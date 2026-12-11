#!/bin/sh
# Write THIRD_PARTY_NOTICES.md: the license of every module compiled into the
# release binaries, and of the Go standard library.
set -eu
cd "$(dirname "$0")/.."
mods="$(
  for os in linux darwin; do
    GOOS=$os go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}}@{{.Version}}@{{.Dir}}{{end}}{{end}}' ./cmd/klaigo
  done | sort -u
)"
{
  echo "# Third-party notices"
  echo
  echo "The klaigo release binaries include the following software."
  echo
  echo "## Go standard library"
  echo
  echo '```'
  # The Go standard library and golang.org/x modules share one license text.
  cat "$(ls "$(go env GOMODCACHE)"/golang.org/x/sys@*/LICENSE | head -1)"
  echo '```'
  for m in $mods; do
    path=${m%%@*}; rest=${m#*@}; version=${rest%%@*}; dir=${rest#*@}
    f="$(ls "$dir"/LICENSE* "$dir"/COPYING* 2>/dev/null | head -1)"
    [ -n "$f" ] || { echo "no license file for $path" >&2; exit 1; }
    echo
    echo "## $path $version"
    echo
    echo '```'
    cat "$f"
    echo '```'
  done
} > THIRD_PARTY_NOTICES.md
echo "wrote THIRD_PARTY_NOTICES.md"
