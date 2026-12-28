#!/bin/sh
# Build/install jjv into this directory. Re-run after editing the core host.
#   macOS: builds xray + the jjv-core host (ObjC) and links the app's geo assets.
#   Windows: no host to build — the client's own core (xvpnsdk.exe) is an HTTP daemon jjv
#            drives directly; just build/fetch xray.exe and set JJV_CORE_BIN (see README).
#   Linux: builds xray only. No native core exists; run the Windows core under Wine
#          (JJV_CORE_BIN) — see README "Platform support".
# Requires: go; on macOS also clang (Xcode CLT) and the JumpJump app in /Applications.
set -e
here=$(cd "$(dirname "$0")" && pwd)
os=$(uname -s)

# 1. Stock Xray, for the split-routing layer in front of the masked core.
echo "building xray..."
mkdir -p "$here/bin"
GOBIN="$here/bin" go install -trimpath -ldflags "-s -w" github.com/xtls/xray-core/main@v1.260327.0
mv -f "$here/bin/main" "$here/bin/xray"

# 2. Pure-Go control plane (signed API): login / data / getNodesV2, no proprietary core.
echo "building jjv-api (pure-Go control plane)..."
(cd "$here/apicore" && go build -trimpath -ldflags "-s -w" -o "$here/bin/jjv-api" .)

if [ "$os" = "Darwin" ]; then
    echo "building jjv-core (macOS ObjC host)..."
    arch=$(uname -m)
    clang -arch "$arch" -O2 -fobjc-arc -framework Foundation -framework CoreFoundation \
        -o "$here/jjv-core" "$here/jjv-core.m"
    app=/Applications/jumpjumpvpn.app
    echo "linking geo assets..."
    mkdir -p "$here/assets"
    ln -sf "$app/Contents/Resources/assets/geoip.dat"   "$here/assets/geoip.dat"
    ln -sf "$app/Contents/Resources/assets/geosite.dat" "$here/assets/geosite.dat"
elif [ "$os" = "Linux" ]; then
    echo "xray built. No native Linux core exists; run the Windows core (xvpnsdk.exe)" >&2
    echo "under Wine and set JJV_CORE_BIN to it — see README 'Platform support'." >&2
else
    echo "no core host for $os yet; only xray was built" >&2
fi

# CLI on PATH.
mkdir -p "$HOME/.local/bin"
ln -sf "$here/jjv.py" "$HOME/.local/bin/jjv"
echo "done. ensure ~/.local/bin is on PATH, then: jjv bootstrap && jjv login"
