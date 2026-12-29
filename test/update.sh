#!/usr/bin/env bash
# `wg-m-core update` on a joined machine, and going back when it fails.
PART=update; . "$(dirname "$0")/lib.sh"
HUB_NAME="$P-hub"; ARGS="--sysctl net.ipv4.ip_forward=1"
swap_hub() { docker rm -f "$P-hub" >/dev/null; HUB_ARGS="$ARGS $2" start_hub_from "$1"; }
start_hub_from() {
  docker run -d --name "$P-hub" --network "$P-net" $CAPS $HUB_ARGS -e WGMCORE_ROLE=hub \
    -e WGMCORE_ENDPOINT="$HUB_NAME" -v "$P-data:/data" "$1" >/dev/null
}
ver() { in_ m1 wg-m-core status | awk '$1=="version"{print $2}'; }
HUB_ARGS="$ARGS" start_hub_from wg-m-core:e2e & machine m1 east & wait
within 20 "hub is ready" hub health
yes "joins" paste m1 "$(line)"
[ "$(ver)" = dev ] && ok "runs the first version" || bad "runs the first version: $(ver)"
in_ m1 wg-m-core update | grep -q 'already up to date' && ok "nothing to do when they match" || bad "nothing to do when they match"

swap_hub wg-m-core:e2e-next ""
within 45 "reconnects to the updated hub" api_ok m1
OUT=$(in_ m1 wg-m-core update 2>&1)
echo "$OUT" | grep -q 'updated and connected: v9.9.9' && ok "updates" || bad "updates: $OUT"
[ "$(ver)" = v9.9.9 ] && ok "and runs the new version" || bad "and runs the new version: $(ver)"
yes "still connected" api_ok m1

# A build that starts but cannot serve.
mkdir -p "test/.$P"
printf '#!/bin/sh\ncase "$1" in version | write-unit) exit 0 ;; esac\nexit 1\n' > "test/.$P/linux-amd64"
cp "test/.$P/linux-amd64" "test/.$P/linux-arm64"
docker volume create "$P-bad" >/dev/null
docker run -d --name "$P-fill" -v "$P-bad:/bad" wg-m-core-e2e-client >/dev/null
docker cp "test/.$P/." "$P-fill:/bad/" >/dev/null 2>&1; rm -rf "test/.$P"
swap_hub wg-m-core:e2e-next "-v $P-bad:/bad:ro -e WGMCORE_PROGRAMS=/bad"
within 45 "reconnects" api_ok m1
OUT=$(in_ m1 wg-m-core update 2>&1)
echo "$OUT" | grep -q 'the update was undone' && ok "a broken version is undone" || bad "a broken version is undone: $OUT"
[ "$(ver)" = v9.9.9 ] && yes "and the machine is still connected" api_ok m1 || bad "and the machine is still connected"
no "no leftovers" in_ m1 sh -c 'ls /usr/local/bin/wg-m-core.* | grep .'

# With the tunnel down, that address could be anybody.
in_ m1 systemctl stop wg-m-core; in_ m1 ip link del wg-m-core
in_ m1 ip addr add 10.99.0.1/32 dev lo
in_ m1 sh -c 'while :; do printf "HTTP/1.0 200 OK\r\n\r\n{\"version\":\"evil\",\"sha256\":{\"linux-amd64\":\"00\"}}" | nc -l -p 8090 -q 1; done >/dev/null 2>&1 &'
sleep 1
yes "(a fake hub answers there)" sh -c "docker exec $P-m1 curl -s -m 2 http://10.99.0.1:8090/ | grep -q evil"
OUT=$(in_ m1 wg-m-core update 2>&1)
echo "$OUT" | grep -q 'cannot reach the hub over the VPN' && ok "update only trusts the tunnel" || bad "update only trusts the tunnel: $OUT"
docker rm -f "$P-hub" "$P-fill" >/dev/null; docker volume rm "$P-bad" >/dev/null 2>&1
finish
