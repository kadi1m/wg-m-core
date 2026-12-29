#!/bin/sh
# Installs the wg-m-core hub on this machine, or updates it.
#   install-hub.sh PUBLIC-IP-OR-NAME [VERSION]
#   install-hub.sh                              update, keeping all settings
# Everything lives in /opt/wg-m-core, or next to this file when it was copied
# there together with an image in wg-m-core.tar.gz.
main() {
  set -eu
  repo=ghcr.io/kadi1m/wg-m-core
  say() { echo "==> $*"; }
  die() { echo "install-hub: $*" >&2; exit 1; }

  [ "$(id -u)" = 0 ] || die "run this as root"
  command -v docker >/dev/null || die "Docker is not installed here; see https://docs.docker.com/engine/install/"
  docker compose version >/dev/null 2>&1 || die "the Docker compose plugin is not installed here"

  dir=/opt/wg-m-core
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
  if [ -n "${1:-}" ]; then setting WGMCORE_ENDPOINT "$1"; fi
  grep -q '^WGMCORE_ENDPOINT=.' .env 2>/dev/null || die "give this machine's public IP or name"

  if [ -n "$local" ]; then
    say "loading the image"
    docker load -q -i wg-m-core.tar.gz
    image=wg-m-core:latest
  else
    ver=${2:-latest}
    image=$repo:${ver#v}
    say "downloading $image"
    docker pull -q "$image"
  fi
  # The compose file comes out of the image, so the two always match.
  docker run --rm --network none "$image" compose hub > hub.compose.yml.new || die "this image has no compose file; is it an old version?"
  mv hub.compose.yml.new hub.compose.yml
  setting WGMCORE_IMAGE "$image"

  mkdir -p data
  chmod 700 data

  say "starting the hub"
  docker compose -f hub.compose.yml up -d
  n=0
  until docker exec wg-m-core wg-m-core health >/dev/null 2>&1; do
    n=$((n + 1))
    if [ $n -ge 30 ]; then
      docker logs --tail 20 wg-m-core >&2
      die "the hub did not become ready; its last messages are above"
    fi
    sleep 1
  done

  # So that `wg-m-core invite` and the rest work here without docker exec.
  cmd=/usr/local/bin/wg-m-core
  if [ ! -e "$cmd" ] || [ "$(head -c 2 "$cmd")" = '#!' ]; then
    printf '#!/bin/sh\nexec docker exec -i wg-m-core wg-m-core "$@"\n' > "$cmd"
    chmod 755 "$cmd"
  fi
  docker exec wg-m-core wg-m-core status
}
main "$@"
