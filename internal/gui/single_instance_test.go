package gui

import (
	"path/filepath"
	"testing"
)

func TestSingleInstanceLockPreventsDuplicateAndReleasesCleanly(t *testing.T) {
	t.Setenv("ANTIGRAVITY_TEST", "1")
	tmp := t.TempDir()
	name := "AntigravityTurboGUI_Test_" + filepath.Base(tmp)
	acquire := func() (func(), bool) {
		return acquireSingleInstanceLockForTest(tmp, name)
	}

	release1, ok1 := acquire()
	if !ok1 || release1 == nil {
		t.Fatal("expected first single-instance lock acquisition to succeed")
	}

	release2, ok2 := acquire()
	if ok2 {
		if release2 != nil {
			release2()
		}
		release1()
		t.Fatal("expected second concurrent single-instance lock acquisition to fail")
	}

	release1()
	// Calling release twice must be idempotent and safe.
	release1()

	release3, ok3 := acquire()
	if !ok3 || release3 == nil {
		t.Fatal("expected lock acquisition to succeed after previous release")
	}
	release3()
}
