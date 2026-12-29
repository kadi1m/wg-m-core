#!/bin/sh
# Writes THIRD_PARTY_LICENSES.txt: the licence of every library in the program.
# Run it after changing dependencies.
set -eu
cd "$(dirname "$0")/.."
new=THIRD_PARTY_LICENSES.new
trap 'rm -f "$new" "$new.list"' EXIT
section() { printf '\n================ %s ================\n\n' "$1"; tr -d '\r' < "$2"; }

GOOS=linux go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}}{{end}}{{end}}' ./cmd/wg-m-core | tr -d '\r' | LC_ALL=C sort -u | grep . > "$new.list"
echo "wg-m-core includes the following software." > "$new"
section "The Go standard library and runtime" "$(go env GOROOT | tr '\\' '/')/LICENSE" >> "$new"
while read -r path ver; do
  dir=$(go list -m -f '{{.Dir}}' "$path" | tr '\\' '/')
  found=
  for f in "$dir"/*; do
    case "$(basename "$f" | tr '[:upper:]' '[:lower:]')" in
      license* | licence* | copying* | notice*) ;;
      *) continue ;;
    esac
    found=1
    section "$path $ver" "$f" >> "$new"
  done
  [ -n "$found" ] || { echo "no licence found for $path" >&2; exit 1; }
done < "$new.list"
mv "$new" THIRD_PARTY_LICENSES.txt
