package shortcut

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEncodeICNSAndBuildMacOSAppBundle(t *testing.T) {
	tmp := t.TempDir()
	icnsPath := filepath.Join(tmp, "AppIcon.icns")
	if err := EnsureTurboICNS(icnsPath, true); err != nil {
		t.Fatalf("EnsureTurboICNS failed: %v", err)
	}
	raw, err := os.ReadFile(icnsPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) < 64 || string(raw[0:4]) != "icns" {
		t.Fatalf("invalid icns header: len=%d magic=%q", len(raw), string(raw[:4]))
	}
	declaredLen := binary.BigEndian.Uint32(raw[4:8])
	if int(declaredLen) != len(raw) {
		t.Fatalf("icns length mismatch: header=%d actual=%d", declaredLen, len(raw))
	}
	if !bytes.Contains(raw, []byte("ic09")) || !bytes.Contains(raw, []byte{0x89, 'P', 'N', 'G'}) {
		t.Fatalf("expected 512px ic09 PNG chunk inside icns")
	}

	// Test script-launcher bundle mode
	bundle := filepath.Join(tmp, "Antigravity Turbo.app")
	if err := BuildMacOSAppBundle(bundle, "/Users/test/.local/bin/antigravity-turbo", "4.1.64", false); err != nil {
		t.Fatalf("BuildMacOSAppBundle(script) failed: %v", err)
	}
	plist, err := os.ReadFile(filepath.Join(bundle, "Contents", "Info.plist"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(plist), "<string>4.1.64</string>") || !strings.Contains(string(plist), "com.rezarashidi.antigravity-turbo") {
		t.Fatalf("unexpected Info.plist:\n%s", string(plist))
	}
	launcher, err := os.ReadFile(filepath.Join(bundle, "Contents", "MacOS", "antigravity-turbo"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(launcher), "'/Users/test/.local/bin/antigravity-turbo' gui") {
		t.Fatalf("unexpected launcher script: %s", string(launcher))
	}

	// Test self-contained copyBinary mode (for .dmg packaging)
	fakeBin := filepath.Join(tmp, "fake-bin")
	_ = os.WriteFile(fakeBin, []byte("macho-stub"), 0o755)
	dmgBundle := filepath.Join(tmp, "DMG.app")
	if err := BuildMacOSAppBundle(dmgBundle, fakeBin, "4.1.64", true); err != nil {
		t.Fatalf("BuildMacOSAppBundle(copyBinary) failed: %v", err)
	}
	gotBin, err := os.ReadFile(filepath.Join(dmgBundle, "Contents", "MacOS", "antigravity-turbo"))
	if err != nil || string(gotBin) != "macho-stub" {
		t.Fatalf("expected copied binary payload, got %q err=%v", string(gotBin), err)
	}
}
