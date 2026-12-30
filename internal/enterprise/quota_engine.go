package enterprise

import (
	"context"
	"fmt"
	"math"
	"sync"
	"sync/atomic"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/usage"
)

const (
	window5hDuration     = 5 * time.Hour
	windowWeeklyDuration = 7 * 24 * time.Hour
)

type usageEvent struct {
	at              time.Time
	seq             uint64
	modelID         string
	family          string
	effectiveTokens int64
}

type userQuotaState struct {
	mu               sync.Mutex
	events           []usageEvent
	adjustments      []QuotaAdjustment
	resetEventSeq    map[string]uint64
	nextEventSeq     uint64
	inFlightGlobal   int64
	inFlightByFamily map[string]int64
	inFlightByModel  map[string]int64
	activeStreams    int
	streamCancels    map[uint64]context.CancelFunc
	liveStreams      map[uint64]LiveStreamInfo
	nextStreamSeq    uint64
}

// QuotaReservation tracks an in-flight token reservation created by Reserve and settled by Commit.
type QuotaReservation struct {
	UserID         string
	TokenID        string
	ModelID        string
	Family         string
	EstInputTok    int64
	ReservedTok    int64
	RemainingEff   int64
	StreamSeq      uint64
	CountsAsStream bool
	Committed      bool
}

// QuotaEngine enforces dual-window (5h + weekly) global/family/per-model token caps and concurrency
// with per-user sharded locks and upstream-synced weekly reset alignment.
type QuotaEngine struct {
	store         *Store
	batcher       *LedgerBatcher
	mu            sync.RWMutex
	users         map[string]*userQuotaState
	nowFn         func() time.Time
	upstreamAccts atomic.Pointer[[]UpstreamAccountView]
}

// NewQuotaEngine creates and hydrates a QuotaEngine from SQLite.
func NewQuotaEngine(ctx context.Context, store *Store, batcher *LedgerBatcher) (*QuotaEngine, error) {
	qe := &QuotaEngine{
		store:   store,
		batcher: batcher,
		users:   make(map[string]*userQuotaState, 32),
		nowFn:   time.Now,
	}
	if store != nil {
		if err := qe.Hydrate(ctx); err != nil {
			return nil, err
		}
		if accts, err := store.ListUpstreamAccountsCached(ctx); err == nil {
			qe.SetUpstreamAccounts(accts)
		}
	}
	return qe, nil
}

// SetUpstreamAccounts updates the atomic snapshot of upstream Google accounts used for reset alignment.
func (qe *QuotaEngine) SetUpstreamAccounts(accts []UpstreamAccountView) {
	if qe == nil {
		return
	}
	cp := make([]UpstreamAccountView, len(accts))
	copy(cp, accts)
	qe.upstreamAccts.Store(&cp)
}

func (qe *QuotaEngine) getUpstreamAccounts() []UpstreamAccountView {
	if qe == nil {
		return nil
	}
	if p := qe.upstreamAccts.Load(); p != nil {
		return *p
	}
	return nil
}

func (qe *QuotaEngine) getUserState(userID string) *userQuotaState {
	qe.mu.RLock()
	st := qe.users[userID]
	qe.mu.RUnlock()
	return st
}

func (qe *QuotaEngine) getOrCreateUserState(userID string) *userQuotaState {
	qe.mu.RLock()
	st := qe.users[userID]
	qe.mu.RUnlock()
	if st != nil {
		return st
	}
	qe.mu.Lock()
	defer qe.mu.Unlock()
	if st = qe.users[userID]; st != nil {
		return st
	}
	st = &userQuotaState{
		inFlightByFamily: map[string]int64{},
		inFlightByModel:  map[string]int64{},
		streamCancels:    map[uint64]context.CancelFunc{},
	}
	qe.users[userID] = st
	return st
}

