//go:build windows

package gui

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/paths"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/safefs"
	"golang.org/x/sys/windows"
)

const (
	siMutexName = `Local\AntigravityTurboGUI_SingleInstance_v1`
	siSWRestore = 9
)

var (
	siFocusMu     sync.Mutex
	siFocusTarget uint32
	siFocusCbOnce sync.Once
	siFocusCbPtr  uintptr
)

func siFocusCallback(hwnd uintptr, _ uintptr) uintptr {
	var pid uint32
	_, _, _ = procWinPid.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if pid != siFocusTarget {
		return 1
	}
	vis, _, _ := procIsVis.Call(hwnd)
	if vis == 0 {
		return 1
	}
	iconic, _, _ := procIsIconic.Call(hwnd)
	if iconic != 0 {
		_, _, _ = procShowWindow.Call(hwnd, siSWRestore)
	}
	_, _, _ = procSetForeground.Call(hwnd)
	return 0
}

func focusWindowsGUIProcess(pid uint32) {
	if pid == 0 {
		return
	}
	siFocusMu.Lock()
	defer siFocusMu.Unlock()
	siFocusTarget = pid
	siFocusCbOnce.Do(func() {
		siFocusCbPtr = syscall.NewCallback(siFocusCallback)
	})
	_, _, _ = procEnumWin.Call(siFocusCbPtr, 0)
}

func acquireSingleInstanceLock() (func(), bool) {
	pidPath := filepath.Join(paths.CacheDir(), "gui_instance.pid")
	return acquireSingleInstanceLockAt(siMutexName, pidPath)
}

func acquireSingleInstanceLockForTest(dir, name string) (func(), bool) {
	return acquireSingleInstanceLockAt(`Local\`+name, filepath.Join(dir, "gui_instance.pid"))
}

func acquireSingleInstanceLockAt(mutexName, pidPath string) (func(), bool) {
	namePtr, err := windows.UTF16PtrFromString(mutexName)
	if err != nil {
		return func() {}, true
	}
	h, err := windows.CreateMutex(nil, false, namePtr)
	if h == 0 {
		return func() {}, true
	}
	if err == windows.ERROR_ALREADY_EXISTS {
		if raw, rErr := os.ReadFile(pidPath); rErr == nil {
			if pid, pErr := strconv.ParseUint(strings.TrimSpace(string(raw)), 10, 32); pErr == nil && pid > 0 {
				focusWindowsGUIProcess(uint32(pid))
			}
		}
		_ = windows.CloseHandle(h)
		return nil, false
	}
	if err != nil {
		_ = windows.CloseHandle(h)
		return func() {}, true
	}
	myPID := strconv.Itoa(os.Getpid())
	_ = os.MkdirAll(filepath.Dir(pidPath), 0o700)
	_ = safefs.WriteFileAtomic(pidPath, []byte(myPID), 0o600)
	var once sync.Once
	return func() {
		once.Do(func() {
			if raw, rErr := os.ReadFile(pidPath); rErr == nil && strings.TrimSpace(string(raw)) == myPID {
				_ = os.Remove(pidPath)
			}
			_ = windows.CloseHandle(h)
		})
	}, true
}
