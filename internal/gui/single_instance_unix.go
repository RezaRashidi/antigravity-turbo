//go:build !windows

package gui

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/paths"
)

func acquireSingleInstanceLock() (func(), bool) {
	lockPath := filepath.Join(paths.CacheDir(), "gui_instance.lock")
	return acquireSingleInstanceLockFile(lockPath)
}

func acquireSingleInstanceLockForTest(dir, name string) (func(), bool) {
	return acquireSingleInstanceLockFile(filepath.Join(dir, name+".lock"))
}

func acquireSingleInstanceLockFile(lockPath string) (func(), bool) {
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o700); err != nil {
		return func() {}, true
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return func() {}, true
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return nil, false
		}
		return func() {}, true
	}
	_ = f.Truncate(0)
	_, _ = f.Seek(0, 0)
	_, _ = f.WriteString(strconv.Itoa(os.Getpid()) + "\n")
	var once sync.Once
	return func() {
		once.Do(func() {
			_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
			_ = f.Close()
		})
	}, true
}
