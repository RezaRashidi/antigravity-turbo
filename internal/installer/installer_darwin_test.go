package installer

import (
	"archive/zip"
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func buildMinimalThinMachO(cpuType uint32) []byte {
	buf := make([]byte, 32)
	binary.LittleEndian.PutUint32(buf[0:4], 0xfeedfacf) // MH_MAGIC_64
	binary.LittleEndian.PutUint32(buf[4:8], cpuType)
	binary.LittleEndian.PutUint32(buf[12:16], 2) // MH_EXECUTE
	return buf
}

func TestBuildDownloadURLForDarwin(t *testing.T) {
	appArm, appFn := buildDownloadURLFor("darwin", "arm64", "app", "2.43.1", "4643048328658944")
	if !strings.Contains(appArm, "/darwin-arm/Antigravity.zip") || appFn != "Antigravity-App-2.43.1-darwin-arm64.zip" {
		t.Fatalf("unexpected darwin/arm64 app URL: %s (%s)", appArm, appFn)
	}
	appX64, appX64Fn := buildDownloadURLFor("darwin", "amd64", "app", "2.43.1", "4643048328658944")
	if !strings.Contains(appX64, "/darwin-x64/Antigravity.zip") || appX64Fn != "Antigravity-App-2.43.1-darwin-x64.zip" {
		t.Fatalf("unexpected darwin/amd64 app URL: %s (%s)", appX64, appX64Fn)
	}
	ideArm, ideFn := buildDownloadURLFor("darwin", "arm64", "ide", "2.10.0", "5643617398816768")
	if !strings.Contains(ideArm, "/darwin-arm/Antigravity%20IDE.zip") || ideFn != "Antigravity-IDE-2.10.0-darwin-arm64.zip" {
		t.Fatalf("unexpected darwin/arm64 ide URL: %s (%s)", ideArm, ideFn)
	}
}

func TestVerifyMacOSBundleArch(t *testing.T) {
	tmp := t.TempDir()
	armApp := filepath.Join(tmp, "Arm.app")
	if err := os.MkdirAll(filepath.Join(armApp, "Contents", "MacOS"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(armApp, "Contents", "MacOS", "Antigravity"), buildMinimalThinMachO(0x0100000c), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := verifyMacOSBundleArch(armApp, "arm64"); err != nil {
		t.Fatalf("expected arm64 bundle to pass arm64 check: %v", err)
	}
	if err := verifyMacOSBundleArch(armApp, "amd64"); err == nil {
		t.Fatal("expected arm64 bundle to fail amd64 check")
	}

	x64App := filepath.Join(tmp, "Intel.app")
	if err := os.MkdirAll(filepath.Join(x64App, "Contents", "MacOS"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(x64App, "Contents", "MacOS", "Antigravity"), buildMinimalThinMachO(0x01000007), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := verifyMacOSBundleArch(x64App, "amd64"); err != nil {
		t.Fatalf("expected x86_64 bundle to pass amd64 check: %v", err)
	}
	if err := verifyMacOSBundleArch(x64App, "arm64"); err == nil {
		t.Fatal("expected x86_64-only bundle to fail arm64 check")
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
