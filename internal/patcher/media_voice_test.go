package patcher

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/version"
)

func TestMediaVoiceRegistryAndIntegrationLifecycle(t *testing.T) {
	reg, err := version.LoadPatchRegistry()
	if err != nil {
		t.Fatalf("LoadPatchRegistry: %v", err)
	}
	meta, ok := reg["media_voice"]
	if !ok {
		t.Fatalf("media_voice missing from patch_versions.json")
	}
	if meta.Role != "addon" || len(meta.Requires) != 0 {
		t.Fatalf("media_voice must be standalone addon with zero requires, got role=%q requires=%v", meta.Role, meta.Requires)
	}

	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("ANTIGRAVITY_TEST", "1")
	t.Setenv("ANTIGRAVITY_TEST_MEDIA_INTEGRATION", "1")

	cfgDir := filepath.Join(tmpHome, ".gemini", "config")
	_ = os.MkdirAll(cfgDir, 0o755)
	mcpPath := filepath.Join(cfgDir, "mcp_config.json")
	_ = os.WriteFile(mcpPath, []byte(`{"mcpServers":{"portainer":{"command":"p"},"grafana":{"command":"g"}}}`), 0o600)

	// User config file must survive unpatch untouched.
	mediaCfgDir := filepath.Join(tmpHome, ".config", "antigravity")
	_ = os.MkdirAll(mediaCfgDir, 0o700)
	mediaCfgPath := filepath.Join(mediaCfgDir, "media_voice.json")
	_ = os.WriteFile(mediaCfgPath, []byte(`{"schema":1,"lb_strategy":"sticky_session"}`), 0o600)

	if err := InstallMediaVoiceIntegration(); err != nil {
		t.Fatalf("InstallMediaVoiceIntegration: %v", err)
	}
	raw, _ := os.ReadFile(mcpPath)
	var doc struct {
		MCPServers map[string]any `json:"mcpServers"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		t.Fatalf("invalid mcp_config.json: %s", string(raw))
	}
	if doc.MCPServers["portainer"] == nil || doc.MCPServers["grafana"] == nil || doc.MCPServers["antigravity_media"] == nil {
		t.Fatalf("expected existing + antigravity_media servers preserved: %+v", doc.MCPServers)
	}
	skillPath := filepath.Join(cfgDir, "skills", "antigravity-media", "SKILL.md")
	skillRaw, err := os.ReadFile(skillPath)
	if err != nil {
		t.Fatalf("expected SKILL.md created: %v", err)
	}
	skillTxt := string(skillRaw)
	for _, forbidden := range []string{"gemini-3.8-flash-tts", "lyria-3.5", "lyria-4", "Paid tier only"} {
		if strings.Contains(skillTxt, forbidden) {
			t.Fatalf("SKILL.md must stay dynamic and not hardcode %q", forbidden)
		}
	}

	RemoveMediaVoiceIntegration()
	raw2, _ := os.ReadFile(mcpPath)
	doc.MCPServers = nil
	_ = json.Unmarshal(raw2, &doc)
	if doc.MCPServers["antigravity_media"] != nil {
		t.Fatalf("expected antigravity_media removed")
	}
	if doc.MCPServers["portainer"] == nil || doc.MCPServers["grafana"] == nil {
		t.Fatalf("existing MCP servers must survive unpatch: %+v", doc.MCPServers)
	}
	if _, err := os.Stat(skillPath); !os.IsNotExist(err) {
		t.Fatalf("expected SKILL.md removed")
	}
	if _, err := os.Stat(mediaCfgPath); err != nil {
		t.Fatalf("media_voice.json user data must survive unpatch: %v", err)
	}
}
