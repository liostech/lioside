#!/usr/bin/env bash
set -euo pipefail

# Package lioside for Linux into a self-contained .tar.gz with XDG .desktop entry, icons, LICENSE, and install.sh.
# Usage: scripts/package-linux.sh <arch: amd64|arm64> [version] [dist_dir]

ARCH="${1:-amd64}"
VERSION="${2:-0.1.0}"
DIST_DIR="${3:-dist}"

ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"
STAGE_DIR="$(mktemp -d)"
trap 'rm -rf "$STAGE_DIR"' EXIT

mkdir -p "$ROOT_DIR/$DIST_DIR"

PKG_NAME="lioside-${VERSION}-linux-${ARCH}"
PKG_DIR="$STAGE_DIR/$PKG_NAME"
mkdir -p "$PKG_DIR"

echo "==> Building lioside (linux/$ARCH, version=$VERSION)..."
CGO_ENABLED=0 GOOS=linux GOARCH="$ARCH" go build \
  -trimpath \
  -ldflags="-s -w -X main.appVersion=${VERSION}" \
  -o "$PKG_DIR/lioside" \
  "$ROOT_DIR/cmd/lioside"

chmod +x "$PKG_DIR/lioside"
cp "$ROOT_DIR/assets/icon.png" "$PKG_DIR/lioside.png"
cp "$ROOT_DIR/assets/icon.svg" "$PKG_DIR/lioside.svg"
cp "$ROOT_DIR/LICENSE" "$PKG_DIR/LICENSE"
cp "$ROOT_DIR/NOTICE" "$PKG_DIR/NOTICE"

cat >"$PKG_DIR/lioside.desktop" <<'EOF'
[Desktop Entry]
Type=Application
Name=lioside
GenericName=Embedded Firmware IDE
Comment=Lightweight native embedded firmware IDE with PlatformIO, ACP AI Assistant, and Lioslab 2D WASM Simulator
Exec=lioside %F
Icon=lioside
Terminal=false
Categories=Development;IDE;Electronics;
StartupWMClass=lioside
EOF

cat >"$PKG_DIR/install.sh" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
PREFIX="${PREFIX:-$HOME/.local}"
install -Dm755 "$HERE/lioside" "$PREFIX/bin/lioside"
install -Dm644 "$HERE/lioside.png" "$PREFIX/share/icons/hicolor/512x512/apps/lioside.png"
install -Dm644 "$HERE/lioside.svg" "$PREFIX/share/icons/hicolor/scalable/apps/lioside.svg"
install -Dm644 "$HERE/lioside.desktop" "$PREFIX/share/applications/lioside.desktop"
echo "Installed lioside to $PREFIX/bin/lioside"
EOF
chmod +x "$PKG_DIR/install.sh"

TAR_OUT="$ROOT_DIR/$DIST_DIR/${PKG_NAME}.tar.gz"
rm -f "$TAR_OUT"
tar -C "$STAGE_DIR" -czf "$TAR_OUT" "$PKG_NAME"
echo "==> Created $TAR_OUT"
