//go:build darwin

package shortcut

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/paths"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/version"
)

// Apply creates or removes the macOS ~/Applications/Antigravity Turbo.app launcher bundle and optional Desktop symlink.
func Apply(opts Options) ([]string, error) {
	home := paths.HomeDir()
	appsDir := filepath.Join(home, "Applications")
	desktopDir := filepath.Join(home, "Desktop")
	appBundle := filepath.Join(appsDir, "Antigravity Turbo.app")
	desktopLink := filepath.Join(desktopDir, "Antigravity Turbo.app")

	wantMenu := opts.Menu || (!opts.Desktop && !opts.Menu)
	wantDesktop := opts.Desktop || (!opts.Desktop && !opts.Menu)

	var changed []string
	if opts.Remove {
		if wantDesktop {
			if err := os.Remove(desktopLink); err == nil {
				changed = append(changed, desktopLink)
			}
		}
		if wantMenu {
			if err := os.RemoveAll(appBundle); err == nil {
				changed = append(changed, appBundle)
			}
		}
		return changed, nil
	}

	turboExe := strings.TrimSpace(opts.TurboExe)
	if turboExe == "" {
		turboExe, _ = os.Executable()
	}
	if strings.ContainsAny(turboExe, "\r\n\x00") {
		return nil, fmt.Errorf("invalid characters in Turbo executable path")
	}

	// If the user already installed Antigravity Turbo.app into /Applications (e.g. via .dmg), point Desktop symlink there.
	systemBundle := "/Applications/Antigravity Turbo.app"
	bundleTarget := appBundle
	if st, err := os.Stat(systemBundle); err == nil && st.IsDir() {
		bundleTarget = systemBundle
	} else if wantMenu {
		if !opts.SkipExisting || func() bool { _, err := os.Stat(appBundle); return err != nil }() {
			if err := BuildMacOSAppBundle(appBundle, turboExe, version.Current(), false); err != nil {
				return changed, err
			}
			changed = append(changed, appBundle)
		}
	}

	if wantDesktop {
		if !opts.SkipExisting || func() bool { _, err := os.Lstat(desktopLink); return err != nil }() {
			_ = os.MkdirAll(desktopDir, 0o755)
			_ = os.Remove(desktopLink)
			if err := os.Symlink(bundleTarget, desktopLink); err == nil {
				changed = append(changed, desktopLink)
			}
		}
	}
	return changed, nil
}
