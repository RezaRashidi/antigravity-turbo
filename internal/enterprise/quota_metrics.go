package enterprise

import (
	"context"
	"sort"
	"time"
)

// LiveStreamInfo captures lightweight in-memory metadata for an active streaming request.
type LiveStreamInfo struct {
	UserID         string    `json:"user_id"`
	Username       string    `json:"username"`
	ModelID        string    `json:"model_id"`
	Family         string    `json:"family"`
	UpstreamEmail  string    `json:"upstream_account,omitempty"`
	StartedAt      string    `json:"started_at"`
	ElapsedSec     int64     `json:"elapsed_sec"`
	BytesStreamed  int64     `json:"bytes_streamed"`
	EstTokens      int64     `json:"est_tokens"`
	ExactTokens    bool      `json:"exact_tokens"`
	LiveTokPerSec  float64   `json:"live_tok_per_sec"`
	TTFTMs         int64     `json:"ttft_ms"`
	WaitingContent bool      `json:"waiting_content"`
	Phase          string    `json:"phase"`
	StalledSec     int64     `json:"stalled_sec"`
	attemptStartAt time.Time `json:"-"`
	firstContentAt time.Time `json:"-"`
	firstAnswerAt  time.Time `json:"-"`
	lastChunkAt    time.Time `json:"-"`
}

// SetLiveChangeHook registers a non-blocking callback invoked when live streams start, bind upstream, or finish.
func (qe *QuotaEngine) SetLiveChangeHook(fn func()) {
	if qe == nil {
		return
	}
	if fn == nil {
		qe.onLiveChange.Store(nil)
		return
	}
	qe.onLiveChange.Store(&fn)
}

func (qe *QuotaEngine) notifyLiveChange() {
	if qe == nil {
		return
	}
	if p := qe.onLiveChange.Load(); p != nil && *p != nil {
		(*p)()
	}
}

// RegisterStreamCancel binds a live stream's CancelFunc so Suspend/Revoke/Shutdown terminates it immediately.
func (qe *QuotaEngine) RegisterStreamCancel(res *QuotaReservation, cancel context.CancelFunc) {
	qe.RegisterLiveStream(res, "", cancel)
}

// RegisterLiveStream binds a live stream's CancelFunc and lightweight UI metadata (zero DB writes).
func (qe *QuotaEngine) RegisterLiveStream(res *QuotaReservation, username string, cancel context.CancelFunc) {
	if res == nil || cancel == nil {
		return
	}
	if st := qe.getUserState(res.UserID); st != nil {
		now := qe.nowFn().UTC()
		st.mu.Lock()
		st.streamCancels[res.StreamSeq] = cancel
		if st.liveStreams == nil {
			st.liveStreams = make(map[uint64]LiveStreamInfo, 2)
		}
		st.liveStreams[res.StreamSeq] = LiveStreamInfo{
			UserID:    res.UserID,
			Username:  username,
			ModelID:   res.ModelID,
			Family:    res.Family,
			StartedAt: now.Format(time.RFC3339Nano),
		}
		st.mu.Unlock()
		qe.notifyLiveChange()
	}
}

// SetStreamUpstream updates the upstream Google pool account currently serving an active stream.
func (qe *QuotaEngine) SetStreamUpstream(res *QuotaReservation, upstreamEmail string) {
	if res == nil || upstreamEmail == "" {
		return
	}
	if st := qe.getUserState(res.UserID); st != nil {
		changed := false
		st.mu.Lock()
		if info, ok := st.liveStreams[res.StreamSeq]; ok && info.UpstreamEmail != upstreamEmail {
			info.UpstreamEmail = upstreamEmail
			st.liveStreams[res.StreamSeq] = info
			changed = true
		}
		st.mu.Unlock()
		if changed {
			qe.notifyLiveChange()
		}
	}
}

