//go:build darwin

package patcher

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func convertBinaryPlistToXML(plistPath string) error {
	if os.Getenv("ANTIGRAVITY_TEST") == "1" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "plutil", "-convert", "xml1", "--", plistPath).CombinedOutput()
	if err != nil {
		return fmt.Errorf("plutil xml1 failed: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func codesignAppBundle(appDir string) error {
	if os.Getenv("ANTIGRAVITY_TEST") == "1" || strings.TrimSpace(appDir) == "" {
		return nil
	}
	if st, err := os.Stat(filepath.Join(appDir, "Contents", "MacOS")); err != nil || !st.IsDir() {
		return nil
	}
	if _, err := exec.LookPath("codesign"); err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "codesign", "--force", "--deep", "--preserve-metadata=entitlements", "--sign", "-", "--", appDir).CombinedOutput()
	if err != nil {
		return fmt.Errorf("codesign ad-hoc re-sign failed for %s: %w (%s)", appDir, err, strings.TrimSpace(string(out)))
	}
	if _, xErr := exec.LookPath("xattr"); xErr == nil {
		xCtx, xCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer xCancel()
		_ = exec.CommandContext(xCtx, "xattr", "-dr", "com.apple.quarantine", "--", appDir).Run()
	}
	return nil
}
