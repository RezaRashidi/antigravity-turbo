package patcher

import (
	"errors"
	"os"
	"testing"
	"time"
)

func TestIsFileLockErrorClassification(t *testing.T) {
	lockErrs := []error{
		os.ErrPermission,
		errors.New("rename C:\\tmp C:\\app.asar: Access is denied."),
		errors.New("The process cannot access the file because it is being used by another process."),
		errors.New("The process cannot access the file because another process has locked a portion of the file."),
		errors.New("cannot access the file"),
		errors.New("sharing violation"),
		errors.New("text file busy"),
	}
	for _, err := range lockErrs {
		if !isFileLockError(err) {
			t.Fatalf("expected isFileLockError=true for %v", err)
		}
	}
	if isFileLockError(nil) || isFileLockError(os.ErrNotExist) || isFileLockError(errors.New("disk full")) {
		t.Fatalf("expected non-lock errors to return false")
	}
}

func TestRenameWithRetryRecoversAfterTransientLocks(t *testing.T) {
	attempts := 0
	err := renameWithRetryFn(func(_, _ string) error {
		attempts++
		if attempts < 3 {
			return errors.New("Access is denied.")
		}
		return nil
	}, "a", "b", []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond})
	if err != nil || attempts != 3 {
		t.Fatalf("expected recovery on attempt 3, got err=%v attempts=%d", err, attempts)
	}

	// Non-lock error must abort immediately without retrying.
	attempts = 0
	err = renameWithRetryFn(func(_, _ string) error {
		attempts++
		return os.ErrNotExist
	}, "a", "b", []time.Duration{time.Millisecond, time.Millisecond})
	if !errors.Is(err, os.ErrNotExist) || attempts != 1 {
		t.Fatalf("expected immediate stop on non-lock error, got err=%v attempts=%d", err, attempts)
	}
}
