#!/bin/sh
# Install a released tfmutate binary after verifying it against checksums.txt.
# Usage: install.sh [VERSION] [DIR]   (VERSION without the leading "v")
set -eu

VERSION="${1:-1.4.3}" # x-release-please-version
DIR="${2:-$HOME/.local/bin}"
BASE="https://github.com/Endika/tfmutate/releases/download/v$VERSION"

die() {
	echo "install.sh: $*" >&2
	exit 1
}

case "$(uname -s)" in
Linux) os=linux ;;
Darwin) os=darwin ;;
*) die "unsupported OS $(uname -s): releases exist for Linux and macOS (use WSL on Windows)" ;;
esac

case "$(uname -m)" in
x86_64 | amd64) arch=amd64 ;;
aarch64 | arm64) arch=arm64 ;;
*) die "unsupported architecture $(uname -m): releases exist for amd64 and arm64" ;;
esac

if command -v curl >/dev/null 2>&1; then
	fetch() { curl -fsSL -o "$2" "$1"; }
elif command -v wget >/dev/null 2>&1; then
	fetch() { wget -q -O "$2" "$1"; }
else
	die "neither curl nor wget found"
fi

if command -v sha256sum >/dev/null 2>&1; then
	sha256() { sha256sum "$1" | cut -d ' ' -f 1; }
elif command -v shasum >/dev/null 2>&1; then
	sha256() { shasum -a 256 "$1" | cut -d ' ' -f 1; }
else
	die "neither sha256sum nor shasum found"
fi

archive="tfmutate_${VERSION}_${os}_${arch}.tar.gz"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT HUP INT TERM

fetch "$BASE/$archive" "$tmp/$archive" || die "cannot download $BASE/$archive"
fetch "$BASE/checksums.txt" "$tmp/checksums.txt" || die "cannot download $BASE/checksums.txt"

want="$(awk -v f="$archive" '$2 == f { print $1 }' "$tmp/checksums.txt")"
[ -n "$want" ] || die "$archive is not listed in checksums.txt"
got="$(sha256 "$tmp/$archive")"
[ "$want" = "$got" ] || die "checksum mismatch for $archive: expected $want, got $got"

mkdir -p "$DIR"
tar -xzf "$tmp/$archive" -C "$tmp" tfmutate
mv "$tmp/tfmutate" "$DIR/tfmutate"
chmod 755 "$DIR/tfmutate"
echo "installed $DIR/tfmutate (v$VERSION, $os/$arch)"
