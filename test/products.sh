#!/usr/bin/env bash
# API keys: each product manages and reaches only its own devices.
PART=products; . "$(dirname "$0")/lib.sh"
HUB_NAME="$P-hub"
HUB_ARGS="--sysctl net.ipv4.ip_forward=1"
start_hub
within 20 "hub is ready" hub health
hub device add phone 2>/dev/null | device phone
hub device add east --kind node --address 10.99.0.2 2>/dev/null | join_of > "/tmp/$P.j"; OPEN=80 node east "$(cat "/tmp/$P.j")"; rm -f "/tmp/$P.j"
KEY_A=$(hub key add alpha main 2>/dev/null)
KEY_B=$(hub key add beta main 2>/dev/null)
listen hub 5432; listen hub 22; listen east 80
within 20 "owner reaches the API and the node" sh -c "docker exec $P-phone curl -sf -m 2 http://10.99.0.1:8090/healthz && docker exec $P-phone nc -z -w 2 10.99.0.2 80"

api() { local k=$1 m=$2 p=$3; shift 3; in_ phone curl -s -m 5 -X "$m" -H "Authorization: Bearer $k" "http://10.99.0.1:8090$p" "$@"; }
code() { api "$@" -o /dev/null -w '%{http_code}'; }
field() { sed -n "s/.*\"$1\":\"\([^\"]*\)\".*/\1/p"; }
A_SRV=$(api "$KEY_A" POST /v1/devices -d '{"name":"srv","kind":"node"}')
A_DEV=$(api "$KEY_A" POST /v1/devices -d '{"name":"dev"}')
B_SRV=$(api "$KEY_B" POST /v1/devices -d '{"name":"srv","kind":"node"}')
OPEN=80 node asrv "$(echo "$A_SRV" | field join)"
OPEN=80 node bsrv "$(echo "$B_SRV" | field join)"
echo "$A_DEV" | field config | sed 's/\\n/\n/g' | device adev
listen asrv 80; listen bsrv 80
within 20 "alpha's node is connected" in_ asrv wg-m-core health
no "alpha's device does not reach alpha's node before a rule" reach adev 10.99.0.11 80
[ "$(code "$KEY_A" POST /v1/rules -d '{"action":"allow","from":"all","to":"all"}')" = 200 ] && ok "alpha opens its own machines" || bad "alpha opens its own machines"
within 5 "alpha's device reaches alpha's node" reach adev 10.99.0.11 80
[ "$(code "$KEY_A" POST /v1/rules -d '{"action":"allow","from":"dev","to":"hub"}')" = 403 ] && ok "alpha cannot open the hub" || bad "alpha cannot open the hub"
within 20 "beta's node is connected" in_ bsrv wg-m-core health
yes "owner reaches beta's node" reach phone 10.99.0.13 80
no "alpha's device does not reach beta's node" reach adev 10.99.0.13 80
no "alpha's device does not reach the owner's node" reach adev 10.99.0.2 80
no "alpha's device does not reach SSH on the hub" reach adev 10.99.0.1 22
yes "alpha's device reaches the API" in_ adev curl -sf -m 2 http://10.99.0.1:8090/healthz
B_ID=$(echo "$B_SRV" | field id)
[ "$(code "$KEY_A" DELETE "/v1/devices/$B_ID")" = 404 ] && ok "alpha cannot delete beta's node" || bad "alpha cannot delete beta's node"
[ "$(code nokey GET /v1/devices)" = 401 ] && ok "no key, no list" || bad "no key, no list"
[ "$(code "$KEY_A" GET /v1/keys)" = 404 ] && ok "keys cannot be managed over the network" || bad "keys cannot be managed over the network"

# Hub ports: granted, then taken away under an open connection.
hub open 5432 >/dev/null
no "a port open on the hub is not open to everybody" reach adev 10.99.0.1 5432
hub allow alpha/dev hub >/dev/null
yes "alpha's device reaches the granted port" reach adev 10.99.0.1 5432
no "but still not SSH" reach adev 10.99.0.1 22
in_ adev bash -c 'exec 3<>/dev/tcp/10.99.0.1/5432; for i in $(seq 40); do echo $i >&3; read -t 1 -u 3 x && echo $x; sleep 0.2; done' > "/tmp/$P.open" 2>/dev/null &
sleep 2
hub deny alpha/dev hub >/dev/null
sleep 1; before=$(wc -l < "/tmp/$P.open"); sleep 3; after=$(wc -l < "/tmp/$P.open")
[ "$before" -gt 0 ] && [ "$before" = "$after" ] && ok "taking access away cuts open connections" || bad "taking access away cuts open connections ($before, $after)"
rm -f "/tmp/$P.open"

# A product that sends changes as fast as it can, and its owner who has enough.
docker run -d --name "$P-flood" --network "container:$P-adev" wg-m-core-e2e-client bash -c "
  one() { while :; do curl -s -m 20 -o /dev/null -X POST -H 'Authorization: Bearer $KEY_A' -d '{\"action\":\"'\$1'\",\"from\":\"all\",\"to\":\"all\"}' http://10.99.0.1:8090/v1/rules; done; }
  for i in \$(seq 100); do one allow & one deny & done; wait" >/dev/null
sleep 4
T=$(date +%s%N); hub device list >/dev/null; A=$(((  $(date +%s%N) - T) / 1000000))
[ $A -lt 3000 ] && ok "a flood of changes does not lock the owner out" || bad "a flood of changes does not lock the owner out ($A ms)"
[ "$(code "$KEY_B" GET /v1/devices)" = 200 ] && ok "nor other products" || bad "nor other products"
ID=$(hub key list | awk '$2=="alpha"{print $1}')
T=$(date +%s%N); hub key revoke "$ID" >/dev/null; A=$(((  $(date +%s%N) - T) / 1000000))
[ $A -lt 3000 ] && ok "the key is revoked at once" || bad "the key is revoked at once ($A ms)"
N=$(docker exec "$P-hub" sh -c 'grep -c rule. /data/audit.log'); sleep 3
[ "$N" -gt 5 ] && [ "$(docker exec "$P-hub" sh -c 'grep -c rule. /data/audit.log')" = "$N" ] && ok "and nothing it sent happens after that" || bad "and nothing it sent happens after that"
docker rm -f "$P-flood" >/dev/null

# A product that starts a change and never finishes sending it.
KEY_C=$(hub key add gamma main 2>/dev/null)
docker run -d --name "$P-slow" --network "container:$P-adev" wg-m-core-e2e-client bash -c "
  half() { exec 3<>/dev/tcp/10.99.0.1/8090; printf 'POST /v1/rules HTTP/1.1\r\nHost: x\r\nAuthorization: Bearer $KEY_C\r\nContent-Length: 50\r\n\r\n{' >&3; sleep 9; }
  while :; do (half) & sleep 1; done" >/dev/null
sleep 3
T=$(date +%s%N); C=$(code "$KEY_B" POST /v1/rules -d '{"action":"allow","from":"all","to":"all"}'); A=$(((  $(date +%s%N) - T) / 1000000))
[ "$C" = 200 ] && [ $A -lt 2000 ] && ok "a slow product does not hold up the others" || bad "a slow product does not hold up the others ($C, $A ms)"
docker rm -f "$P-slow" >/dev/null

[ "$(docker logs "$P-hub" 2>&1 | grep -cE 'wgk_live_|wgj1_|PrivateKey')" = 0 ] && ok "no secrets in the log" || bad "no secrets in the log"
finish
