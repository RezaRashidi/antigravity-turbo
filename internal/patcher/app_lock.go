package patcher

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/paths"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/proc"
)

var renameRetryBackoffs = []time.Duration{
	100 * time.Millisecond,
	200 * time.Millisecond,
	300 * time.Millisecond,
	500 * time.Millisecond,
	600 * time.Millisecond,
	800 * time.Millisecond,
}

// isFileLockError detects Windows NTFS sharing/lock/access-denied errors (including locale-independent Win32 errnos)
// and POSIX ETXTBSY caused when a running Electron process or antivirus scan still holds an open handle on app.asar.
func isFileLockError(err error) bool {
	if err == nil {
		return false
	}
	if os.IsPermission(err) {
		return true
	}
	if runtime.GOOS == "windows" {
		// Win32 ERROR_ACCESS_DENIED (5), ERROR_SHARING_VIOLATION (32), ERROR_LOCK_VIOLATION (33)
		var errno syscall.Errno
		if errors.As(err, &errno) && (errno == 5 || errno == 32 || errno == 33) {
			return true
		}
	}
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "access is denied") ||
		strings.Contains(low, "being used by another process") ||
		strings.Contains(low, "locked a portion of the file") ||
		strings.Contains(low, "cannot access the file") ||
		strings.Contains(low, "sharing violation") ||
		strings.Contains(low, "lock violation") ||
		strings.Contains(low, "text file busy")
}

// renameWithRetry atomically renames src over dst, retrying transient file-lock errors
// (e.g. dying Electron helper handles or Windows Defender real-time scans).
func renameWithRetry(src, dst string) error {
	if runtime.GOOS == "windows" {
		// Clear any read-only attribute on destination before MoveFileEx replacement.
		_ = os.Chmod(dst, 0o644)
	}
	return renameWithRetryFn(os.Rename, src, dst, renameRetryBackoffs)
}

func renameWithRetryFn(renameFn func(string, string) error, src, dst string, backoffs []time.Duration) error {
	err := renameFn(src, dst)
	if err == nil || !isFileLockError(err) {
		return err
	}
	for _, wait := range backoffs {
		time.Sleep(wait)
		if runtime.GOOS == "windows" {
			_ = os.Chmod(dst, 0o644)
		}
		if err = renameFn(src, dst); err == nil || !isFileLockError(err) {
			return err
		}
	}
	return err
}

// withWindowsAppUnlocked stops a running Antigravity App on Windows before mutating app.asar
// (since NTFS denies renaming over a memory-mapped Electron archive) and relaunches it after success.
func withWindowsAppUnlocked(appDir string, fn func() error) error {
	if runtime.GOOS != "windows" || os.Getenv("ANTIGRAVITY_TEST") == "1" {
		return fn()
	}
	wasRunning := proc.IsAntigravityRunningInDir("app", appDir)
	var preservedArgs []string
	if wasRunning {
		preservedArgs, _ = proc.StopAntigravityTarget("app", appDir, 8*time.Second)
		time.Sleep(350 * time.Millisecond)
	}
	err := fn()
	if err != nil && isFileLockError(err) {
		// A background tray/helper/bundled-LS process may have held app.asar or app.asar.unpacked even if initial check missed it.
		extraArgs, _ := proc.StopAntigravityTarget("app", appDir, 6*time.Second)
		if !wasRunning && len(extraArgs) > 0 {
			preservedArgs = extraArgs
		}
		time.Sleep(450 * time.Millisecond)
		err = fn()
	}
	if err != nil {
		if isFileLockError(err) {
			return fmt.Errorf("Antigravity App is locking app.asar — close Antigravity from System Tray or Task Manager and retry (%w)", err)
		}
		return err
	}
	if wasRunning {
		if exe := paths.DetectApp(appDir).Executable; strings.TrimSpace(exe) != "" {
			time.Sleep(200 * time.Millisecond)
			_ = proc.Relaunch(0, exe, preservedArgs)
		}
	}
	return nil
}
