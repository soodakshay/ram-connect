#!/usr/bin/env bash
set -euo pipefail

: "${VM_NAME:?}"
: "${SSH_PORT:?}"
: "${APP_PORT:?}"
: "${TF_DIR:?}"
: "${APP_DIR:?}"

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
KEY="$TF_DIR/.ssh/id_ed25519"
REMOTE_DIR="/home/ubuntu/ram-connect"
ENV_FILE="/home/ubuntu/.config/ram-connect/compose.env"

remote() {
  ssh -i "$KEY" -p "$SSH_PORT" \
    -o BatchMode=yes \
    -o StrictHostKeyChecking=no \
    -o UserKnownHostsFile=/dev/null \
    -o ConnectTimeout=5 \
    -o LogLevel=ERROR \
    ubuntu@127.0.0.1 "$@"
}

echo "Waiting for the VM to answer SSH..."
ready=0
for _ in $(seq 1 120); do
  if remote true >/dev/null 2>&1; then
    ready=1
    break
  fi
  sleep 5
done
if [ "$ready" -ne 1 ]; then
  echo "The VM did not answer SSH on 127.0.0.1:$SSH_PORT." >&2
  exit 1
fi

echo "Waiting for cloud-init..."
remote 'cloud-init status --wait >/dev/null 2>&1 || true'

echo "Waiting for Docker..."
ready=0
for _ in $(seq 1 180); do
  if remote 'sudo -n docker info >/dev/null 2>&1'; then
    ready=1
    break
  fi
  sleep 5
done
if [ "$ready" -ne 1 ]; then
  echo "Docker did not start in the VM." >&2
  remote 'cloud-init status --long || true'
  exit 1
fi

echo "Copying the app..."
rsync -a --delete \
  --exclude '.git/' \
  --exclude 'terraform/.cache/' \
  --exclude 'terraform/.terraform/' \
  --exclude 'terraform/.ssh/' \
  --exclude 'terraform/terraform.tfstate*' \
  --exclude 'coverage.out' \
  --exclude '*.iso' \
  --exclude '.DS_Store' \
  -e "ssh -i $KEY -p $SSH_PORT -o BatchMode=yes -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o LogLevel=ERROR" \
  "$APP_DIR/" "ubuntu@127.0.0.1:$REMOTE_DIR/"

echo "Carrying over a setup from before the rename to ram-connect..."
"$APP_DIR/deploy/move-from-ram-remote.sh"
remote "DOCKER='sudo -n docker' '$REMOTE_DIR/deploy/move-from-ram-remote.sh'"

echo "Writing the compose environment..."
remote 'install -d -m 700 /home/ubuntu/.config/ram-connect
if [ ! -s /home/ubuntu/.config/ram-connect/compose.env ]; then
  umask 077
  printf "POSTGRES_PASSWORD=%s\nRAM_CONNECT_SEALING_KEY=%s\nRAM_CONNECT_PORT=8080\n" "$(openssl rand -hex 24)" "$(openssl rand -base64 32)" > /home/ubuntu/.config/ram-connect/compose.env
fi
chmod 600 /home/ubuntu/.config/ram-connect/compose.env'

echo "Building and starting the app..."
remote "cd '$REMOTE_DIR' && sudo -n docker compose -f deploy/compose.yaml -f terraform/compose.always.yaml --env-file '$ENV_FILE' up -d --build"

echo "Waiting for the app..."
ready=0
for _ in $(seq 1 120); do
  if curl -fsS -o /dev/null "http://127.0.0.1:$APP_PORT/"; then
    ready=1
    break
  fi
  sleep 5
done
if [ "$ready" -ne 1 ]; then
  echo "The app did not answer on 127.0.0.1:$APP_PORT." >&2
  remote "cd '$REMOTE_DIR' && sudo -n docker compose -f deploy/compose.yaml -f terraform/compose.always.yaml --env-file '$ENV_FILE' logs --tail=50" || true
  exit 1
fi

remote "cd '$REMOTE_DIR' && sudo -n docker compose -f deploy/compose.yaml -f terraform/compose.always.yaml --env-file '$ENV_FILE' ps"
echo "App on a home server: http://127.0.0.1:$APP_PORT/"

KEY_FILE="$HOME/.config/ram-connect/tailscale-auth-key"
if [ -s "$KEY_FILE" ]; then
  "$SCRIPT_DIR/tailscale-up.sh"
else
  echo "Tailscale is installed but not signed in."
  echo "Put an auth key in $KEY_FILE (mode 600), then run:"
  echo "  $SCRIPT_DIR/tailscale-up.sh"
fi
