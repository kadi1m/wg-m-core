#!/usr/bin/env bash
# The install script and hub.compose.yml on a machine with its own Docker.
PART=install; . "$(dirname "$0")/lib.sh"
docker run -d --privileged --name "$P-vps" --network "$P-net" -e DOCKER_TLS_CERTDIR= docker:29-dind --host=unix:///var/run/docker.sock >/dev/null
vps() { in_ vps "$@"; }
within 40 "the machine's Docker is up" vps docker info
docker pull -q nginx:alpine >/dev/null # save takes only what is already here
docker save wg-m-core:e2e nginx:alpine | vps docker load -q >/dev/null
vps docker tag wg-m-core:e2e wg-m-core:latest
vps mkdir -p /opt/wg-m-core/data
docker cp deploy/install-hub.sh "$P-vps:/opt/wg-m-core/" >/dev/null 2>&1
vps sh -c 'docker save wg-m-core:latest | gzip > /opt/wg-m-core/wg-m-core.tar.gz'

HUBKEY=$(docker run --rm wg-m-core-e2e-client wg genkey); PCKEY=$(docker run --rm wg-m-core-e2e-client wg genkey)
pub() { echo "$1" | docker run --rm -i wg-m-core-e2e-client wg pubkey; }
echo "$HUBKEY" | vps sh -c 'cat > /opt/wg-m-core/data/hub.key'
no "refuses without an address" vps sh /opt/wg-m-core/install-hub.sh
no "refuses what is not an address" vps sh /opt/wg-m-core/install-hub.sh 'x; id'
yes "installs from two files" vps sh /opt/wg-m-core/install-hub.sh "$P-vps"
vps docker exec wg-m-core wg-m-core status | grep -q "$(pub "$HUBKEY")" && ok "keeps a key that was put there" || bad "keeps a key that was put there"
yes "adds the PC with its own key" vps docker exec wg-m-core wg-m-core device add windows-pc --address 10.99.0.10 --public-key "$(pub "$PCKEY")"
printf '[Interface]\nPrivateKey = %s\nAddress = 10.99.0.10/32\n[Peer]\nPublicKey = %s\nEndpoint = %s:51821\nAllowedIPs = 10.99.0.0/24\nPersistentKeepalive = 25\n' "$PCKEY" "$(pub "$HUBKEY")" "$P-vps" | device pc
within 20 "the PC connects" in_ pc curl -sf -m 2 http://10.99.0.1:8090/healthz

vps docker run -d -p 10.99.0.1:5432:80 nginx:alpine >/dev/null
node one "$(vps docker exec wg-m-core wg-m-core device add one --kind node 2>/dev/null | join_of)"
node two "$(vps docker exec wg-m-core wg-m-core device add two --kind node 2>/dev/null | join_of)"
vps sh -c 'wg-m-core open 5432 && wg-m-core allow one hub' >/dev/null
within 20 "a port published by Docker works once allowed" reach one 10.99.0.1 5432
within 20 "the other node is connected" in_ two wg-m-core health
no "and is closed without" reach two 10.99.0.1 5432
yes "the PC reaches it" reach pc 10.99.0.1 5432

