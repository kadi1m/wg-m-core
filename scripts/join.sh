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

  # ---- look: the same in deploy/install-hub.sh and scripts/join.sh ----
  # On a terminal the steps hang on a wire: orange on the hub, blue on any
  # other machine, as in the docs. In a log or a pipe they are plain lines.
  # look hub|machine
  look() {
    fancy='' first=1 pid='' log='' mode=''
    bold='' dim='' red='' end='' hub='' machine=''
    trap 'look_end' EXIT
    trap 'exit 130' INT
    trap 'exit 143' TERM
    [ -t 1 ] && [ "${TERM:-dumb}" != dumb ] || return 0
    fancy=1
    log=$(mktemp)
    on=● ring=○ cross=✕ wire=│ dash=─ pulse=━ mode=unicode
    case "$TERM ${LC_ALL:-${LC_CTYPE:-${LANG:-}}}" in
      linux\ *) on='' ;;
      *.[Uu][Tt][Ff]*) ;;
      *.*) on='' ;;
    esac
    if [ -z "$on" ]; then on='*' ring=o cross=x wire='|' dash=- pulse='=' mode=ascii; fi
    if [ -z "${NO_COLOR:-}" ]; then
      esc=$(printf '\033')
      bold="${esc}[1m" dim="${esc}[2m" red="${esc}[31m" end="${esc}[0m"
      case "$TERM" in
        xterm* | *256* | tmux* | screen* | alacritty | foot*) hub="${esc}[38;5;208m" machine="${esc}[38;5;75m" mode="$mode 256" ;;
        *) hub="${esc}[33m" machine="${esc}[34m" mode="$mode 16" ;;
      esac
    fi
    if [ "$1" = hub ]; then hue=$hub; else hue=$machine; fi
    printf '\033[?25l'
  }
  look_end() {
    if [ -n "$pid" ]; then kill "$pid" 2>/dev/null || true; fi
    if [ -n "$log" ]; then rm -f "$log"; fi
    if [ -n "$fancy" ]; then printf '\033[?25h'; fi
  }
  title() {
    [ -n "$fancy" ] || return 0
    if [ "$on" = ● ]; then
      printf '\n  %s█ █ █ █▀▀ ▄▄ █▀▄▀█ ▄▄ █▀▀ █▀█ █▀█ █▀▀%s\n' "$bold" "$end"
      printf '  %s▀▄▀▄▀ █▄█    █ ▀ █    █▄▄ █▄█ █▀▄ ██▄%s\n' "$bold" "$end"
    else
      printf '\n  %swg-m-core%s\n' "$bold" "$end"
    fi
    printf '\n  %s\n\n' "$1"
  }
  # gap: the piece of wire between two steps
  gap() {
    if [ -z "$first" ]; then printf '  %s%s%s\n' "$hue" "$wire" "$end"; fi
    first=''
  }
  # note TEXT: something that is already so
  note() {
    [ -n "$fancy" ] || return 0
    gap
    printf '  %s%s%s  %s\n' "$hue" "$on" "$end" "$1"
  }
  # step DOING DONE COMMAND...: say DOING while the command runs, then DONE
  step() {
    doing=$1 after=$2
    shift 2
    if [ -z "$fancy" ]; then
      echo "==> $doing"
      "$@"
      return
    fi
    gap
    "$@" > "$log" 2>&1 < /dev/null &
    pid=$!
    began=$(date +%s) n=0
    while kill -0 "$pid" 2>/dev/null; do
      took=$(($(date +%s) - began)) bar='' i=0
      while [ $i -lt 8 ]; do
        case $((n % 11 - i)) in
          0 | 1 | 2) bar="$bar$hue$pulse$end" ;;
          *) bar="$bar$dim$dash$end" ;;
        esac
        i=$((i + 1))
      done
      printf '\r  %s%s%s  %-22s %s  %s%ss%s\033[K' "$hue" "$ring" "$end" "$doing" "$bar" "$dim" "$took" "$end"
      n=$((n + 1))
      sleep 0.1 2>/dev/null || sleep 1
    done
    rc=0
    wait "$pid" || rc=$?
    pid=''
    if [ $rc != 0 ]; then
      printf '\r  %s%s%s  %s\033[K\n\n' "$red" "$cross" "$end" "$doing"
      tail -n 25 "$log" >&2
      exit $rc
    fi
    if [ "$took" = 0 ]; then took=''; else took="${took}s"; fi
    printf '\r  %s%s%s  %-22s %s%s%s\033[K\n' "$hue" "$on" "$end" "$after" "$dim" "$took" "$end"
  }
  # ---- end of look ----

  # nftables keeps this machine's ports closed.
  get_nftables() {
    if command -v apt-get >/dev/null 2>&1; then
      apt-get update -qq && DEBIAN_FRONTEND=noninteractive apt-get install -y -qq nftables >/dev/null
    elif command -v dnf >/dev/null 2>&1; then
      dnf install -y -q nftables
    elif command -v yum >/dev/null 2>&1; then
      yum install -y -q nftables
    fi
    command -v nft >/dev/null 2>&1 || die "install the package nftables and paste the line again"
  }
  get_program() {
    curl -sSk --retry 3 --pinnedpubkey "$pin" -K "$tmp/auth" -o "$tmp/wg-m-core" -w '%{http_code}' "$url/program/$kind" > "$tmp/status" ||
      die "the download failed"
    [ "$(cat "$tmp/status")" = 200 ] || die "the hub refused (the code is used up, expired or cut off): make a new one there with: wg-m-core invite"
  }

  look machine
  title "Putting this machine on your network"
  command -v nft >/dev/null 2>&1 || step "Installing nftables" "Installed nftables" get_nftables

  # The line sends the code in as a part of this script, and from here it goes
  # on in a file and in the environment: never as an argument, which every user
  # on this machine could see.
  code=$1
  shift
  tmp=$(mktemp -d)
  trap 'rm -rf "$tmp"; look_end' EXIT
  (umask 077; printf 'header = "Authorization: Bearer %s"\n' "$code" > "$tmp/auth")
  step "Downloading" "Downloaded wg-m-core" get_program
  mkdir -p /usr/local/bin
  chmod 755 "$tmp/wg-m-core"
  mv -f "$tmp/wg-m-core" "$bin"
  command -v restorecon >/dev/null 2>&1 && restorecon "$bin" || true
  # The program shows its own steps, in the same way.
  WGMCORE_LOOK="$mode" WGMCORE_CODE="$code" "$bin" enroll "$url" "$pin" "$@"
}
main "$@"
