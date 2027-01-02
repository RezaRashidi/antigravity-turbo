package patcher

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/asarutil"
)

func TestUpdateAndRestoreAsarIntegrityPlistOnMacOSBundle(t *testing.T) {
	tmp := t.TempDir()
	appBundle := filepath.Join(tmp, "Antigravity.app")
	resDir := filepath.Join(appBundle, "Contents", "Resources")
	if err := os.MkdirAll(resDir, 0o755); err != nil {
		t.Fatal(err)
	}

	srcDir := filepath.Join(tmp, "src")
	if err := os.MkdirAll(filepath.Join(srcDir, "dist"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "package.json"), []byte(`{"version":"2.43.1"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "dist", "utils.js"), []byte(`win.loadURL("http://127.0.0.1");`), 0o644); err != nil {
		t.Fatal(err)
	}
	asarPath := filepath.Join(resDir, "app.asar")
	if err := asarutil.Pack(asarPath, srcDir, map[string]bool{}); err != nil {
		t.Fatal(err)
	}
	wantHash, err := asarutil.HeaderSHA256(asarPath)
	if err != nil || len(wantHash) != 64 {
		t.Fatalf("expected 64-char sha256 header hash, got %q (err=%v)", wantHash, err)
	}

	origPlist := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleName</key>
	<string>Antigravity</string>
	<key>ElectronAsarIntegrity</key>
	<dict>
		<key>Resources/app.asar</key>
		<dict>
			<key>algorithm</key>
			<string>SHA256</string>
			<key>hash</key>
			<string>0000000000000000000000000000000000000000000000000000000000000000</string>
		</dict>
	</dict>
</dict>
</plist>
`
	plistPath := filepath.Join(appBundle, "Contents", "Info.plist")
	if err := os.WriteFile(plistPath, []byte(origPlist), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := UpdateAsarIntegrityPlist(appBundle, asarPath); err != nil {
		t.Fatalf("UpdateAsarIntegrityPlist failed: %v", err)
	}
	updatedRaw, err := os.ReadFile(plistPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(updatedRaw), "<string>"+wantHash+"</string>") {
		t.Fatalf("expected updated plist to contain hash %s, got:\n%s", wantHash, string(updatedRaw))
	}
	if _, err := os.Stat(plistPath + ".orig"); err != nil {
		t.Fatalf("expected Info.plist.orig backup to be created: %v", err)
	}

	if err := RestoreInfoPlist(appBundle); err != nil {
		t.Fatalf("RestoreInfoPlist failed: %v", err)
	}
	restoredRaw, err := os.ReadFile(plistPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(restoredRaw) != origPlist {
		t.Fatalf("expected RestoreInfoPlist to restore exact original plist")
	}
}
