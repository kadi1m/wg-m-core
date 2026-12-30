# Shared by the end-to-end parts. Every part has its own containers and network,
# so they can run at the same time.
set -u
export MSYS_NO_PATHCONV=1
P="wg-m-core-e2e-$PART-$$"
CAPS="--cap-drop ALL --cap-add NET_ADMIN --security-opt no-new-privileges --read-only --tmpfs /run"
pass=0 fail=0

cleanup() {
  local ids
  ids=$(docker ps -aq --filter "name=^$P-")
  [ -n "$ids" ] && docker rm -fv $ids >/dev/null 2>&1
  docker volume rm "$P-data" >/dev/null 2>&1
  docker network rm "$P-net" >/dev/null 2>&1
}
trap cleanup EXIT
docker network create "$P-net" >/dev/null || exit 1
docker volume create "$P-data" >/dev/null

ok() { pass=$((pass + 1)); echo "ok    [$PART] $1"; }
bad() { fail=$((fail + 1)); echo "FAIL  [$PART] $1"; }
yes() { local n=$1; shift; if "$@" >/dev/null 2>&1; then ok "$n"; else bad "$n"; fi; }
no() { local n=$1; shift; if "$@" >/dev/null 2>&1; then bad "$n"; else ok "$n"; fi; }
# within SECONDS NAME COMMAND...: true as soon as the command works
within() {
  local end=$((SECONDS + $1)) n=$2; shift 2
  while [ $SECONDS -lt $end ]; do "$@" >/dev/null 2>&1 && { ok "$n"; return; }; sleep 1; done
  bad "$n"
}
finish() { echo "---   [$PART] $pass passed, $fail failed"; [ $fail -eq 0 ]; }

in_() { local c=$1; shift; docker exec -i "$P-$c" "$@"; }
hub() { in_ hub wg-m-core "$@"; }
# reach FROM ADDRESS PORT: can that container open a TCP connection?
reach() { in_ "$1" nc -z -w 2 "$2" "$3"; }
# listen CONTAINER PORT: answer on a port in that container's network
listen() { docker run -d --name "$P-listen-$1-$2" --network "container:$P-$1" wg-m-core-e2e-client nc -lk -p "$2" -e cat >/dev/null; }

# start_hub [NETWORK]: the real image with the same restrictions as the compose file
start_hub() {
  docker run -d --name "$P-hub" --network "${1:-$P-net}" $CAPS ${HUB_ARGS:-} \
    -e WGMCORE_ROLE=hub -e WGMCORE_ENDPOINT="$HUB_NAME" -v "$P-data:/data" wg-m-core:e2e >/dev/null
}
# device NAME: a machine with only standard WireGuard tools, given the config on stdin
device() {
  docker run -d --name "$P-$1" --network "$P-net" --cap-add NET_ADMIN wg-m-core-e2e-client >/dev/null
  in_ "$1" sh -c 'mkdir -p /etc/wireguard; umask 077; cat > /etc/wireguard/wg0.conf; wg-quick up wg0' >/dev/null 2>&1
}
# [OPEN=PORTS] node NAME JOIN: our image as a node, on its own network like the sidecar
node() {
  docker run -d --name "$P-$1" --network "$P-net" $CAPS --tmpfs /data -e WGMCORE_ROLE=node -e WGMCORE_JOIN="$2" -e WGMCORE_OPEN="${OPEN:-}" wg-m-core:e2e >/dev/null
}
join_of() { sed -n 's/^WGMCORE_JOIN=//p'; }
# machine NAME HOSTNAME: a fresh Ubuntu server with systemd
machine() {
  docker run -d --privileged --cgroupns=private --name "$P-$1" --hostname "$2" --network "$P-net" wg-m-core-e2e-machine >/dev/null
  local n=0
  until docker exec "$P-$1" test -d /run/systemd/system -a -S /run/dbus/system_bus_socket 2>/dev/null; do
    n=$((n + 1)); [ $n -gt 60 ] && { bad "machine $1 boots"; return; }; sleep 0.5
  done
}
# line [ARGS]: the Linux line that `wg-m-core invite ARGS` prints
line() { hub invite "$@" | grep '^{ echo'; }
code_in() { echo "$1" | sed "s/.*set -- \([^ ']*\).*/\1/"; }
# As typed into a shell, so the line itself is not an argument of anything.
paste() { echo "$2" | in_ "$1" sh; }
# on_terminal CONTAINER COMMAND...: with a terminal, as when somebody types it
on_terminal() { local c=$1; shift; docker exec -t -e TERM="${TERM_IS:-xterm-256color}" -e NO_COLOR="${NO_COLOR:-}" "$P-$c" "$@" 2>&1; }
# cursor_back TEXT: is the last thing it did with the cursor showing it?
cursor_back() { [ "$(grep -o $'\033\[?25[lh]' <<<"$1" | tail -1)" = $'\033[?25h' ]; }
ip_of() { docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "$P-$1"; }
# stream_ends NAME ADDRESS PORT COMMAND...: web asks once over UDP and then only
# listens. Does the command stop what keeps flowing back?
stream_ends() {
  local name=$1 to=$2 port=$3 a b c; shift 3
  in_ web sh -c "{ echo go; sleep 12; } | nc -u -w 12 $to $port" > "/tmp/$P.udp" 2>/dev/null &
  sleep 2; a=$(wc -l < "/tmp/$P.udp"); "$@" >/dev/null; sleep 1
  b=$(wc -l < "/tmp/$P.udp"); sleep 2; c=$(wc -l < "/tmp/$P.udp")
  [ "$a" -gt 0 ] && [ "$b" = "$c" ] && ok "$name" || bad "$name ($a, $b, $c)"
  rm -f "/tmp/$P.udp"
}
# streamer CONTAINER PORT [ARGS]: sends a line every 0.1 s to whoever asked once
streamer() {
  docker run -d --name "$P-stream-$1-$2" --network "container:$P-$1" wg-m-core-e2e-client \
    socat "UDP-LISTEN:$2,fork,reuseaddr" 'SYSTEM:while echo x; do sleep 0.1; done' >/dev/null
}
api_ok() { in_ "$1" curl -sf -m 2 http://10.99.0.1:8090/healthz; }

# doc PAGE TEXT [NAME=VALUE...]: the command with TEXT in it from the docs, filled in
doc() {
  local c v; c=$(grep -F -- "$2" "docs/$1.md" | head -1); shift 2
  for v in "$@"; do c=${c//"{{${v%%=*}}}"/${v#*=}}; done
  echo "$c"
}
