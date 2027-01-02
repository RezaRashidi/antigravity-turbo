//go:build darwin

package accounts

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

const darwinKeychainCacheTTL = 5 * time.Minute

var (
	darwinKeychainMu      sync.Mutex
	darwinKeychainCached  []nativeAccountCandidate
	darwinKeychainAt      time.Time
	darwinKeychainHasData bool
)

// discoverOSKeyringCandidates queries macOS Keychain for Antigravity/Jetski OAuth entries with a strict
// timeout and 5-minute positive/negative cache, skipping Keychain when Enterprise Hub is active.
func discoverOSKeyringCandidates() []nativeAccountCandidate {
	if os.Getenv("ANTIGRAVITY_TEST") == "1" || shouldSkipNativeSyncForIsolatedTest() {
		return nil
	}
	if IsEnterpriseBridgeTokenActive() || IsEnterpriseHubActive(ReadDiskSnapshot()) {
		return nil
	}
	darwinKeychainMu.Lock()
	if darwinKeychainHasData && time.Since(darwinKeychainAt) < darwinKeychainCacheTTL {
		cp := append([]nativeAccountCandidate(nil), darwinKeychainCached...)
		darwinKeychainMu.Unlock()
		return cp
	}
	darwinKeychainMu.Unlock()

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

	darwinKeychainMu.Lock()
	darwinKeychainCached = append([]nativeAccountCandidate(nil), out...)
	darwinKeychainAt = time.Now()
	darwinKeychainHasData = true
	darwinKeychainMu.Unlock()
	return out
}
