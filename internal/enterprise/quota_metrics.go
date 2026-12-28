package enterprise

import (
	"context"
	"time"
)

// RegisterStreamCancel binds a live stream's CancelFunc so Suspend/Revoke/Shutdown terminates it immediately.
func (qe *QuotaEngine) RegisterStreamCancel(res *QuotaReservation, cancel context.CancelFunc) {
	if res == nil || cancel == nil {
		return
	}
	if st := qe.getUserState(res.UserID); st != nil {
		st.mu.Lock()
		st.streamCancels[res.StreamSeq] = cancel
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
	for _, e := range entries {
		e.st.mu.Lock()
		n := e.st.activeStreams
		e.st.mu.Unlock()
		if n > 0 {
			total += n
			byUser[e.uid] = n
		}
	}
	return total, byUser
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
