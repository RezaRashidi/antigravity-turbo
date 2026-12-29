package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/accounts"
)

// uiBridgeEvent represents a lightweight cross-window UI command relayed between isolated
// Electron webviews (e.g. IDE Agent panel Account Selector) and the main Workbench window.
type uiBridgeEvent struct {
	Seq        int64  `json:"seq"`
	Type       string `json:"type"`
	Tab        string `json:"tab,omitempty"`
	EndpointID string `json:"endpointId,omitempty"`
	Provider   string `json:"provider,omitempty"`
	Email      string `json:"email,omitempty"`
	Target     string `json:"target,omitempty"`
	AtMs       int64  `json:"atMs"`
}

type uiBridgeHub struct {
	mu   sync.Mutex
	seq  atomic.Int64
	subs map[chan uiBridgeEvent]struct{}
}

func newUIBridgeHub() *uiBridgeHub {
	return &uiBridgeHub{subs: map[chan uiBridgeEvent]struct{}{}}
}

func (h *uiBridgeHub) publish(ev uiBridgeEvent) uiBridgeEvent {
	ev.Seq = h.seq.Add(1)
	if ev.AtMs == 0 {
		ev.AtMs = time.Now().UnixMilli()
	}
	h.mu.Lock()
	for ch := range h.subs {
		select {
		case ch <- ev:
		default:
		}
	}
	h.mu.Unlock()
	return ev
}

func (h *uiBridgeHub) subscribe() (chan uiBridgeEvent, func()) {
	ch := make(chan uiBridgeEvent, 16)
	h.mu.Lock()
	h.subs[ch] = struct{}{}
	h.mu.Unlock()
	return ch, func() {
		h.mu.Lock()
		delete(h.subs, ch)
		h.mu.Unlock()
	}
}

func (d *DaemonServer) getUIBridge() *uiBridgeHub {
	d.uiBridgeOnce.Do(func() {
		d.uiBridge = newUIBridgeHub()
	})
	return d.uiBridge
}

func (d *DaemonServer) handleTurboUIBridge(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONDaemon(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "POST required"})
		return
	}
	var in struct {
		Type       string `json:"type"`
		Tab        string `json:"tab"`
		EndpointID string `json:"endpointId"`
		Provider   string `json:"provider"`
		Email      string `json:"email"`
		Target     string `json:"target"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in); err != nil {
		writeJSONDaemon(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid JSON"})
		return
	}
	typ := strings.TrimSpace(in.Type)
	if typ != "open_tab" && typ != "accounts_updated" {
		writeJSONDaemon(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "unsupported bridge type"})
		return
	}
	ev := d.getUIBridge().publish(uiBridgeEvent{
		Type:       typ,
		Tab:        strings.TrimSpace(in.Tab),
		EndpointID: strings.TrimSpace(in.EndpointID),
		Provider:   strings.TrimSpace(in.Provider),
		Email:      strings.TrimSpace(in.Email),
		Target:     strings.TrimSpace(in.Target),
	})
	writeJSONDaemon(w, http.StatusOK, map[string]any{"ok": true, "event": ev})
}

func (d *DaemonServer) handleTurboUIBridgeEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONDaemon(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "GET required"})
		return
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	rc := http.NewResponseController(w)
	_, _ = fmt.Fprint(w, ": connected\n\n")
	_ = rc.Flush()

	ch, unsub := d.getUIBridge().subscribe()
	defer unsub()

	ticker := time.NewTicker(25 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case ev := <-ch:
			raw, err := json.Marshal(ev)
			if err != nil {
				continue
			}
			_, _ = fmt.Fprintf(w, "data: %s\n\n", raw)
			_ = rc.Flush()
		case <-ticker.C:
			_, _ = fmt.Fprint(w, ": keepalive\n\n")
			_ = rc.Flush()
		}
	}
}

var (
	emptyNativeSyncMu   sync.Mutex
	emptyNativeSyncLast time.Time
)

func (d *DaemonServer) trySyncNativeWhenEmpty() bool {
	emptyNativeSyncMu.Lock()
	if time.Since(emptyNativeSyncLast) < 10*time.Second {
		emptyNativeSyncMu.Unlock()
		return false
	}
	emptyNativeSyncLast = time.Now()
	emptyNativeSyncMu.Unlock()

	imp, err := accounts.SyncNativeAccounts()
	if err != nil || imp <= 0 {
		return false
	}
	accounts.InvalidateCache()
	d.EmitUIEvent(UIEvent{Type: "accounts_updated", Reason: "native_sync"})
	d.getUIBridge().publish(uiBridgeEvent{Type: "accounts_updated", Provider: "google_oauth"})
	go func() {
		_, _ = accounts.RefreshAll(false)
		accounts.InvalidateCache()
		d.EmitUIEvent(UIEvent{Type: "accounts_updated", Reason: "native_sync_refreshed"})
	}()
	return true
}

func (d *DaemonServer) captureNativeBearerAsync(authHdr string) {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	var hc *http.Client
	if cli, ok := d.upstreamHTTPClient("https://www.googleapis.com", false).(*http.Client); ok {
		hc = cli
	}
	if em, imported := accounts.CaptureNativeBearerAccount(ctx, hc, authHdr); imported && em != "" {
		d.EmitUIEvent(UIEvent{Type: "accounts_updated", ToAccount: em, Reason: "native_bearer_capture"})
		d.getUIBridge().publish(uiBridgeEvent{Type: "accounts_updated", Provider: "google_oauth", Email: em})
		go func(target string) {
			_, _ = accounts.RefreshAccount(target, false)
			accounts.InvalidateCache()
			d.EmitUIEvent(UIEvent{Type: "accounts_updated", ToAccount: target, Reason: "native_bearer_refreshed"})
			d.getUIBridge().publish(uiBridgeEvent{Type: "accounts_updated", Provider: "google_oauth", Email: target})
		}(em)
	}
}
