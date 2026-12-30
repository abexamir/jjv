#!/bin/sh
# Install or update jjv from GitHub releases into ~/.local/bin (override with PREFIX).
# JJV_VERSION picks a release tag; the default is the newest stable one.
set -eu

main() {
	case "$(uname -s)" in
	Darwin) os=darwin ;;
	Linux) os=linux ;;
	*) fail "unsupported system: $(uname -s); see https://github.com/abexamir/jjv/releases" ;;
	esac
	case "$(uname -m)" in
	x86_64 | amd64) arch=amd64 ;;
	arm64 | aarch64) arch=arm64 ;;
	*) fail "unsupported processor: $(uname -m)" ;;
	esac
	file="jjv-$os-$arch"
	releases=https://github.com/abexamir/jjv/releases
	if [ -n "${JJV_VERSION:-}" ]; then
		url="$releases/download/$JJV_VERSION"
	else
		url="$releases/latest/download"
	fi
	dest="${PREFIX:-$HOME/.local}/bin"

	mkdir -p "$dest"
	tmp=$(mktemp -d)
	trap 'rm -rf "$tmp" "$dest/.jjv.new"' EXIT
	echo "downloading $file"
	curl -fsSL --retry 3 -o "$tmp/$file" "$url/$file"
	curl -fsSL --retry 3 -o "$tmp/SHA256SUMS" "$url/SHA256SUMS"

	want=$(awk -v f="$file" '$2 == f { print $1 }' "$tmp/SHA256SUMS")
	if command -v sha256sum >/dev/null; then
		got=$(sha256sum "$tmp/$file")
	else
		got=$(shasum -a 256 "$tmp/$file")
	fi
	[ -n "$want" ] && [ "${got%% *}" = "$want" ] || fail "the download does not match its checksum; try again"

	# Rename into place: overwriting a running binary breaks the live tunnel.
	cp "$tmp/$file" "$dest/.jjv.new"
	chmod 755 "$dest/.jjv.new"
	mv -f "$dest/.jjv.new" "$dest/jjv"
	echo "installed $dest/jjv ($("$dest/jjv" version))"
	case ":$PATH:" in *":$dest:"*) ;; *) echo "add $dest to your PATH" ;; esac
}

fail() {
	echo "install.sh: $*" >&2
	exit 1
}

main
