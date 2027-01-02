package patcher

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/paths"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/safefs"
)

func sameBinaryPath(a, b string) bool {
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if ca == cb {
		return true
	}
	return runtime.GOOS == "windows" && strings.EqualFold(ca, cb)
}

func stageBinaryFile(src, dst string) error {
	if sameBinaryPath(src, dst) {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	binDir := filepath.Dir(dst)
	tmpFile, err := os.CreateTemp(binDir, ".antigravity-stage-*.tmp")
	if err != nil {
		return err
	}
	tmp := tmpFile.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmp)
		}
	}()
	if _, err := io.Copy(tmpFile, in); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o755); err != nil {
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		if runtime.GOOS == "windows" {
			old := dst + ".old"
			_ = os.Remove(old)
			if rErr := os.Rename(dst, old); rErr == nil {
				if rErr2 := os.Rename(tmp, dst); rErr2 == nil {
					cleanup = false
					return nil
				}
				_ = os.Rename(old, dst)
			}
		}
		return err
	}
	cleanup = false
	return nil
}

func findSiblingDaemonBinary(turboExe string) string {
	daemonName := "antigravity-daemon"
	if runtime.GOOS == "windows" {
		daemonName += ".exe"
	}
	cands := []string{
		strings.TrimSpace(os.Getenv("ANTIGRAVITY_DAEMON_BIN")),
		filepath.Join(filepath.Dir(turboExe), daemonName),
		filepath.Join(paths.HomeDir(), ".local", "bin", daemonName),
	}
	if runtime.GOOS == "windows" {
		if lad := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); lad != "" {
			cands = append(cands, filepath.Join(lad, "antigravity-turbo", daemonName))
		}
		cands = append(cands, filepath.Join(paths.HomeDir(), "AppData", "Local", "antigravity-turbo", daemonName))
	}
	for _, c := range cands {
		if c == "" {
			continue
		}
		if fi, err := os.Stat(c); err == nil && !fi.IsDir() {
			return c
		}
	}
	return ""
}

// StageTurboBinary copies the running antigravity-turbo binary and any sibling lightweight
// antigravity-daemon binary into ~/.config/antigravity/bin/ so Electron ASAR can execute them cleanly.
func StageTurboBinary() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	binDir := paths.BinDir()
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		return "", err
	}
	name := "antigravity-turbo"
	daemonName := "antigravity-daemon"
	if runtime.GOOS == "windows" {
		name += ".exe"
		daemonName += ".exe"
	}
	dst := filepath.Join(binDir, name)
	if err := stageBinaryFile(exe, dst); err != nil {
		return "", err
	}
	if daemonSrc := findSiblingDaemonBinary(exe); daemonSrc != "" {
		_ = stageBinaryFile(daemonSrc, filepath.Join(binDir, daemonName))
	}
	return dst, nil
}

func replaceFirstSubmatch(re *regexp.Regexp, src, repl string) string {
	loc := re.FindStringSubmatchIndex(src)
	if loc == nil {
		return src
	}
	expanded := re.ExpandString(nil, repl, src, loc)
	return src[:loc[0]] + string(expanded) + src[loc[1]:]
}

func copyHostDir(src, dst string) error {
	cleanDst := filepath.Clean(dst)
	if err := os.MkdirAll(cleanDst, 0o755); err != nil {
		return err
	}
	return filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, rErr := filepath.Rel(src, p)
		if rErr != nil {
			return rErr
		}
		target := filepath.Join(cleanDst, rel)
		if !safefs.IsWithinDir(cleanDst, target) {
			return os.ErrPermission
		}
		if d.Type()&os.ModeSymlink != 0 {
			link, rErr := os.Readlink(p)
			if rErr != nil {
				return rErr
			}
			if vErr := safefs.ValidateSafeSymlinkTarget(cleanDst, target, link); vErr != nil {
				return vErr
			}
			_ = os.Remove(target)
			return os.Symlink(strings.TrimSpace(link), target)
		}
		if d.IsDir() {
			return safefs.EnsureSafeDir(cleanDst, target, 0o755)
		}
		if err := safefs.EnsureSafeDir(cleanDst, filepath.Dir(target), 0o755); err != nil {
			return err
		}
		in, err := os.Open(p)
		if err != nil {
			return err
		}
		defer in.Close()
		perm := os.FileMode(0o644)
		if info, iErr := d.Info(); iErr == nil && info.Mode().Perm() != 0 {
			perm = info.Mode().Perm()
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
		if err != nil {
			return err
		}
		_, cErr := io.Copy(out, in)
		clErr := out.Close()
		if cErr != nil {
			return cErr
		}
		return clErr
	})
}