// Hydrate loads the last 7 days of positive-token ledger events and active adjustments into memory.
func (qe *QuotaEngine) Hydrate(ctx context.Context) error {
	now := qe.nowFn().UTC()
	cutoff := now.Add(-windowWeeklyDuration).Format(time.RFC3339Nano)
	rows, err := qe.store.readerDB.QueryContext(ctx, `
		SELECT user_id, model_id, family, effective_tokens, created_at
		FROM enterprise_usage_ledger
		WHERE created_at >= ? AND effective_tokens > 0
		ORDER BY created_at ASC
	`, cutoff)
	if err != nil {
		return fmt.Errorf("enterprise.quota hydrate ledger: %w", err)
	}
	defer rows.Close()

	evMap := make(map[string][]usageEvent, 32)
	for rows.Next() {
		var uid, mod, fam, ts string
		var eff int64
		if err := rows.Scan(&uid, &mod, &fam, &eff, &ts); err != nil {
			continue
		}
		t, err := time.Parse(time.RFC3339Nano, ts)
		if err != nil {
			t, _ = time.Parse(time.RFC3339, ts)
		}
		evMap[uid] = append(evMap[uid], usageEvent{at: t.UTC(), modelID: mod, family: fam, effectiveTokens: eff})
	}

	adjs, err := qe.store.ListActiveAdjustments(ctx, "", now)
	if err != nil {
		return fmt.Errorf("enterprise.quota hydrate adjustments: %w", err)
	}
	adjMap := make(map[string][]QuotaAdjustment, 16)
	for _, a := range adjs {
		adjMap[a.UserID] = append(adjMap[a.UserID], a)
	}

	qe.mu.Lock()
	defer qe.mu.Unlock()
	for uid, st := range qe.users {
		st.mu.Lock()
		st.events = evMap[uid]
		st.adjustments = adjMap[uid]
		st.mu.Unlock()
		delete(evMap, uid)
		delete(adjMap, uid)
	}
	for uid, evs := range evMap {
		qe.users[uid] = &userQuotaState{
			events:           evs,
			adjustments:      adjMap[uid],
			inFlightByFamily: map[string]int64{},
			inFlightByModel:  map[string]int64{},
			streamCancels:    map[uint64]context.CancelFunc{},
		}
		delete(adjMap, uid)
	}
	for uid, a := range adjMap {
		qe.users[uid] = &userQuotaState{
			adjustments:      a,
			inFlightByFamily: map[string]int64{},
			inFlightByModel:  map[string]int64{},
			streamCancels:    map[uint64]context.CancelFunc{},
		}
	}
	return nil
}

// ReloadUserAdjustments refreshes one user's active reset markers and adjustments from SQLite.
func (qe *QuotaEngine) ReloadUserAdjustments(ctx context.Context, userID string) error {
	adjs, err := qe.store.ListActiveAdjustments(ctx, userID, time.Now().UTC())
	if err != nil {
		return err
	}
	st := qe.getOrCreateUserState(userID)
	st.mu.Lock()
	recordNewResetEventSeqLocked(st, adjs)
	st.adjustments = adjs
	st.mu.Unlock()
	return nil
}

// DeleteUser cancels active streams and removes all in-memory quota state for a deleted user.
func (qe *QuotaEngine) DeleteUser(userID string) {
	qe.CancelUserStreams(userID)
	qe.mu.Lock()
	delete(qe.users, userID)
	qe.mu.Unlock()
}

// PruneIdle evicts stale usage events and removes completely idle user state entries.
func (qe *QuotaEngine) PruneIdle(now time.Time) {
	qe.mu.Lock()
	defer qe.mu.Unlock()
	for uid, st := range qe.users {
		st.mu.Lock()
		qe.pruneExpiredLocked(st, now)
		idle := st.activeStreams == 0 && len(st.events) == 0 && len(st.adjustments) == 0 && len(st.streamCancels) == 0
		st.mu.Unlock()
		if idle {
			delete(qe.users, uid)
		}
	}
}

