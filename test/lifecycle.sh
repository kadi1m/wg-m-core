#!/usr/bin/env bash
# A hub in host mode: the network outlives the container, as it does with
# network_mode: host. "$P-host" stands in for the machine.
PART=lifecycle; . "$(dirname "$0")/lib.sh"
HUB_NAME="$P-host"
docker run -d --name "$P-host" --network "$P-net" --cap-add NET_ADMIN --sysctl net.ipv4.ip_forward=1 wg-m-core-e2e-client >/dev/null
# The machine drops everything by default, like ufw does.
in_ host sh -c 'iptables -P INPUT DROP; iptables -P FORWARD DROP; iptables -A INPUT -m state --state ESTABLISHED,RELATED -j ACCEPT; iptables -A INPUT -i lo -j ACCEPT'

# Bring the key and the device from an older, hand-made hub.
HUBKEY=$(in_ host wg genkey); HUBPUB=$(echo "$HUBKEY" | in_ host wg pubkey)
PCKEY=$(in_ host wg genkey); PCPUB=$(echo "$PCKEY" | in_ host wg pubkey)
echo "$HUBKEY" | docker run --rm -i -v "$P-data:/data" --entrypoint sh wg-m-core:e2e -c 'cat > /data/hub.key'
start_hub "container:$P-host"
within 20 "hub is ready" hub health
[ "$(in_ host wg show wg-m-core public-key)" = "$HUBPUB" ] && ok "the hub kept the old key" || bad "the hub kept the old key"
hub device add windows-pc --address 10.99.0.10 --public-key "$PCPUB" >/dev/null 2>&1
printf '[Interface]\nPrivateKey = %s\nAddress = 10.99.0.10/32\n[Peer]\nPublicKey = %s\nEndpoint = %s:51821\nAllowedIPs = 10.99.0.0/24\nPersistentKeepalive = 5\n' "$PCKEY" "$HUBPUB" "$P-host" | device pc
within 20 "the PC's old config still works, through the host firewall" in_ pc curl -sf -m 2 http://10.99.0.1:8090/healthz
listen host 22
within 10 "PC reaches SSH on the machine" reach pc 10.99.0.1 22
OPEN=80 node east "$(hub device add east --kind node 2>/dev/null | join_of)"
listen east 80
within 20 "PC reaches a node through the host firewall" reach pc 10.99.0.11 80

no "a second copy on the same data refuses to start" docker run --rm --name "$P-second" --network "container:$P-host" $CAPS -e WGMCORE_ROLE=hub -e WGMCORE_ENDPOINT=x -v "$P-data:/data" wg-m-core:e2e
no "down refuses while the service runs" hub down

docker stop -t 5 "$P-hub" >/dev/null
[ "$(docker inspect -f '{{.State.ExitCode}}' "$P-hub")" = 0 ] && ok "stops cleanly" || bad "stops cleanly"
yes "service stopped: PC still reaches the machine" reach pc 10.99.0.1 22
yes "service stopped: PC still reaches the node" reach pc 10.99.0.11 80
docker start "$P-hub" >/dev/null
within 20 "service back: ready" hub health
yes "service back: PC still connected" in_ pc curl -sf -m 2 http://10.99.0.1:8090/healthz

in_ host sh -c 'ip link del wg-m-core; nft delete table inet wgmcore; iptables -D INPUT -i wg-m-core -m comment --comment wgmcore -j ACCEPT'
within 20 "interface, rules and devices come back by themselves" sh -c "docker exec $P-host sh -c 'wg show wg-m-core peers | grep -q . && nft list table inet wgmcore && iptables -S INPUT | grep -q \"i wg-m-core\"'"
within 45 "and the PC reconnects" reach pc 10.99.0.1 22

docker stop -t 5 "$P-hub" >/dev/null
down() { docker run --rm --network "container:$P-host" $CAPS -e WGMCORE_ROLE=hub -e WGMCORE_ENDPOINT=x -v "$P-data:/data" wg-m-core:e2e down; }
yes "down works once stopped" down
no "down removed the interface" in_ host ip link show wg-m-core
no "down removed the firewall table" in_ host nft list table inet wgmcore
no "down removed the host rules" sh -c "docker exec $P-host iptables -S | grep -q wgmcore"

in_ host sh -c 'ip link add wg-m-core type wireguard; wg genkey > /tmp/k; wg set wg-m-core private-key /tmp/k'
OTHER=$(in_ host wg show wg-m-core public-key)
no "down leaves someone else's interface alone" down
docker start "$P-hub" >/dev/null; sleep 3
no "not ready while the name is taken" hub health
[ "$(in_ host wg show wg-m-core public-key)" = "$OTHER" ] && ok "and does not touch it" || bad "and does not touch it"
finish
