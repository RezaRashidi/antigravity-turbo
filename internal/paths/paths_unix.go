//go:build !windows

package paths

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

// ChownToSudoOwner recursively restores SUDO_UID:SUDO_GID ownership on root-created config files when invoked via sudo.
func ChownToSudoOwner(root string) {
	if os.Geteuid() != 0 || strings.TrimSpace(root) == "" {
		return
	}
	uid, errU := strconv.Atoi(strings.TrimSpace(os.Getenv("SUDO_UID")))
	gid, errG := strconv.Atoi(strings.TrimSpace(os.Getenv("SUDO_GID")))
	if errU != nil || errG != nil || uid <= 0 || gid <= 0 {
		return
	}
	_ = filepath.WalkDir(root, func(p string, _ os.DirEntry, err error) error {
		if err == nil {
			_ = os.Lchown(p, uid, gid)
		}
		return nil
	})
}

func candidateAppDirs(overrideDir string) []string {
	home := HomeDir()
	confApp, _ := ReadInstallOverrides()
	cands := []string{
		overrideDir,
		os.Getenv("ANTIGRAVITY_APP_DIR"),
		confApp,
	}
	if runtime.GOOS == "darwin" {
		cands = append(cands,
			"/Applications/Antigravity.app",
			filepath.Join(home, "Applications", "Antigravity.app"),
			"/Applications/Antigravity Hub.app",
			filepath.Join(home, "Applications", "Antigravity Hub.app"),
		)
	}
	cands = append(cands,
		"/opt/antigravity2",
		"/opt/Antigravity-x64",
		"/opt/Antigravity",
		"/opt/antigravity",
		filepath.Join(home, ".local", "share", "antigravity"),
	)
	return uniqueNonEmpty(cands)
}

func candidateIDEDirs(overrideDir string) []string {
	home := HomeDir()
	_, confIDE := ReadInstallOverrides()
	cands := []string{
		overrideDir,
		os.Getenv("ANTIGRAVITY_IDE_DIR"),
		confIDE,
	}
	if runtime.GOOS == "darwin" {
		cands = append(cands,
			"/Applications/Antigravity IDE.app",
			filepath.Join(home, "Applications", "Antigravity IDE.app"),
		)
	}
	cands = append(cands,
		"/opt/antigravity-ide",
		"/opt/antigravity",
		"/usr/share/antigravity",
		filepath.Join(home, ".local", "share", "antigravity-ide"),
	)
	return uniqueNonEmpty(cands)
}

func findAppExecutable(dir string) string {
	for _, name := range []string{
		"Contents/MacOS/Antigravity",
		"Contents/MacOS/Antigravity Hub",
		"Contents/MacOS/Electron",
		"antigravity",
		"Antigravity",
		"antigravity-hub",
	} {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}

func findIDEExecutable(dir string) string {
	for _, name := range []string{
		"Contents/MacOS/Antigravity IDE",
		"Contents/MacOS/Electron",
		"Contents/MacOS/Antigravity",
		"antigravity-ide",
		"bin/antigravity-ide",
		"antigravity",
		"Antigravity IDE",
		"bin/antigravity",
	} {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}
