#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
LIOSLAB_DIR="${LIOSLAB_DIR:-$ROOT/../lioslab}"
OUT_DIR="$ROOT/internal/sim3d/assets"

if [ ! -f "$LIOSLAB_DIR/apps/web/src/robot3d.ts" ]; then
  echo "error: LIOSLAB_DIR ($LIOSLAB_DIR) does not contain apps/web/src/robot3d.ts" >&2
  exit 1
fi

mkdir -p "$OUT_DIR"
TMP_ENTRY="$LIOSLAB_DIR/apps/web/src/.lioside-3d-entry.ts"
trap 'rm -f "$TMP_ENTRY"' EXIT
cp "$ROOT/internal/sim3d/web/host.ts" "$TMP_ENTRY"

TMP_JS="$(mktemp)"
trap 'rm -f "$TMP_ENTRY" "$TMP_JS"' EXIT

bun build "$TMP_ENTRY" \
  --bundle \
  --minify \
  --format=esm \
  --target=browser \
  --outfile="$TMP_JS"

gzip -9 -c "$TMP_JS" > "$OUT_DIR/robot3d.js.gz"
gzip -9 -c "$ROOT/internal/sim3d/web/robot3d.css" > "$OUT_DIR/robot3d.css.gz"

ls -lh "$OUT_DIR"
