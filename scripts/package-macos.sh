#!/usr/bin/env bash
set -euo pipefail

# Package lioside into a native macOS .app bundle, .zip archive, and .dmg disk image.
# Usage: scripts/package-macos.sh <arch: arm64|amd64> [version] [dist_dir]

ARCH="${1:-arm64}"
VERSION="${2:-0.1.0}"
DIST_DIR="${3:-dist}"
CLEAN_VER="${VERSION#v}"

ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"
STAGE_DIR="$(mktemp -d)"
trap 'rm -rf "$STAGE_DIR"' EXIT

mkdir -p "$ROOT_DIR/$DIST_DIR"

APP_DIR="$STAGE_DIR/lioside.app"
CONTENTS="$APP_DIR/Contents"
mkdir -p "$CONTENTS/MacOS" "$CONTENTS/Resources"

echo "==> Building lioside (darwin/$ARCH, version=$VERSION)..."
CGO_ENABLED=0 GOOS=darwin GOARCH="$ARCH" go build \
  -trimpath \
  -ldflags="-s -w -X main.appVersion=${VERSION}" \
  -o "$CONTENTS/MacOS/lioside" \
  "$ROOT_DIR/cmd/lioside"

chmod +x "$CONTENTS/MacOS/lioside"

# Generate multi-resolution macOS AppIcon.icns from assets/icon.png
if command -v sips >/dev/null 2>&1 && command -v iconutil >/dev/null 2>&1; then
  ICONSET="$STAGE_DIR/AppIcon.iconset"
  mkdir -p "$ICONSET"
  SRC_PNG="$ROOT_DIR/assets/icon.png"
  for sz in 16 32 128 256 512; do
    sips -z "$sz" "$sz" "$SRC_PNG" --out "$ICONSET/icon_${sz}x${sz}.png" >/dev/null
    sz2=$((sz * 2))
    if [ "$sz2" -le 1024 ]; then
      sips -z "$sz2" "$sz2" "$SRC_PNG" --out "$ICONSET/icon_${sz}x${sz}@2x.png" >/dev/null
    fi
  done
  iconutil -c icns "$ICONSET" -o "$CONTENTS/Resources/AppIcon.icns"
fi

cat >"$CONTENTS/Info.plist" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>CFBundleDevelopmentRegion</key>
  <string>en</string>
  <key>CFBundleExecutable</key>
  <string>lioside</string>
  <key>CFBundleIconFile</key>
  <string>AppIcon</string>
  <key>CFBundleIdentifier</key>
  <string>dev.liostech.lioside</string>
  <key>CFBundleInfoDictionaryVersion</key>
  <string>6.0</string>
  <key>CFBundleName</key>
  <string>lioside</string>
  <key>CFBundleDisplayName</key>
  <string>lioside</string>
  <key>CFBundlePackageType</key>
  <string>APPL</string>
  <key>CFBundleShortVersionString</key>
  <string>${CLEAN_VER}</string>
  <key>CFBundleVersion</key>
  <string>${CLEAN_VER}</string>
  <key>LSMinimumSystemVersion</key>
  <string>12.0</string>
  <key>NSHighResolutionCapable</key>
  <true/>
  <key>NSSupportsAutomaticGraphicsSwitching</key>
  <true/>
</dict>
</plist>
EOF

# Ad-hoc code sign so Apple Silicon Gatekeeper accepts the bundle locally
if command -v codesign >/dev/null 2>&1; then
  codesign --force --deep --sign - "$APP_DIR"
fi

BASE_NAME="lioside-${VERSION}-darwin-${ARCH}"

# Create .zip preserving macOS bundle metadata
ZIP_OUT="$ROOT_DIR/$DIST_DIR/${BASE_NAME}.zip"
rm -f "$ZIP_OUT"
ditto -c -k --sequesterRsrc --keepParent "$APP_DIR" "$ZIP_OUT"
echo "==> Created $ZIP_OUT"

# Create drag-to-Applications .dmg
if command -v hdiutil >/dev/null 2>&1; then
  DMG_STAGE="$STAGE_DIR/dmg"
  mkdir -p "$DMG_STAGE"
  cp -R "$APP_DIR" "$DMG_STAGE/lioside.app"
  ln -s /Applications "$DMG_STAGE/Applications"
  DMG_OUT="$ROOT_DIR/$DIST_DIR/${BASE_NAME}.dmg"
  rm -f "$DMG_OUT"
  hdiutil create \
    -volname "lioside ${VERSION}" \
    -srcfolder "$DMG_STAGE" \
    -ov \
    -format UDZO \
    "$DMG_OUT" >/dev/null
  echo "==> Created $DMG_OUT"
fi