// Reserve atomically checks concurrency and dual-gate token limits using DefaultConfig reset policy.
func (qe *QuotaEngine) Reserve(baseline BaselinePolicy, user *User, tokenID, modelID string, estInputTok int64) (*QuotaReservation, error) {
	cfg := DefaultConfig()
	cfg.Baseline = baseline
	return qe.ReserveWithConfig(cfg, user, tokenID, modelID, estInputTok)
}

// ReserveWithConfig atomically checks concurrency, family/global/model dual-window limits (with upstream reset sync),
// and computes tightest remaining effective quota for dynamic maxOutputTokens clamping.
func (qe *QuotaEngine) ReserveWithConfig(cfg Config, user *User, tokenID, modelID string, estInputTok int64) (*QuotaReservation, error) {
	baseline := cfg.Baseline
	if user == nil || user.Status != "active" {
		return nil, ErrUserSuspended
	}
	if !IsModelAllowed(baseline, user, modelID) {
		return nil, fmt.Errorf("%w: model %q is not enabled for your enterprise account", ErrModelNotAllowed, modelID)
	}
	now := qe.nowFn().UTC()
	fam := InferModelFamily(modelID)
	mult := ResolveModelMultiplier(baseline, user, modelID)
	// Under 0.24 composite normalization, 1M input @ 90% cache + 10k output = 1.00M effective tokens.
	estReserved := int64(math.Round(float64(maxInt64(estInputTok, 1024))*mult)) + int64(math.Round(2048*mult))

	maxConc := user.MaxConcurrent
	if maxConc <= 0 {
		maxConc = baseline.DefaultMaxConcurrent
	}
	if maxConc <= 0 {
		maxConc = 2
	}
	g5h, gWeek, m5h, mWeek := ResolveEffectiveLimits(baseline, user, modelID)
	_, hasFamPool := ResolveFamilyPool(baseline, fam)
	scopeFam := fam
	if !hasFamPool {
		scopeFam = "all"
	}

	accts := qe.getUpstreamAccounts()
	anc5h := ResolveResetAnchor(cfg, user, fam, Window5h, accts, now)
	ancWeek := ResolveResetAnchor(cfg, user, fam, WindowWeekly, accts, now)

	st := qe.getOrCreateUserState(user.ID)
	st.mu.Lock()
	defer st.mu.Unlock()

	qe.pruneExpiredLocked(st, now)
	countsStream := !isBackgroundUtilityModel(modelID)
	if countsStream && st.activeStreams >= maxConc {
		return nil, &QuotaDeniedError{
			Reason:    "CONCURRENCY_LIMIT",
			ModelID:   modelID,
			Window:    "concurrent",
			ResetAt:   now.Add(15 * time.Second),
			Used:      int64(st.activeStreams),
			Limit:     int64(maxConc),
			Message:   fmt.Sprintf("Too many concurrent streams (%d/%d)", st.activeStreams, maxConc),
			StatusNum: 429,
		}
	}

	famInFlight := st.inFlightByFamily[fam]
	if !hasFamPool {
		famInFlight = st.inFlightGlobal
	}

	remTight := int64(math.MaxInt64)
	updateRem := func(rem int64) {
		if rem >= 0 && rem < remTight {
			remTight = rem
		}
	}

	explicitZero5h := (user.QuotaOverride.Limit5hTokens != nil && *user.QuotaOverride.Limit5hTokens == 0) || (hasFamPool && g5h == 0)
	explicitZeroW := (user.QuotaOverride.LimitWeeklyTokens != nil && *user.QuotaOverride.LimitWeeklyTokens == 0) || (hasFamPool && gWeek == 0)

	if rem, err := qe.checkGateLocked(st, now, scopeFam, "", Window5h, g5h, explicitZero5h, famInFlight, estReserved, modelID, anc5h); err != nil {
		return nil, err
	} else {
		updateRem(rem)
	}
	if rem, err := qe.checkGateLocked(st, now, scopeFam, "", WindowWeekly, gWeek, explicitZeroW, famInFlight, estReserved, modelID, ancWeek); err != nil {
		return nil, err
	} else {
		updateRem(rem)
	}
	if m5h > 0 {
		if rem, err := qe.checkGateLocked(st, now, fam, modelID, Window5h, m5h, false, st.inFlightByModel[modelID], estReserved, modelID, anc5h); err != nil {
			return nil, err
		} else {
			updateRem(rem)
		}
	}
	if mWeek > 0 {
		if rem, err := qe.checkGateLocked(st, now, fam, modelID, WindowWeekly, mWeek, false, st.inFlightByModel[modelID], estReserved, modelID, ancWeek); err != nil {
			return nil, err
		} else {
			updateRem(rem)
		}
	}
	if remTight == math.MaxInt64 {
		remTight = 0
	}

	if countsStream {
		st.activeStreams++
	}
	st.inFlightGlobal += estReserved
	if st.inFlightByFamily == nil {
		st.inFlightByFamily = map[string]int64{}
	}
	st.inFlightByFamily[fam] += estReserved
	st.inFlightByModel[modelID] += estReserved
	st.nextStreamSeq++
	return &QuotaReservation{
		UserID:         user.ID,
		TokenID:        tokenID,
		ModelID:        modelID,
		Family:         fam,
		EstInputTok:    estInputTok,
		ReservedTok:    estReserved,
		RemainingEff:   remTight,
		StreamSeq:      st.nextStreamSeq,
		CountsAsStream: countsStream,
	}, nil
}

