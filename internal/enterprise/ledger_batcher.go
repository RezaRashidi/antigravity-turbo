package enterprise

import (
	"context"
	"sync"
	"sync/atomic"
	"time"
)

const (
	ledgerBatchChanCap  = 4096
	ledgerBatchMaxSize  = 64
	ledgerBatchInterval = 250 * time.Millisecond
	touchFlushInterval  = 5 * time.Second
	touchDebounceWindow = 60 * time.Second
)

type tokenTouch struct {
	tokenID  string
	ip       string
	subnet24 string
	at       time.Time
}

// LedgerBatcher serializes durable usage ledger writes and debounced token touches into batched
// SQLite transactions so the hot SSE proxy path never blocks on disk fsync.
type LedgerBatcher struct {
	store  *Store
	hubLog *HubLogger
	ch     chan LedgerEntry
	done   chan struct{}
	closed atomic.Bool
	closeM sync.RWMutex

	touchMu     sync.Mutex
	pendingT    map[string]tokenTouch
	lastFlushed map[string]tokenTouch
}

// NewLedgerBatcher starts a background writer loop that must be drained via Close.
func NewLedgerBatcher(store *Store) *LedgerBatcher {
	lb := &LedgerBatcher{
		store:       store,
		ch:          make(chan LedgerEntry, ledgerBatchChanCap),
		done:        make(chan struct{}),
		pendingT:    make(map[string]tokenTouch, 32),
		lastFlushed: make(map[string]tokenTouch, 64),
	}
	go lb.loop()
	return lb
}

// SetLogger attaches an optional HubLogger so SQLite batch write failures are surfaced instead of ignored.
func (lb *LedgerBatcher) SetLogger(l *HubLogger) {
	if lb != nil {
		lb.hubLog = l
	}
}

// EnqueueLedger submits a completed usage ledger row; falls back to sync write if queue is full.
func (lb *LedgerBatcher) EnqueueLedger(entry LedgerEntry) {
	if entry.CreatedAt.IsZero() {
		entry.CreatedAt = time.Now().UTC()
	}
	lb.closeM.RLock()
	if lb.closed.Load() {
		lb.closeM.RUnlock()
		lb.flushBatch([]LedgerEntry{entry}, nil)
		return
	}
	select {
	case lb.ch <- entry:
		lb.closeM.RUnlock()
		return
	default:
		lb.closeM.RUnlock()
		lb.flushBatch([]LedgerEntry{entry}, nil)
	}
}

// EnqueueTokenTouch records 60s-debounced last_used_at/last_ip updates without contending on the ledger channel.
func (lb *LedgerBatcher) EnqueueTokenTouch(tokenID, ip string, at time.Time) {
	if tokenID == "" || lb.closed.Load() {
		return
	}
	utc := at.UTC()
	lb.touchMu.Lock()
	if prev, ok := lb.lastFlushed[tokenID]; ok && prev.ip == ip && utc.Sub(prev.at) < touchDebounceWindow {
		lb.touchMu.Unlock()
		return
	}
	if len(lb.pendingT) < 2048 {
		lb.pendingT[tokenID] = tokenTouch{tokenID: tokenID, ip: ip, subnet24: subnet24Of(ip), at: utc}
	}
	lb.touchMu.Unlock()
}

// Close flushes all queued ledger entries and token touches cleanly and waits for the background goroutine to exit.
func (lb *LedgerBatcher) Close() {
	lb.closeM.Lock()
	if !lb.closed.Swap(true) {
		close(lb.ch)
	}
	lb.closeM.Unlock()
	<-lb.done
}

func (lb *LedgerBatcher) drainTouches() map[string]tokenTouch {
	lb.touchMu.Lock()
	defer lb.touchMu.Unlock()
	if len(lb.pendingT) == 0 {
		return nil
	}
	out := lb.pendingT
	lb.pendingT = make(map[string]tokenTouch, 32)
	if len(lb.lastFlushed) > 4096 {
		clear(lb.lastFlushed)
	}
	for k, v := range out {
		lb.lastFlushed[k] = v
	}
	return out
}