// SetStreamAttemptStart records the final upstream attempt start time so retry waits do not skew live speed/TTFT.
func (qe *QuotaEngine) SetStreamAttemptStart(res *QuotaReservation, t time.Time) {
	if res == nil || t.IsZero() {
		return
	}
	if st := qe.getUserState(res.UserID); st != nil {
		st.mu.Lock()
		if info, ok := st.liveStreams[res.StreamSeq]; ok {
			info.attemptStartAt = t.UTC()
			st.liveStreams[res.StreamSeq] = info
		}
		st.mu.Unlock()
	}
}

// UpdateStreamProgress records throttled in-memory streaming progress for live UI speed display.
func (qe *QuotaEngine) UpdateStreamProgress(res *QuotaReservation, p StreamProgress) {
	if res == nil {
		return
	}
	if st := qe.getUserState(res.UserID); st != nil {
		now := qe.nowFn().UTC()
		st.mu.Lock()
		if info, ok := st.liveStreams[res.StreamSeq]; ok {
			info.BytesStreamed = p.BytesStreamed
			if p.Phase != "" {
				info.Phase = p.Phase
			}
			if p.ExactTokens {
				info.ExactTokens = true
				if tot := p.AnswerTokens + p.ThoughtTokens; tot > 0 {
					info.EstTokens = tot
				}
			} else if p.HasAnswer && p.AnswerTokens > info.EstTokens {
				info.EstTokens = p.AnswerTokens
			}
			if p.HasContent && info.firstContentAt.IsZero() {
				info.firstContentAt = now
			}
			if p.HasAnswer && info.firstAnswerAt.IsZero() {
				info.firstAnswerAt = now
			}
			info.lastChunkAt = now
			st.liveStreams[res.StreamSeq] = info
		}
		st.mu.Unlock()
	}
}

// CancelUserStreams immediately cancels all active in-flight streams belonging to userID.
func (qe *QuotaEngine) CancelUserStreams(userID string) int {
	st := qe.getUserState(userID)
	if st == nil {
		return 0
	}
	st.mu.Lock()
	if len(st.streamCancels) == 0 {
		st.mu.Unlock()
		return 0
	}
	cancels := make([]context.CancelFunc, 0, len(st.streamCancels))
	for seq, fn := range st.streamCancels {
		cancels = append(cancels, fn)
		delete(st.streamCancels, seq)
	}
	st.mu.Unlock()
	for _, fn := range cancels {
		fn()
	}
	return len(cancels)
}

// CancelAllStreams immediately cancels every active in-flight stream across all users during graceful shutdown.
func (qe *QuotaEngine) CancelAllStreams() int {
	qe.mu.RLock()
	states := make([]*userQuotaState, 0, len(qe.users))
	for _, st := range qe.users {
		states = append(states, st)
	}
	qe.mu.RUnlock()

	var cancels []context.CancelFunc
	for _, st := range states {
		st.mu.Lock()
		for seq, fn := range st.streamCancels {
			cancels = append(cancels, fn)
			delete(st.streamCancels, seq)
		}
		st.mu.Unlock()
	}
	for _, fn := range cancels {
		fn()
	}
	return len(cancels)
}

// ActiveStreamCounts returns total active streams and per-user active stream counts.
func (qe *QuotaEngine) ActiveStreamCounts() (total int, byUser map[string]int) {
	total, byUser, _, _ = qe.ActiveStreamsSnapshot()
	return total, byUser
}

