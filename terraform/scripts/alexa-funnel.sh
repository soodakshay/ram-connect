#!/usr/bin/env bash
# Opens only POST /alexa to the internet, for the owner's Alexa skill:
# Tailscale Funnel on port 8443, path /alexa, to the app's /alexa. The rest
# of the app stays on the tailnet (Serve on 443). Run on the home server
# after tailscale-up.sh. "off" closes it again.
set -euo pipefail

: "${SSH_PORT:=2222}"
: "${TF_DIR:=$HOME/ram-connect/terraform}"

KEY="$TF_DIR/.ssh/id_ed25519"

remote() {
  ssh -i "$KEY" -p "$SSH_PORT" \
    -o BatchMode=yes \
    -o StrictHostKeyChecking=no \
    -o UserKnownHostsFile=/dev/null \
    -o ConnectTimeout=5 \
    -o LogLevel=ERROR \
    ubuntu@127.0.0.1 "$@"
}

if [ "${1:-on}" = "off" ]; then
  remote "sudo -n tailscale funnel --https=8443 --set-path=/alexa off"
  echo "Alexa's way in is closed."
  exit 0
fi

remote "sudo -n tailscale funnel --bg --https=8443 --set-path=/alexa http://127.0.0.1:8080/alexa"

dns="$(remote 'sudo -n tailscale status --json' | sed -n 's/.*"DNSName": *"\([^"]*\)".*/\1/p' | head -n 1)"
dns="${dns%.}"
echo "Alexa's endpoint: https://$dns:8443/alexa (only this path is on the internet)"