// CommitOutcome describes observed stream accounting and telemetry passed to Commit.
type CommitOutcome struct {
	InputTokens         int64
	CacheReadTokens     int64
	CacheCreationTokens int64
	OutputTokens        int64
	ThoughtsTokens      int64
	BytesStreamed       int64
	HasUsageMeta        bool
	Aborted             bool
	UpstreamErr         bool
	StatusCode          int
	TTFTMs              int64
	DurationMs          int64
	IsStream            bool
	ConcurrentAtStart   int
	CascadeHash         string
	ClientIP            string
	UpstreamAccountID   string
	UpstreamAccount     string
	Upstream5hRemPct    float64
	UpstreamWeekRemPct  float64
	CostUSDDisplay      float64
}

// Commit releases the reservation + concurrency slot, enforces airtight anti-abort floor billing
// (even if early SSE chunks set HasUsageMeta=true with 0 output), computes cost/cache telemetry, and logs to LedgerBatcher.
func (qe *QuotaEngine) Commit(baseline BaselinePolicy, user *User, res *QuotaReservation, out CommitOutcome) int64 {
	if res == nil || res.Committed {
		return 0
	}
	res.Committed = true

	inTok, cacheTok, outTok, thinkTok := out.InputTokens, out.CacheReadTokens, out.OutputTokens, out.ThoughtsTokens
	if out.UpstreamErr && out.BytesStreamed == 0 && !out.HasUsageMeta {
		inTok, cacheTok, outTok, thinkTok = 0, 0, 0, 0
	} else if !out.HasUsageMeta {
		if out.Aborted || out.BytesStreamed > 0 {
			inTok = maxInt64(inTok, res.EstInputTok)
			// Discount raw SSE JSON framing overhead (~10 bytes/token) when estimating aborted output.
			outTok = maxInt64(outTok, (out.BytesStreamed+9)/10)
		} else if out.StatusCode >= 400 {
			inTok, cacheTok, outTok, thinkTok = 0, 0, 0, 0
		}
	} else if out.Aborted || (outTok == 0 && thinkTok == 0 && out.BytesStreamed > 1024) {
		// Prevent mid-stream abort bypass after early 0-output usageMetadata chunk.
		inTok = maxInt64(inTok, res.EstInputTok)
		outTok = maxInt64(outTok, (out.BytesStreamed+9)/10)
	}
	if cacheTok > inTok {
		cacheTok = inTok
	}
	uncached := maxInt64(0, inTok-cacheTok)
	eff := ComputeEffectiveTokens(inTok, cacheTok, outTok, thinkTok, baseline, user, res.ModelID)
	now := qe.nowFn().UTC()

	if st := qe.getUserState(res.UserID); st != nil {
		st.mu.Lock()
		if res.CountsAsStream && st.activeStreams > 0 {
			st.activeStreams--
		}
		delete(st.streamCancels, res.StreamSeq)
		delete(st.liveStreams, res.StreamSeq)
		st.inFlightGlobal = maxInt64(0, st.inFlightGlobal-res.ReservedTok)
		if cur := st.inFlightByFamily[res.Family] - res.ReservedTok; cur > 0 {
			st.inFlightByFamily[res.Family] = cur
		} else {
			delete(st.inFlightByFamily, res.Family)
		}
		if cur := st.inFlightByModel[res.ModelID] - res.ReservedTok; cur > 0 {
			st.inFlightByModel[res.ModelID] = cur
		} else {
			delete(st.inFlightByModel, res.ModelID)
		}
		if eff > 0 {
			appendUsageEventLocked(st, usageEvent{
				at:              now,
				modelID:         res.ModelID,
				family:          res.Family,
				effectiveTokens: eff,
			})
		}
		st.mu.Unlock()
	}

	costUSD := out.CostUSDDisplay
	if costUSD <= 0 && (inTok > 0 || outTok > 0 || thinkTok > 0) {
		costUSD = usage.ComputeCostUSD(res.ModelID, int(inTok), int(cacheTok), int(outTok+thinkTok))
	}
	noCacheCost := 0.0
	if cacheTok > 0 {
		noCacheCost = usage.ComputeCostUSD(res.ModelID, int(inTok), 0, int(outTok+thinkTok))
	}
	savingsUSD := math.Max(0, noCacheCost-costUSD)
	hitPct, cacheStatus := ClassifyCacheStatus(inTok, cacheTok)
	tokPerSec, decodeTPS := computeTurnSpeeds(outTok, thinkTok, out.TTFTMs, out.DurationMs, out.IsStream, out.Aborted, out.StatusCode)

	if qe.batcher != nil && (eff > 0 || out.StatusCode >= 200) {
		qe.batcher.EnqueueLedger(LedgerEntry{
			UserID:              res.UserID,
			TokenID:             res.TokenID,
			ModelID:             res.ModelID,
			Family:              res.Family,
			InputTokens:         inTok,
			UncachedInputTokens: uncached,
			CacheReadTokens:     cacheTok,
			CacheCreationTokens: out.CacheCreationTokens,
			OutputTokens:        outTok,
			ThoughtsTokens:      thinkTok,
			EffectiveTokens:     eff,
			CacheHitPct:         hitPct,
			CacheStatus:         cacheStatus,
			CacheSavingsUSD:     savingsUSD,
			CostUSDDisplay:      costUSD,
			TTFTMs:              out.TTFTMs,
			DurationMs:          out.DurationMs,
			TokPerSec:           tokPerSec,
			DecodeTokPerSec:     decodeTPS,
			ConcurrentAtStart:   out.ConcurrentAtStart,
			CascadeHash:         out.CascadeHash,
			Aborted:             out.Aborted,
			ClientIP:            out.ClientIP,
			UpstreamAccountID:   out.UpstreamAccountID,
			UpstreamAccount:     out.UpstreamAccount,
			Upstream5hRemPct:    out.Upstream5hRemPct,
			UpstreamWeekRemPct:  out.UpstreamWeekRemPct,
			StatusCode:          out.StatusCode,
			CreatedAt:           now,
		})
	}
	return eff
}
