#!/bin/sh
# Build jjv from this checkout and install it to ~/.local/bin (override with PREFIX).
set -e
cd "$(dirname "$0")"
dest="${PREFIX:-$HOME/.local}/bin"
mkdir -p "$dest"
# Rename into place: overwriting a running binary breaks the live tunnel.
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o "$dest/.jjv.new" ./cmd/jjv
mv -f "$dest/.jjv.new" "$dest/jjv"
echo "installed $dest/jjv ($("$dest/jjv" version))"
case ":$PATH:" in *":$dest:"*) ;; *) echo "add $dest to your PATH" ;; esac
