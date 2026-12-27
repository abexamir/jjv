#!/bin/sh
# Build/install jjv's binaries into this directory. Re-run after editing jjv-core.m.
# Requires: go, clang (Xcode CLT), and the JumpJump app installed at /Applications.
set -e
here=$(cd "$(dirname "$0")" && pwd)
app=/Applications/jumpjumpvpn.app
assets=$app/Contents/Resources/assets

# 1. Stock Xray, for the split-routing layer in front of the masked core.
echo "building xray..."
mkdir -p "$here/bin"
GOBIN="$here/bin" go install -trimpath -ldflags "-s -w" github.com/xtls/xray-core/main@v1.260327.0
mv -f "$here/bin/main" "$here/bin/xray"

# 2. jjv-core: hosts the app's embedded masked core.
echo "building jjv-core..."
arch=$(uname -m | sed 's/^arm64$/arm64/;s/^x86_64$/x86_64/')
clang -arch "$arch" -O2 -fobjc-arc -framework Foundation -o "$here/jjv-core" "$here/jjv-core.m"

# 3. Geo data the core needs, from the installed app.
echo "linking geo assets..."
mkdir -p "$here/assets"
ln -sf "$assets/geoip.dat"   "$here/assets/geoip.dat"
ln -sf "$assets/geosite.dat" "$here/assets/geosite.dat"

# 4. CLI on PATH.
mkdir -p "$HOME/.local/bin"
ln -sf "$here/jjv.py" "$HOME/.local/bin/jjv"
echo "done. ensure ~/.local/bin is on PATH, then: jjv bootstrap && jjv login"
