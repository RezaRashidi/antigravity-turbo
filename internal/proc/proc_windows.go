//go:build windows

package proc

import (
	"os/exec"
	"syscall"
)

// ConfigureDetached detaches a background helper/daemon cmd without showing a console window.
func ConfigureDetached(cmd *exec.Cmd) {
	const detachedProcess = 0x00000008
	const createNewProcessGroup = 0x00000200
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: detachedProcess | createNewProcessGroup,
		HideWindow:    true,
	}
}

// ConfigureDetachedGUI detaches a visible GUI application (Antigravity App/IDE or Turbo GUI)
// WITHOUT setting HideWindow=true (SW_HIDE), which would hide the replacement window on Windows.
func ConfigureDetachedGUI(cmd *exec.Cmd) {
	const detachedProcess = 0x00000008
	const createNewProcessGroup = 0x00000200
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: detachedProcess | createNewProcessGroup,
		HideWindow:    false,
	}
}

func isZombiePID(_ int32) bool { return false }
