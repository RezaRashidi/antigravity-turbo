package installer

import (
	"archive/zip"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuildDownloadURLForDarwin(t *testing.T) {
	appArm, appFn := buildDownloadURLFor("darwin", "arm64", "app", "2.43.1", "4643048328658944")
	if !strings.Contains(appArm, "/darwin-arm/Antigravity.zip") || appFn != "Antigravity-App-2.43.1.zip" {
		t.Fatalf("unexpected darwin/arm64 app URL: %s (%s)", appArm, appFn)
	}
	appX64, _ := buildDownloadURLFor("darwin", "amd64", "app", "2.43.1", "4643048328658944")
	if !strings.Contains(appX64, "/darwin-x64/Antigravity.zip") {
		t.Fatalf("unexpected darwin/amd64 app URL: %s", appX64)
	}
	ideArm, ideFn := buildDownloadURLFor("darwin", "arm64", "ide", "2.10.0", "5643617398816768")
	if !strings.Contains(ideArm, "/darwin-arm/Antigravity%20IDE.zip") || ideFn != "Antigravity-IDE-2.10.0.zip" {
		t.Fatalf("unexpected darwin/arm64 ide URL: %s (%s)", ideArm, ideFn)
	}
}

func TestExtractZipMacOSAppBundlePreservesAsarOrig(t *testing.T) {
	tmp := t.TempDir()
	zipPath := filepath.Join(tmp, "Antigravity-App-2.43.1.zip")
	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	add := func(name, body string) {
		w, wErr := zw.Create(name)
		if wErr != nil {
			t.Fatal(wErr)
		}
		_, _ = w.Write([]byte(body))
	}
	add("Antigravity.app/Contents/Info.plist", "<plist/>")
	add("Antigravity.app/Contents/Resources/app.asar", "asar-bytes")
	add("__MACOSX/._Antigravity.app", "junk")
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()

	dest := filepath.Join(tmp, "Applications", "Antigravity.app")
	if err := InstallPackage(context.Background(), "app", zipPath, dest, nil); err != nil {
		t.Fatalf("InstallPackage(.zip) failed: %v", err)
	}
	orig, err := os.ReadFile(filepath.Join(dest, "Contents", "Resources", "app.asar.orig"))
	if err != nil || string(orig) != "asar-bytes" {
		t.Fatalf("expected Contents/Resources/app.asar.orig backup, got %q err=%v", string(orig), err)
	}
	if _, err := os.Stat(filepath.Join(dest, "__MACOSX")); !os.IsNotExist(err) {
		t.Fatalf("__MACOSX metadata should be skipped during zip extraction")
	}
}
