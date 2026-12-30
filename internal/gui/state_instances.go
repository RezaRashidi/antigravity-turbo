package gui

import (
	"os"
	"path/filepath"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/paths"
)

func detectAllInstances(appInfo, ideInfo paths.InstallInfo) []InstanceItem {
	home := paths.HomeDir()
	return []InstanceItem{
		{
			ID:           "app1",
			Name:         "Antigravity App",
			Kind:         "app",
			EngineDir:    appInfo.Dir,
			Executable:   appInfo.Executable,
			ProfileDir:   home,
			Version:      appInfo.Version,
			Installed:    appInfo.Installed,
			HistoryMode:  "Primary Master",
			SkillsMode:   "Shared",
			AccountsMode: "Shared (:41999)",
			KeyringMode:  detectKeyringState(filepath.Join(home, ".gemini", "cache", "antigravity-keyring-unavailable")),
			IsPrimary:    true,
		},
		{
			ID:           "ide1",
			Name:         "Antigravity IDE",
			Kind:         "ide",
			EngineDir:    ideInfo.Dir,
			Executable:   ideInfo.Executable,
			ProfileDir:   home,
			Version:      ideInfo.Version,
			Installed:    ideInfo.Installed,
			HistoryMode:  detectSharedLink(filepath.Join(home, ".gemini", "antigravity")),
			SkillsMode:   detectSharedLink(filepath.Join(home, ".gemini", "antigravity", "skills")),
			AccountsMode: "Shared (:41999)",
			KeyringMode:  detectKeyringState(filepath.Join(home, ".gemide", "cache", "antigravity-keyring-unavailable")),
			IsPrimary:    true,
		},
	}
}

func detectSharedLink(target string) string {
	fi, err := os.Lstat(target)
	if err != nil {
		return "Default"
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return "Shared Sync"
	}
	return "Isolated"
}

func detectKeyringState(marker string) string {
	if _, err := os.Stat(marker); err == nil {
		return "File Storage"
	}
	return "GNOME Keyring"
}
