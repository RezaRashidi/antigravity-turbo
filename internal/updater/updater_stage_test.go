package updater

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestWritableSwapRollbackAndProxyOptions(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "antigravity-turbo")
	staged := filepath.Join(dir, "antigravity-turbo.staged")
	backup := exe + ".prev"

	if err := os.WriteFile(exe, []byte("old-binary-v1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(staged, []byte("new-binary-v2"), 0o755); err != nil {
		t.Fatal(err)
	}

	ok, reason := IsExecutableWritable(exe)
	if !ok {
		t.Fatalf("expected temp dir executable writable, got reason=%q", reason)
	}

	if err := SwapExecutableWithBackup(staged, exe, backup); err != nil {
		t.Fatalf("SwapExecutableWithBackup: %v", err)
	}
	got, _ := os.ReadFile(exe)
	if string(got) != "new-binary-v2" {
		t.Fatalf("expected new-binary-v2 after swap, got %q", string(got))
	}
	prev, _ := os.ReadFile(backup)
	if string(prev) != "old-binary-v1" {
		t.Fatalf("expected old-binary-v1 in backup, got %q", string(prev))
	}

	if err := RollbackExecutable(backup, exe); err != nil {
		t.Fatalf("RollbackExecutable: %v", err)
	}
	restored, _ := os.ReadFile(exe)
	if string(restored) != "old-binary-v1" {
		t.Fatalf("expected old-binary-v1 after rollback, got %q", string(restored))
	}

	// Verify resolveUpdateProxyFunc handles direct vs explicit proxy URLs cleanly.
	if fn := resolveUpdateProxyFunc("direct"); fn != nil {
		t.Fatal("expected nil proxy func for direct")
	}
	pFn := resolveUpdateProxyFunc("socks5h://127.0.0.1:1080")
	if pFn == nil {
		t.Fatal("expected non-nil proxy func for socks5h URL")
	}
	req, _ := http.NewRequest(http.MethodGet, "https://api.github.com/", nil)
	pu, err := pFn(req)
	if err != nil || pu == nil || pu.Scheme != "socks5h" || pu.Host != "127.0.0.1:1080" {
		t.Fatalf("unexpected proxy URL resolved: %v err=%v", pu, err)
	}

	// Explicit proxy skips local DNS lookup (avoids poisoned/offline local DNS) while enforcing strict HTTPS + GitHub host allowlist.
	if err := validateUpdateFetchURLWithProxy(context.Background(), "https://release-assets.githubusercontent.com/pkg/bin", "socks5h://127.0.0.1:1080"); err != nil {
		t.Fatalf("expected allowlisted GitHub HTTPS URL over explicit proxy to pass, got %v", err)
	}
	if err := validateUpdateFetchURLWithProxy(context.Background(), "http://github.com/pkg/bin", "socks5h://127.0.0.1:1080"); err == nil {
		t.Fatal("expected HTTP downgrade rejected even with explicit proxy")
	}
	if err := validateUpdateFetchURLWithProxy(context.Background(), "https://evil.example.com/bin", "socks5h://127.0.0.1:1080"); err == nil {
		t.Fatal("expected non-GitHub host rejected even with explicit proxy")
	}
	if err := validateUpdateFetchURLWithProxy(context.Background(), "https://10.10.34.35/bin", "socks5h://127.0.0.1:1080"); err == nil {
		t.Fatal("expected IP literal rejected even with explicit proxy")
	}

	// CheckSelfWithOptions runs safely under ANTIGRAVITY_TEST=1 with SkipLocalRepo/SkipPatchCheck.
	t.Setenv("ANTIGRAVITY_TEST", "1")
	res := CheckSelfWithOptions(context.Background(), Options{
		ProxyURL:       "direct",
		SkipPatchCheck: true,
		SkipLocalRepo:  true,
	})
	if res.CurrentVersion == "" {
		t.Fatal("expected non-empty CurrentVersion")
	}
	if _, err := DownloadVerifiedReleaseBinary(context.Background(), Options{ProxyURL: "direct"}, staged, false, nil); err != nil {
		t.Fatalf("expected dry test DownloadVerifiedReleaseBinary to succeed, got %v", err)
	}

	// SmokeTestBinary on current test executable fails fast cleanly with non-zero or runs on Unix.
	if runtime.GOOS != "windows" {
		sh := filepath.Join(dir, "fake_ok.sh")
		_ = os.WriteFile(sh, []byte("#!/bin/sh\necho v4.1.99\n"), 0o755)
		out, err := SmokeTestBinary(context.Background(), sh)
		if err != nil || out != "v4.1.99" {
			t.Fatalf("SmokeTestBinary failed: out=%q err=%v", out, err)
		}
		bad := filepath.Join(dir, "fake_bad.sh")
		_ = os.WriteFile(bad, []byte("#!/bin/sh\nexit 1\n"), 0o755)
		if _, err := SmokeTestBinary(context.Background(), bad); err == nil {
			t.Fatal("expected SmokeTestBinary error for exiting binary")
		}
	}
}