// ActiveStreamsSnapshot returns total active streams, counts per user and upstream account, and live stream details.
func (qe *QuotaEngine) ActiveStreamsSnapshot() (total int, byUser map[string]int, byUpstream map[string]int, details []LiveStreamInfo) {
	now := qe.nowFn().UTC()
	qe.mu.RLock()
	entries := make([]struct {
		uid string
		st  *userQuotaState
	}, 0, len(qe.users))
	for uid, st := range qe.users {
		entries = append(entries, struct {
			uid string
			st  *userQuotaState
		}{uid, st})
	}
	qe.mu.RUnlock()

	byUser = make(map[string]int, len(entries))
	byUpstream = make(map[string]int, 4)
	details = make([]LiveStreamInfo, 0, 8)
	for _, e := range entries {
		e.st.mu.Lock()
		n := e.st.activeStreams
		if n > 0 {
			total += n
			byUser[e.uid] = n
		}
		for _, info := range e.st.liveStreams {
			if info.UpstreamEmail != "" {
				byUpstream[info.UpstreamEmail]++
			}
			if t, err := time.Parse(time.RFC3339Nano, info.StartedAt); err == nil {
				elMs := now.Sub(t).Milliseconds()
				if elMs >= 0 {
					info.ElapsedSec = elMs / 1000
				}
				speedBase := t
				if !info.attemptStartAt.IsZero() {
					speedBase = info.attemptStartAt
				}
				speedElMs := now.Sub(speedBase).Milliseconds()
				if !info.firstContentAt.IsZero() {
					if ttft := info.firstContentAt.Sub(speedBase).Milliseconds(); ttft >= 0 {
						info.TTFTMs = ttft
					}
					info.WaitingContent = false
				} else {
					info.WaitingContent = true
				}
				if info.Phase == "" {
					if !info.firstAnswerAt.IsZero() {
						info.Phase = "streaming"
					} else if !info.firstContentAt.IsZero() {
						info.Phase = "thinking"
					} else {
						info.Phase = "waiting"
					}
				}
				if info.Phase == "streaming" && !info.firstAnswerAt.IsZero() && info.EstTokens > 0 && !info.ExactTokens {
					if ansMs := now.Sub(info.firstAnswerAt).Milliseconds(); ansMs >= 300 {
						info.LiveTokPerSec = round1(float64(info.EstTokens) * 1000.0 / float64(ansMs))
					}
				} else if info.ExactTokens && info.EstTokens > 0 && speedElMs >= 300 {
					info.LiveTokPerSec = round1(float64(info.EstTokens) * 1000.0 / float64(speedElMs))
				}
				stallThresh := int64(30)
				if info.Phase == "streaming" {
					stallThresh = 15
				}
				if !info.lastChunkAt.IsZero() {
					if stSec := int64(now.Sub(info.lastChunkAt).Seconds()); stSec >= stallThresh {
						info.StalledSec = stSec
					}
				}
			} else {
				info.WaitingContent = info.firstContentAt.IsZero()
			}
			details = append(details, info)
		}
		e.st.mu.Unlock()
	}
	sort.Slice(details, func(i, j int) bool {
		if details[i].StartedAt != details[j].StartedAt {
			return details[i].StartedAt < details[j].StartedAt
		}
		return details[i].Username < details[j].Username
	})
	return total, byUser, byUpstream, details
}

// Recent24hUsageByUser returns total effective tokens consumed per user in the last 24h for one family.
func (qe *QuotaEngine) Recent24hUsageByUser(family string) map[string]int64 {
	cutoff := qe.nowFn().UTC().Add(-24 * time.Hour)
	qe.mu.RLock()
	entries := make([]struct {
		uid string
		st  *userQuotaState
	}, 0, len(qe.users))
	for uid, st := range qe.users {
		entries = append(entries, struct {
			uid string
			st  *userQuotaState
		}{uid, st})
	}
	qe.mu.RUnlock()

	out := make(map[string]int64, len(entries))
	for _, e := range entries {
		e.st.mu.Lock()
		var sum int64
		for _, ev := range e.st.events {
			if ev.at.Before(cutoff) {
				continue
			}
			if family != "" && family != "all" && ev.family != family {
				continue
			}
			sum += ev.effectiveTokens
		}
		e.st.mu.Unlock()
		if sum > 0 {
			out[e.uid] = sum
		}
	}
	return out
}
