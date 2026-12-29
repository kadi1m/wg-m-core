#!/usr/bin/env bash
# Setting a machine up again, leaving, and invites across a hub restart.
PART=rejoin; . "$(dirname "$0")/lib.sh"
HUB_NAME="$P-hub"; HUB_ARGS="--sysctl net.ipv4.ip_forward=1"
start_hub & machine m1 db & machine m2 fresh & wait
within 20 "hub is ready" hub health
yes "joins with a name and address" paste m1 "$(line db --address 10.99.0.5)"
hub open 5432 >/dev/null; hub allow db hub >/dev/null
listen hub 5432
yes "and reaches a port on the hub" in_ m1 nc -z -w 3 10.99.0.1 5432
no "a taken name is refused on the hub" hub invite db

L=$(line db --replace)
docker restart -t 3 "$P-hub" >/dev/null; within 20 "hub is ready after a restart" hub health
within 10 "an open invite survives the restart" in_ m2 curl -sk -m 2 "https://$P-hub:51821/"
OUT=$(paste m2 "$L" 2>&1)
echo "$OUT" | grep -q 'connected: this machine is db, at 10.99.0.5' && ok "a new machine takes over the name and address" || bad "a new machine takes over the name and address: $OUT"
yes "with its rules" sh -c "docker rm -f $P-listen-hub-5432; docker run -d --name $P-listen-hub-5432 --network container:$P-hub wg-m-core-e2e-client nc -lk -p 5432 -e cat; sleep 1; docker exec $P-m2 nc -z -w 3 10.99.0.1 5432"
no "and the old machine is out" api_ok m1

yes "the old machine joins again under a new name" paste m1 "$(line db-old)"
yes "and is connected" api_ok m1
yes "leave works" in_ m1 wg-m-core leave
no "leave removed the interface" in_ m1 ip link show wg-m-core
no "and the firewall table" in_ m1 nft list table inet wgmcore
no "leave removed the service and files" in_ m1 sh -c 'ls -d /etc/wg-m-core /var/lib/wg-m-core /usr/local/bin/wg-m-core /etc/systemd/system/wg-m-core.service | grep .'
in_ m1 ip link add dummy0 type dummy; in_ m1 ip addr add 10.99.0.77/25 dev dummy0; in_ m1 ip link set dummy0 up
no "a machine whose own network overlaps is left alone" paste m1 "$(line clash)"
no "with no service started" in_ m1 systemctl is-active wg-m-core

line --hours 2 >/dev/null
for i in $(hub invite list | awk '/^i_/{print $1}'); do hub invite cancel "$i" >/dev/null; done
within 5 "cancelling the last invite closes the page" sh -c "! docker exec $P-m2 curl -sk -m 2 -o /dev/null https://$P-hub:51821/"
finish
