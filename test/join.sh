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
no "a wrong code is refused" paste m1 "${L/set -- /set -- x}"
# Another user on that machine, looking at the process list all the time.
in_ m1 sh -c "setpriv --reuid 65534 --regid 65534 --clear-groups sh -c 'while :; do cat /proc/[0-9]*/cmdline 2>/dev/null | tr \"\\0\" \" \"; done' > /tmp/seen 2>/dev/null &"
OUT=$(paste m1 "sleep 1; $L" 2>&1)
in_ m1 pkill -u 65534
echo "$OUT" | grep -q 'connected: this machine is east-01, at 10.99.0.10' && ok "one line joins and names the machine" || bad "one line joins and names the machine: $OUT"
[ "$(in_ m1 grep -c 'enroll https' /tmp/seen)" -gt 0 ] && no "the code never shows in the process list" in_ m1 grep -qF "$(code_in "$L")" /tmp/seen || bad "the code never shows in the process list (nothing seen)"
yes "the new machine reaches the hub" api_ok m1
no "the same line does not work on another machine" paste m2 "$L"
no "the same line again is refused" paste m1 "$L"
in_ m3 sh -c 'printf "#!/bin/sh\n" > /usr/local/bin/wg-m-core'
no "the hub itself is not joined to itself" paste m3 "$(line)"
in_ m3 rm /usr/local/bin/wg-m-core
yes "and does not disturb the connection" api_ok m1

machine m4 drawn
in_ m4 sh -c 'cat > /root/line' <<<"$(line --open 22)"
OUT=$(on_terminal m4 sh /root/line)
grep -q '●.*Joined as drawn' <<<"$OUT" && grep -q 'Open to your network: 22' <<<"$OUT" && ! grep -q '==>' <<<"$OUT" && cursor_back "$OUT" && ok "on a terminal it draws the steps" || bad "on a terminal it draws the steps: $OUT"
OUT=$(on_terminal m4 sh /root/line)
grep -q '✕.*Joining' <<<"$OUT" && grep -q 'not valid any more' <<<"$OUT" && cursor_back "$OUT" && ok "and says what is wrong with a used line" || bad "and says what is wrong with a used line: $OUT"
yes "which does not disturb it either" api_ok m4

L=$(line --uses 2)
# One address holding on to as many connections as it can.
docker run -d --name "$P-idle" --network "$P-net" wg-m-core-e2e-client bash -c "while :; do for i in \$(seq 300); do (exec 3<>/dev/tcp/$P-hub/51821; sleep 20) & done; sleep 4; done" >/dev/null 2>&1
sleep 3; T=$(date +%s%N); page; T=$((($(date +%s%N) - T) / 1000000))
[ $T -lt 1500 ] && ok "one address cannot keep others off the join page" || bad "one address cannot keep others off the join page ($T ms)"
docker rm -f "$P-idle" >/dev/null
paste m2 "$L" > "/tmp/$P.2" 2>&1 & paste m3 "$L" > "/tmp/$P.3" 2>&1 & wait
grep -hq 'machine is web,' /tmp/$P.[23] && grep -hq 'machine is web-2,' /tmp/$P.[23] && ok "one line joins two machines at once" || bad "one line joins two machines at once: $(cat /tmp/$P.[23])"
rm -f /tmp/$P.[23]
in_ m1 sh -c 'nc -lk -p 80 >/dev/null 2>&1 &'
M1=$(ip_of m1)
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
[ "$(docker logs "$P-hub" 2>&1 | grep -cF "$(code_in "$L")")" = 0 ] && ok "no codes in the log" || bad "no codes in the log"
finish
