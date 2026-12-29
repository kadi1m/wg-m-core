#!/usr/bin/env bash
# Containers next to the hub: published ports, trusted interfaces, and an app
# that joins through a sidecar.
PART=published; . "$(dirname "$0")/lib.sh"
HUB_NAME="$P-hub"
HUB_ARGS="--sysctl net.ipv4.ip_forward=1 -e WGMCORE_TRUSTED_INTERFACES=br-test*,docker0"
start_hub
within 20 "hub is ready (with a wildcard interface)" hub health

# A database "container" behind a bridge on the hub, published on its VPN address.
docker run -d --name "$P-db" --network "container:$P-hub" --privileged wg-m-core-e2e-client sh -ec '
  ip netns add db; ip link add br-test1 type veth peer name eth0 netns db
  ip addr add 172.30.99.1/24 dev br-test1; ip link set br-test1 up
  ip -n db addr add 172.30.99.2/24 dev eth0; ip -n db link set eth0 up; ip -n db link set lo up
  ip -n db route add default via 172.30.99.1
  iptables -t nat -A POSTROUTING -s 172.30.99.0/24 ! -o br-test1 -j MASQUERADE # as Docker does
  iptables -t nat -A PREROUTING -d 10.99.0.1 -p tcp --dport 5432 -j DNAT --to 172.30.99.2:9999
  exec ip netns exec db nc -lk -p 9999 -e cat' >/dev/null
hub open 5432 >/dev/null
hub device add dev --kind node 2>/dev/null > /tmp/$P.j; hub allow dev hub >/dev/null; OPEN=80 node dev "$(join_of < /tmp/$P.j)"
hub device add other --kind node 2>/dev/null > /tmp/$P.j; node other "$(join_of < /tmp/$P.j)"; rm -f /tmp/$P.j
within 25 "both nodes are connected" sh -c "docker exec $P-dev wg-m-core health && docker exec $P-other wg-m-core health"
within 10 "a published container port works once allowed" reach dev 10.99.0.1 5432
no "and not without" reach other 10.99.0.1 5432
# A device that edits its own config to send more through the tunnel.
hub device add sly --product evil 2>/dev/null | sed 's|^AllowedIPs = .*|&, 172.30.99.0/24|' | device sly
hub device add owner 2>/dev/null | sed 's|^AllowedIPs = .*|&, 172.30.99.0/24|' | device owner
within 10 "the owner reaches a container's own address" reach owner 172.30.99.2 9999
yes "a product's device is connected" in_ sly curl -sf -m 2 http://10.99.0.1:8090/healthz
no "but does not reach a container's own address" reach sly 172.30.99.2 9999

listen dev 80
inner() { docker exec "$P-db" ip netns exec db "$@"; }
docker run -d --name "$P-out" --network "$P-net" --cap-add NET_ADMIN wg-m-core-e2e-client >/dev/null
in_ out ip route add 10.99.0.1/32 via "$(ip_of hub)"
no "a published port on the VPN address is closed to the outside" reach out 10.99.0.1 5432
yes "a trusted container reaches the API" inner curl -sf -m 2 http://10.99.0.1:8090/healthz
yes "a trusted container reaches a node" inner nc -z -w 2 10.99.0.10 80

# An app on the VPN through the real sidecar compose file.
printf 'networks: { default: { external: true, name: %s-net } }\n' "$P" > "test/.$P.yml"
APP_JOIN=$(hub device add app --kind node --address 10.99.0.5 2>/dev/null | join_of)
compose() { WGMCORE_IMAGE=wg-m-core:e2e WGMCORE_JOIN="$APP_JOIN" docker compose -p "$P-app" -f deploy/sidecar.compose.yml -f "test/.$P.yml" "$@"; }
yes "the sidecar compose file starts" compose up -d
rm -f "test/.$P.yml"
within 20 "owner reaches the app through its sidecar" in_ owner curl -sf -m 2 http://10.99.0.5/
no "the app cannot change the tunnel" docker exec "$P-app-app-1" ip link set wg-m-core down
finish
