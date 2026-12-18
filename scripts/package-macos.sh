#!/usr/bin/env bash
set -euo pipefail

# Package lioside into a native macOS .app bundle, .zip archive, and .dmg disk image.
# Usage: scripts/package-macos.sh <arch: arm64|amd64> [version] [dist_dir]

ARCH="${1:-arm64}"
VERSION="${2:-0.1.0}"
DIST_DIR="${3:-dist}"
CLEAN_VER="${VERSION#v}"
TAG_VER="v${CLEAN_VER}"
UPDATE_REPO="${UPDATE_REPO:-liostech/lioside}"

ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"
STAGE_DIR="$(mktemp -d)"
trap 'rm -rf "$STAGE_DIR"' EXIT

mkdir -p "$ROOT_DIR/$DIST_DIR"

UPDATE_PUBLIC_KEY="${LIOSIDE_UPDATE_PUBLIC_KEY:-}"
if [ -z "$UPDATE_PUBLIC_KEY" ] && [ -n "${MYGO_UPDATER_PRIVATE_KEY:-}" ]; then
  UPDATE_PUBLIC_KEY="$(cd "$ROOT_DIR" && go run ./cmd/update-tool pubkey)"
fi

LDFLAGS="-s -w -X main.appVersion=${CLEAN_VER} -X github.com/egoist/mygo.packageName=lioside -X github.com/egoist/mygo.packageVersion=${CLEAN_VER} -X github.com/egoist/mygo.packageIdentifier=dev.liostech.lioside"
if [ -n "$UPDATE_PUBLIC_KEY" ]; then
  FEED_URL="https://github.com/${UPDATE_REPO}/releases/latest/download/update-darwin-${ARCH}.json"
  LDFLAGS="${LDFLAGS} -X github.com/egoist/mygo.packageUpdateFeed=${FEED_URL} -X github.com/egoist/mygo.packageUpdateKey=${UPDATE_PUBLIC_KEY}"
  echo "==> Auto-updater enabled (feed=${FEED_URL})"
fi

APP_DIR="$STAGE_DIR/lioside.app"
CONTENTS="$APP_DIR/Contents"
mkdir -p "$CONTENTS/MacOS" "$CONTENTS/Resources"

echo "==> Building lioside (darwin/$ARCH, version=$VERSION)..."
CGO_ENABLED=0 GOOS=darwin GOARCH="$ARCH" go build \
  -trimpath \
  -ldflags="$LDFLAGS" \
  -o "$CONTENTS/MacOS/lioside" \
  "$ROOT_DIR/cmd/lioside"

chmod +x "$CONTENTS/MacOS/lioside"

# Build & bundle native Rust Lioslab SoC engine (libliosim_native.dylib) if Rust toolchain is present
if command -v cargo >/dev/null 2>&1; then
  RUST_TARGET="aarch64-apple-darwin"
  if [ "$ARCH" = "amd64" ]; then
    RUST_TARGET="x86_64-apple-darwin"
  fi
  echo "==> Building native Rust simulator library (${RUST_TARGET})..."
  if cargo build --release --target "$RUST_TARGET" --manifest-path "$ROOT_DIR/modules/liosim/rust/Cargo.toml"; then
    cp "$ROOT_DIR/modules/liosim/rust/target/${RUST_TARGET}/release/libliosim_native.dylib" "$CONTENTS/Resources/libliosim_native.dylib"
    echo "==> Bundled Contents/Resources/libliosim_native.dylib"
  else
    echo "WARN: cargo build for ${RUST_TARGET} failed; app will fall back to wazero WASM runtime."
  fi
fi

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

# Code sign: uses Developer ID Application + hardened runtime when APPLE_SIGNING_IDENTITY is set,
# otherwise falls back to ad-hoc signing so Apple Silicon accepts the bundle locally.
if command -v codesign >/dev/null 2>&1; then
  if [ -n "${APPLE_SIGNING_IDENTITY:-}" ]; then
    echo "==> Signing macOS bundle with Developer ID (${APPLE_SIGNING_IDENTITY})..."
    if [ -f "$CONTENTS/Resources/libliosim_native.dylib" ]; then
      codesign --force --options runtime --timestamp --sign "$APPLE_SIGNING_IDENTITY" "$CONTENTS/Resources/libliosim_native.dylib"
    fi
    codesign --force --deep --options runtime --timestamp --sign "$APPLE_SIGNING_IDENTITY" "$APP_DIR"
  else
    codesign --force --deep --sign - "$APP_DIR"
  fi
fi

BASE_NAME="lioside-${VERSION}-darwin-${ARCH}"

# Create .zip preserving macOS bundle metadata
ZIP_OUT="$ROOT_DIR/$DIST_DIR/${BASE_NAME}.zip"
rm -f "$ZIP_OUT"
ditto -c -k --sequesterRsrc --keepParent "$APP_DIR" "$ZIP_OUT"
echo "==> Created $ZIP_OUT"

# Optional Apple notarization + stapling when App Store Connect API credentials are configured
if [ -n "${APPLE_SIGNING_IDENTITY:-}" ] && [ -n "${APPLE_NOTARY_KEY_PATH:-}" ] && [ -n "${APPLE_NOTARY_KEY_ID:-}" ] && [ -n "${APPLE_NOTARY_ISSUER_ID:-}" ] && command -v xcrun >/dev/null 2>&1; then
  echo "==> Submitting ${BASE_NAME}.zip to Apple notarization service..."
  xcrun notarytool submit "$ZIP_OUT" \
    --key "$APPLE_NOTARY_KEY_PATH" \
    --key-id "$APPLE_NOTARY_KEY_ID" \
    --issuer "$APPLE_NOTARY_ISSUER_ID" \
    --wait
  xcrun stapler staple "$APP_DIR"
  rm -f "$ZIP_OUT"
  ditto -c -k --sequesterRsrc --keepParent "$APP_DIR" "$ZIP_OUT"
  echo "==> Notarized and re-packed $ZIP_OUT"
fi

# Create MyGo auto-updater .tar.gz (single root entry: lioside.app/) and signed manifest if key is set
UPDATE_TAR="$ROOT_DIR/$DIST_DIR/${BASE_NAME}.tar.gz"
rm -f "$UPDATE_TAR"
COPYFILE_DISABLE=1 tar -C "$STAGE_DIR" -czf "$UPDATE_TAR" "lioside.app"
echo "==> Created $UPDATE_TAR"

if [ -n "${MYGO_UPDATER_PRIVATE_KEY:-}" ]; then
  ARCHIVE_URL="https://github.com/${UPDATE_REPO}/releases/download/${TAG_VER}/${BASE_NAME}.tar.gz"
  MANIFEST_OUT="$ROOT_DIR/$DIST_DIR/update-darwin-${ARCH}.json"
  (cd "$ROOT_DIR" && go run ./cmd/update-tool sign \
    -archive "$UPDATE_TAR" \
    -version "$CLEAN_VER" \
    -url "$ARCHIVE_URL" \
    -changelog "$ROOT_DIR/CHANGELOG.md" \
    -out "$MANIFEST_OUT")
fi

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
