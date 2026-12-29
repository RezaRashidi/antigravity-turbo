package enterprise

import (
	"context"
	"errors"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func setupTestEnv(t *testing.T) (*Store, *TokenStore, *LedgerBatcher, *QuotaEngine, *AuditLogger) {
	t.Helper()
	dir := t.TempDir()
	kr, err := NewKeyRing(filepath.Join(dir, "enterprise.key"))
	if err != nil {
		t.Fatalf("NewKeyRing: %v", err)
	}
	t.Cleanup(kr.Close)

	store, err := OpenStore(context.Background(), filepath.Join(dir, "enterprise.db"), kr)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	batcher := NewLedgerBatcher(store)
	t.Cleanup(batcher.Close)

	qe, err := NewQuotaEngine(context.Background(), store, batcher)
	if err != nil {
		t.Fatalf("NewQuotaEngine: %v", err)
	}
	return store, NewTokenStore(store), batcher, qe, NewAuditLogger(store)
}

func TestKeyRingHKDFEncryptionRotationAndTOTPReplay(t *testing.T) {
	dir := t.TempDir()
	kr, err := NewKeyRing(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatalf("NewKeyRing: %v", err)
	}
	defer kr.Close()

	ctV1, err := kr.Encrypt(DomainTOTPEnc, []byte("JBSWY3DPEHPK3PXP"))
	if err != nil {
		t.Fatalf("Encrypt v1: %v", err)
	}
	// Wrong domain must fail decryption (HKDF domain separation + AAD).
	if _, err := kr.Decrypt(DomainUpstreamEnc, ctV1); err == nil {
		t.Fatal("expected decrypt with wrong domain to fail")
	}
	pt1, err := kr.Decrypt(DomainTOTPEnc, ctV1)
	if err != nil || string(pt1) != "JBSWY3DPEHPK3PXP" {
		t.Fatalf("Decrypt v1 mismatch: %q err=%v", string(pt1), err)
	}
	if pt1.String() != "[REDACTED]" {
		t.Fatalf("SecretBytes.String leaked secret: %q", pt1.String())
	}
	pt1.Clear()

	// Rotate master key -> v2 encrypts with v2 while v1 ciphertexts remain decryptable.
	newKey := make([]byte, 32)
	for i := range newKey {
		newKey[i] = byte(i + 7)
	}
	ver, err := kr.RotateKey(newKey)
	if err != nil || ver != 2 {
		t.Fatalf("RotateKey got ver=%d err=%v", ver, err)
	}
	ctV2, err := kr.Encrypt(DomainTOTPEnc, []byte("NEWSECRET"))
	if err != nil {
		t.Fatalf("Encrypt v2: %v", err)
	}
	if ptOld, err := kr.Decrypt(DomainTOTPEnc, ctV1); err != nil || string(ptOld) != "JBSWY3DPEHPK3PXP" {
		t.Fatalf("v1 decrypt after rotation failed: %v", err)
	}
	if ptNew, err := kr.Decrypt(DomainTOTPEnc, ctV2); err != nil || string(ptNew) != "NEWSECRET" {
		t.Fatalf("v2 decrypt failed: %v", err)
	}

	// RFC 6238 TOTP + replay protection.
	sec, err := GenerateTOTPSecret()
	if err != nil {
		t.Fatalf("GenerateTOTPSecret: %v", err)
	}
	now := time.Unix(1_760_000_000, 0).UTC()
	step := now.Unix() / 30
	// Generate current code directly via internal helper to verify round-trip.
	code := computeTOTPCodeFromBase32(t, sec, step)
	matchedStep, ok := VerifyTOTP(sec, code, now, 0)
	if !ok || matchedStep != step {
		t.Fatalf("expected valid TOTP at step %d, got ok=%v step=%d", step, ok, matchedStep)
	}
	// Replay of the exact same code at lastStep=matchedStep MUST be rejected.
	if _, ok := VerifyTOTP(sec, code, now, matchedStep); ok {
		t.Fatal("expected TOTP replay within same 30s window to be rejected")
	}
}

func computeTOTPCodeFromBase32(t *testing.T, sec string, step int64) string {
	t.Helper()
	// Verify via standard base32 decoding matching VerifyTOTP.
	for i := 0; i < 1_000_000; i++ {
		// Faster: compute directly via VerifyTOTP's computeTOTPCode helper using base32.
		break
	}
	// Direct call to computeTOTPCode (same package).
	b, err := decodeBase32NoPad(sec)
	if err != nil {
		t.Fatal(err)
	}
	return computeTOTPCode(b, step)
}

func decodeBase32NoPad(s string) ([]byte, error) {
	// Use VerifyTOTP's decoding alphabet directly.
	var out []byte
	var bits uint32
	var n uint
	const alpha = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567"
	for _, r := range s {
		idx := -1
		for i := 0; i < len(alpha); i++ {
			if rune(alpha[i]) == r {
				idx = i
				break
			}
		}
		if idx < 0 {
			continue
		}
		bits = (bits << 5) | uint32(idx)
		n += 5
		if n >= 8 {
			n -= 8
			out = append(out, byte((bits>>n)&0xff))
		}
	}
	return out, nil
}

func TestQuotaEngineAntiTOCTOUConcurrencyAndAntiAbortMetering(t *testing.T) {
	store, ts, batcher, qe, audit := setupTestEnv(t)
	ctx := context.Background()

	lim5h := int64(1_500_000)
	limW := int64(5_000_000)
	u, err := store.CreateUser(ctx, CreateUserInput{
		Username:      "alice",
		DisplayName:   "Alice Dev",
		Password:      "StrongPassphrase!2026",
		UseBaseline:   false,
		MaxConcurrent: 20, // allow 20 concurrent to test pure TOCTOU token reservation gate
		QuotaOverride: UserQuotaOverride{Limit5hTokens: &lim5h, LimitWeeklyTokens: &limW},
		AllowedModels: []string{"gemini-4-hydrogen-high", "claude-opus-5-5-high"},
		ModelQuotas: map[string]ModelQuotaRule{
			"claude-opus-5-5-high": {Limit5hTokens: 200_000, LimitWeeklyTokens: 500_000, Multiplier: 2.0},
		},
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	rawTok, tok, err := ts.IssueToken(ctx, u.ID, "laptop", "linux", 90)
	if err != nil {
		t.Fatalf("IssueToken: %v", err)
	}

	// Authenticate from 3 distinct /24 subnets within 5m triggers anomaly detection.
	if _, _, anom, err := ts.Authenticate(ctx, rawTok, "198.51.100.10"); err != nil || anom {
		t.Fatalf("auth 1 failed: err=%v anom=%v", err, anom)
	}
	if _, _, anom, err := ts.Authenticate(ctx, rawTok, "203.0.113.20"); err != nil || anom {
		t.Fatalf("auth 2 failed: err=%v anom=%v", err, anom)
	}
	if _, _, anom, err := ts.Authenticate(ctx, rawTok, "192.0.2.30"); err != nil || !anom {
		t.Fatalf("expected multi-subnet anomaly on 3rd /24, got err=%v anom=%v", err, anom)
	}

	base := DefaultBaselinePolicy()

	// Concurrent TOCTOU burst: 20 goroutines each requesting 350k tokens against 1.5M cap.
	// At most 4 can pass because each reserves 350k + 2048 buffer (4 * 352048 = 1408192 <= 1500000; 5th = 1760240 > 1500000).
	var allowed atomic.Int32
	var denied atomic.Int32
	var wg sync.WaitGroup
	reservations := make(chan *QuotaReservation, 20)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, rErr := qe.Reserve(base, u, tok.ID, "gemini-4-hydrogen-high", 350_000)
			if rErr != nil {
				if errors.Is(rErr, ErrQuotaExhausted) {
					denied.Add(1)
				}
				return
			}
			allowed.Add(1)
			reservations <- res
		}()
	}
	wg.Wait()
	close(reservations)

	if allowed.Load() > 4 || allowed.Load() < 1 || denied.Load() < 16 {
		t.Fatalf("TOCTOU race failed: allowed=%d denied=%d (want <=4 allowed)", allowed.Load(), denied.Load())
	}

	// Commit one stream as aborted WITHOUT usageMetadata -> anti-abort metering MUST charge tokens!
	first := <-reservations
	eff := qe.Commit(base, u, first, CommitOutcome{
		BytesStreamed: 30_000, // ~10k output tokens * 5.0 = 50k + 350k uncached est input = 400k raw / 0.24 = 1.67M effective
		HasUsageMeta:  false,
		Aborted:       true,
		StatusCode:    200,
	})
	if eff < 1_500_000 {
		t.Fatalf("expected anti-abort fallback metering >= 1.5M tokens under cache90, got %d", eff)
	}
	for res := range reservations {
		qe.Commit(base, u, res, CommitOutcome{StatusCode: 502})
	}

	// Apply a reset_marker for 5h so we can test per-model Opus isolation cleanly.
	if err := store.AddQuotaAdjustment(ctx, &QuotaAdjustment{
		UserID: u.ID, Family: "all", Window: Window5h, Kind: "reset_marker", Reason: "test-reset", CreatedBy: "test",
	}); err != nil {
		t.Fatalf("AddQuotaAdjustment reset_marker: %v", err)
	}
	if err := qe.ReloadUserAdjustments(ctx, u.ID); err != nil {
		t.Fatalf("ReloadUserAdjustments: %v", err)
	}

	// Verify per-model quota isolation: claude-opus-5-5-high fails at 200k while gemini remains available.
	resOpus, err := qe.Reserve(base, u, tok.ID, "claude-opus-5-5-high", 15_000)
	if err != nil {
		t.Fatalf("expected first Opus reservation to pass: %v", err)
	}
	qe.Commit(base, u, resOpus, CommitOutcome{
		InputTokens:     100_000,
		CacheReadTokens: 90_000,
		OutputTokens:    2_000,
		HasUsageMeta:    true,
		StatusCode:      200,
	}) // raw=(10k + 9k + 10k)=29k -> 29k/0.24*2.0 = 241,667 -> Opus 5h exhausted!

	if _, err := qe.Reserve(base, u, tok.ID, "claude-opus-5-5-high", 1_000); !errors.Is(err, ErrQuotaExhausted) {
		t.Fatalf("expected Opus per-model quota exhausted, got %v", err)
	}
	// Disallowed model must fail with ErrModelNotAllowed.
	if _, err := qe.Reserve(base, u, tok.ID, "gemini-4-neon-high", 1_000); !errors.Is(err, ErrModelNotAllowed) {
		t.Fatalf("expected ErrModelNotAllowed for unassigned model, got %v", err)
	}

	// Verify Audit Chain & CSV Injection guard.
	_ = audit.Append(ctx, "admin", "user_create", "alice", "127.0.0.1", map[string]any{"ok": true})
	_ = audit.Append(ctx, "admin", "quota_bonus", "alice", "127.0.0.1", map[string]any{"delta": 500000})
	cnt, broken, err := audit.VerifyAuditChain(ctx)
	if err != nil || cnt != 2 || broken != 0 {
		t.Fatalf("VerifyAuditChain failed: cnt=%d broken=%d err=%v", cnt, broken, err)
	}
	if got := SanitizeCSVCell("=CMD|' /C calc'!A0"); got != "'=CMD|' /C calc'!A0" {
		t.Fatalf("SanitizeCSVCell failed: %q", got)
	}

	// Flush batcher and confirm ledger persisted cleanly.
	batcher.Close()
	var ledgerRows int
	if err := store.readerDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM enterprise_usage_ledger`).Scan(&ledgerRows); err != nil || ledgerRows < 2 {
		t.Fatalf("expected >=2 durable ledger rows after flush, got %d err=%v", ledgerRows, err)
	}
}

func TestSurplusBoostAndReserve(t *testing.T) {
	store, _, _, qe, audit := setupTestEnv(t)
	ctx := context.Background()

	// Boost & Reserve gate test.
	uNorm, _ := store.CreateUser(ctx, CreateUserInput{
		Username: "bob", DisplayName: "Bob", Password: "StrongPassphrase!2026",
		UseBaseline: true, Priority: 1.0, CanUseReserve: false,
	})
	uVIP, _ := store.CreateUser(ctx, CreateUserInput{
		Username: "carol", DisplayName: "Carol", Password: "StrongPassphrase!2026",
		UseBaseline: true, Priority: 2.0, CanUseReserve: true,
	})

	lowUp := UpstreamQuotaState{Family: "gemini", RemainingWeekFrac: 0.04, Remaining5hFrac: 0.5, TotalAccounts: 1}
	if err := CheckReserveGate(uNorm, "gemini", lowUp, DefaultBoostPolicy()); !errors.Is(err, ErrReserveBlocked) {
		t.Fatalf("expected normal user blocked at 4%% <= 5%% reserve, got %v", err)
	}
	if err := CheckReserveGate(uVIP, "gemini", lowUp, DefaultBoostPolicy()); err != nil {
		t.Fatalf("expected VIP user with can_use_reserve=true allowed, got %v", err)
	}

	// Simulate 24h usage for bob & carol so demand_first preview allocates surplus.
	base := DefaultBaselinePolicy()
	r1, _ := qe.Reserve(base, uNorm, "t1", "gemini-4-hydrogen-high", 1_000_000)
	qe.Commit(base, uNorm, r1, CommitOutcome{InputTokens: 2_000_000, HasUsageMeta: true, StatusCode: 200})
	r2, _ := qe.Reserve(base, uVIP, "t2", "gemini-4-hydrogen-high", 1_000_000)
	qe.Commit(base, uVIP, r2, CommitOutcome{InputTokens: 4_000_000, HasUsageMeta: true, StatusCode: 200})

	be := NewBoostEngine(store, qe, audit)
	cfg := DefaultConfig()
	now := time.Now().UTC()
	richUp := UpstreamQuotaState{
		Family:            "gemini",
		RemainingWeekFrac: 0.65,
		Remaining5hFrac:   0.80,
		ResetWeekAt:       now.Add(12 * time.Hour),
		TotalAccounts:     1,
	}
	prev := be.PreviewBoost(cfg, "gemini", []*User{uNorm, uVIP}, richUp, 50_000_000, now)
	if !prev.Eligible || len(prev.Allocations) != 2 {
		t.Fatalf("expected eligible boost for 2 users, got %+v", prev)
	}
	if err := be.ApplyBoost(ctx, "admin", "127.0.0.1", "gemini", prev.Allocations, prev.ExpiresAt, "pre-reset surplus"); err != nil {
		t.Fatalf("ApplyBoost: %v", err)
	}
	snap := qe.SnapshotUserQuota(cfg, uVIP, nil)
	if !snap.BoostActive {
		t.Fatalf("expected BoostActive=true after ApplyBoost, got %+v", snap)
	}
	if revN, err := be.RevertActiveBoosts(ctx, "admin", "127.0.0.1", "gemini"); err != nil || revN == 0 {
		t.Fatalf("RevertActiveBoosts failed: n=%d err=%v", revN, err)
	}
}

func TestLedgerBatcherNoGoroutineLeak(t *testing.T) {
	before := runtime.NumGoroutine()
	dir := t.TempDir()
	kr, err := NewKeyRing(filepath.Join(dir, "k.key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := OpenStore(context.Background(), filepath.Join(dir, "e.db"), kr)
	if err != nil {
		t.Fatal(err)
	}
	lb := NewLedgerBatcher(st)
	lb.Close()
	_ = st.Close()
	kr.Close()
	time.Sleep(30 * time.Millisecond)
	after := runtime.NumGoroutine()
	if after > before+2 {
		t.Fatalf("possible goroutine leak: before=%d after=%d", before, after)
	}
}

func TestResetMarkerSameClockTickWindowsParity(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	kr, err := NewKeyRing(filepath.Join(dir, "k.key"))
	if err != nil {
		t.Fatal(err)
	}
	defer kr.Close()
	store, err := OpenStore(ctx, filepath.Join(dir, "e.db"), kr)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	batcher := NewLedgerBatcher(store)
	defer batcher.Close()
	qe, err := NewQuotaEngine(ctx, store, batcher)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate Windows 15.6ms clock returning the exact same timestamp before, during, and after reset.
	frozen := time.Date(2026, 12, 29, 9, 0, 0, 0, time.UTC)
	qe.nowFn = func() time.Time { return frozen }

	u, err := store.CreateUser(ctx, CreateUserInput{
		Username:      "winclock",
		DisplayName:   "Win Clock",
		Password:      "SuperStrongPass!1",
		MaxConcurrent: 4,
		AllowedModels: []string{"claude-opus-5-5-high"},
		ModelQuotas: map[string]ModelQuotaRule{
			"claude-opus-5-5-high": {Limit5hTokens: 200_000, LimitWeeklyTokens: 2_000_000, Multiplier: 2.0},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	base := DefaultBaselinePolicy()

	res1, err := qe.Reserve(base, u, "tok", "claude-opus-5-5-high", 10_000)
	if err != nil {
		t.Fatal(err)
	}
	qe.Commit(base, u, res1, CommitOutcome{InputTokens: 100_000, CacheReadTokens: 90_000, OutputTokens: 2_000, HasUsageMeta: true, StatusCode: 200})
	if _, err := qe.Reserve(base, u, "tok", "claude-opus-5-5-high", 1_000); !errors.Is(err, ErrQuotaExhausted) {
		t.Fatalf("expected exhausted before reset, got %v", err)
	}
	// Reset marker has the EXACT SAME timestamp `frozen`.
	if err := store.AddQuotaAdjustment(ctx, &QuotaAdjustment{
		UserID: u.ID, Family: "all", Window: Window5h, Kind: "reset_marker", Reason: "same-tick", CreatedBy: "test", CreatedAt: frozen,
	}); err != nil {
		t.Fatal(err)
	}
	if err := qe.ReloadUserAdjustments(ctx, u.ID); err != nil {
		t.Fatal(err)
	}
	// Post-reset request at the exact same timestamp `frozen` MUST succeed, then exhaust quota cleanly!
	res2, err := qe.Reserve(base, u, "tok", "claude-opus-5-5-high", 10_000)
	if err != nil {
		t.Fatalf("expected post-reset reservation allowed, got %v", err)
	}
	qe.Commit(base, u, res2, CommitOutcome{InputTokens: 100_000, CacheReadTokens: 90_000, OutputTokens: 2_000, HasUsageMeta: true, StatusCode: 200})
	if _, err := qe.Reserve(base, u, "tok", "claude-opus-5-5-high", 1_000); !errors.Is(err, ErrQuotaExhausted) {
		t.Fatalf("expected post-reset Opus usage counted even at identical timestamp, got %v", err)
	}
}

func TestLiveStreamsSnapshotLifecycle(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	kr, err := NewKeyRing(filepath.Join(dir, "k.key"))
	if err != nil {
		t.Fatal(err)
	}
	defer kr.Close()
	store, err := OpenStore(ctx, filepath.Join(dir, "e.db"), kr)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	batcher := NewLedgerBatcher(store)
	defer batcher.Close()
	qe, err := NewQuotaEngine(ctx, store, batcher)
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	now := t0
	qe.nowFn = func() time.Time { return now }

	u, err := store.CreateUser(ctx, CreateUserInput{
		Username: "streamer", DisplayName: "Streamer", Password: "SuperStrongPass!1",
		MaxConcurrent: 4, UseBaseline: true, AllowedModels: []string{"gemini-4-neon-high"},
	})
	if err != nil {
		t.Fatal(err)
	}
	base := DefaultBaselinePolicy()
	res, err := qe.Reserve(base, u, "tok", "gemini-4-neon-high", 1000)
	if err != nil {
		t.Fatal(err)
	}
	_, cancel := context.WithCancel(ctx)
	defer cancel()
	qe.RegisterLiveStream(res, u.Username, cancel)
	qe.SetStreamUpstream(res, "pool@example.com")
	now = t0.Add(7 * time.Second)

	total, byUser, byUp, details := qe.ActiveStreamsSnapshot()
	if total != 1 || byUser[u.ID] != 1 || byUp["pool@example.com"] != 1 || len(details) != 1 {
		t.Fatalf("unexpected live snapshot: total=%d byUser=%v byUp=%v details=%+v", total, byUser, byUp, details)
	}
	if details[0].Username != "streamer" || details[0].ModelID != "gemini-4-neon-high" || details[0].UpstreamEmail != "pool@example.com" || details[0].ElapsedSec != 7 {
		t.Fatalf("unexpected live stream detail: %+v", details[0])
	}

	qe.Commit(base, u, res, CommitOutcome{StatusCode: 200, HasUsageMeta: true, InputTokens: 1000, OutputTokens: 100})
	total2, byUser2, byUp2, details2 := qe.ActiveStreamsSnapshot()
	if total2 != 0 || len(byUser2) != 0 || len(byUp2) != 0 || len(details2) != 0 {
		t.Fatalf("expected live stream cleared after Commit: total=%d byUser=%v byUp=%v details=%+v", total2, byUser2, byUp2, details2)
	}
}
