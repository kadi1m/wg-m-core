#!/usr/bin/env bash
# What people type: the questions of the installer, and the commands in the docs that ask for a secret.
PART=prompts; . "$(dirname "$0")/lib.sh"

docker run -d --privileged --name "$P-vps" --network "$P-net" -e DOCKER_TLS_CERTDIR= docker:29-dind --host=unix:///var/run/docker.sock >/dev/null
vps() { docker exec -i "$P-vps" "$@"; }
within 40 "the machine's Docker is up" vps docker info

# Without an address, the published one-liner asks on the terminal. Nothing is
# published yet, so it stops at the download, after saving the answer.
vps apk add -q socat bash
vps sh -c 'cat > /tmp/install.sh' < deploy/install-hub.sh
vps sh -c 'printf "#!/bin/sh\necho 203.0.113.7\n" > /tmp/curl; printf "#!/bin/sh\ncat /tmp/install.sh | PATH=/tmp:\$PATH sh\n" > /tmp/ask.sh; chmod +x /tmp/curl'
# answer TEXT: what somebody types; prints the terminal
answer() { (sleep 3; printf "$1"; sleep 2) | docker exec -i -e TERM="${TERM_IS:-dumb}" "$P-vps" timeout 25 socat -T 15 - 'EXEC:sh /tmp/ask.sh,pty,setsid,ctty,echo=0' 2>&1; }
saved() { vps cat /opt/wg-m-core/.env | grep -qx "WGMCORE_ENDPOINT=$1"; }
answer '\n' | grep -q 'address of this server \[203.0.113.7\]' && saved 203.0.113.7 && ok "asks, and Enter takes the address it found" || bad "asks, and Enter takes the address it found"
vps rm -rf /opt/wg-m-core
OUT=$(answer 'https://x.com\n10.0.0.4\nvpn.example.com\n')
echo "$OUT" | grep -q 'not an address' && echo "$OUT" | grep -q 'only works inside' && saved vpn.example.com && ok "explains a wrong answer and asks again" || bad "explains a wrong answer and asks again: $OUT"
vps rm -rf /opt/wg-m-core
OUT=$(TERM_IS=xterm-256color answer 'https://x.com\n\n')
grep -q '○.*address of this server \[203.0.113.7\]' <<<"$OUT" && grep -q '│.*not an address' <<<"$OUT" && grep -q '●.*This server is 203.0.113.7' <<<"$OUT" && saved 203.0.113.7 && ok "asks on the wire when it draws" || bad "asks on the wire when it draws: $OUT"
vps rm -rf /opt/wg-m-core
# Ctrl+C during a download that takes forever
vps sh -c 'printf "#!/bin/sh\n[ \"\$1\" = pull ] && exec sleep 77\nexec /usr/local/bin/docker \"\$@\"\n" > /tmp/docker; chmod +x /tmp/docker'
OUT=$( (sleep 2; printf '\n'; sleep 2; printf '\003'; sleep 1) | docker exec -i -e TERM=xterm-256color "$P-vps" timeout 25 socat -T 15 - 'EXEC:sh /tmp/ask.sh,pty,setsid,ctty,echo=0' 2>&1)
grep -q '○.*Downloading' <<<"$OUT" && cursor_back "$OUT" && ! vps pgrep -f 'sleep 77' >/dev/null && ok "Ctrl+C stops it and gives the cursor back" || bad "Ctrl+C stops it and gives the cursor back: $OUT $(vps ps)"
vps rm -rf /opt/wg-m-core /tmp/docker
no "without a terminal it stops" vps sh -c 'cat /tmp/install.sh | sh'
vps rm -rf /opt/wg-m-core

# secret FILE COMMAND: paste a secret at the prompt; it must be saved, unseen and private
vps sh -c 'printf "#!/bin/sh\nexec \"\$@\"\n" > /usr/local/bin/sudo; chmod +x /usr/local/bin/sudo'
secret() {
  vps sh -c 'cat > /tmp/doc.sh' <<<"$2"
  local seen; seen=$( (sleep 1; printf 'pasted-secret\n'; sleep 1) | vps socat -T 5 - 'EXEC:sh /tmp/doc.sh,pty,setsid,ctty' 2>&1)
  [ "$(vps sh -c "cat $1; stat -c %a $1" | tr '\n' ' ')" = 'pasted-secret 600 ' ] && ! grep -q pasted-secret <<<"$seen"
}
yes "the documented way to keep an old key" secret /opt/wg-m-core/data/hub.key "$(doc install 'read -rsp')"
yes "the documented way to save a join key" secret /tmp/.env "cd /tmp; $(doc containers 'read -rsp')"
finish
