#!/usr/bin/env bash
set -euo pipefail

# Package lioside for Linux into a self-contained .tar.gz with XDG .desktop entry, icons, LICENSE, and install.sh.
# Usage: scripts/package-linux.sh <arch: amd64|arm64> [version] [dist_dir]

ARCH="${1:-amd64}"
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
  FEED_URL="https://github.com/${UPDATE_REPO}/releases/latest/download/update-linux-${ARCH}.json"
  LDFLAGS="${LDFLAGS} -X github.com/egoist/mygo.packageUpdateFeed=${FEED_URL} -X github.com/egoist/mygo.packageUpdateKey=${UPDATE_PUBLIC_KEY}"
  echo "==> Auto-updater enabled (feed=${FEED_URL})"
fi

PKG_NAME="lioside-${VERSION}-linux-${ARCH}"
PKG_DIR="$STAGE_DIR/$PKG_NAME"
mkdir -p "$PKG_DIR"

echo "==> Building lioside (linux/$ARCH, version=$VERSION)..."
CGO_ENABLED=0 GOOS=linux GOARCH="$ARCH" go build \
  -trimpath \
  -ldflags="$LDFLAGS" \
  -o "$PKG_DIR/lioside" \
  "$ROOT_DIR/cmd/lioside"

chmod +x "$PKG_DIR/lioside"

# Build & bundle native Rust Lioslab SoC engine (libliosim_native.so) if Rust toolchain is present
if command -v cargo >/dev/null 2>&1; then
  RUST_TARGET="x86_64-unknown-linux-gnu"
  if [ "$ARCH" = "arm64" ]; then
    RUST_TARGET="aarch64-unknown-linux-gnu"
  fi
  HOST_ARCH="$(uname -m)"
  if [ "$ARCH" = "amd64" ] && [ "$HOST_ARCH" = "x86_64" ]; then
    echo "==> Building native Rust simulator library (native x86_64)..."
    if cargo build --release --manifest-path "$ROOT_DIR/modules/liosim/rust/Cargo.toml"; then
      cp "$ROOT_DIR/modules/liosim/rust/target/release/libliosim_native.so" "$PKG_DIR/libliosim_native.so"
      echo "==> Bundled libliosim_native.so"
    fi
  elif [ "$ARCH" = "arm64" ] && [ "$HOST_ARCH" = "aarch64" ]; then
    echo "==> Building native Rust simulator library (native aarch64)..."
    if cargo build --release --manifest-path "$ROOT_DIR/modules/liosim/rust/Cargo.toml"; then
      cp "$ROOT_DIR/modules/liosim/rust/target/release/libliosim_native.so" "$PKG_DIR/libliosim_native.so"
      echo "==> Bundled libliosim_native.so"
    fi
  elif cargo build --release --target "$RUST_TARGET" --manifest-path "$ROOT_DIR/modules/liosim/rust/Cargo.toml"; then
    cp "$ROOT_DIR/modules/liosim/rust/target/${RUST_TARGET}/release/libliosim_native.so" "$PKG_DIR/libliosim_native.so"
    echo "==> Bundled libliosim_native.so (${RUST_TARGET})"
  else
    echo "WARN: native Rust build skipped for ${RUST_TARGET}; app will fall back to wazero WASM runtime."
  fi
fi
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

cat >"$PKG_DIR/99-lioside-udev.rules" <<'EOF'
# lioside embedded USB serial, JTAG/SWD, and DFU device rules
SUBSYSTEM=="tty", KERNEL=="ttyACM[0-9]*|ttyUSB[0-9]*", MODE="0666", TAG+="uaccess", ENV{ID_MM_DEVICE_IGNORE}="1"
SUBSYSTEMS=="usb", ATTRS{idVendor}=="303a", MODE="0666", TAG+="uaccess", ENV{ID_MM_DEVICE_IGNORE}="1"
SUBSYSTEMS=="usb", ATTRS{idVendor}=="1a86", MODE="0666", TAG+="uaccess", ENV{ID_MM_DEVICE_IGNORE}="1"
SUBSYSTEMS=="usb", ATTRS{idVendor}=="10c4", MODE="0666", TAG+="uaccess", ENV{ID_MM_DEVICE_IGNORE}="1"
SUBSYSTEMS=="usb", ATTRS{idVendor}=="0403", MODE="0666", TAG+="uaccess", ENV{ID_MM_DEVICE_IGNORE}="1"
SUBSYSTEMS=="usb", ATTRS{idVendor}=="067b", MODE="0666", TAG+="uaccess", ENV{ID_MM_DEVICE_IGNORE}="1"
SUBSYSTEMS=="usb", ATTRS{idVendor}=="2341", MODE="0666", TAG+="uaccess", ENV{ID_MM_DEVICE_IGNORE}="1"
SUBSYSTEMS=="usb", ATTRS{idVendor}=="2a03", MODE="0666", TAG+="uaccess", ENV{ID_MM_DEVICE_IGNORE}="1"
SUBSYSTEMS=="usb", ATTRS{idVendor}=="2e8a", MODE="0666", TAG+="uaccess", ENV{ID_MM_DEVICE_IGNORE}="1"
SUBSYSTEMS=="usb", ATTRS{idVendor}=="0483", MODE="0666", TAG+="uaccess", ENV{ID_MM_DEVICE_IGNORE}="1"
SUBSYSTEMS=="usb", ATTRS{idVendor}=="16c0", MODE="0666", TAG+="uaccess", ENV{ID_MM_DEVICE_IGNORE}="1"
SUBSYSTEMS=="usb", ATTRS{idVendor}=="0d28", MODE="0666", TAG+="uaccess", ENV{ID_MM_DEVICE_IGNORE}="1"
SUBSYSTEMS=="usb", ATTRS{idVendor}=="1366", MODE="0666", TAG+="uaccess", ENV{ID_MM_DEVICE_IGNORE}="1"
SUBSYSTEMS=="usb", ATTRS{idVendor}=="1915", MODE="0666", TAG+="uaccess", ENV{ID_MM_DEVICE_IGNORE}="1"
SUBSYSTEMS=="usb", ATTRS{idVendor}=="239a", MODE="0666", TAG+="uaccess", ENV{ID_MM_DEVICE_IGNORE}="1"
SUBSYSTEMS=="usb", ATTRS{idVendor}=="1b4f", MODE="0666", TAG+="uaccess", ENV{ID_MM_DEVICE_IGNORE}="1"
SUBSYSTEMS=="usb", ATTRS{idVendor}=="2886", MODE="0666", TAG+="uaccess", ENV{ID_MM_DEVICE_IGNORE}="1"
SUBSYSTEMS=="usb", ATTRS{idVendor}=="04d8", MODE="0666", TAG+="uaccess", ENV{ID_MM_DEVICE_IGNORE}="1"
EOF

