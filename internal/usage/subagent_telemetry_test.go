package usage

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/accounts"
)

func TestSubagentPlaceholderTimingPairingAndAccountDisplay(t *testing.T) {
	t.Setenv("ANTIGRAVITY_TEST", "1")
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("REAL_HOME", tmp)
	cfgDir := filepath.Join(tmp, ".config", "antigravity")
	t.Setenv("ANTIGRAVITY_CONFIG_DIR", cfgDir)

	accDir := filepath.Join(cfgDir, "accounts")
	t.Setenv("ANTIGRAVITY_ACCOUNTS_DIR", accDir)
	if err := os.MkdirAll(accDir, 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(accDir, "codex-user1.json"), []byte(`{
		"email":"codex-user1",
		"label":"Codex (user1)",
		"provider":"codex_oauth",
		"available_models":["gpt-6.3-astra"],
		"license_status":"ok"
	}`), 0o600)
	accounts.InvalidateCache()
	defer accounts.InvalidateCache()

	// Subagent brain directory with SYSTEM_MESSAGE + PLANNER_RESPONSE carrying unresolved Codex placeholder MODEL_PLACEHOLDER_M1452
	// and router_timings.jsonl carrying resolved model gpt-6.3-astra + account codex-user1 (no entry in bindings.json!).
	subCid := "subagent-codex-1111"
	logsDir := filepath.Join(tmp, ".gemini", "antigravity", "brain", subCid, ".system_generated", "logs")
	if err := os.MkdirAll(logsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	tsISO := now.Format(time.RFC3339)
	tsMs := now.UnixMilli()

	tLines := `{"step_index":0,"type":"SYSTEM_MESSAGE","content":"Investigate repo","created_at":"` + tsISO + `"}` + "\n" +
		`{"step_index":1,"type":"PLANNER_RESPONSE","model":"MODEL_PLACEHOLDER_M1452","input_tokens":5200,"cache_read_tokens":4800,"output_tokens":420,"created_at":"` + tsISO + `"}` + "\n"
	if err := os.WriteFile(filepath.Join(logsDir, "transcript.jsonl"), []byte(tLines), 0o600); err != nil {
		t.Fatal(err)
	}
	rtRaw, _ := json.Marshal(RouterTimingRecord{
		StartedAt:       tsMs - 4000,
		EndedAt:         tsMs,
		CascadeID:       subCid,
		Account:         "codex-user1",
		Provider:        "codex_oauth",
		Model:           "gpt-6.3-astra",
		InputTokens:     5200,
		CacheReadTokens: 4800,
		OutputTokens:    420,
		TTFTMs:          600,
		GenMs:           3400,
		TotalMs:         4000,
		TokPerSec:       123.5,
		E2ETokPerSec:    105.0,
		RateQuality:     "ok",
		InputNormalized: true,
	})
	if err := os.WriteFile(filepath.Join(logsDir, "router_timings.jsonl"), append(rtRaw, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}

	st := NewStore()
	act := st.ActiveCascade(subCid)
	if act["account"] != "codex-user1" {
		t.Fatalf("expected subagent account fallback to codex-user1 from router_timings, got %v", act["account"])
	}
	if act["accountDisplayEmail"] != "Codex (user1)" {
		t.Fatalf("expected accountDisplayEmail=Codex (user1), got %v", act["accountDisplayEmail"])
	}
	turns, _ := act["turnsList"].([]ScannedTurn)
	if len(turns) != 1 {
		t.Fatalf("expected 1 turn in turnsList, got %d", len(turns))
	}
	if turns[0].Model == "MODEL_PLACEHOLDER_M1452" || turns[0].Model == "unknown" {
		t.Fatalf("expected paired Codex model name, got %q", turns[0].Model)
	}
	if turns[0].AccountDisplayEmail != "Codex (user1)" {
		t.Fatalf("expected turn AccountDisplayEmail=Codex (user1), got %q", turns[0].AccountDisplayEmail)
	}
	if turns[0].TokPerSec <= 0 {
		t.Fatalf("expected paired router timing speed > 0, got %v", turns[0].TokPerSec)
	}

	// Brand-new subagent with only in-memory RecordTurn (no transcript.jsonl yet) must synthesize turnsList.
	memSub := "subagent-mem-only-2222"
	st.RecordTurn(TurnRecord{
		CascadeID:  memSub,
		Account:    "codex-user1",
		Provider:   "codex_oauth",
		Model:      "gpt-6.3-astra",
		PromptTok:  2000,
		CachedTok:  8000,
		OutputTok:  300,
		ThoughtTok: 50,
		DurationMs: 3500,
	})
	memAct := st.ActiveCascade(memSub)
	memTurns, _ := memAct["turnsList"].([]ScannedTurn)
	if len(memTurns) != 1 {
		t.Fatalf("expected 1 synthesized in-memory turn for fresh subagent, got %d", len(memTurns))
	}
	if memTurns[0].AccountDisplayEmail != "Codex (user1)" || memTurns[0].OutputTokens != 300 || memTurns[0].CacheHitPct != 80 {
		t.Fatalf("unexpected synthesized subagent turn: %+v", memTurns[0])
	}
}
