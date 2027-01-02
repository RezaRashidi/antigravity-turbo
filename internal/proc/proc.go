// Package proc inspects running Antigravity processes and launches detached replacement instances.
package proc

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/paths"
	"github.com/shirou/gopsutil/v4/process"
)

// Exists checks whether a live (non-zombie) process with the given PID is still running.
func Exists(pid int32) bool {
	if pid <= 0 {
		return false
	}
	ok, err := process.PidExists(pid)
	if err != nil || !ok {
		return false
	}
	return !isZombiePID(pid)
}

// WaitExit blocks until pid exits or timeout elapses.
func WaitExit(pid int32, timeout time.Duration) bool {
	if pid <= 0 {
		return true
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if !Exists(pid) {
			return true
		}
		time.Sleep(150 * time.Millisecond)
	}
	return !Exists(pid)
}

func isTargetProcessMatch(name, exe, target, appDir, ideDir string) bool {
	ln := strings.ToLower(name)
	le := strings.ToLower(exe)
	cleanLE := strings.ToLower(filepath.Clean(exe))
	matchesDetectedApp := appDir != "" && appDir != "." && (cleanLE == appDir || strings.HasPrefix(cleanLE, appDir+string(filepath.Separator)))
	matchesDetectedIDE := ideDir != "" && ideDir != "." && (cleanLE == ideDir || strings.HasPrefix(cleanLE, ideDir+string(filepath.Separator)))
	if !strings.Contains(ln, "antigravity") && !strings.Contains(le, "antigravity") && !matchesDetectedApp && !matchesDetectedIDE {
		return false
	}
	if strings.Contains(ln, "turbo") || strings.Contains(ln, "daemon") || strings.Contains(ln, "language_server") {
		return false
	}
	switch target {
	case "ide":
		return matchesDetectedIDE || strings.Contains(le, "antigravity-ide") || strings.Contains(le, "antigravity ide") || strings.Contains(ln, "antigravity ide") || strings.Contains(le, "/opt/antigravity/") || strings.Contains(le, "/usr/share/antigravity/")
	case "app":
		return matchesDetectedApp || strings.Contains(le, "antigravity2") || strings.Contains(le, "antigravity-x64") || (!matchesDetectedIDE && !strings.Contains(le, "ide") && !strings.Contains(le, "/opt/antigravity/") && !strings.Contains(le, "/usr/share/antigravity/") && strings.Contains(ln, "antigravity"))
	default:
		return true
	}
}

// IsAntigravityRunning checks whether an Antigravity App or IDE process is currently active.
func IsAntigravityRunning(target string) bool {
	return IsAntigravityRunningInDir(target, "")
}

// IsAntigravityRunningInDir checks whether an Antigravity App or IDE process is active, honoring an explicit installDir override.
func IsAntigravityRunningInDir(target, installDir string) bool {
	procs, err := process.Processes()
	if err != nil {
		return false
	}
	var appDir, ideDir string
	if target == "ide" {
		ideDir = strings.ToLower(filepath.Clean(paths.DetectIDE(installDir).Dir))
		appDir = strings.ToLower(filepath.Clean(paths.DetectApp("").Dir))
	} else {
		appDir = strings.ToLower(filepath.Clean(paths.DetectApp(installDir).Dir))
		ideDir = strings.ToLower(filepath.Clean(paths.DetectIDE("").Dir))
	}
	selfPid := int32(os.Getpid())
	for _, p := range procs {
		if p.Pid == selfPid {
			continue
		}
		name, err := p.Name()
		if err != nil {
			continue
		}
		exe, _ := p.Exe()
		if isTargetProcessMatch(name, exe, target, appDir, ideDir) {
			return true
		}
	}
	return false
}

func isProcessUnderDir(name, exe, targetDir string) bool {
	if targetDir == "" || targetDir == "." || strings.TrimSpace(exe) == "" {
		return false
	}
	ln := strings.ToLower(name)
	if strings.Contains(ln, "turbo") {
		return false
	}
	cleanExe := strings.ToLower(filepath.Clean(exe))
	cleanDir := strings.ToLower(filepath.Clean(targetDir))
	return cleanExe == cleanDir || strings.HasPrefix(cleanExe, cleanDir+string(filepath.Separator))
}

func collectTargetRootArgs(procs []*process.Process, target, appDir, ideDir string) ([]*process.Process, []string) {
	selfPid := int32(os.Getpid())
	matched := map[int32]*process.Process{}
	for _, p := range procs {
		if p.Pid == selfPid {
			continue
		}
		name, err := p.Name()
		if err != nil {
			continue
		}
		exe, _ := p.Exe()
		if isTargetProcessMatch(name, exe, target, appDir, ideDir) {
			matched[p.Pid] = p
		}
	}
	var roots []*process.Process
	var preservedArgs []string
	for _, p := range matched {
		ppid, _ := p.Ppid()
		if matched[ppid] != nil {
			continue
		}
		roots = append(roots, p)
		if len(preservedArgs) == 0 {
			if cmdline, cErr := p.CmdlineSlice(); cErr == nil && len(cmdline) > 1 {
				for _, a := range cmdline[1:] {
					if strings.HasPrefix(a, "--password-store=") ||
						strings.HasPrefix(a, "--ozone-platform=") ||
						strings.HasPrefix(a, "--user-data-dir=") ||
						strings.HasPrefix(a, "--class=") ||
						strings.HasPrefix(a, "--name=") {
						preservedArgs = append(preservedArgs, a)
					}
				}
			}
		}
	}
	var all []*process.Process
	for _, p := range matched {
		all = append(all, p)
	}
	if len(roots) == 0 {
		roots = all
	}
	return all, preservedArgs
}