func prependImportIfMissing(mainJsPath, importLine string) error {
	raw, err := os.ReadFile(mainJsPath)
	if err != nil {
		return err
	}
	code := string(raw)
	if !strings.Contains(code, strings.TrimSpace(importLine)) {
		return os.WriteFile(mainJsPath, []byte(importLine+code), 0o644)
	}
	return nil
}

func removeImportLine(mainJsPath, importSubstr string) {
	raw, err := os.ReadFile(mainJsPath)
	if err != nil {
		return
	}
	code := string(raw)
	code = strings.ReplaceAll(code, "import './"+importSubstr+"';\n\n", "")
	code = strings.ReplaceAll(code, "import './"+importSubstr+"';\n", "")
	code = strings.ReplaceAll(code, "import './"+importSubstr+"';", "")
	_ = os.WriteFile(mainJsPath, []byte(code), 0o644)
}

func isElfBinaryFile(p string) bool {
	f, err := os.Open(p)
	if err != nil {
		return false
	}
	defer f.Close()
	buf := make([]byte, 4)
	if n, err := f.Read(buf); err != nil || n < 4 {
		return false
	}
	return buf[0] == 0x7f && buf[1] == 'E' && buf[2] == 'L' && buf[3] == 'F'
}

func ideSettingsBaseDir() string {
	if runtime.GOOS == "windows" {
		if ad := os.Getenv("APPDATA"); ad != "" {
			return ad
		}
		return filepath.Join(paths.HomeDir(), "AppData", "Roaming")
	}
	if runtime.GOOS == "darwin" {
		return filepath.Join(paths.HomeDir(), "Library", "Application Support")
	}
	return filepath.Join(paths.HomeDir(), ".config")
}

func ideSettingsPath() string {
	if custom := strings.TrimSpace(os.Getenv("ANTIGRAVITY_IDE_SETTINGS_PATH")); custom != "" {
		return custom
	}
	return filepath.Join(ideSettingsBaseDir(), "Antigravity IDE", "User", "settings.json")
}

func ideSecondarySettingsPath() string {
	if strings.TrimSpace(os.Getenv("ANTIGRAVITY_IDE_SETTINGS_PATH")) != "" {
		return ""
	}
	return filepath.Join(ideSettingsBaseDir(), "Antigravity", "User", "settings.json")
}

// syncSecondaryIdeSettingsCloudCodeURL mirrors jetski.cloudCodeUrl into Antigravity/User/settings.json
// whenever the Antigravity IDE profile directory exists alongside Antigravity IDE/.
func syncSecondaryIdeSettingsCloudCodeURL(cloudCodeURL string) error {
	sp := ideSecondarySettingsPath()
	if sp == "" {
		return nil
	}
	appProfileDir := filepath.Dir(filepath.Dir(sp))
	if fi, err := os.Stat(appProfileDir); err != nil || !fi.IsDir() {
		return nil
	}
	cfg := map[string]any{}
	raw, err := os.ReadFile(sp)
	if err == nil && len(strings.TrimSpace(string(raw))) > 0 {
		if uErr := json.Unmarshal(stripJSONCCommentsAndTrailingCommas(raw), &cfg); uErr != nil {
			// Refuse to overwrite user settings.json if JSONC parsing fails.
			return nil
		}
	} else if err != nil && cloudCodeURL == "" {
		return nil
	}
	if cloudCodeURL == "" {
		if _, exists := cfg["jetski.cloudCodeUrl"]; !exists {
			return nil
		}
		delete(cfg, "jetski.cloudCodeUrl")
	} else {
		cfg["jetski.cloudCodeUrl"] = cloudCodeURL
	}
	if err := os.MkdirAll(filepath.Dir(sp), 0o755); err != nil {
		return err
	}
	out, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return safefs.WriteFileAtomic(sp, append(out, '\n'), 0o644)
}
