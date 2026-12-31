package patcher

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/paths"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/safefs"
)

const (
	mediaMCPServerKey = "antigravity_media"
	mediaSkillDirName = "antigravity-media"
)

func mediaMCPConfigPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", fmt.Errorf("cannot resolve user home directory")
	}
	return filepath.Join(home, ".gemini", "config", "mcp_config.json"), nil
}

func mediaSkillFilePath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", fmt.Errorf("cannot resolve user home directory")
	}
	return filepath.Join(home, ".gemini", "config", "skills", mediaSkillDirName, "SKILL.md"), nil
}

func resolveTurboBinaryForMCP() string {
	exeName := "antigravity-turbo"
	if runtime.GOOS == "windows" {
		exeName = "antigravity-turbo.exe"
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		cand := filepath.Join(home, ".local", "bin", exeName)
		if _, sErr := os.Stat(cand); sErr == nil {
			return cand
		}
	}
	if cur, err := os.Executable(); err == nil && strings.Contains(strings.ToLower(filepath.Base(cur)), "antigravity-turbo") {
		return cur
	}
	return exeName
}

// InstallMediaVoiceIntegration atomically registers the antigravity_media MCP entry
// (preserving all existing MCP servers) and installs the companion SKILL.md for agents.
func InstallMediaVoiceIntegration() error {
	if os.Getenv("ANTIGRAVITY_TEST") == "1" && os.Getenv("ANTIGRAVITY_TEST_MEDIA_INTEGRATION") != "1" {
		return nil
	}
	cfgPath, err := mediaMCPConfigPath()
	if err != nil {
		return err
	}
	doc := map[string]any{}
	if raw, rErr := os.ReadFile(cfgPath); rErr == nil && len(strings.TrimSpace(string(raw))) > 0 {
		if jErr := json.Unmarshal(raw, &doc); jErr != nil {
			return fmt.Errorf("parse mcp_config.json: %w", jErr)
		}
	}
	servers, _ := doc["mcpServers"].(map[string]any)
	if servers == nil {
		servers = map[string]any{}
	}
	servers[mediaMCPServerKey] = map[string]any{
		"command": resolveTurboBinaryForMCP(),
		"args":    []string{"mcp-media"},
	}
	doc["mcpServers"] = servers
	encoded, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	if err := safefs.WriteFileAtomic(cfgPath, encoded, 0o600); err != nil {
		return fmt.Errorf("write mcp_config.json: %w", err)
	}

	skillPath, err := mediaSkillFilePath()
	if err != nil {
		return err
	}
	skillBody := `---
name: antigravity-media
description: Use when the user asks to generate speech/voice audio (TTS), generate music, or generate images using the standalone Media & Voice Studio patch (antigravity_media MCP).
---

# Antigravity Media & Voice Studio

Do NOT assume fixed model IDs, prices, or Free/Paid tier rules — models, plans, and availability change dynamically.

1. Always call ` + "`list_media_models`" + ` first to inspect the live enabled sections (` + "`tts`" + `, ` + "`music`" + `, ` + "`image`" + `), active default models, enabled model list, voices, load-balancing strategy, observed per-key tier, and any per-model quota/cooldown state.
2. Only call tools whose section is currently enabled in ` + "`list_media_models`" + `:
   - **Speech (TTS):** ` + "`generate_speech(text, model?, voice?, style?, session_id?, output_dir?, filename?)`" + ` — omit ` + "`model`" + `/` + "`voice`" + ` to use the active configured defaults, or pick an enabled ID returned by ` + "`list_media_models`" + `.
   - **Music:** ` + "`generate_music(prompt, model?, session_id?, output_dir?, filename?)`" + ` — omit ` + "`model`" + ` to use the active default. Reuse the same ` + "`session_id`" + ` for multi-turn edits when ` + "`sticky_session`" + ` is active.
   - **Images:** ` + "`generate_image(prompt, model?, aspect_ratio?, session_id?, output_dir?, filename?)`" + ` — only call when ` + "`image`" + ` is enabled.
3. On ` + "`HTTP 429`" + ` or quota errors, report the exact upstream quota ID/reason from the tool error instead of guessing whether all keys or other models are blocked (cooldowns are tracked per model when Google reports a ` + "`PerModel`" + ` limit).
4. Return a clickable ` + "`file://`" + ` link to the saved audio/image file and summarize the actual metadata returned (` + "`model`" + `, ` + "`voice`" + `, ` + "`audio_sec`" + `, ` + "`mime_type`" + `, and estimated cost if present).
`
	return safefs.WriteFileAtomic(skillPath, []byte(skillBody), 0o644)
}

// RemoveMediaVoiceIntegrationForTarget removes the global antigravity_media MCP entry and companion SKILL.md
// only when the sibling target (App vs IDE) does not still have media_voice installed.
func RemoveMediaVoiceIntegrationForTarget(removedTarget string) {
	if os.Getenv("ANTIGRAVITY_TEST") == "1" && os.Getenv("ANTIGRAVITY_TEST_MEDIA_INTEGRATION") != "1" {
		return
	}
	sibling := "ide"
	if strings.EqualFold(removedTarget, "ide") {
		sibling = "app"
	}
	if siblingMediaVoiceInstalled(sibling) {
		return
	}
	RemoveMediaVoiceIntegration()
}

func siblingMediaVoiceInstalled(target string) bool {
	var dir string
	if target == "ide" {
		info := paths.DetectIDE("")
		if !info.Installed {
			return false
		}
		dir = info.Dir
	} else {
		info := paths.DetectApp("")
		if !info.Installed {
			return false
		}
		dir = info.Dir
	}
	for _, st := range InspectTarget(target, dir) {
		if st.ID == "media_voice" && st.Installed {
			return true
		}
	}
	return false
}

// RemoveMediaVoiceIntegration removes only the antigravity_media MCP entry and companion SKILL.md,
// preserving all other MCP servers, media_voice.json keys, media_usage.json stats, and generated files.
func RemoveMediaVoiceIntegration() {
	if os.Getenv("ANTIGRAVITY_TEST") == "1" && os.Getenv("ANTIGRAVITY_TEST_MEDIA_INTEGRATION") != "1" {
		return
	}
	if cfgPath, err := mediaMCPConfigPath(); err == nil {
		if raw, rErr := os.ReadFile(cfgPath); rErr == nil {
			var doc map[string]any
			if json.Unmarshal(raw, &doc) == nil {
				if servers, ok := doc["mcpServers"].(map[string]any); ok {
					if _, exists := servers[mediaMCPServerKey]; exists {
						delete(servers, mediaMCPServerKey)
						doc["mcpServers"] = servers
						if encoded, mErr := json.MarshalIndent(doc, "", "  "); mErr == nil {
							_ = safefs.WriteFileAtomic(cfgPath, encoded, 0o600)
						}
					}
				}
			}
		}
	}
	if skillPath, err := mediaSkillFilePath(); err == nil {
		_ = os.RemoveAll(filepath.Dir(skillPath))
	}
}
