# Security

wg-m-core sets up tunnels and firewall rules and, while an invite is open, answers on a public port. **It has not been audited by anybody independent.** Keep that in mind before you put it in front of something that matters.

## Reporting a problem

Please do not open a public issue. Use **Security → Report a vulnerability** on this repository, which only the maintainer can see. Say which version you run (`wg-m-core version`) and how to reproduce it. This is maintained by one person: expect a first answer within a week.

Fixes go into the newest release only.

## What it protects, and how

- **Traffic** is encrypted by WireGuard in the Linux kernel. This project does not contain its own ciphers.
- **Joining**: an invite code has 256 random bits, works a set number of times and expires. The hub stores only its hash. The pasted line holds the fingerprint of the hub's certificate, so a machine never talks to another server. The machine makes its own private key and does not send it.
- **Access**: a connection between machines needs a rule on the hub and an open port on the machine. Each side enforces its own half.
- **Reports** from a machine about itself are signed with a secret that comes from its WireGuard key and the hub's, so other programs and users on that machine cannot speak for it.
- **Updates** come from your hub, only through the tunnel, and are checked against the hub's SHA-256.
- **API keys** have 256 random bits, are stored as hashes and only work over the VPN.

## What it does not protect against

- **Somebody who controls the hub** can add devices, allow connections, read what machines send each other through it, and offer a changed program to machines that run `update`. They cannot open ports on a machine, unless it has `trust-master on` or runs such an update. Use SSH, TLS and passwords inside the VPN as you would outside it.
- **Root on a joined machine** has that machine's access until you revoke it.
- **Reloading the firewall** on a machine with `flush ruleset` also removes this project's table. It is put back within 15 seconds. If the service is stopped, it stays away until the service runs again.
- **Containers you trust**: `WGMCORE_TRUSTED_INTERFACES` gives everything on those Docker networks the same access as your own PC.
- **The join line in the wrong hands**, before it is used. Cancel it with `wg-m-core invite cancel`.
