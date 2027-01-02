package installer

import (
	"archive/zip"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/safefs"
)

func installZipPackage(ctx context.Context, target, archivePath, destDir string, cb ProgressCallback) error {
	cleanDest := filepath.Clean(destDir)
	parentDir := filepath.Dir(cleanDest)
	if err := os.MkdirAll(parentDir, 0o755); err != nil {
		return err
	}
	if runtime.GOOS == "darwin" && os.Getenv("ANTIGRAVITY_TEST") != "1" {
		if dittoBin, err := exec.LookPath("ditto"); err == nil && dittoBin != "" {
			return installMacOSZipWithDitto(ctx, dittoBin, target, archivePath, cleanDest, cb)
		}
	}
	return extractZipPureGo(target, archivePath, cleanDest, cb)
}

func extractZipPureGo(target, archivePath, destDir string, cb ProgressCallback) error {
	zr, err := zip.OpenReader(archivePath)
	if err != nil {
		return err
	}
	defer zr.Close()

	stripPrefix := detectZipTopAppPrefix(zr.File)
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return err
	}
	er, err := safefs.OpenExtractRoot(destDir, 0o755)
	if err != nil {
		return err
	}
	defer er.Close()

	budget := maxTarTotalBytes
	for _, f := range zr.File {
		name := strings.TrimPrefix(filepath.ToSlash(f.Name), "./")
		if name == "" || strings.HasPrefix(name, "__MACOSX/") {
			continue
		}
		rel := name
		if stripPrefix != "" {
			if !strings.HasPrefix(name, stripPrefix) {
				continue
			}
			rel = strings.TrimPrefix(name, stripPrefix)
		}
		rel = strings.TrimPrefix(rel, "/")
		if rel == "" {
			continue
		}
		mode := f.Mode()
		if f.FileInfo().IsDir() {
			if err := er.MkdirAll(rel, (mode.Perm())|0o755); err != nil {
				return err
			}
			continue
		}
		if mode&os.ModeSymlink != 0 {
			rc, oErr := f.Open()
			if oErr != nil {
				return oErr
			}
			linkBytes, rErr := io.ReadAll(io.LimitReader(rc, 4096))
			_ = rc.Close()
			if rErr != nil {
				return rErr
			}
			if err := er.Symlink(rel, string(linkBytes)); err != nil {
				return err
			}
			continue
		}
		if int64(f.UncompressedSize64) > maxTarEntryBytes || int64(f.UncompressedSize64) > budget {
			return fmt.Errorf("zip entry %s exceeds extraction budget", f.Name)
		}
		rc, oErr := f.Open()
		if oErr != nil {
			return oErr
		}
		perm := mode.Perm()
		if perm == 0 {
			perm = 0o644
		}
		_, wErr := er.WriteStream(rel, rc, perm, maxTarEntryBytes, &budget)
		_ = rc.Close()
		if wErr != nil {
			return wErr
		}
	}
	if target == "app" {
		refreshAppAsarOrig(destDir)
	}
	if cb != nil {
		cb("extract", 100, "Extracted into "+destDir)
	}
	return nil
}

// detectZipTopAppPrefix returns "<Name>.app/" when all non-__MACOSX entries sit inside one top-level .app bundle.
func detectZipTopAppPrefix(files []*zip.File) string {
	top := ""
	for _, f := range files {
		name := strings.TrimPrefix(filepath.ToSlash(f.Name), "./")
		if name == "" || strings.HasPrefix(name, "__MACOSX/") {
			continue
		}
		seg, _, _ := strings.Cut(name, "/")
		if seg == "" {
			continue
		}
		if top == "" {
			top = seg
		} else if top != seg {
			return ""
		}
	}
	if strings.HasSuffix(strings.ToLower(top), ".app") {
		return top + "/"
	}
	return ""
}
