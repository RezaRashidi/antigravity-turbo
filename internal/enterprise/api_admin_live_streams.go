package enterprise

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"
)

const (
	maxAdminLiveSSEClients  = 16
	liveSSEActiveTickPeriod = 1 * time.Second
	liveSSEKeepalivePeriod  = 15 * time.Second
	liveSSECoalesceDebounce = 50 * time.Millisecond
)

// liveStreamHub fans out non-blocking notifications to admin Overview SSE subscribers
// and closes them immediately when the worker enters graceful shutdown or reload drain.
type liveStreamHub struct {
	mu      sync.Mutex
	subs    map[chan struct{}]struct{}
	closed  bool
	closeCh chan struct{}
}

func newLiveStreamHub() *liveStreamHub {
	return &liveStreamHub{
		subs:    make(map[chan struct{}]struct{}, 4),
		closeCh: make(chan struct{}),
	}
}

func (lh *liveStreamHub) Subscribe() (chan struct{}, <-chan struct{}, bool) {
	if lh == nil {
		return nil, nil, false
	}
	lh.mu.Lock()
	defer lh.mu.Unlock()
	if lh.closed || len(lh.subs) >= maxAdminLiveSSEClients {
		return nil, nil, false
	}
	ch := make(chan struct{}, 1)
	lh.subs[ch] = struct{}{}
	return ch, lh.closeCh, true
}

func (lh *liveStreamHub) Unsubscribe(ch chan struct{}) {
	if lh == nil || ch == nil {
		return
	}
	lh.mu.Lock()
	delete(lh.subs, ch)
	lh.mu.Unlock()
}

// Notify wakes all connected admin SSE listeners without blocking stream hot paths.
func (lh *liveStreamHub) Notify() {
	if lh == nil {
		return
	}
	lh.mu.Lock()
	if !lh.closed {
		for ch := range lh.subs {
			select {
			case ch <- struct{}{}:
			default:
			}
		}
	}
	lh.mu.Unlock()
}

// CloseAll terminates all active admin SSE listeners immediately so graceful drain never blocks on open tabs.
func (lh *liveStreamHub) CloseAll() {
	if lh == nil {
		return
	}
	lh.mu.Lock()
	if !lh.closed {
		lh.closed = true
		close(lh.closeCh)
		for ch := range lh.subs {
			delete(lh.subs, ch)
		}
	}
	lh.mu.Unlock()
}

func (h *Hub) buildLiveStreamsPayload() map[string]any {
	totalStreams, byUser, byUpstream, liveStreams := h.quota.ActiveStreamsSnapshot()
	if liveStreams == nil {
		liveStreams = []LiveStreamInfo{}
	}
	if byUpstream == nil {
		byUpstream = map[string]int{}
	}
	return map[string]any{
		"ok":                  true,
		"active_streams":      totalStreams,
		"active_stream_users": len(byUser),
		"active_by_upstream":  byUpstream,
		"live_streams":        liveStreams,
		"server_time":         time.Now().UTC().Format(time.RFC3339),
	}
}

// handleAdminOverviewLive returns an ultra-lightweight (<1 KB, pure in-memory, zero SQLite) snapshot
// of live active streams for fast fallback polling and instant manual refresh.
func (h *Hub) handleAdminOverviewLive(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := h.requireAdminSession(w, r); !ok {
		return
	}
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "GET required"})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, h.buildLiveStreamsPayload())
}

// handleAdminOverviewEvents streams live active-stream transitions and 1-second speed ticks via SSE.
func (h *Hub) handleAdminOverviewEvents(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := h.requireAdminSession(w, r); !ok {
		return
	}
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "GET required"})
		return
	}
	if h.draining.Load() || h.liveHub == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "hub_draining"})
		return
	}
	subCh, closeCh, ok := h.liveHub.Subscribe()
	if !ok {
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "too_many_live_stream_subscribers"})
		return
	}
	defer h.liveHub.Unsubscribe(subCh)

	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	flush := func() {
		if rc.Flush() != nil {
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
		}
	}

	writeSnapshot := func() (activeCount int, ok bool) {
		payload := h.buildLiveStreamsPayload()
		raw, err := json.Marshal(payload)
		if err != nil {
			return 0, false
		}
		if _, err := fmt.Fprintf(w, "event: live\ndata: %s\n\n", raw); err != nil {
			return 0, false
		}
		flush()
		if n, _ := payload["active_streams"].(int); n > 0 {
			return n, true
		}
		return 0, true
	}

	activeCount, ok := writeSnapshot()
	if !ok {
		return
	}

	activeTicker := time.NewTicker(liveSSEActiveTickPeriod)
	defer activeTicker.Stop()
	keepaliveTicker := time.NewTicker(liveSSEKeepalivePeriod)
	defer keepaliveTicker.Stop()

	var debounceTimer *time.Timer
	var debounceCh <-chan time.Time
	stopDebounce := func() {
		if debounceTimer != nil {
			if !debounceTimer.Stop() {
				select {
				case <-debounceTimer.C:
				default:
				}
			}
			debounceTimer = nil
			debounceCh = nil
		}
	}
	defer stopDebounce()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-closeCh:
			return
		case <-subCh:
			if debounceTimer == nil {
				debounceTimer = time.NewTimer(liveSSECoalesceDebounce)
				debounceCh = debounceTimer.C
			}
		case <-debounceCh:
			debounceTimer = nil
			debounceCh = nil
			activeCount, ok = writeSnapshot()
			if !ok {
				return
			}
		case <-activeTicker.C:
			if activeCount > 0 {
				activeCount, ok = writeSnapshot()
				if !ok {
					return
				}
			}
		case <-keepaliveTicker.C:
			if _, err := fmt.Fprint(w, "event: ping\ndata: {}\n\n"); err != nil {
				return
			}
			flush()
		}
	}
}
