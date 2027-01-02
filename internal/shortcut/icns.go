package shortcut

import (
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"fmt"
	"image"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
)

type icnsChunkSpec struct {
	osType [4]byte
	size   int
}

var icnsPNGChunks = []icnsChunkSpec{
	{osType: [4]byte{'i', 'c', 'p', '4'}, size: 16},
	{osType: [4]byte{'i', 'c', 'p', '5'}, size: 32},
	{osType: [4]byte{'i', 'c', 'p', '6'}, size: 64},
	{osType: [4]byte{'i', 'c', '0', '7'}, size: 128},
	{osType: [4]byte{'i', 'c', '0', '8'}, size: 256},
	{osType: [4]byte{'i', 'c', '0', '9'}, size: 512},
}

// EncodeICNS encodes img into an Apple Icon Image (.icns) container with PNG-compressed retina sizes.
func EncodeICNS(img image.Image) ([]byte, error) {
	if img == nil {
		return nil, fmt.Errorf("nil icon image")
	}
	var body bytes.Buffer
	for _, spec := range icnsPNGChunks {
		scaled := scaleRGBABilinear(img, spec.size, spec.size)
		var pngBuf bytes.Buffer
		if err := png.Encode(&pngBuf, scaled); err != nil {
			return nil, err
		}
		chunkLen := uint32(8 + pngBuf.Len())
		body.Write(spec.osType[:])
		var lenBE [4]byte
		binary.BigEndian.PutUint32(lenBE[:], chunkLen)
		body.Write(lenBE[:])
		body.Write(pngBuf.Bytes())
	}
	totalLen := uint32(8 + body.Len())
	var out bytes.Buffer
	out.Grow(int(totalLen))
	out.WriteString("icns")
	var totBE [4]byte
	binary.BigEndian.PutUint32(totBE[:], totalLen)
	out.Write(totBE[:])
	out.Write(body.Bytes())
	return out.Bytes(), nil
}

// EnsureTurboICNS writes the embedded Antigravity Turbo lightning .icns icon cleanly.
func EnsureTurboICNS(destICNS string, overwrite bool) error {
	if !overwrite {
		if st, err := os.Stat(destICNS); err == nil && st.Size() >= 1000 {
			return nil
		}
	}
	img, err := RenderTurboIconImage()
	if err != nil {
		return err
	}
	data, err := EncodeICNS(img)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(destICNS), 0o755); err != nil {
		return err
	}
	return os.WriteFile(destICNS, data, 0o644)
}

func escapePlistXML(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

// BuildMacOSAppBundle creates a standard macOS .app bundle for Antigravity Turbo.
// When copyBinary is true, turboExe is copied into Contents/MacOS/antigravity-turbo (self-contained for .dmg);
// otherwise a POSIX launcher script execs turboExe gui.
func BuildMacOSAppBundle(bundleDir, turboExe, ver string, copyBinary bool) error {
	cleanDir := filepath.Clean(strings.TrimSpace(bundleDir))
	if cleanDir == "" || cleanDir == "." || cleanDir == "/" {
		return fmt.Errorf("invalid macOS bundle path %q", bundleDir)
	}
	ver = strings.TrimPrefix(strings.TrimSpace(ver), "v")
	if ver == "" {
		ver = "4.0.0"
	}
	macosDir := filepath.Join(cleanDir, "Contents", "MacOS")
	resDir := filepath.Join(cleanDir, "Contents", "Resources")
	if err := os.MkdirAll(macosDir, 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(resDir, 0o755); err != nil {
		return err
	}
	if err := EnsureTurboICNS(filepath.Join(resDir, "AppIcon.icns"), true); err != nil {
		return err
	}

	plist := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleDevelopmentRegion</key>
	<string>en</string>
	<key>CFBundleDisplayName</key>
	<string>Antigravity Turbo</string>
	<key>CFBundleExecutable</key>
	<string>antigravity-turbo</string>
	<key>CFBundleIconFile</key>
	<string>AppIcon</string>
	<key>CFBundleIdentifier</key>
	<string>com.rezarashidi.antigravity-turbo</string>
	<key>CFBundleInfoDictionaryVersion</key>
	<string>6.0</string>
	<key>CFBundleName</key>
	<string>Antigravity Turbo</string>
	<key>CFBundlePackageType</key>
	<string>APPL</string>
	<key>CFBundleShortVersionString</key>
	<string>` + escapePlistXML(ver) + `</string>
	<key>CFBundleVersion</key>
	<string>` + escapePlistXML(ver) + `</string>
	<key>LSMinimumSystemVersion</key>
	<string>12.0</string>
	<key>NSHighResolutionCapable</key>
	<true/>
	<key>NSSupportsAutomaticGraphicsSwitching</key>
	<true/>
</dict>
</plist>
`
	if err := os.WriteFile(filepath.Join(cleanDir, "Contents", "Info.plist"), []byte(plist), 0o644); err != nil {
		return err
	}

	exeDst := filepath.Join(macosDir, "antigravity-turbo")
	if copyBinary {
		src := strings.TrimSpace(turboExe)
		if src == "" {
			var err error
			src, err = os.Executable()
			if err != nil {
				return err
			}
		}
		in, err := os.Open(src)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(exeDst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, in); err != nil {
			_ = out.Close()
			return err
		}
		return out.Close()
	}

	target := strings.TrimSpace(turboExe)
	if target == "" {
		target, _ = os.Executable()
	}
	if strings.ContainsAny(target, "\r\n\x00") {
		return fmt.Errorf("invalid characters in Turbo executable path")
	}
	escapedTarget := "'" + strings.ReplaceAll(target, "'", `'\''`) + "'"
	launcher := "#!/bin/sh\nexec " + escapedTarget + " gui \"$@\"\n"
	return os.WriteFile(exeDst, []byte(launcher), 0o755)
}
