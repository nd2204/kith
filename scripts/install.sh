#!/bin/sh
# Install kith on macOS or Linux, without sudo.
#
#   curl -fsSL https://github.com/nd2204/kith/releases/latest/download/install.sh | sh
#   curl -fsSL https://github.com/nd2204/kith/releases/latest/download/install.sh | sh -s -- --version v1.2.3
#
# Installs to ~/.local/bin/kith, or to $KITH_INSTALL_DIR/kith. The SHA-256 of
# the archive is always checked against checksums.txt; the minisign signature
# of checksums.txt is checked when minisign is installed. On Windows use
# install.ps1. See docs/PRD.md section 17.3.
set -eu

# Keep these in step with internal/release.Pinned (a test checks).
KEY_ACTIVE="RWRxM0Cn1ehqziUbNcVITvluLPRJvW6RLX9zSzUP5yYTNMKdlZmRl5M3"
KEY_BACKUP="RWSoExkbCwrzweuji/ThbtkVZxkP24CZN1NUCMF0yvGdsbSqa29I8kY3"

RELEASES_URL="${KITH_RELEASES_URL:-https://github.com/nd2204/kith/releases}"

say() { printf '%s\n' "$*" >&2; }
die() {
	say "kith install: $*"
	exit 1
}

usage() {
	say "usage: install.sh [--version vX.Y.Z]"
	say "  KITH_INSTALL_DIR  install directory (default ~/.local/bin)"
}

version=""
while [ $# -gt 0 ]; do
	case "$1" in
	--version)
		[ $# -ge 2 ] || die "--version needs a value"
		version="$2"
		shift 2
		;;
	--version=*)
		version="${1#--version=}"
		shift
		;;
	-h | --help)
		usage
		exit 0
		;;
	*)
		usage
		die "unknown argument: $1"
		;;
	esac
done

case "$(uname -s)" in
Darwin) os=darwin ;;
Linux) os=linux ;;
*) die "unsupported OS $(uname -s); on Windows run install.ps1" ;;
esac
case "$(uname -m)" in
x86_64 | amd64) arch=amd64 ;;
arm64 | aarch64) arch=arm64 ;;
*) die "unsupported CPU $(uname -m)" ;;
esac
# An x86_64 shell under Rosetta on Apple silicon still gets the native build.
if [ "$os/$arch" = darwin/amd64 ] && [ "$(sysctl -n sysctl.proc_translated 2>/dev/null || true)" = 1 ]; then
	arch=arm64
fi

archive="kith_${os}_${arch}.tar.gz"
if [ -n "$version" ]; then
	case "$version" in v*) ;; *) version="v$version" ;; esac
	base="$RELEASES_URL/download/$version"
else
	base="$RELEASES_URL/latest/download"
fi

if command -v curl >/dev/null 2>&1; then
	fetch() { curl -fsSL -o "$2" "$1"; }
elif command -v wget >/dev/null 2>&1; then
	fetch() { wget -q -O "$2" "$1"; }
else
	die "need curl or wget"
fi

if command -v sha256sum >/dev/null 2>&1; then
	sha256() { sha256sum "$1" | cut -d ' ' -f 1; }
elif command -v shasum >/dev/null 2>&1; then
	sha256() { shasum -a 256 "$1" | cut -d ' ' -f 1; }
elif command -v openssl >/dev/null 2>&1; then
	sha256() { openssl dgst -sha256 -r "$1" | cut -d ' ' -f 1; }
else
	die "need sha256sum, shasum or openssl to check the download"
fi

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT INT TERM

say "Downloading $archive from $base"
fetch "$base/$archive" "$tmp/$archive" || die "download failed: $base/$archive"
fetch "$base/checksums.txt" "$tmp/checksums.txt" || die "download failed: $base/checksums.txt"

# checksums.txt and this script come over the same TLS connection, so the
# signature adds protection only when minisign is already trusted here.
if command -v minisign >/dev/null 2>&1; then
	sig="checksums.txt.minisig"
	fetch "$base/$sig" "$tmp/$sig" || die "download failed: $base/$sig"
	if minisign -V -q -m "$tmp/checksums.txt" -x "$tmp/$sig" -P "$KEY_ACTIVE" >/dev/null 2>&1 ||
		minisign -V -q -m "$tmp/checksums.txt" -x "$tmp/$sig" -P "$KEY_BACKUP" >/dev/null 2>&1; then
		say "Signature of checksums.txt verified"
	else
		die "checksums.txt.minisig does not verify with kith's release keys"
	fi
else
	say "minisign not found: checked SHA-256 only. To check the signature too, download"
	say "checksums.txt and checksums.txt.minisig from $base and run:"
	say "  minisign -Vm checksums.txt -P $KEY_ACTIVE"
	say "or, for a release signed with the backup key:"
	say "  minisign -Vm checksums.txt -P $KEY_BACKUP"
fi

want="$(awk -v f="$archive" '$2 == f { print $1 }' "$tmp/checksums.txt")"
[ -n "$want" ] || die "checksums.txt does not list $archive"
got="$(sha256 "$tmp/$archive")"
[ "$got" = "$want" ] || die "SHA-256 mismatch for $archive: got $got, checksums.txt says $want"

tar -xzf "$tmp/$archive" -C "$tmp" kith || die "cannot unpack $archive"

dir="${KITH_INSTALL_DIR:-$HOME/.local/bin}"
mkdir -p "$dir"
# Copy next to the target, then rename over it: a running kith keeps its
# old inode and nobody sees a half-written file.
cp "$tmp/kith" "$dir/.kith.new.$$"
chmod 755 "$dir/.kith.new.$$"
mv -f "$dir/.kith.new.$$" "$dir/kith"

installed="$("$dir/kith" version 2>/dev/null | head -n 1 || true)"
say "Installed ${installed:-kith} to $dir/kith"

# Restart the Agent if `kith agent install` registered it; installing the
# Agent is the job of `kith init` and `kith join`. The names must match what
# `kith agent install` registers.
restarted=""
case "$os" in
darwin)
	label="gui/$(id -u)/com.github.nd2204.kith.agent"
	if command -v launchctl >/dev/null 2>&1 && launchctl print "$label" >/dev/null 2>&1; then
		launchctl kickstart -k "$label" >/dev/null 2>&1 && restarted=yes || restarted=no
	fi
	;;
linux)
	unit="kith-agent.service"
	if command -v systemctl >/dev/null 2>&1 && systemctl --user cat "$unit" >/dev/null 2>&1; then
		systemctl --user try-restart "$unit" >/dev/null 2>&1 && restarted=yes || restarted=no
	fi
	;;
esac
case "$restarted" in
yes) say "Restarted the kith Agent" ;;
no) say "warning: could not restart the kith Agent; it keeps running the old version until restarted" ;;
esac

case ":$PATH:" in
*":$dir:"*) ;;
*)
	say ""
	say "$dir is not on your PATH. Add it in your shell profile:"
	say "  export PATH=\"$dir:\$PATH\""
	;;
esac