// StopAntigravityTarget gracefully stops running processes for target ("app" or "ide") and returns preserved user launch flags.
func StopAntigravityTarget(target, installDir string, timeout time.Duration) ([]string, error) {
	if os.Getenv("ANTIGRAVITY_TEST") == "1" {
		return nil, nil
	}
	procs, err := process.Processes()
	if err != nil {
		return nil, err
	}
	appDir, ideDir := "", ""
	if target == "ide" {
		ideDir = strings.ToLower(filepath.Clean(paths.DetectIDE(installDir).Dir))
		appDir = strings.ToLower(filepath.Clean(paths.DetectApp("").Dir))
	} else {
		appDir = strings.ToLower(filepath.Clean(paths.DetectApp(installDir).Dir))
		ideDir = strings.ToLower(filepath.Clean(paths.DetectIDE("").Dir))
	}
	matched, preservedArgs := collectTargetRootArgs(procs, target, appDir, ideDir)
	if runtime.GOOS == "windows" {
		// On Windows, also stop helper/bundled language_server processes launched from inside targetDir
		// so app.asar and app.asar.unpacked handles are fully released before atomic rename.
		targetDir := appDir
		if target == "ide" {
			targetDir = ideDir
		}
		seen := make(map[int32]bool, len(matched))
		for _, p := range matched {
			seen[p.Pid] = true
		}
		selfPid := int32(os.Getpid())
		for _, p := range procs {
			if p.Pid == selfPid || seen[p.Pid] {
				continue
			}
			name, nErr := p.Name()
			if nErr != nil {
				continue
			}
			exe, _ := p.Exe()
			if isProcessUnderDir(name, exe, targetDir) {
				seen[p.Pid] = true
				matched = append(matched, p)
			}
		}
	}
	if len(matched) == 0 {
		return nil, nil
	}
	for _, p := range matched {
		_ = p.Terminate()
	}
	deadline := time.Now().Add(timeout)
	graceEnd := time.Now().Add(2500 * time.Millisecond)
	killed := false
	for time.Now().Before(deadline) {
		anyAlive := false
		for _, p := range matched {
			if Exists(p.Pid) {
				anyAlive = true
				if !killed && !time.Now().Before(graceEnd) {
					_ = p.Kill()
				}
			}
		}
		if !killed && !time.Now().Before(graceEnd) {
			killed = true
		}
		if !anyAlive {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	return preservedArgs, nil
}

// RestartTarget stops any active instance of target ("app" or "ide") and launches a fresh replacement.
func RestartTarget(target, installDir string, extraArgs []string) error {
	t := "app"
	exe := ""
	if target == "ide" {
		t = "ide"
		exe = paths.DetectIDE(installDir).Executable
	} else {
		exe = paths.DetectApp(installDir).Executable
	}
	if strings.TrimSpace(exe) == "" {
		return fmt.Errorf("%s executable not found", strings.ToUpper(t))
	}
	preservedArgs, _ := StopAntigravityTarget(t, installDir, 8*time.Second)
	if len(extraArgs) > 0 {
		preservedArgs = append(preservedArgs, extraArgs...)
	}
	time.Sleep(200 * time.Millisecond)
	return Relaunch(0, exe, preservedArgs)
}

func cleanRelaunchExecPath(execPath string) string {
	s := strings.TrimSpace(execPath)
	for strings.HasSuffix(strings.ToLower(s), " (deleted)") {
		s = strings.TrimSpace(s[:len(s)-len(" (deleted)")])
	}
	if s == "" {
		return ""
	}
	return filepath.Clean(s)
}

func envWithoutKey(env []string, dropKey string) []string {
	return envWithoutKeys(env, dropKey)
}

func envWithoutKeys(env []string, dropKeys ...string) []string {
	prefixes := make([]string, 0, len(dropKeys))
	for _, k := range dropKeys {
		prefixes = append(prefixes, strings.ToUpper(k)+"=")
	}
	out := make([]string, 0, len(env))
	for _, entry := range env {
		up := strings.ToUpper(entry)
		skip := false
		for _, p := range prefixes {
			if strings.HasPrefix(up, p) {
				skip = true
				break
			}
		}
		if !skip {
			out = append(out, entry)
		}
	}
	return out
}

// Relaunch waits for waitPID to exit (up to 25s) and launches execPath detached with args.
func Relaunch(waitPID int32, execPath string, args []string) error {
	if waitPID > 0 {
		if !WaitExit(waitPID, 25*time.Second) {
			return fmt.Errorf("process %d did not exit within timeout", waitPID)
		}
		time.Sleep(250 * time.Millisecond)
	}
	cleanExec := cleanRelaunchExecPath(execPath)
	if cleanExec == "" {
		return fmt.Errorf("executable path required")
	}
	cmd := exec.Command(cleanExec, args...)
	cmd.Dir = filepath.Dir(cleanExec)
	cmd.Env = envWithoutKeys(os.Environ(), "ELECTRON_RUN_AS_NODE", "ELECTRON_NO_ATTACH_CONSOLE", "VSCODE_IPC_HOOK", "VSCODE_NLS_CONFIG", "VSCODE_AMD_ENTRYPOINT")
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	ConfigureDetachedGUI(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