vps wg-m-core invite | grep -q "https://$P-vps:51821/" && ok "wg-m-core works on the machine itself" || bad "wg-m-core works on the machine itself"
yes "and its join page is reachable" in_ pc curl -sk -m 3 -o /dev/null "https://$P-vps:51821/"
printf 'FROM wg-m-core:latest\nLABEL newer=1\n' | vps docker build -q -t wg-m-core:latest - >/dev/null
vps sh -c 'docker save wg-m-core:latest | gzip > /opt/wg-m-core/wg-m-core.tar.gz'
yes "installing again updates it" vps sh /opt/wg-m-core/install-hub.sh
[ "$(vps docker inspect -f '{{.Image}}' wg-m-core)" = "$(vps docker image inspect -f '{{.Id}}' wg-m-core:latest)" ] && ok "to the new image" || bad "to the new image"
yes "and the PC stays connected" in_ pc curl -sf -m 2 http://10.99.0.1:8090/healthz
# On a terminal it draws the same steps.
OUT=$(on_terminal vps sh /opt/wg-m-core/install-hub.sh)
grep -q '●.*The hub is running' <<<"$OUT" && grep -q '3 of 3 connected' <<<"$OUT" && ! grep -q '==>' <<<"$OUT" && ok "on a terminal it draws the steps" || bad "on a terminal it draws the steps: $OUT"
yes "and gives the cursor back" cursor_back "$OUT"
OUT=$(NO_COLOR=1 TERM_IS=linux on_terminal vps sh /opt/wg-m-core/install-hub.sh)
grep -q 'The hub is running' <<<"$OUT" && ! LC_ALL=C grep -q $'\033\[3\|[\x80-\xff]' <<<"$OUT" && ok "without colours and signs where they are not wanted" || bad "without colours and signs where they are not wanted: $OUT"
OUT=$(on_terminal vps sh -c "cat /opt/wg-m-core/install-hub.sh | sh -s -- $P-vps v0.0.9; echo code=\$?")
grep -q '✕.*Downloading' <<<"$OUT" && grep -qi 'error\|not found\|denied' <<<"$OUT" && grep -q 'code=[1-9]' <<<"$OUT" && cursor_back "$OUT" && ok "a failed step says why and stops" || bad "a failed step says why and stops: $OUT"
yes "and leaves the hub running" vps wg-m-core health
# A hub that cannot start: here, because its key is not the one that is running.
vps sh -c 'cd /opt/wg-m-core/data && cp -p hub.key /tmp/hub.key && cat > hub.key && docker restart -t 2 wg-m-core >/dev/null' <<<"$(docker run --rm wg-m-core-e2e-client wg genkey)"
T=$SECONDS; OUT=$(on_terminal vps sh /opt/wg-m-core/install-hub.sh); T=$((SECONDS - T))
grep -q 'did not become ready: .*another hub key' <<<"$OUT" && cursor_back "$OUT" && [ $T -lt 45 ] && ok "a hub that cannot start says why, soon" || bad "a hub that cannot start says why, soon ($T s): $OUT"
vps wg-m-core status | grep -q 'problem .*another hub key' && ok "and so does its status" || bad "and so does its status"
vps sh -c 'cat /tmp/hub.key > /opt/wg-m-core/data/hub.key && docker restart -t 2 wg-m-core >/dev/null'
within 20 "and works again with its own key" vps wg-m-core health
# The published way: piped into sh, with the image coming from a registry.
vps docker tag wg-m-core:latest ghcr.io/kadi1m/wg-m-core:0.0.1
vps sh -c 'printf "#!/bin/sh\n[ \"\$1\" = pull ] && exit 0\n[ \"\$RUNS\$4\" = v0.0.2version ] && echo wg-m-core v0.0.2 && exit 0\nexec /usr/local/bin/docker \"\$@\"\n" > /tmp/docker; chmod +x /tmp/docker' # nothing is published yet
yes "the piped installer moves to a published version" vps sh -c "export PATH=/tmp:\$PATH; cat /opt/wg-m-core/install-hub.sh | sh -s -- $P-vps v0.0.1"
vps grep -qx 'WGMCORE_IMAGE=ghcr.io/kadi1m/wg-m-core:0.0.1' /opt/wg-m-core/.env && ok "and remembers it" || bad "and remembers it"
yes "with the PC still connected" in_ pc curl -sf -m 2 http://10.99.0.1:8090/healthz
# `wg-m-core update` on the hub, with GitHub played by a script.
vps docker tag wg-m-core:latest ghcr.io/kadi1m/wg-m-core:0.0.2
vps sh -c 'cat > /tmp/curl; chmod +x /tmp/curl' <<'END'
#!/bin/sh
[ -z "$OFFLINE" ] || exit 6
for a; do last=$a; done
case "$last" in
  */releases/latest) printf '%s' "https://github.com/kadi1m/wg-m-core/releases/tag/${LATEST:-v0.0.2}" ;;
  */install-hub.sh) while [ "$1" != -o ]; do shift; done; cp /opt/wg-m-core/install-hub.sh "$2" ;;
  *) exit 22 ;;
esac
END
KEY=$(vps wg-m-core status | grep 'public key'); update() { vps env PATH="/tmp:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin" "$@" 2>&1; }
OUT=$(update wg-m-core update); vps grep -qx 'WGMCORE_IMAGE=ghcr.io/kadi1m/wg-m-core:0.0.2' /opt/wg-m-core/.env && grep -q 'hub, ready' <<<"$OUT" && ok "the hub updates itself with one command" || bad "the hub updates itself with one command: $OUT"
[ "$(vps wg-m-core status | grep 'public key')" = "$KEY" ] && ok "and keeps its key" || bad "and keeps its key"
yes "with the PC still connected" in_ pc curl -sf -m 2 http://10.99.0.1:8090/healthz
update wg-m-core update v0.0.1 >/dev/null; vps grep -qx 'WGMCORE_IMAGE=ghcr.io/kadi1m/wg-m-core:0.0.1' /opt/wg-m-core/.env && ok "or to a certain version" || bad "or to a certain version"
grep -q 'already up to date: v0.0.2' <<<"$(update RUNS=v0.0.2 wg-m-core update)" && ok "and does nothing when it has the newest" || bad "and does nothing when it has the newest"
OUT=$(update OFFLINE=1 wg-m-core update) && bad "says so without internet" || { grep -q 'cannot reach GitHub' <<<"$OUT" && ok "says so without internet" || bad "says so without internet: $OUT"; }
no "refuses what is not a version" update wg-m-core update --older
[ -z "$(vps sh -c 'ls -d /tmp/tmp.* 2>/dev/null')" ] && ok "and leaves nothing in /tmp" || bad "and leaves nothing in /tmp"
# The command from the docs, as it is written there.
vps sh -c 'printf "#!/bin/sh\nexec \"\$@\"\n" > /usr/local/bin/sudo; chmod +x /usr/local/bin/sudo'
yes "the documented way to change a setting" vps sh -c "$(doc settings 'sed -i' SETTING=WGMCORE_API_PORT VALUE=9000)"
yes "takes effect, with the PC still connected" within 10 "the API is on its new port" in_ pc curl -sf -m 2 http://10.99.0.1:9000/healthz
yes "and can be changed back" vps sh -c "$(doc settings 'sed -i' SETTING=WGMCORE_API_PORT VALUE=8090)"
yes "without a second line for it" vps sh -c '[ "$(grep -c ^WGMCORE_API_PORT= /opt/wg-m-core/.env)" = 1 ]'

yes "compose down leaves the PC connected" sh -c "docker exec -w /opt/wg-m-core $P-vps docker compose -f hub.compose.yml down && docker exec $P-pc ping -c1 -W2 10.99.0.1"
yes "the documented removal works" vps sh -c 'cd /opt/wg-m-core && docker compose -f hub.compose.yml run --rm wg-m-core down && ! ip link show wg-m-core'
finish
