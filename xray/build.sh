#!/usr/bin/env bash
# Build the patched open-source data-plane core, xray-jjv.
#
# JumpJump's premium nodes are plain xray (vmess/vless + ws + mux); the servers differ from
# stock xray-core only in the vmess request header (see PROTOCOL.md). This clones upstream
# xray-core v26.9.9, applies that small delta (vmess-jjv.patch), and builds a native binary
# into ../bin/xray-jjv. No proprietary core, no Wine, no bionic - works on linux/amd64,
# macOS and Windows alike. jjv uses it automatically where no proprietary core runs; force
# with JJV_DATAPLANE=xray.
set -euo pipefail

HERE="$(cd "$(dirname "$0")" && pwd)"
ROOT="$(cd "$HERE/.." && pwd)"
XVER="v26.9.9"
WORK="$HERE/.build"
BIN_DIR="$ROOT/bin"
ASSET_DIR="$ROOT/assets"

: "${GOOS:=}"; : "${GOARCH:=}"
case "$(uname -s)-${GOOS}" in
  *-windows|MINGW*-|MSYS*-|CYGWIN*-) EXT=".exe" ;;
  *) EXT="" ;;
esac
OUT="$BIN_DIR/xray-jjv$EXT"

command -v go >/dev/null || { echo "error: Go toolchain not found (need Go >=1.26)"; exit 1; }

mkdir -p "$WORK" "$BIN_DIR" "$ASSET_DIR"
if [ ! -d "$WORK/xray-core/.git" ]; then
  echo ">> cloning xray-core $XVER"
  git clone --depth 1 --branch "$XVER" https://github.com/XTLS/Xray-core.git "$WORK/xray-core"
fi
cd "$WORK/xray-core"
git checkout -- . 2>/dev/null || true
echo ">> applying vmess-jjv.patch"
git apply --3way "$HERE/vmess-jjv.patch" || git apply "$HERE/vmess-jjv.patch"

echo ">> building xray-jjv (GOOS=${GOOS:-native} GOARCH=${GOARCH:-native})"
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o "$OUT" ./main
echo ">> built: $OUT"

# geo data: xray needs geoip.dat/geosite.dat for geoip:/geosite: routing rules.
if [ ! -s "$ASSET_DIR/geoip.dat" ] || [ ! -s "$ASSET_DIR/geosite.dat" ]; then
  echo ">> fetching geoip.dat / geosite.dat"
  curl -fsSL -o "$ASSET_DIR/geoip.dat"   https://github.com/Loyalsoldier/v2ray-rules-dat/releases/latest/download/geoip.dat   || echo "   (fetch geoip.dat manually into assets/)"
  curl -fsSL -o "$ASSET_DIR/geosite.dat" https://github.com/Loyalsoldier/v2ray-rules-dat/releases/latest/download/geosite.dat || echo "   (fetch geosite.dat manually into assets/)"
fi
echo ">> done. jjv will use it automatically (or set JJV_DATAPLANE=xray)."
