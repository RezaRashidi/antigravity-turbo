//go:build !windows

package paths

import (
	"os"
	"path/filepath"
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
	return uniqueNonEmpty([]string{
		overrideDir,
		os.Getenv("ANTIGRAVITY_APP_DIR"),
		confApp,
		"/opt/antigravity2",
		"/opt/Antigravity-x64",
		"/opt/Antigravity",
		"/opt/antigravity",
		filepath.Join(home, ".local", "share", "antigravity"),
	})
}

func candidateIDEDirs(overrideDir string) []string {
	home := HomeDir()
	_, confIDE := ReadInstallOverrides()
	return uniqueNonEmpty([]string{
		overrideDir,
		os.Getenv("ANTIGRAVITY_IDE_DIR"),
		confIDE,
		"/opt/antigravity-ide",
		"/opt/antigravity",
		"/usr/share/antigravity",
		filepath.Join(home, ".local", "share", "antigravity-ide"),
	})
}

func findAppExecutable(dir string) string {
	for _, name := range []string{"antigravity", "Antigravity", "antigravity-hub"} {
		p := filepath.Join(dir, name)
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}

func findIDEExecutable(dir string) string {
	for _, name := range []string{"antigravity-ide", "bin/antigravity-ide", "antigravity", "Antigravity IDE", "bin/antigravity", "Contents/MacOS/Electron", "Contents/MacOS/Antigravity"} {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}
