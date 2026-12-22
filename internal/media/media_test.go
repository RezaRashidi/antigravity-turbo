package media

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	t.Setenv("ANTIGRAVITY_TEST", "1")
	dir := t.TempDir()
	return NewStore(filepath.Join(dir, "media_voice.json"), filepath.Join(dir, "media_usage.json"))
}

func TestDefaultConfigMatchesApprovedDefaults(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.LBStrategy != StrategyStickySession {
		t.Fatalf("LBStrategy = %q, want sticky_session", cfg.LBStrategy)
	}
	if !cfg.Sections[SectionTTS].Enabled || cfg.Sections[SectionTTS].DefaultModel != "gemini-3.8-flash-tts" {
		t.Fatalf("unexpected TTS defaults: %+v", cfg.Sections[SectionTTS])
	}
	if !cfg.Sections[SectionMusic].Enabled || cfg.Sections[SectionMusic].DefaultModel != "lyria-3-clip-preview" {
		t.Fatalf("unexpected Music defaults: %+v", cfg.Sections[SectionMusic])
	}
	if cfg.Sections[SectionImage].Enabled {
		t.Fatalf("Image section must be disabled by default")
	}
}

func TestLoadBalancingStickyRoundRobinAndLeastUsed(t *testing.T) {
	st := newTestStore(t)
	k1, err := st.UpsertKey(KeyConfig{Label: "K1", Provider: "gemini", APIKey: "TEST_KEY_1_EXAMPLE_0001", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	k2, err := st.UpsertKey(KeyConfig{Label: "K2", Provider: "gemini", APIKey: "TEST_KEY_2_EXAMPLE_0002", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(k1.KeyMasked, "TEST_KEY_1_EXAMPLE") {
		t.Fatalf("raw key leaked in KeyMasked: %s", k1.KeyMasked)
	}

	// Sticky session pins consistently.
	c1, _, err := st.SelectCandidates("gemini", "chat-alpha", nil)
	if err != nil || c1[0].ID == "" {
		t.Fatalf("sticky select 1 failed: %v", err)
	}
	c2, _, err := st.SelectCandidates("gemini", "chat-alpha", nil)
	if err != nil || c2[0].ID != c1[0].ID {
		t.Fatalf("expected sticky pin %s, got %s", c1[0].ID, c2[0].ID)
	}

	// Cooldown triggers failover to the other key.
	st.RecordFailure(c1[0].ID, SectionTTS, "gemini-3.8-flash-tts", 429, []byte(`{"error":{"message":"Quota exceeded FreeTier","details":[{"retryDelay":"45s","violations":[{"quotaId":"GenerateRequestsPerDayFreeTier","quotaValue":"15"}]}]}}`), "HTTP 429")
	c3, _, err := st.SelectCandidates("gemini", "chat-alpha", nil)
	if err != nil || c3[0].ID == c1[0].ID {
		t.Fatalf("expected failover away from cooled key %s, got %+v err=%v", c1[0].ID, c3, err)
	}
	views := st.ListSanitizedKeys()
	for _, v := range views {
		if v.ID == c1[0].ID && v.EffectiveTier != "free" {
			t.Fatalf("expected FreeTier detected, got %q", v.EffectiveTier)
		}
	}

	// PerModel 429 on Lyria MUST NOT block TTS on the same key!
	stPM := newTestStore(t)
	pmKey, _ := stPM.UpsertKey(KeyConfig{Label: "PM", Provider: "gemini", APIKey: "TEST_PM_KEY_0001_ZZZZ", Enabled: true})
	stPM.RecordFailure(pmKey.ID, SectionMusic, "lyria-3-clip-preview", 429, []byte(`{"error":{"message":"Quota exceeded","details":[{"retryDelay":"60s","violations":[{"quotaId":"GenerateRequestsPerDayPerProjectPerModel-FreeTier","quotaValue":"0"}]}]}}`), "HTTP 429")
	if _, _, err := stPM.SelectCandidatesForModel("gemini", "lyria-3-clip-preview", "", nil); err == nil {
		t.Fatalf("expected lyria-3-clip-preview cooled down on key")
	}
	ttsCands, _, err := stPM.SelectCandidatesForModel("gemini", "gemini-3.8-flash-tts", "", nil)
	if err != nil || len(ttsCands) != 1 || ttsCands[0].ID != pmKey.ID {
		t.Fatalf("expected TTS to remain healthy despite Lyria PerModel 429, got %+v err=%v", ttsCands, err)
	}
	if est := EstimateCostUSDForModel(ModelEntry{ID: "x", PricePerCall: 0.25}, SectionMusic, "x", 0, 0, 0); est != 0.25 {
		t.Fatalf("expected PricePerCall override 0.25, got %v", est)
	}
	msg := formatUpstreamError(429, []byte("{\n  \"error\": {\n    \"code\": 429,\n    \"message\": \"Quota exceeded\",\n    \"details\": [{\"retryDelay\": \"30s\", \"violations\": [{\"quotaId\": \"PerModel-FreeTier\", \"quotaValue\": \"0\"}]}]\n  }\n}"))
	if !strings.Contains(msg, "PerModel-FreeTier") || !strings.Contains(msg, "retry=30s") || strings.Contains(msg, "\n") {
		t.Fatalf("unexpected formatUpstreamError: %q", msg)
	}

	// Legacy PerModel global quota_exhausted record must auto-heal to healthy so TTS isn't blocked.
	stLeg := newTestStore(t)
	legK, _ := stLeg.UpsertKey(KeyConfig{Label: "Leg", Provider: "gemini", APIKey: "TEST_LEG_KEY_0001_ZZZZ", Enabled: true})
	stLeg.mu.Lock()
	ls := stLeg.loadUsageLocked()
	ls.ByKey[legK.ID] = KeyRuntimeUsage{
		Status:        "quota_exhausted",
		CooldownUntil: stLeg.nowFn().Unix() + 1200,
		LastQuotaID:   "GenerateRequestsPerDayPerProjectPerModel-FreeTier",
		LastError:     "truncated old json",
	}
	_ = stLeg.saveUsageLocked(ls)
	stLeg.mu.Unlock()
	if got := stLeg.ListSanitizedKeys()[0]; got.Usage.Status != "healthy" || got.CooldownSec != 0 || got.Usage.LastError != "" {
		t.Fatalf("expected legacy PerModel global cooldown auto-cleared, got %+v", got)
	}
	if _, _, err := stLeg.SelectCandidatesForModel("gemini", "gemini-3.8-flash-tts", "", nil); err != nil {
		t.Fatalf("expected legacy PerModel key selectable, got %v", err)
	}

	// Fresh store for round_robin and least_used.
	st2 := newTestStore(t)
	a1, _ := st2.UpsertKey(KeyConfig{Label: "A1", Provider: "gemini", APIKey: "TEST_RR_KEY_AAAA_1111", Enabled: true})
	a2, _ := st2.UpsertKey(KeyConfig{Label: "A2", Provider: "gemini", APIKey: "TEST_RR_KEY_BBBB_2222", Enabled: true})
	_, _ = st2.UpdateConfig(StrategyRoundRobin, 60, nil)
	r1, _, _ := st2.SelectCandidates("gemini", "", nil)
	r2, _, _ := st2.SelectCandidates("gemini", "", nil)
	if r1[0].ID == r2[0].ID {
		t.Fatalf("round_robin returned same key twice: %s", r1[0].ID)
	}
	_ = k2

	_, _ = st2.UpdateConfig(StrategyLeastUsed, 60, nil)
	st2.RecordSuccess(a1.ID, SectionTTS, "gemini-3.8-flash-tts", "", 10, 100, 4.0)
	lu, _, _ := st2.SelectCandidates("gemini", "", nil)
	if lu[0].ID != a2.ID {
		t.Fatalf("least_used picked %s instead of %s", lu[0].ID, a2.ID)
	}
}

func TestWrapPCM16ToWAVAndSampleRate(t *testing.T) {
	if sr := ParsePCMSampleRate("audio/L16;codec=pcm;rate=24000"); sr != 24000 {
		t.Fatalf("ParsePCMSampleRate = %d", sr)
	}
	pcm := make([]byte, 4800) // 0.1s at 24kHz 16-bit mono
	wav := WrapPCM16ToWAV(pcm, 24000, 1)
	if len(wav) != 44+len(pcm) {
		t.Fatalf("wav len = %d", len(wav))
	}
	if string(wav[0:4]) != "RIFF" || string(wav[8:12]) != "WAVE" || string(wav[36:40]) != "data" {
		t.Fatalf("invalid WAV header: %q", string(wav[:16]))
	}
	if sr := binary.LittleEndian.Uint32(wav[24:28]); sr != 24000 {
		t.Fatalf("WAV header sampleRate = %d", sr)
	}
}

func TestClientGenerateTTSMusicAndFailClosedImage(t *testing.T) {
	st := newTestStore(t)
	var hits atomic.Int32
	var sawV1Beta atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if strings.Contains(r.URL.Path, "/v1beta/") {
			sawV1Beta.Store(true)
		}
		if r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/models") {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"models": []map[string]any{
					{"name": "models/gemini-3.8-flash-tts"},
					{"name": "models/lyria-realtime-exp"},
					{"name": "models/lyria-4"},
					{"name": "models/gemini-3.9-flash-image"},
				},
			})
			return
		}
		pcm := make([]byte, 4800)
		b64 := base64.StdEncoding.EncodeToString(pcm)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"candidates": []map[string]any{
				{"content": map[string]any{"parts": []map[string]any{
					{"inlineData": map[string]any{"mimeType": "audio/L16;codec=pcm;rate=24000", "data": b64}},
				}}},
			},
			"usageMetadata": map[string]any{"promptTokenCount": 5, "candidatesTokenCount": 25},
		})
	}))
	defer srv.Close()

	_, _ = st.UpsertKey(KeyConfig{Label: "MockGem", Provider: "gemini", APIKey: "MOCK_KEY_SECRET_123456", BaseURL: srv.URL + "/v1", Enabled: true})
	cli := NewClient(st, srv.Client)

	// Image is disabled by default -> fail-closed.
	if _, err := cli.Generate(context.Background(), GenerateRequest{Section: SectionImage, Prompt: "cat"}); err == nil || !strings.Contains(err.Error(), "section_disabled") {
		t.Fatalf("expected section_disabled for image, got %v", err)
	}

	// TTS works, auto-pins URL to v1beta, wraps PCM to WAV, saves in allowed temp dir.
	outDir := t.TempDir()
	res, err := cli.Generate(context.Background(), GenerateRequest{Section: SectionTTS, Text: "Salam", OutputDir: outDir, Filename: "hi.wav"})
	if err != nil {
		t.Fatalf("TTS Generate failed: %v", err)
	}
	if !sawV1Beta.Load() {
		t.Fatalf("expected gemini URL normalized to /v1beta")
	}
	if res.MimeType != "audio/wav" || res.SavedPath == "" {
		t.Fatalf("unexpected TTS result: %+v", res)
	}
	rawWav, err := os.ReadFile(res.SavedPath)
	if err != nil || string(rawWav[:4]) != "RIFF" {
		t.Fatalf("saved WAV invalid: err=%v", err)
	}

	// Reject arbitrary non-allowlisted output directory.
	if _, err := saveMediaOutput("/etc", "evil.wav", SectionTTS, "audio/wav", res.DataB64); err == nil {
		t.Fatalf("expected /etc output_dir rejected")
	}

	// Discover skips retired lyria-realtime-exp and adds new models.
	added, cfg, err := cli.DiscoverModels(context.Background(), "")
	if err != nil {
		t.Fatalf("DiscoverModels failed: %v", err)
	}
	if added != 1 { // only gemini-3.9-flash-image is new; lyria-realtime-exp skipped
		t.Fatalf("expected 1 new model added, got %d", added)
	}
	for _, m := range cfg.Sections[SectionMusic].Models {
		if strings.Contains(m.ID, "realtime-exp") {
			t.Fatalf("retired lyria-realtime-exp must not be added")
		}
	}
}
