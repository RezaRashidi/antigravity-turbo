package patcher

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/RezaRashidi/antigravity-suite-manager/internal/asarutil"
	"github.com/RezaRashidi/antigravity-suite-manager/internal/safefs"
)

var rePlistHashTag = regexp.MustCompile(`(<key>\s*hash\s*</key>\s*<string>)([0-9a-fA-F]{32,128})(</string>)`)

// UpdateAsarIntegrityPlist updates ElectronAsarIntegrity SHA-256 hash inside macOS Contents/Info.plist
// after repacking Contents/Resources/app.asar, preserving a one-time Info.plist.orig backup.
func UpdateAsarIntegrityPlist(appDir, asarPath string) error {
	infoPlist := filepath.Join(appDir, "Contents", "Info.plist")
	raw, err := os.ReadFile(infoPlist)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	origPlist := infoPlist + ".orig"
	if _, statErr := os.Stat(origPlist); os.IsNotExist(statErr) {
		if bErr := copyFileAtomicStage(infoPlist, origPlist, 0o644); bErr != nil {
			return fmt.Errorf("backup Info.plist: %w", bErr)
		}
	}
	if bytes.HasPrefix(raw, []byte("bplist")) {
		if cErr := convertBinaryPlistToXML(infoPlist); cErr != nil {
			return fmt.Errorf("convert binary Info.plist to xml: %w", cErr)
		}
		raw, err = os.ReadFile(infoPlist)
		if err != nil {
			return err
		}
	}
	xmlText := string(raw)
	anchorIdx := strings.Index(xmlText, "<key>ElectronAsarIntegrity</key>")
	if anchorIdx < 0 {
		return nil
	}
	sum, err := asarutil.HeaderSHA256(asarPath)
	if err != nil {
		return fmt.Errorf("compute asar header sha256: %w", err)
	}
	tail := xmlText[anchorIdx:]
	relIdx := strings.Index(tail, "Resources/app.asar")
	if relIdx < 0 {
		return nil
	}
	dictStart := anchorIdx + relIdx
	dictEndRel := strings.Index(xmlText[dictStart:], "</dict>")
	if dictEndRel < 0 {
		return nil
	}
	dictSlice := xmlText[dictStart : dictStart+dictEndRel]
	loc := rePlistHashTag.FindStringSubmatchIndex(dictSlice)
	if loc == nil {
		return nil
	}
	updatedDict := dictSlice[:loc[4]] + sum + dictSlice[loc[5]:]
	if updatedDict == dictSlice {
		return nil
	}
	nextXML := xmlText[:dictStart] + updatedDict + xmlText[dictStart+dictEndRel:]
	return safefs.WriteFileAtomic(infoPlist, []byte(nextXML), 0o644)
}

// RestoreInfoPlist restores Contents/Info.plist from Info.plist.orig on macOS unpatch.
func RestoreInfoPlist(appDir string) error {
	infoPlist := filepath.Join(appDir, "Contents", "Info.plist")
	origPlist := infoPlist + ".orig"
	if _, err := os.Stat(origPlist); err != nil {
		return nil
	}
	if err := copyFileAtomicStage(origPlist, infoPlist, 0o644); err != nil {
		return err
	}
	_ = os.Remove(origPlist)
	return nil
}

func finalizeDarwinAppBundle(appDir, asarPath string) error {
	if err := UpdateAsarIntegrityPlist(appDir, asarPath); err != nil {
		return err
	}
	return codesignAppBundle(appDir)
}

func restoreDarwinAppBundle(appDir string) {
	_ = RestoreInfoPlist(appDir)
	_ = codesignAppBundle(appDir)
}
