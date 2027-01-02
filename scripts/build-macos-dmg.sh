#!/usr/bin/env bash
# Package a built macOS antigravity-turbo binary into Antigravity Turbo.app and a compressed UDZO .dmg installer.
# Usage: bash scripts/build-macos-dmg.sh <raw-darwin-binary> <arch> <out-dmg-path> [host-helper-bin]
set -euo pipefail

RAW_BIN="${1:?raw darwin binary path required}"
ARCH="${2:?arch (arm64|amd64) required}"
OUT_DMG="${3:?output .dmg path required}"
HELPER_BIN="${4:-$RAW_BIN}"

if [ "$(uname -s 2>/dev/null || true)" != "Darwin" ]; then
    echo "Error: build-macos-dmg.sh must run on macOS (requires hdiutil and codesign)." >&2
    exit 1
fi
if [ ! -f "$RAW_BIN" ]; then
    echo "Error: binary not found: $RAW_BIN" >&2
    exit 1
fi

STAGE_DIR="$(mktemp -d "${TMPDIR:-/tmp}/agy-dmg-${ARCH}-XXXXXX")"
cleanup() {
    rm -rf "$STAGE_DIR"
}
trap cleanup EXIT

DMG_ROOT="${STAGE_DIR}/dmg-root"
APP_BUNDLE="${DMG_ROOT}/Antigravity Turbo.app"
mkdir -p "$DMG_ROOT" "$(dirname "$OUT_DMG")"

# Reuse antigravity-turbo's built-in Pure-Go ICNS + Info.plist + .app bundle generator.
"$HELPER_BIN" shortcut --macos-bundle "$APP_BUNDLE" --macos-bin "$RAW_BIN"

# Sign Antigravity Turbo.app (Developer ID if configured, otherwise ad-hoc so Apple Silicon runs cleanly).
if [ -n "${MACOS_SIGN_IDENTITY:-}" ]; then
    codesign --force --deep --options runtime --timestamp --sign "$MACOS_SIGN_IDENTITY" -- "$APP_BUNDLE"
else
    codesign --force --deep --sign - -- "$APP_BUNDLE"
fi
codesign --verify --deep --strict -- "$APP_BUNDLE"

ln -s /Applications "${DMG_ROOT}/Applications"

rm -f "$OUT_DMG"
for attempt in 1 2 3; do
    if hdiutil create \
        -volname "Antigravity Turbo" \
        -srcfolder "$DMG_ROOT" \
        -ov \
        -format UDZO \
        -imagekey zlib-level=9 \
        "$OUT_DMG"; then
        break
    fi
    [ "$attempt" -eq 3 ] && exit 1
    sleep 2
done

if [ -n "${MACOS_SIGN_IDENTITY:-}" ]; then
    codesign --force --timestamp --sign "$MACOS_SIGN_IDENTITY" -- "$OUT_DMG"
    if [ -n "${APPLE_NOTARY_APPLE_ID:-}" ] && [ -n "${APPLE_NOTARY_TEAM_ID:-}" ] && [ -n "${APPLE_NOTARY_PASSWORD:-}" ]; then
        xcrun notarytool submit "$OUT_DMG" \
            --apple-id "$APPLE_NOTARY_APPLE_ID" \
            --team-id "$APPLE_NOTARY_TEAM_ID" \
            --password "$APPLE_NOTARY_PASSWORD" \
            --wait
        xcrun stapler staple "$OUT_DMG"
    fi
fi

echo "[OK] Built macOS DMG (${ARCH}): ${OUT_DMG}"
