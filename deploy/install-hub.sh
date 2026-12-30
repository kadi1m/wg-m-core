#!/bin/sh
# Installs the wg-m-core hub on this machine, or updates it.
#   install-hub.sh                              asks for what it needs
#   install-hub.sh PUBLIC-IP-OR-NAME [VERSION]  asks nothing
# Afterwards, `sudo wg-m-core update` gets the newest version.
# Everything lives in /opt/wg-m-core, or next to this file when it was copied
# there together with an image in wg-m-core.tar.gz.
main() {
  set -eu
  repo=ghcr.io/kadi1m/wg-m-core
  die() { echo "install-hub: $*" >&2; exit 1; }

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

  [ "$(id -u)" = 0 ] || die "run this as root"
  command -v docker >/dev/null || die "Docker is not installed here; see https://docs.docker.com/engine/install/"
  docker compose version >/dev/null 2>&1 || die "the Docker compose plugin is not installed here"
  engine=$(docker version --format '{{.Server.Version}}' 2>/dev/null) || die "Docker is not running; start it with: systemctl start docker"

  dir=${WGMCORE_DIR:-/opt/wg-m-core}
  local=
  if [ -f "$0" ] && [ -f "$(dirname "$0")/wg-m-core.tar.gz" ]; then
    dir=$(dirname "$0")
    local=1
  fi
  mkdir -p "$dir"
  cd "$dir"

  # setting NAME VALUE: put it in .env in place of the old one
  setting() {
    (umask 077; { grep -v "^$1=" .env 2>/dev/null || true; echo "$1=$2"; } > .env.new)
    mv .env.new .env
  }
  valid() { printf '%s' "$1" | grep -Eq '^[A-Za-z0-9.:-]+$|^\[[0-9A-Fa-f:]+\](:[0-9]+)?$'; }
  private() { printf '%s' "$1" | grep -Eq '^(10|127)\.|^192\.168\.|^172\.(1[6-9]|2[0-9]|3[01])\.|^100\.(6[4-9]|[7-9][0-9]|1[01][0-9]|12[0-7])\.'; }
  # The address the internet sees. Behind a provider's NAT only an outside
  # service can tell.
  guess() {
    a=$(ip -4 route get 1.1.1.1 2>/dev/null | sed -n 's/.* src \([0-9.]*\).*/\1/p')
    if [ -z "$a" ] || private "$a"; then
      a=$(curl -4fsS -m 5 https://icanhazip.com 2>/dev/null | tr -d '[:space:]')
    fi
    if valid "$a" && ! private "$a"; then echo "$a"; fi
  }
  # ask: the script itself may be on stdin, so talk to the terminal
  ask() {
    found=$(guess || true)
    if [ -n "$fancy" ]; then gap; fi
    while :; do
      if [ -n "$found" ]; then
        printf '%sPublic address of this server [%s]: ' "${fancy:+  $hue$ring$end  }" "$found" > /dev/tty
      else
        printf '%sPublic address of this server, for example 203.0.113.5: ' "${fancy:+  $hue$ring$end  }" > /dev/tty
      fi
      if [ -n "$fancy" ]; then printf '\033[?25h' > /dev/tty; fi
      read -r answer < /dev/tty || die "no answer"
      if [ -n "$fancy" ]; then printf '\033[?25l' > /dev/tty; fi
      answer=${answer:-$found}
      if [ -z "$answer" ]; then continue; fi
      if ! valid "$answer"; then
        echo "${fancy:+  $hue$wire$end  }That is not an address. Use an IP address or a name, without https://." > /dev/tty
      elif private "$answer"; then
        echo "${fancy:+  $hue$wire$end  }That address only works inside your own network. Use the public one." > /dev/tty
      else
        # Up one line: the answer takes the place of the question.
        if [ -n "$fancy" ]; then printf '\033[1A\r\033[K' > /dev/tty; first=1; fi
        return 0
      fi
    done
  }

  # Runs in the background on a terminal, so what it changes it writes to files.
  start() {
    # The compose file comes out of the image, so the two always match.
    docker run --rm --network none "$image" compose hub > hub.compose.yml.new || die "this image has no compose file; is it an old version?"
    mv hub.compose.yml.new hub.compose.yml
    setting WGMCORE_IMAGE "$image"

    mkdir -p data
    chmod 700 data

    docker compose -f hub.compose.yml up -d
    limit=$(($(date +%s) + 30))
    until docker exec wg-m-core wg-m-core health >/dev/null 2>&1; do
      if [ "$(date +%s)" -ge $limit ]; then
        why=$(docker exec wg-m-core wg-m-core status 2>/dev/null | sed -n 's/^  problem  *//p')
        if [ -n "$why" ]; then die "the hub did not become ready: $why"; fi
        docker logs --tail 20 wg-m-core >&2
        die "the hub did not become ready; its last messages are above"
      fi
      sleep 1
    done
  }

  # ending: what a person needs to know now
  ending() {
    field() { printf '%s\n' "$status" | sed -n "s/^  $1  *//p"; }
    # The device table: how many there are, and how many of them are connected
    counts=$(printf '%s\n' "$status" | awk 'on {n++; if ($4 == "yes") y++} $1 == "NAME" {on = 1} END {print n + 0, y + 0}')
    all=${counts% *} up=${counts#* }
    port=$(field endpoint)
    port=${port##*:}
    sudo=''
    if [ -n "${SUDO_USER:-}" ]; then sudo='sudo '; fi

    printf '\n  %shub%s %s ' "$bold" "$end" "$(field address | cut -d/ -f1)"
    if [ "$up" = 0 ]; then
      line="$hue$on$end" far="$dim$ring$end"
      seg="$dim $dash$end"
    else
      line="$hue$on$end" far="$machine$on$end"
      seg="$hue$pulse$pulse$end"
    fi
    printf '%s' "$line"
    i=0
    while [ $i -lt 7 ]; do
      printf '%s' "$seg"
      sleep 0.05 2>/dev/null || true
      i=$((i + 1))
    done
    if [ "$up" = 0 ]; then printf ' '; fi
    if [ "$all" = 0 ]; then
      printf '%s your first machine\n\n' "$far"
    else
      printf '%s %s of %s connected\n\n' "$far" "$up" "$all"
    fi

    for kind in problem warning; do
      field $kind | while IFS= read -r text; do printf '  %s%s%s %s\n\n' "$red" "$kind:" "$end" "$text"; done
    done
    if [ "$all" = 0 ]; then
      printf '  Add a server or a PC\n    %s%swg-m-core invite --open 22%s\n\n' "$hue" "$sudo" "$end"
      printf '  Add your phone\n    %s%swg-m-core device add phone --qr%s\n\n' "$hue" "$sudo" "$end"
      printf '  Port %s has to be open for UDP and TCP, also in your provider'"'"'s firewall.\n\n' "$port"
    elif [ -n "$before" ] && [ "$before" != "$version" ]; then
      printf '  Now update each machine, on the machine itself\n    %ssudo wg-m-core update%s\n\n' "$machine" "$end"
    fi
    was=''
    if [ -n "$before" ] && [ "$before" != "$version" ]; then was=" (was $before)"; fi
    printf '  %s%s%s  https://kadi1m.github.io/monahan-docs/wg-m-core/%s\n\n' "$dim" "$version" "$was" "$end"
  }

  look hub
  running() { docker exec wg-m-core wg-m-core version 2>/dev/null | awk '{print $2}'; }
  before=$(running)
  if [ -n "$before" ]; then title "Updating the hub on this server"; else title "Setting up the hub on this server"; fi
  note "Docker $engine is ready"

  if [ -n "${1:-}" ]; then
    valid "$1" || die "$1 is not an address; use an IP address or a name, without https://"
    setting WGMCORE_ENDPOINT "$1"
  elif ! grep -q '^WGMCORE_ENDPOINT=.' .env 2>/dev/null; then
    { : > /dev/tty; } 2>/dev/null || die "give this machine's public IP or name"
    ask
    setting WGMCORE_ENDPOINT "$answer"
  fi
  note "This server is $(sed -n 's/^WGMCORE_ENDPOINT=//p' .env)"

  if [ -n "$local" ]; then
    image=wg-m-core:latest
    step "Loading the hub" "Loaded the hub" docker load -q -i wg-m-core.tar.gz
  else
    ver=${2:-latest}
    image=$repo:${ver#v}
    step "Downloading the hub" "Downloaded the hub" docker pull -q "$image"
  fi
  step "Starting the hub" "The hub is running" start

  # So that `wg-m-core invite` and the rest work here without docker exec.
  cmd=/usr/local/bin/wg-m-core
  if [ ! -e "$cmd" ] || [ "$(head -c 2 "$cmd")" = '#!' ]; then
    # A new file in place of the old one, which may be what is running us.
    hub_command | sed "s|@DIR@|$(pwd)|" > "$cmd.new"
    chmod 755 "$cmd.new"
    mv -f "$cmd.new" "$cmd"
  fi
  status=$(docker exec wg-m-core wg-m-core status)
  version=$(running)
  if [ -n "$fancy" ]; then ending; else printf '%s\n' "$status"; fi
}

# hub_command prints /usr/local/bin/wg-m-core for this server: `update` runs the
# newest installer, and everything else goes to the program in the container.
hub_command() {
  cat <<'END'
#!/bin/sh
# Written by install-hub.sh.
update() {
  site=https://github.com/kadi1m/wg-m-core/releases
  die() { echo "wg-m-core: $*" >&2; exit 1; }
  case "$*" in
    '' | v[0-9]* | [0-9]*) ;;
    *) die "on the hub, write it as: sudo wg-m-core update, or with a version: sudo wg-m-core update v0.1.3" ;;
  esac
  [ $# -le 1 ] || die "give one version"
  [ "$(id -u)" = 0 ] || die "run it with sudo: sudo wg-m-core update"
  want=${1:-}
  if [ -z "$want" ]; then
    want=$(curl -fsSLI -o /dev/null -w '%{url_effective}' "$site/latest") || die "cannot reach GitHub"
    want=${want##*/}
  fi
  want=v${want#v}
  have=$(docker exec wg-m-core wg-m-core version 2>/dev/null | awk '{print $2}')
  if [ "$have" = "$want" ]; then
    echo "already up to date: $have"
    exit 0
  fi
  tmp=$(mktemp -d)
  trap 'rm -rf "$tmp"' EXIT
  trap 'exit 130' INT
  curl -fsSL -o "$tmp/install-hub.sh" "$site/latest/download/install-hub.sh" || die "cannot download the installer"
  WGMCORE_DIR='@DIR@' sh "$tmp/install-hub.sh" '' "$want"
  exit
}
if [ "${1:-}" = update ]; then
  shift
  update "$@"
fi
exec docker exec -i wg-m-core wg-m-core "$@"
END
}
main "$@"
