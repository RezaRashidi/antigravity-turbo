//go:build darwin

package serverctl

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/paths"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/safefs"
)

// ServiceStatus describes macOS LaunchAgent installation and runtime state.
type ServiceStatus struct {
	Supported bool   `json:"supported"`
	UnitPath  string `json:"unitPath,omitempty"`
	Installed bool   `json:"installed"`
	Enabled   bool   `json:"enabled"`
	Active    bool   `json:"active"`
	State     string `json:"state,omitempty"`
	Linger    string `json:"linger,omitempty"`
}

// UserUnitFilePath returns the macOS LaunchAgent plist path (~/Library/LaunchAgents/app.antigravity.server.plist).
func UserUnitFilePath() string {
	home := paths.HomeDir()
	if home == "" {
		home = os.Getenv("HOME")
	}
	return filepath.Join(home, "Library", "LaunchAgents", LaunchdServiceLabel+".plist")
}

func launchdDomain() string {
	return "gui/" + strconv.Itoa(os.Getuid())
}

func launchdServiceTarget() string {
	return launchdDomain() + "/" + LaunchdServiceLabel
}

func runLaunchctl(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var buf bytes.Buffer
	cmd := exec.CommandContext(ctx, "launchctl", args...)
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	return strings.TrimSpace(buf.String()), err
}

// QueryServiceStatus checks macOS LaunchAgent installation and runtime state safely.
func QueryServiceStatus() ServiceStatus {
	plistPath := UserUnitFilePath()
	st := ServiceStatus{
		Supported: true,
		UnitPath:  plistPath,
	}
	if _, err := os.Stat(plistPath); err == nil {
		st.Installed = true
	}
	if os.Getenv("ANTIGRAVITY_TEST") == "1" {
		return st
	}
	if _, err := exec.LookPath("launchctl"); err != nil {
		st.Supported = false
		return st
	}
	out, err := runLaunchctl("print", launchdServiceTarget())
	if err == nil {
		st.Enabled = true
		low := strings.ToLower(out)
		if strings.Contains(low, "state = running") {
			st.Active = true
			st.State = "active"
		} else {
			st.State = "loaded"
		}
	} else if st.Installed {
		st.State = "inactive"
	} else {
		st.State = "not-installed"
	}
	return st
}

// InstallUserService writes the macOS LaunchAgent plist, creates log directories, and bootstraps it via launchctl.
func InstallUserService(turboExe string, routerPort int, withApp bool, appDir string) (ServiceStatus, string, error) {
	plistPath := UserUnitFilePath()
	plistBody := BuildLaunchdPlist(turboExe, routerPort, withApp, appDir)
	if err := os.MkdirAll(filepath.Dir(plistPath), 0o755); err != nil {
		return QueryServiceStatus(), "", err
	}
	stdoutPath, _ := LaunchdLogPaths()
	if err := os.MkdirAll(filepath.Dir(stdoutPath), 0o755); err != nil {
		return QueryServiceStatus(), "", err
	}
	if err := safefs.WriteFileAtomic(plistPath, []byte(plistBody), 0o644); err != nil {
		return QueryServiceStatus(), "", err
	}
	if os.Getenv("ANTIGRAVITY_TEST") == "1" {
		return QueryServiceStatus(), "Written LaunchAgent plist (test mode)", nil
	}
	if _, err := exec.LookPath("launchctl"); err != nil {
		return QueryServiceStatus(), "", fmt.Errorf("launchctl not found; plist written to %s", plistPath)
	}
	// Bootout any prior registration before bootstrapping updated plist.
	_, _ = runLaunchctl("bootout", launchdDomain(), plistPath)
	if out, err := runLaunchctl("bootstrap", launchdDomain(), plistPath); err != nil {
		return QueryServiceStatus(), out, fmt.Errorf("launchctl bootstrap failed: %w (%s)", err, out)
	}
	_, _ = runLaunchctl("kickstart", "-k", launchdServiceTarget())
	return QueryServiceStatus(), "Loaded and started macOS LaunchAgent " + LaunchdServiceLabel + " (" + plistPath + ")", nil
}

// UninstallUserService unloads and removes the macOS LaunchAgent plist.
func UninstallUserService() (string, error) {
	plistPath := UserUnitFilePath()
	if os.Getenv("ANTIGRAVITY_TEST") != "1" {
		if _, err := exec.LookPath("launchctl"); err == nil {
			_, _ = runLaunchctl("bootout", launchdDomain(), plistPath)
		}
	}
	if err := os.Remove(plistPath); err != nil && !os.IsNotExist(err) {
		return "", err
	}
	return "Removed " + plistPath, nil
}

// ControlUserService executes start|stop|restart|status|logs on the macOS LaunchAgent.
func ControlUserService(action string) (string, error) {
	if os.Getenv("ANTIGRAVITY_TEST") == "1" {
		return "dryTest: " + action, nil
	}
	plistPath := UserUnitFilePath()
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "start":
		if _, err := runLaunchctl("print", launchdServiceTarget()); err != nil {
			return runLaunchctl("bootstrap", launchdDomain(), plistPath)
		}
		return runLaunchctl("kickstart", launchdServiceTarget())
	case "stop":
		return runLaunchctl("bootout", launchdDomain(), plistPath)
	case "restart":
		if _, err := runLaunchctl("print", launchdServiceTarget()); err != nil {
			return runLaunchctl("bootstrap", launchdDomain(), plistPath)
		}
		return runLaunchctl("kickstart", "-k", launchdServiceTarget())
	case "status":
		return runLaunchctl("print", launchdServiceTarget())
	case "logs":
		stdoutPath, stderrPath := LaunchdLogPaths()
		var out strings.Builder
		for _, p := range []string{stdoutPath, stderrPath} {
			if raw, err := os.ReadFile(p); err == nil && len(raw) > 0 {
				lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
				if len(lines) > 60 {
					lines = lines[len(lines)-60:]
				}
				out.WriteString("== " + filepath.Base(p) + " ==\n")
				out.WriteString(strings.Join(lines, "\n") + "\n")
			}
		}
		if out.Len() == 0 {
			return "No logs recorded yet at " + stdoutPath, nil
		}
		return out.String(), nil
	default:
		return "", fmt.Errorf("unknown service action %q", action)
	}
}

// EnsureNeedrestartIgnored is a Linux-only no-op on macOS.
func EnsureNeedrestartIgnored() {}
