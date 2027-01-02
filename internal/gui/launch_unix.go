//go:build !windows

package gui

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/paths"
)

func hideCommandWindow(_ *exec.Cmd) {}

func applyPlatformWindowTheme(_ bool) {}

func launchInstanceDetached(inst InstanceItem) error {
	exe := strings.TrimSpace(inst.Executable)
	if exe == "" {
		return fmt.Errorf("executable not found for %s — check Installation Paths", fallbackDash(inst.Name))
	}
	if runtime.GOOS == "darwin" && inst.IsPrimary && strings.HasSuffix(strings.ToLower(exe), ".app") {
		cmd := exec.Command("open", "-a", exe)
		if err := cmd.Start(); err != nil {
			return err
		}
		go func() { _ = cmd.Wait() }()
		return nil
	}
	var args []string
	if strings.EqualFold(strings.TrimSpace(inst.KeyringMode), "File Storage") {
		args = append(args, "--password-store=basic")
	}
	cmd := exec.Command(exe, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	drop := []string{"ELECTRON_RUN_AS_NODE=", "ELECTRON_NO_ATTACH_CONSOLE=", "VSCODE_IPC_HOOK=", "VSCODE_NLS_CONFIG=", "VSCODE_AMD_ENTRYPOINT="}
	rawEnv := os.Environ()
	env := make([]string, 0, len(rawEnv)+2)
	for _, kv := range rawEnv {
		if !inst.IsPrimary && strings.TrimSpace(inst.ProfileDir) != "" && (strings.HasPrefix(kv, "HOME=") || strings.HasPrefix(kv, "REAL_HOME=")) {
			continue
		}
		up := strings.ToUpper(kv)
		skip := false
		for _, p := range drop {
			if strings.HasPrefix(up, p) {
				skip = true
				break
			}
		}
		if !skip {
			env = append(env, kv)
		}
	}
	if !inst.IsPrimary && strings.TrimSpace(inst.ProfileDir) != "" {
		env = append(env, "HOME="+inst.ProfileDir, "REAL_HOME="+paths.HomeDir())
	}
	cmd.Env = env
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
