//go:build darwin

package accounts

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"time"
)

// discoverOSKeyringCandidates queries macOS Keychain for Antigravity/Jetski OAuth entries with a strict timeout.
func discoverOSKeyringCandidates() []nativeAccountCandidate {
	if os.Getenv("ANTIGRAVITY_TEST") == "1" || shouldSkipNativeSyncForIsolatedTest() {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
	defer cancel()

	services := []string{
		"antigravity-oauth-token-unified",
		"antigravity-oauth-token",
		"jetski-standalone-oauth-token-unified",
		"jetski-standalone-oauth-token",
		"google-antigravity",
		"antigravity",
	}
	fallbackEmail := readNativeFallbackEmail(nativeConfigRoots())
	var out []nativeAccountCandidate
	for _, svc := range services {
		if ctx.Err() != nil {
			break
		}
		cmd := exec.CommandContext(ctx, "security", "find-generic-password", "-s", svc, "-w")
		raw, err := cmd.Output()
		if err != nil || len(raw) == 0 || len(raw) > 512*1024 {
			continue
		}
		blob := []byte(strings.TrimSpace(string(raw)))
		if cand, ok := parseOSKeyringBlob("macos-keychain", svc, blob, "", fallbackEmail); ok {
			out = append(out, cand)
		}
	}
	return out
}
