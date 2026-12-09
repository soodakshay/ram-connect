#!/usr/bin/env bash
set -euo pipefail

: "${VM_NAME:?}"
: "${VM_CPUS:?}"
: "${VM_MEMORY_MB:?}"
: "${VM_DISK_GB:?}"
: "${SSH_PORT:?}"
: "${APP_PORT:?}"
: "${TF_DIR:?}"
: "${UBUNTU_IMAGE_URL:?}"

VBOX="${VBOXMANAGE:-VBoxManage}"
if ! command -v "$VBOX" >/dev/null 2>&1; then
  echo "VBoxManage is not on the path." >&2
  exit 1
fi
if ! command -v xorriso >/dev/null 2>&1; then
  echo "xorriso is needed to make the cloud-init seed ISO." >&2
  exit 1
fi

CACHE="$TF_DIR/.cache"
VMS="$CACHE/vms"
IMAGE="$CACHE/noble-server-cloudimg-amd64.vmdk"
SEED="$CACHE/seed.iso"
VDI="$VMS/$VM_NAME/os.vdi"
KEY="$TF_DIR/.ssh/id_ed25519"

mkdir -p "$CACHE" "$VMS" "$TF_DIR/.ssh"

# A download may still be running from an earlier attempt. Wait for it,
# then check the size so a half-written image never gets cloned.
if pgrep -f "curl.*noble-server-cloudimg-amd64.vmdk" >/dev/null 2>&1; then
  echo "Waiting for the Ubuntu image download to finish..."
  while pgrep -f "curl.*noble-server-cloudimg-amd64.vmdk" >/dev/null 2>&1; do
    sleep 5
  done
fi

if [ ! -s "$IMAGE" ]; then
  echo "Downloading the Ubuntu 24.04 cloud image..."
  curl -fL --retry 3 --retry-delay 5 -o "$IMAGE" "$UBUNTU_IMAGE_URL"
fi

remote_size="$(curl -fsSIL "$UBUNTU_IMAGE_URL" | awk 'tolower($1) == "content-length:" { gsub("\r", "", $2); print $2; exit }')"
local_size="$(stat -c %s "$IMAGE" 2>/dev/null || echo 0)"
if [ -n "$remote_size" ] && [ "$local_size" != "$remote_size" ]; then
  echo "The image is incomplete; downloading it again..."
  rm -f "$IMAGE"
  curl -fL --retry 3 --retry-delay 5 -o "$IMAGE" "$UBUNTU_IMAGE_URL"
fi

if [ ! -f "$KEY" ]; then
  ssh-keygen -q -t ed25519 -N "" -C "ram-connect" -f "$KEY"
fi
chmod 600 "$KEY"

public_key="$(cat "$KEY.pub")"
sed -e "s|__SSH_PUBLIC_KEY__|$public_key|g" \
    -e "s|__VM_NAME__|$VM_NAME|g" \
    "$TF_DIR/cloud-init/user-data.yaml" > "$CACHE/user-data"
printf 'instance-id: %s\nlocal-hostname: %s\n' "$VM_NAME" "$VM_NAME" > "$CACHE/meta-data"

rm -f "$SEED"
xorriso -as mkisofs -quiet -output "$SEED" -volid cidata -joliet -rock \
  "$CACHE/user-data" "$CACHE/meta-data"

if "$VBOX" list vms | grep -Fq "\"$VM_NAME\""; then
  state="$("$VBOX" showvminfo "$VM_NAME" --machinereadable | sed -n 's/^VMState="\(.*\)"$/\1/p')"
  if [ "$state" != "running" ]; then
    echo "Starting the existing VM..."
    "$VBOX" startvm "$VM_NAME" --type headless
  fi
  exit 0
fi

# A folder without a registered VM is left over from an interrupted run.
if [ -d "$VMS/$VM_NAME" ]; then
  rm -rf "$VMS/$VM_NAME"
fi

echo "Creating the VM..."
"$VBOX" createvm --name "$VM_NAME" --ostype Ubuntu_64 --basefolder "$VMS" --register
"$VBOX" modifyvm "$VM_NAME" \
  --memory "$VM_MEMORY_MB" \
  --cpus "$VM_CPUS" \
  --ioapic on \
  --rtcuseutc on \
  --graphicscontroller vmsvga \
  --nic1 nat \
  --natpf1 "ssh,tcp,127.0.0.1,$SSH_PORT,,22" \
  --natpf1 "app,tcp,127.0.0.1,$APP_PORT,,8080"
"$VBOX" modifyvm "$VM_NAME" --boot1 disk --boot2 dvd --boot3 none --boot4 none
"$VBOX" storagectl "$VM_NAME" --name SATA --add sata --controller IntelAhci --portcount 2 --bootable on

echo "Cloning the cloud image..."
"$VBOX" clonehd "$IMAGE" "$VDI" --format VDI
"$VBOX" modifymedium disk "$VDI" --resize "$((VM_DISK_GB * 1024))"

"$VBOX" storageattach "$VM_NAME" --storagectl SATA --port 0 --device 0 --type hdd --medium "$VDI"
"$VBOX" storageattach "$VM_NAME" --storagectl SATA --port 1 --device 0 --type dvddrive --medium "$SEED"

echo "Starting the VM..."
"$VBOX" startvm "$VM_NAME" --type headless
