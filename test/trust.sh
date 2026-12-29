#!/usr/bin/env bash
# `wg-m-core trust-master on`: a machine lets the hub open and close its ports.
PART=trust; . "$(dirname "$0")/lib.sh"
HUB_NAME="$P-hub"; HUB_ARGS="--sysctl net.ipv4.ip_forward=1"
start_hub & machine m1 web & machine m2 db & wait
within 20 "hub is ready" hub health
L=$(line --open 80 --trust-master)
echo "$L" | grep -q -- "--open 80 --trust-master'" && ok "the line shows what the machine agrees to" || bad "the line shows what the machine agrees to"
OUT=$(paste m1 "$L" 2>&1)
echo "$OUT" | grep -q 'the hub may open and close its ports' && ok "joins and trusts the hub in one go" || bad "joins and trusts the hub in one go: $OUT"
yes "a machine that did not agree joins too" paste m2 "$(line)"
hub device add phone 2>/dev/null | device phone
for m in m1 m2; do in_ $m sh -c 'for p in 80 22 443; do nc -lk -p $p >/dev/null 2>&1 & done'; done
yes "the port from the line is open" reach phone 10.99.0.10 80
no "another is not" reach phone 10.99.0.10 443

T=$SECONDS
hub open web 443 | grep -q 'open to the VPN on web: 80, 443' && ok "the hub opens a port" || bad "the hub opens a port"
[ $((SECONDS - T)) -le 3 ] && ok "at once" || bad "at once ($((SECONDS - T))s)"
yes "and it works" reach phone 10.99.0.10 443
# Some other program on the machine, without root, speaking for it.
FAKE='{"version":"v1","open":["9"],"trust_master":true}'
as_nobody() { in_ m1 setpriv --reuid 65534 --regid 65534 --clear-groups "$@"; }
[ "$(as_nobody curl -s -m 5 -o /dev/null -w '%{http_code}' -d "$FAKE" http://10.99.0.1:8090/v1/self)" = 401 ] && ok "another program there cannot report for the machine" || bad "another program there cannot report for the machine"
in_ m1 sh -c "setpriv --reuid 65534 --regid 65534 --clear-groups sh -c 'while :; do curl -s -m 5 -d \"\$1\" http://10.99.0.1:8090/v1/self; sleep 0.2; done' - '$FAKE' >/dev/null 2>&1 &"
sleep 2
hub device list | grep -E '^web ' | grep -q '80,443 *yes' && ok "nor change what the hub shows" || bad "nor change what the hub shows: $(hub device list)"
yes "the hub closes one that the machine opened" hub close web 80
no "and that works" reach phone 10.99.0.10 80
hub device list | grep -E '^web ' | grep -q '443 *yes' && ok "the device list shows it" || bad "the device list shows it: $(hub device list)"

hub open db 22 2>&1 | grep -q 'trust-master on' && ok "a machine that did not agree is left alone, with a hint" || bad "a machine that did not agree is left alone, with a hint"
no "and stays closed" reach phone 10.99.0.11 22
yes "it can agree later" in_ m2 wg-m-core trust-master on
within 5 "then the hub can open it" hub open db 22
yes "and it works" reach phone 10.99.0.11 22

yes "the machine takes it back" in_ m2 wg-m-core trust-master off
no "and the hub can no longer change it" hub close db 22
yes "what was open stays open" reach phone 10.99.0.11 22
docker restart -t 5 "$P-hub" "$P-m1" >/dev/null
within 60 "trust survives a restart" hub open web 22
in_ m1 wg-m-core ports | grep -q ': 22, 443' && ok "and so do the ports" || bad "and so do the ports: $(in_ m1 wg-m-core ports)"

# The same program, trying to use up what the hub grants this address.
in_ m1 sh -c "echo 'while :; do curl -s -m 5 -o /dev/null http://10.99.0.1:8090/healthz http://10.99.0.1:8090/readyz; done' > /tmp/flood; echo 'exec 3<>/dev/tcp/10.99.0.1/8090; sleep 9' > /tmp/hold
  for i in 1 2 3 4; do setpriv --reuid 65534 --regid 65534 --clear-groups sh /tmp/flood >/dev/null 2>&1 & done
  setpriv --reuid 65534 --regid 65534 --clear-groups bash -c 'while :; do for i in \$(seq 80); do bash /tmp/hold & done; sleep 8; done' >/dev/null 2>&1 &"
sleep 3
yes "a flood from the machine does not stop the hub from closing a port" hub close web 443
yes "nor the machine from updating" in_ m1 wg-m-core update
docker restart -t 3 "$P-hub" >/dev/null
within 45 "nor from reporting again after a restart" hub open web 443
in_ m1 pkill -u 65534
finish
