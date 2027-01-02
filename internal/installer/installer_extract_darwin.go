//go:build darwin

package installer

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/paths"
)

func installMacOSZipWithDitto(ctx context.Context, dittoBin, target, archivePath, destDir string, cb ProgressCallback) error {
	stageDir, err := os.MkdirTemp(filepath.Dir(destDir), ".agy-zip-stage-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stageDir)

	if cb != nil {
		cb("extract", 25, "Extracting macOS bundle...")
	}
	out, err := exec.CommandContext(ctx, dittoBin, "-xk", "--", archivePath, stageDir).CombinedOutput()
	if err != nil {
		return fmt.Errorf("ditto extract failed: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	srcBundle := findStagedAppBundle(stageDir)
	if srcBundle == "" {
		return fmt.Errorf("no .app bundle found inside %s", filepath.Base(archivePath))
	}
	if err := verifyMacOSBundleArch(srcBundle, paths.HostArch()); err != nil {
		return err
	}
	if err := swapMacOSAppBundle(srcBundle, destDir); err != nil {
		return err
	}
	clearMacOSQuarantine(destDir)
	if target == "app" {
		refreshAppAsarOrig(destDir)
	}
	if cb != nil {
		cb("extract", 100, "Installed "+destDir)
	}
	return nil
}

func installMacOSDMG(ctx context.Context, target, archivePath, destDir string, cb ProgressCallback) error {
	if os.Getenv("ANTIGRAVITY_TEST") == "1" {
		return fmt.Errorf("dmg mounting disabled in test mode")
	}
	mountDir, err := os.MkdirTemp("", "agy-dmg-mount-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(mountDir)

	if cb != nil {
		cb("extract", 15, "Mounting DMG image...")
	}
	attachOut, err := exec.CommandContext(ctx, "hdiutil", "attach", "-nobrowse", "-readonly", "-mountpoint", mountDir, "--", archivePath).CombinedOutput()
	if err != nil {
		return fmt.Errorf("hdiutil attach failed: %w (%s)", err, strings.TrimSpace(string(attachOut)))
	}
	defer func() {
		dCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		_ = exec.CommandContext(dCtx, "hdiutil", "detach", "-force", "--", mountDir).Run()
		cancel()
	}()

	srcBundle := findStagedAppBundle(mountDir)
	if srcBundle == "" {
		return fmt.Errorf("no .app bundle found inside DMG %s", filepath.Base(archivePath))
	}
	if err := verifyMacOSBundleArch(srcBundle, paths.HostArch()); err != nil {
		return err
	}
	parentDir := filepath.Dir(destDir)
	if err := os.MkdirAll(parentDir, 0o755); err != nil {
		return err
	}
	stageCopy, err := os.MkdirTemp(parentDir, ".agy-dmg-copy-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stageCopy)

	stagedApp := filepath.Join(stageCopy, filepath.Base(srcBundle))
	if cb != nil {
		cb("extract", 55, "Copying application bundle...")
	}
	if out, err := exec.CommandContext(ctx, "ditto", "--", srcBundle, stagedApp).CombinedOutput(); err != nil {
		return fmt.Errorf("ditto copy failed: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	if err := swapMacOSAppBundle(stagedApp, destDir); err != nil {
		return err
	}
	clearMacOSQuarantine(destDir)
	if target == "app" {
		refreshAppAsarOrig(destDir)
	}
	if cb != nil {
		cb("extract", 100, "Installed "+destDir)
	}
	return nil
}

func findStagedAppBundle(root string) string {
	entries, err := os.ReadDir(root)
	if err != nil {
		return ""
	}
	for _, ent := range entries {
		if ent.IsDir() && strings.HasSuffix(strings.ToLower(ent.Name()), ".app") {
			return filepath.Join(root, ent.Name())
		}
	}
	return ""
}

func swapMacOSAppBundle(srcBundle, destDir string) error {
	cleanDest := filepath.Clean(destDir)
	parentDir := filepath.Dir(cleanDest)
	var oldBackup string
	if _, err := os.Stat(cleanDest); err == nil {
		oldTmp, mkErr := os.MkdirTemp(parentDir, ".agy-app-old-*")
		if mkErr != nil {
			return mkErr
		}
		_ = os.Remove(oldTmp)
		if rErr := os.Rename(cleanDest, oldTmp); rErr != nil {
			return fmt.Errorf("backup existing bundle %s: %w", cleanDest, rErr)
		}
		oldBackup = oldTmp
	}
	if err := os.Rename(srcBundle, cleanDest); err != nil {
		if oldBackup != "" {
			_ = os.Rename(oldBackup, cleanDest)
		}
		return fmt.Errorf("move bundle to %s: %w", cleanDest, err)
	}
	if oldBackup != "" {
		_ = os.RemoveAll(oldBackup)
	}
	return nil
}

func clearMacOSQuarantine(path string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = exec.CommandContext(ctx, "xattr", "-dr", "com.apple.quarantine", "--", path).Run()
}
