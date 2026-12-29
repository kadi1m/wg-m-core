#!/usr/bin/env bash
# A connection between machines needs two things: the hub allows the pair, and
# the machine at the other end has opened the port.
PART=rules; . "$(dirname "$0")/lib.sh"
HUB_NAME="$P-hub"; HUB_ARGS="--sysctl net.ipv4.ip_forward=1"
start_hub
within 20 "hub is ready" hub health
for n in web db cache; do node $n "$(hub device add $n --kind node 2>/dev/null | join_of)"; done
hub device add phone 2>/dev/null | device phone
WEB=10.99.0.10 DB=10.99.0.11 CACHE=10.99.0.12 PHONE=10.99.0.13
listen db 5432; listen db 22; listen cache 6379; listen web 80; listen phone 80
docker run -d --name "$P-dns" --network "container:$P-db" wg-m-core-e2e-client socat UDP-LISTEN:53,fork EXEC:cat >/dev/null
udp() { [ "$(in_ "$1" sh -c "echo hi | nc -u -w 2 $2 $3" 2>/dev/null)" = hi ]; }
on() { local m=$1; shift; in_ "$m" wg-m-core "$@"; }
within 25 "machines are connected" sh -c "for n in web db cache; do docker exec $P-\$n wg-m-core health || exit 1; done"

no "a new machine is closed, to the owner's phone too" reach phone $DB 5432
yes "db opens 5432 and 53/udp" on db open 5432,53/udp
yes "the owner's phone gets in" reach phone $DB 5432
no "but not on other ports" reach phone $DB 22
no "other machines do not: the hub has not allowed it" reach web $DB 5432
no "not even for a ping" in_ web ping -c1 -W2 $DB

yes "the hub allows web to reach db" hub allow web db
yes "web reaches the open port" reach web $DB 5432
yes "and the open UDP port" udp web $DB 53
no "but not a closed one" reach web $DB 22
yes "web opens 80" on web open 80
no "db still may not reach web" reach db $WEB 80
no "and cache may not reach db" reach cache $DB 5432
no "ports cannot be opened from the hub" hub open db 22
no "nor from another machine" on web open db 22

watch_open() { # NAME COMMAND...: does it cut a connection that is in use?
  local name=$1; shift
  in_ web sh -c "(while :; do echo x; sleep 0.2; done) | nc $DB 5432" > "/tmp/$P.open" 2>/dev/null &
  sleep 2; "$@" >/dev/null; sleep 1
  local a b; a=$(wc -l < "/tmp/$P.open"); sleep 2; b=$(wc -l < "/tmp/$P.open")
  [ "$a" -gt 0 ] && [ "$a" = "$b" ] && ok "$name" || bad "$name ($a, $b)"
  rm -f "/tmp/$P.open"
}
watch_open "closing the port cuts the open connection" on db close 5432
yes "and leaves the other port open" udp web $DB 53
on db open 5432 >/dev/null
watch_open "so does deny on the hub" hub deny web db

# A port that the machine itself sends on to another one.
docker run --rm --network "container:$P-db" --cap-add NET_ADMIN wg-m-core-e2e-client iptables -t nat -A PREROUTING -i wg-m-core -p tcp --dport 8000 -j REDIRECT --to-ports 5432
hub allow web db >/dev/null
[ "$(in_ web sh -c "echo hi | nc -w 2 $DB 8000" 2>/dev/null)" = hi ] && ok "a redirected port answers" || bad "a redirected port answers"
# The owner's phone is not bound by rules, but its answers to a machine are.
streamer phone 5003; hub allow web phone >/dev/null; sleep 1
stream_ends "deny ends a stream from the owner's phone" $PHONE 5003 hub deny web phone

# A stream that only flows back, such as video, never notices by itself.
streamer db 5001; streamer hub 5002
on db open 5001/udp >/dev/null; hub allow web db >/dev/null; hub open 5002/udp >/dev/null; hub allow web hub >/dev/null; sleep 1
stream_ends "deny ends a running UDP stream" $DB 5001 hub deny web db
hub allow web db >/dev/null
stream_ends "so does closing the port on the machine" $DB 5001 on db close 5001/udp
stream_ends "deny ends one from the hub" 10.99.0.1 5002 hub deny web hub
hub allow web hub >/dev/null
stream_ends "so does closing the port on the hub" 10.99.0.1 5002 hub close 5002/udp
hub deny web hub >/dev/null; hub deny web db >/dev/null

on db open all >/dev/null; on cache open 6379 >/dev/null
yes "allow all" hub allow all
yes "every machine reaches what is open on the others" sh -c "docker exec $P-cache nc -z -w 2 $DB 22 && docker exec $P-web nc -z -w 2 $CACHE 6379 && docker exec $P-db nc -z -w 2 $WEB 80"
no "but not the owner's phone" reach web $PHONE 80
hub open 22 >/dev/null; docker run -d --name "$P-hubssh" --network "container:$P-hub" wg-m-core-e2e-client nc -lk -p 22 -e cat >/dev/null
no "nor the hub" reach web 10.99.0.1 22
hub allow web hub >/dev/null
yes "until that is allowed too" reach web 10.99.0.1 22
hub allow web db >/dev/null
hub deny web db | grep -q 'still allowed by the rule for all to all' && ok "deny warns when a wider rule remains" || bad "deny warns when a wider rule remains"
yes "deny all" hub deny all
no "closes it again" reach web $CACHE 6379

hub allow all db >/dev/null
node late "$(hub device add late --kind node 2>/dev/null | join_of)"
within 25 "a rule for all covers a new machine" reach late $DB 5432
hub device revoke db >/dev/null
hub rules | grep -qw db && bad "a revoked machine takes its rules along" || ok "a revoked machine takes its rules along"
hub allow web cache >/dev/null; docker restart -t 3 "$P-hub" >/dev/null
within 45 "rules survive a restart of the hub" reach web $CACHE 6379
finish
