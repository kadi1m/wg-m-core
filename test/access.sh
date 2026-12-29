#!/usr/bin/env bash
# What the owner's devices, nodes and outsiders reach.
PART=access; . "$(dirname "$0")/lib.sh"
HUB_NAME="$P-hub"
HUB_ARGS="--sysctl net.ipv4.ip_forward=1"
start_hub
within 20 "hub is ready" hub health

hub device add phone 2>/dev/null | device phone
EAST=$(hub device add east --kind node --address 10.99.0.2 2>/dev/null | join_of)
OPEN=80 node east "$EAST"
hub device add laptop 2>/dev/null | device laptop
listen hub 5432; listen hub 22; listen east 80; listen phone 80

within 20 "owner's phone reaches the API" in_ phone curl -sf -m 2 http://10.99.0.1:8090/healthz
yes "owner's phone reaches a hub port" reach phone 10.99.0.1 5432
within 20 "owner's phone reaches a node" reach phone 10.99.0.2 80
within 20 "node says it is connected" in_ east wg-m-core health
yes "phone can ping the hub" in_ phone ping -c1 -W2 10.99.0.1
no "owner's node does not reach a hub port" in_ east nc -z -w 2 10.99.0.1 5432
yes "owner's laptop reaches the phone" reach laptop 10.99.0.10 80
no "a node does not" reach east 10.99.0.10 80

# Someone on the same outside network as the hub, pointing the VPN range at it.
docker run -d --name "$P-out" --network "$P-net" --cap-add NET_ADMIN wg-m-core-e2e-client >/dev/null
HUB_IP=$(ip_of hub)
in_ out ip route add 10.99.0.0/24 via "$HUB_IP"
in_ out ip route add 10.99.0.2/32 via "$(ip_of east)"
docker run -d --name "$P-only" --network "container:$P-hub" wg-m-core-e2e-client socat TCP-LISTEN:7000,bind=10.99.0.1,fork EXEC:cat >/dev/null
no "an outsider does not reach the API" in_ out curl -sf -m 2 http://10.99.0.1:8090/healthz
no "an outsider does not reach the API on the public address" in_ out curl -sf -m 2 "http://$HUB_IP:8090/healthz"
no "an outsider does not reach a node" reach out 10.99.0.2 80
yes "a service on the hub's VPN address answers the VPN" reach phone 10.99.0.1 7000
no "but not the network outside" reach out 10.99.0.1 7000

hub device revoke laptop >/dev/null
no "a revoked device is cut off" in_ laptop curl -sf -m 2 http://10.99.0.1:8090/healthz
hub device rotate phone >/dev/null 2>&1
no "the old key stops working after a rotate" in_ phone curl -sf -m 2 http://10.99.0.1:8090/healthz
finish
