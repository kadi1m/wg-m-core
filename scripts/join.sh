#!/bin/sh
# Puts this Linux machine on the wg-m-core VPN. Sent by the hub.
main() {
  set -eu
  url='@URL@'
  pin='@PIN@'
  bin=/usr/local/bin/wg-m-core
  die() { echo "wg-m-core: $*" >&2; exit 1; }

  [ "$(id -u)" = 0 ] || die "run the line with sudo, as it was given"
  [ -n "${1:-}" ] || die "the code is missing: paste the whole line"
  # On the hub this is a small script; on a machine that joined, a program.
  if [ "$(head -c 2 "$bin" 2>/dev/null)" = '#!' ]; then
    die "this is the hub itself; run the line on the new machine"
  fi
  case "$(uname -s)-$(uname -m)" in
    Linux-x86_64 | Linux-amd64) kind=linux-amd64 ;;
    Linux-aarch64 | Linux-arm64) kind=linux-arm64 ;;
    *) die "there is no program for $(uname -s) on $(uname -m)" ;;
  esac

  if ! command -v nft >/dev/null 2>&1; then
    echo "==> installing nftables, which keeps this machine's ports closed"
    if command -v apt-get >/dev/null 2>&1; then
      apt-get update -qq && DEBIAN_FRONTEND=noninteractive apt-get install -y -qq nftables >/dev/null
    elif command -v dnf >/dev/null 2>&1; then
      dnf install -y -q nftables
    elif command -v yum >/dev/null 2>&1; then
      yum install -y -q nftables
    fi
    command -v nft >/dev/null 2>&1 || die "install the package nftables and paste the line again"
  fi

  # The line sends the code in as a part of this script, and from here it goes
  # on in a file and in the environment: never as an argument, which every user
  # on this machine could see.
  code=$1
  shift
  tmp=$(mktemp -d)
  trap 'rm -rf "$tmp"' EXIT
  echo "==> downloading"
  (umask 077; printf 'header = "Authorization: Bearer %s"\n' "$code" > "$tmp/auth")
  status=$(curl -sSk --retry 3 --pinnedpubkey "$pin" -K "$tmp/auth" -o "$tmp/wg-m-core" -w '%{http_code}' "$url/program/$kind") ||
    die "the download failed"
  [ "$status" = 200 ] || die "the hub refused (the code is used up, expired or cut off): make a new one there with: wg-m-core invite"
  mkdir -p /usr/local/bin
  chmod 755 "$tmp/wg-m-core"
  mv -f "$tmp/wg-m-core" "$bin"
  command -v restorecon >/dev/null 2>&1 && restorecon "$bin" || true
  WGMCORE_CODE="$code" "$bin" enroll "$url" "$pin" "$@"
}
main "$@"
