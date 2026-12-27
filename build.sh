#!/bin/sh
# Build/install jjv into this directory. Re-run after editing the core host.
#   macOS: builds xray + the jjv-core host (ObjC) and links the app's geo assets.
#   Linux: builds xray and installs the Linux core host (see linux/). Needs the
#          Android core .so and seed config — see linux/README.
# Requires: go; on macOS also clang (Xcode CLT) and the JumpJump app in /Applications.
set -e
here=$(cd "$(dirname "$0")" && pwd)
os=$(uname -s)

# 1. Stock Xray, for the split-routing layer in front of the masked core.
echo "building xray..."
mkdir -p "$here/bin"
GOBIN="$here/bin" go install -trimpath -ldflags "-s -w" github.com/xtls/xray-core/main@v1.260327.0
mv -f "$here/bin/main" "$here/bin/xray"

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
    if [ -f "$here/linux/build.sh" ]; then
        echo "setting up Linux core host..."
        sh "$here/linux/build.sh" "$here"
    else
        echo "xray built; the Linux core host (linux/) is not present in this checkout" >&2
    fi
else
    echo "no core host for $os yet; only xray was built" >&2
fi

# CLI on PATH.
mkdir -p "$HOME/.local/bin"
ln -sf "$here/jjv.py" "$HOME/.local/bin/jjv"
echo "done. ensure ~/.local/bin is on PATH, then: jjv bootstrap && jjv login"