func (lb *LedgerBatcher) loop() {
	defer close(lb.done)
	ticker := time.NewTicker(ledgerBatchInterval)
	defer ticker.Stop()
	touchTicker := time.NewTicker(touchFlushInterval)
	defer touchTicker.Stop()

	entries := make([]LedgerEntry, 0, ledgerBatchMaxSize)
	flush := func(includeTouches bool) {
		var touches map[string]tokenTouch
		if includeTouches {
			touches = lb.drainTouches()
		}
		if len(entries) == 0 && len(touches) == 0 {
			return
		}
		lb.flushBatch(entries, touches)
		entries = entries[:0]
	}

	for {
		select {
		case e, ok := <-lb.ch:
			if !ok {
				flush(true)
				return
			}
			entries = append(entries, e)
			if len(entries) >= ledgerBatchMaxSize {
				flush(false)
			}
		case <-ticker.C:
			flush(false)
		case <-touchTicker.C:
			flush(true)
		}
	}
}

func (lb *LedgerBatcher) flushBatch(entries []LedgerEntry, touches map[string]tokenTouch) {
	if lb.store == nil || lb.store.writerDB == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	tx, err := lb.store.writerDB.BeginTx(ctx, nil)
	if err != nil {
		if lb.hubLog != nil {
			lb.hubLog.Error("ledger", "batch begin tx failed", map[string]any{"error": err.Error()})
		}
		return
	}
	defer func() { _ = tx.Rollback() }()

	if len(entries) > 0 {
		stmt, err := tx.PrepareContext(ctx, `
			INSERT INTO enterprise_usage_ledger (
				user_id, token_id, model_id, family, input_tokens, uncached_input_tokens,
				cache_read_tokens, cache_creation_tokens, output_tokens, thoughts_tokens,
				effective_tokens, cache_hit_pct, cache_status, cache_savings_usd,
				cost_usd_display, ttft_ms, duration_ms, tok_per_sec, decode_tok_per_sec,
				concurrent_at_start, cascade_hash, aborted, client_ip, upstream_account_id,
				upstream_account, upstream_5h_rem_pct, upstream_week_rem_pct, status_code, created_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`)
		if err == nil {
			for _, e := range entries {
				_, _ = stmt.ExecContext(ctx,
					e.UserID, e.TokenID, e.ModelID, e.Family, e.InputTokens, e.UncachedInputTokens,
					e.CacheReadTokens, e.CacheCreationTokens, e.OutputTokens, e.ThoughtsTokens,
					e.EffectiveTokens, e.CacheHitPct, e.CacheStatus, e.CacheSavingsUSD,
					e.CostUSDDisplay, e.TTFTMs, e.DurationMs, e.TokPerSec, e.DecodeTokPerSec,
					e.ConcurrentAtStart, e.CascadeHash, boolToInt(e.Aborted), e.ClientIP,
					e.UpstreamAccountID, e.UpstreamAccount, e.Upstream5hRemPct, e.UpstreamWeekRemPct,
					e.StatusCode, e.CreatedAt.UTC().Format(time.RFC3339Nano),
				)
			}
			_ = stmt.Close()
		}
	}
	if len(touches) > 0 {
		stmt, err := tx.PrepareContext(ctx, `
			UPDATE enterprise_tokens SET last_used_at = ?, last_ip = ?, last_subnet24 = ? WHERE id = ?
		`)
		if err == nil {
			for _, t := range touches {
				_, _ = stmt.ExecContext(ctx, t.at.Format(time.RFC3339), t.ip, t.subnet24, t.tokenID)
			}
			_ = stmt.Close()
		}
	}
	if err := tx.Commit(); err != nil && lb.hubLog != nil {
		lb.hubLog.Error("ledger", "batch commit failed", map[string]any{"entries": len(entries), "touches": len(touches), "error": err.Error()})
	}
}