cat >"$PKG_DIR/install.sh" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
PREFIX="${PREFIX:-$HOME/.local}"
install -Dm755 "$HERE/lioside" "$PREFIX/bin/lioside"
if [ -f "$HERE/libliosim_native.so" ]; then
  install -Dm755 "$HERE/libliosim_native.so" "$PREFIX/lib/libliosim_native.so"
fi
install -Dm644 "$HERE/lioside.png" "$PREFIX/share/icons/hicolor/512x512/apps/lioside.png"
install -Dm644 "$HERE/lioside.svg" "$PREFIX/share/icons/hicolor/scalable/apps/lioside.svg"
install -Dm644 "$HERE/lioside.desktop" "$PREFIX/share/applications/lioside.desktop"
echo "Installed lioside to $PREFIX/bin/lioside"

if [ "${1:-}" = "--with-udev" ] || [ "$(id -u)" -eq 0 ]; then
  SUDO=""
  [ "$(id -u)" -ne 0 ] && SUDO="sudo"
  $SUDO install -Dm644 "$HERE/99-lioside-udev.rules" /etc/udev/rules.d/99-lioside-udev.rules
  $SUDO udevadm control --reload-rules && $SUDO udevadm trigger || true
  TARGET_USER="${SUDO_USER:-$USER}"
  if [ -n "$TARGET_USER" ] && [ "$TARGET_USER" != "root" ]; then
    getent group dialout >/dev/null 2>&1 && $SUDO usermod -aG dialout "$TARGET_USER" || true
    getent group uucp >/dev/null 2>&1 && $SUDO usermod -aG uucp "$TARGET_USER" || true
  fi
  echo "Installed Linux USB udev rules (/etc/udev/rules.d/99-lioside-udev.rules)."
else
  echo "Tip: Run './install.sh --with-udev' (or click 'Fix USB Permissions' inside lioside) for passwordless /dev/ttyACM* & /dev/ttyUSB* flashing."
fi
EOF
chmod +x "$PKG_DIR/install.sh"

TAR_OUT="$ROOT_DIR/$DIST_DIR/${PKG_NAME}.tar.gz"
rm -f "$TAR_OUT"
tar -C "$STAGE_DIR" -czf "$TAR_OUT" "$PKG_NAME"
echo "==> Created $TAR_OUT"

# Create MyGo auto-updater payload (root entry: lioside binary directly for in-place swapFiles)
UPDATE_TAR="$ROOT_DIR/$DIST_DIR/${PKG_NAME}-update.tar.gz"
rm -f "$UPDATE_TAR"
tar -C "$PKG_DIR" -czf "$UPDATE_TAR" "lioside"
echo "==> Created $UPDATE_TAR"

if [ -n "${MYGO_UPDATER_PRIVATE_KEY:-}" ]; then
  ARCHIVE_URL="https://github.com/${UPDATE_REPO}/releases/download/${TAG_VER}/${PKG_NAME}-update.tar.gz"
  MANIFEST_OUT="$ROOT_DIR/$DIST_DIR/update-linux-${ARCH}.json"
  (cd "$ROOT_DIR" && go run ./cmd/update-tool sign \
    -archive "$UPDATE_TAR" \
    -version "$CLEAN_VER" \
    -url "$ARCHIVE_URL" \
    -changelog "$ROOT_DIR/CHANGELOG.md" \
    -out "$MANIFEST_OUT")
fi
