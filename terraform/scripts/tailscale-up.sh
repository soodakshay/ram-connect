#!/usr/bin/env bash
set -euo pipefail

: "${SSH_PORT:=2222}"
: "${TF_DIR:=$HOME/ram-connect/terraform}"
: "${TAILSCALE_HOSTNAME:=ram-connect}"

KEY="$TF_DIR/.ssh/id_ed25519"
REMOTE_KEY="/tmp/ram-connect-tailscale-key"
KEY_FILE="$HOME/.config/ram-connect/tailscale-auth-key"

if [ ! -s "$KEY_FILE" ]; then
  echo "No Tailscale auth key at $KEY_FILE." >&2
  exit 1
fi

mode="$(stat -c %a "$KEY_FILE")"
if [ "$mode" != "600" ]; then
  echo "Set mode 600 on $KEY_FILE first (it is $mode)." >&2
  exit 1
fi

remote() {
  ssh -i "$KEY" -p "$SSH_PORT" \
    -o BatchMode=yes \
    -o StrictHostKeyChecking=no \
    -o UserKnownHostsFile=/dev/null \
    -o ConnectTimeout=5 \
    -o LogLevel=ERROR \
    ubuntu@127.0.0.1 "$@"
}

cleanup() {
  remote "rm -f '$REMOTE_KEY'" >/dev/null 2>&1 || true
}
trap cleanup EXIT

cat "$KEY_FILE" | remote "umask 077; cat > '$REMOTE_KEY'"
remote "sudo -n tailscale up --auth-key=file:$REMOTE_KEY --hostname='$TAILSCALE_HOSTNAME' --ssh"
remote "sudo -n tailscale serve --bg 8080"

ip="$(remote 'tailscale ip -4 | head -n 1')"
if [ -z "$ip" ]; then
  echo "Tailscale did not give the VM an IPv4 address." >&2
  exit 1
fi

dns="$(remote 'sudo -n tailscale status --json' | sed -n 's/.*"DNSName": *"\([^"]*\)".*/\1/p' | head -n 1)"
dns="${dns%.}"

if [ -n "$dns" ]; then
  echo "Tailscale is up. HTTPS: https://$dns/ (tailnet only)"
else
  echo "Tailscale is up. App: http://$ip:8080/"
fi
