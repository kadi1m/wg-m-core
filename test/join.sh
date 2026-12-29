#!/usr/bin/env bash
# The line from `wg-m-core invite`, pasted on fresh Ubuntu servers.
PART=join; . "$(dirname "$0")/lib.sh"
HUB_NAME="$P-hub"; HUB_ARGS="--sysctl net.ipv4.ip_forward=1"
start_hub & machine m1 East-01.lan & machine m2 web & machine m3 web & wait
within 20 "hub is ready" hub health
in_ m1 ufw --force enable >/dev/null 2>&1
page() { in_ m1 curl -sk -m 3 -o /dev/null "https://$P-hub:51821/"; }

no "the join page is closed without an invite" page
L=$(line)
yes "and open with one" page
yes "a wrong pin stops everything" sh -c 'echo "$1" | grep -q "does not match pinned"' - "$(paste m1 "$(echo "$L" | sed 's|sha256//....|sha256//AAAA|')" 2>&1)"
no "and leaves nothing behind" in_ m1 test -e /usr/local/bin/wg-m-core
no "a wrong code is refused" paste m1 "${L}x"
OUT=$(paste m1 "$L" 2>&1)
echo "$OUT" | grep -q 'connected: this machine is east-01, at 10.99.0.10' && ok "one line joins and names the machine" || bad "one line joins and names the machine: $OUT"
yes "the new machine reaches the hub" api_ok m1
no "the same line does not work on another machine" paste m2 "$L"
no "the same line again is refused" paste m1 "$L"
in_ m3 sh -c 'printf "#!/bin/sh\n" > /usr/local/bin/wg-m-core'
no "the hub itself is not joined to itself" paste m3 "$(line)"
in_ m3 rm /usr/local/bin/wg-m-core
yes "and does not disturb the connection" api_ok m1

L=$(line --uses 2)
paste m2 "$L" > "/tmp/$P.2" 2>&1 & paste m3 "$L" > "/tmp/$P.3" 2>&1 & wait
grep -hq 'machine is web,' /tmp/$P.[23] && grep -hq 'machine is web-2,' /tmp/$P.[23] && ok "one line joins two machines at once" || bad "one line joins two machines at once: $(cat /tmp/$P.[23])"
rm -f /tmp/$P.[23]
in_ m1 sh -c 'nc -lk -p 80 >/dev/null 2>&1 &'
M1=$(docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "$P-m1")
to_m1() { in_ m2 nc -z -w 2 10.99.0.10 80; }
no "machines do not reach each other by default" to_m1
hub allow all east-01 >/dev/null
no "nor when only the hub allows it" to_m1
yes "the machine opens a port" in_ m1 wg-m-core open 80
yes "and now they do, through ufw" to_m1
no "ufw still blocks the outside" in_ m2 nc -z -w 2 "$M1" 80
[ "$(in_ m1 stat -c %a /etc/wg-m-core/node.env)" = 600 ] && ok "the key file is private" || bad "the key file is private"
no "the join key is not left behind" in_ m1 test -e /etc/wg-m-core/pending

docker restart -t 5 "$P-m1" >/dev/null
within 40 "a rebooted machine reconnects by itself" api_ok m1
in_ m1 wg-m-core ports | grep -q "this machine: 80" && ok "and remembers its ports" || bad "and remembers its ports"
[ "$(docker logs "$P-hub" 2>&1 | grep -cF "${L##* }")" = 0 ] && ok "no codes in the log" || bad "no codes in the log"
finish
