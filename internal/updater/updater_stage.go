package updater

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/version"
	selfupdate "github.com/creativeprojects/go-selfupdate"
)

// IsExecutableWritable checks non-destructively whether the directory holding exePath permits atomic binary replacement.
func IsExecutableWritable(exePath string) (bool, string) {
	clean := strings.TrimSpace(exePath)
	if clean == "" {
		return false, "executable path unavailable"
	}
	dir := filepath.Dir(clean)
	tmp, err := os.CreateTemp(dir, ".agy-writecheck-*")
	if err != nil {
		return false, fmt.Sprintf("binary directory %s is read-only (%v)", dir, err)
	}
	name := tmp.Name()
	_ = tmp.Close()
	_ = os.Remove(name)
	return true, ""
}

// SmokeTestBinary executes `<binPath> version` with a short timeout to verify the staged binary runs cleanly on this host.
func SmokeTestBinary(ctx context.Context, binPath string) (string, error) {
	sCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(sCtx, binPath, "version")
	out, err := cmd.CombinedOutput()
	trimmed := strings.TrimSpace(string(out))
	if err != nil {
		return trimmed, fmt.Errorf("staged binary smoke test failed: %w (%s)", err, trimmed)
	}
	return trimmed, nil
}

// DownloadVerifiedReleaseBinary downloads the latest GitHub Release asset for the current OS/arch
// through opts.ProxyURL, verifies its SHA-256 checksum and executable magic header, and writes it
// to dstPath without replacing the live executable (allowing smoke testing and atomic rollback).
func DownloadVerifiedReleaseBinary(ctx context.Context, opts Options, dstPath string, force bool, onProgress ProgressFn) (*SelfCheckResult, error) {
	report := func(pct int, stage string) {
		if onProgress != nil {
			onProgress(pct, stage)
		}
	}
	cur := version.Current()
	if os.Getenv("ANTIGRAVITY_TEST") == "1" {
		return &SelfCheckResult{
			CurrentVersion:   cur,
			LatestVersion:    cur,
			UpdateAvailable:  false,
			ReleaseAvailable: false,
			Reason:           "Already up to date",
		}, nil
	}

	ctx = withUpdateTransportContext(ctx, opts)
	report(6, "Checking latest GitHub Release...")
	src := newSafeGitHubSourceWithOptions(opts)
	defer src.Close()
	validator := &selfupdate.ChecksumValidator{UniqueFilename: "SHA256SUMS.txt"}
	up, err := selfupdate.NewUpdater(newSelfUpdateConfig(src, validator))
	if err != nil {
		return nil, fmt.Errorf("init updater: %w", err)
	}
	rel, found, err := up.DetectLatest(ctx, selfupdate.ParseSlug(RepoSlug))
	if err != nil {
		return nil, fmt.Errorf("detect latest release: %w", err)
	}
	if !found || rel == nil {
		return nil, fmt.Errorf("no release asset published for %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	if !force && !isVersionGreater(rel.Version(), cur) {
		report(100, fmt.Sprintf("Already up to date (v%s)", cur))
		return &SelfCheckResult{
			CurrentVersion:   cur,
			LatestVersion:    rel.Version(),
			UpdateAvailable:  false,
			ReleaseAvailable: false,
			ReleaseURL:       rel.URL,
			AssetName:        rel.AssetName,
			Reason:           "Already up to date",
		}, nil
	}

	lowerAsset := strings.ToLower(rel.AssetName)
	isRawBinary := rel.AssetURL != "" && !strings.HasSuffix(lowerAsset, ".tar.gz") && !strings.HasSuffix(lowerAsset, ".tgz") && !strings.HasSuffix(lowerAsset, ".zip")
	if isRawBinary {
		dlClient, cleanupDL := newSafeUpdateHTTPClientWithOptions(3*time.Minute, opts)
		defer cleanupDL()
		if err := downloadRawBinaryWithClient(ctx, dlClient, rel.AssetURL, rel.AssetName, int64(rel.AssetByteSize), rel.Version(), dstPath, report); err != nil {
			_ = os.Remove(dstPath)
			return nil, fmt.Errorf("release download/verification failed: %w", err)
		}
	} else {
		report(35, fmt.Sprintf("Downloading verified archive v%s...", rel.Version()))
		if err := up.UpdateTo(ctx, rel, dstPath); err != nil {
			_ = os.Remove(dstPath)
			return nil, fmt.Errorf("release archive update/checksum failed: %w", err)
		}
		if err := verifyExecutableMagic(dstPath); err != nil {
			_ = os.Remove(dstPath)
			return nil, err
		}
		_ = os.Chmod(dstPath, 0o755)
	}

	return &SelfCheckResult{
		CurrentVersion:   cur,
		LatestVersion:    rel.Version(),
		UpdateAvailable:  true,
		ReleaseAvailable: true,
		ReleaseURL:       rel.URL,
		AssetName:        rel.AssetName,
	}, nil
}

// SwapExecutableWithBackup atomically moves stagedPath into exePath while preserving backupPath for rollback.
func SwapExecutableWithBackup(stagedPath, exePath, backupPath string) error {
	if runtime.GOOS == "windows" {
		_ = os.Remove(backupPath)
		if err := os.Rename(exePath, backupPath); err != nil {
			return fmt.Errorf("backup running executable: %w", err)
		}
		if err := os.Rename(stagedPath, exePath); err != nil {
			_ = os.Rename(backupPath, exePath)
			return fmt.Errorf("install staged executable: %w", err)
		}
		return nil
	}
	// On Unix, copy current exe to backupPath (preserving live inode) then atomically rename stagedPath -> exePath.
	if err := copyFileForRollback(exePath, backupPath); err != nil {
		return fmt.Errorf("create rollback backup: %w", err)
	}
	if err := os.Chmod(stagedPath, 0o755); err != nil {
		_ = os.Remove(backupPath)
		return fmt.Errorf("chmod staged binary: %w", err)
	}
	if err := os.Rename(stagedPath, exePath); err != nil {
		_ = os.Remove(backupPath)
		return fmt.Errorf("atomic rename staged binary: %w", err)
	}
	return nil
}

// RollbackExecutable restores backupPath back onto exePath atomically.
func RollbackExecutable(backupPath, exePath string) error {
	if _, err := os.Stat(backupPath); err != nil {
		return err
	}
	if runtime.GOOS == "windows" {
		_ = os.Remove(exePath + ".failed")
		_ = os.Rename(exePath, exePath+".failed")
		return os.Rename(backupPath, exePath)
	}
	return os.Rename(backupPath, exePath)
}

func copyFileForRollback(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".agy-prev-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := io.Copy(tmp, in); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, 0o755); err != nil {
		return err
	}
	if err := os.Rename(tmpName, dst); err != nil {
		return err
	}
	cleanup = false
	return nil
}
