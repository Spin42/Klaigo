#!/bin/sh
# Install klaigo: download the release for this machine, check its checksum,
# put the binary in ~/.local/bin and start the guided setup.
#
#   curl -fsSL https://raw.githubusercontent.com/Spin42/Klaigo/main/scripts/install.sh | sh
#
# Environment:
#   KLAIGO_REPO      GitHub owner/repo to download from
#   KLAIGO_VERSION   release tag, default: latest
#   KLAIGO_BASE_URL  download directory holding the archives and SHA256SUMS (overrides the two above)
#   KLAIGO_BIN_DIR   where to put the binary, default: ~/.local/bin
#   KLAIGO_NO_SETUP  set to 1 to skip the guided setup
set -eu

repo="${KLAIGO_REPO:-Spin42/Klaigo}"
version="${KLAIGO_VERSION:-latest}"
bin_dir="${KLAIGO_BIN_DIR:-$HOME/.local/bin}"

say() { printf '%s\n' "$*"; }
die() { printf 'klaigo install: %s\n' "$*" >&2; exit 1; }

case "$(uname -s)" in
  Linux) os=linux ;;
  Darwin) os=darwin ;;
  *) die "unsupported system $(uname -s); klaigo runs on Linux and macOS" ;;
esac
case "$(uname -m)" in
  x86_64 | amd64) arch=amd64 ;;
  aarch64 | arm64) arch=arm64 ;;
  *) die "unsupported processor $(uname -m)" ;;
esac

if [ -n "${KLAIGO_BASE_URL:-}" ]; then
  base="$KLAIGO_BASE_URL"
elif [ "$version" = latest ]; then
  base="https://github.com/$repo/releases/latest/download"
else
  base="https://github.com/$repo/releases/download/$version"
fi

if command -v curl >/dev/null 2>&1; then
  fetch() { curl -fsSL "$1" -o "$2"; }
elif command -v wget >/dev/null 2>&1; then
  fetch() { wget -q "$1" -O "$2"; }
else
  die "needs curl or wget"
fi

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT INT TERM
archive="klaigo_${os}_${arch}.tar.gz"

say "Downloading klaigo for $os/$arch..."
fetch "$base/$archive" "$tmp/$archive" || die "download failed: $base/$archive"
fetch "$base/SHA256SUMS" "$tmp/SHA256SUMS" || die "download failed: $base/SHA256SUMS"

want="$(grep " $archive\$" "$tmp/SHA256SUMS" | cut -d' ' -f1)"
[ -n "$want" ] || die "$archive is not listed in SHA256SUMS"
if command -v sha256sum >/dev/null 2>&1; then
  got="$(sha256sum "$tmp/$archive" | cut -d' ' -f1)"
else
  got="$(shasum -a 256 "$tmp/$archive" | cut -d' ' -f1)"
fi
[ "$want" = "$got" ] || die "checksum mismatch for $archive"

tar -xzf "$tmp/$archive" -C "$tmp"
mkdir -p "$bin_dir"
install -m 755 "$tmp/klaigo_${os}_${arch}/klaigo" "$bin_dir/klaigo"
say "Installed $("$bin_dir/klaigo" version) to $bin_dir/klaigo"

case ":$PATH:" in
  *":$bin_dir:"*) ;;
  *) say "Note: $bin_dir is not on your PATH. Add it, or run $bin_dir/klaigo directly." ;;
esac

if [ "${KLAIGO_NO_SETUP:-}" = 1 ]; then
  say "Run the guided setup when ready: $bin_dir/klaigo setup"
  exit 0
fi
# The script itself arrives on stdin when piped from curl; read answers from the terminal.
if [ -r /dev/tty ] && ( : </dev/tty ) 2>/dev/null; then
  exec "$bin_dir/klaigo" setup </dev/tty
fi
say "No terminal to ask questions on. Run the guided setup yourself: $bin_dir/klaigo setup"
