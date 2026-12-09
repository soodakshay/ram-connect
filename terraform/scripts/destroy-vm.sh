#!/usr/bin/env bash
set -euo pipefail

: "${VM_NAME:?}"
: "${TF_DIR:?}"

VBOX="${VBOXMANAGE:-VBoxManage}"
if ! command -v "$VBOX" >/dev/null 2>&1; then
  echo "VBoxManage is not on the path." >&2
  exit 1
fi

if "$VBOX" list vms | grep -Fq "\"$VM_NAME\""; then
  "$VBOX" controlvm "$VM_NAME" poweroff >/dev/null 2>&1 || true
  "$VBOX" unregistervm "$VM_NAME" --delete
fi

rm -rf "${TF_DIR:?}/.cache/vms/$VM_NAME"
