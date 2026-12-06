#!/usr/bin/env bash
# Cross-compiles multi-arch SLD binaries with the production dashboard embedded
# and writes SHA256SUMS into dist/release/.
#
# Usage:
#   VERSION=v3.1.0 bash scripts/release-build.sh
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
VERSION="${VERSION:-dev}"
OUT_DIR="${OUT_DIR:-$ROOT/dist/release}"

TARGETS=(
  "linux/amd64/sld-linux-amd64"
  "linux/arm64/sld-linux-arm64"
  "darwin/amd64/sld-darwin-amd64"
  "darwin/arm64/sld-darwin-arm64"
  "windows/amd64/sld-windows-amd64.exe"
  "windows/arm64/sld-windows-arm64.exe"
)

echo "==> Building frontend dashboard..."
(cd "$ROOT/sld-dashboard" && npm ci --no-audit --no-fund && npx vite build)

echo "==> Embedding dashboard assets..."
rm -rf "$ROOT/pkg/assets/gui"/*
cp -r "$ROOT/sld-dashboard/dist"/* "$ROOT/pkg/assets/gui/"

mkdir -p "$OUT_DIR"
rm -f "$OUT_DIR"/*

for entry in "${TARGETS[@]}"; do
  IFS='/' read -r goos goarch name <<< "$entry"
  echo "==> Building $name ($goos/$goarch)..."
  (
    cd "$ROOT"
    CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" \
      go build -trimpath -ldflags "-s -w -X main.Version=${VERSION}" \
      -o "$OUT_DIR/$name" ./cmd/sld
  )
done

echo "==> Generating SHA256SUMS..."
(cd "$OUT_DIR" && sha256sum sld-* > SHA256SUMS)
cat "$OUT_DIR/SHA256SUMS"
echo "==> Done: $OUT_DIR"

