//go:build windows

package gui

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	winDetachedProcess       = 0x00000008
	winCreateNewProcessGroup = 0x00000200
	winSWShowNormal          = 1
)

var (
	modLaunchShell32 = windows.NewLazySystemDLL("shell32.dll")
	procShellExecute = modLaunchShell32.NewProc("ShellExecuteW")
)

func hideCommandWindow(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
}

func applyPlatformWindowTheme(dark bool) {
	setWinDarkTitleMode(dark)
}

func cleanWindowsLaunchEnv() []string {
	drop := []string{"ELECTRON_RUN_AS_NODE=", "ELECTRON_NO_ATTACH_CONSOLE=", "VSCODE_IPC_HOOK=", "VSCODE_NLS_CONFIG=", "VSCODE_AMD_ENTRYPOINT="}
	raw := os.Environ()
	out := make([]string, 0, len(raw))
	for _, kv := range raw {
		up := strings.ToUpper(kv)
		skip := false
		for _, p := range drop {
			if strings.HasPrefix(up, p) {
				skip = true
				break
			}
		}
		if !skip {
			out = append(out, kv)
		}
	}
	return out
}

func shellExecuteOpenWindows(exe, dir string) error {
	verbPtr, err := windows.UTF16PtrFromString("open")
	if err != nil {
		return err
	}
	exePtr, err := windows.UTF16PtrFromString(exe)
	if err != nil {
		return err
	}
	dirPtr, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return err
	}
	r, _, callErr := procShellExecute.Call(
		0,
		uintptr(unsafe.Pointer(verbPtr)),
		uintptr(unsafe.Pointer(exePtr)),
		0,
		uintptr(unsafe.Pointer(dirPtr)),
		uintptr(winSWShowNormal),
	)
	if r <= 32 {
		if callErr != nil && callErr != syscall.Errno(0) {
			return fmt.Errorf("ShellExecuteW failed (%d): %w", r, callErr)
		}
		return fmt.Errorf("ShellExecuteW failed with code %d", r)
	}
	return nil
}

func launchInstanceDetached(inst InstanceItem) error {
	exe := strings.TrimSpace(inst.Executable)
	if exe == "" {
		return fmt.Errorf("executable not found for %s — check Installation Paths", fallbackDash(inst.Name))
	}
	if _, statErr := os.Stat(exe); statErr != nil {
		return fmt.Errorf("executable missing at %s: %w", exe, statErr)
	}
	dir := filepath.Dir(exe)
	ext := strings.ToLower(filepath.Ext(exe))
	var cmd *exec.Cmd
	if ext == ".cmd" || ext == ".bat" {
		cmd = exec.Command("cmd.exe")
		cmd.SysProcAttr = &syscall.SysProcAttr{
			HideWindow:    true,
			CreationFlags: winCreateNewProcessGroup,
			CmdLine:       fmt.Sprintf(`cmd.exe /c "%s"`, exe),
		}
	} else {
		cmd = exec.Command(exe)
		cmd.SysProcAttr = &syscall.SysProcAttr{
			HideWindow:    false,
			CreationFlags: winDetachedProcess | winCreateNewProcessGroup,
		}
	}
	cmd.Dir = dir
	cmd.Env = cleanWindowsLaunchEnv()
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	if err := cmd.Start(); err != nil {
		if ext == ".exe" {
			if shErr := shellExecuteOpenWindows(exe, dir); shErr == nil {
				return nil
			}
		}
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
