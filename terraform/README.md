# ram-connect on a home server

This Terraform setup makes a fresh Ubuntu 24.04 VM in VirtualBox on a home server,
installs Docker and Compose in it, copies ram-connect in, and runs the app
with `restart: always`. Tailscale is installed; once signed in, Serve puts
the app on the tailnet over HTTPS.

It needs no `sudo` on a home server: VirtualBox runs as your user, and Terraform
and its scripts work in your home directory.

## What it makes

- A `ram-connect` VM: 4 vCPUs, 4 GB RAM, 40 GB disk.
- SSH from the home server on `127.0.0.1:2222`; the app for testing on
  `http://127.0.0.1:8081/`.
- HTTPS on the tailnet at `https://ram-connect.example.ts.net/`
  (tailnet only; no public address).
- A fresh app database. Nothing is copied from the development machine, so sign in again.
- `restart: always` on both the app and Postgres.
- A host crontab `@reboot` entry (`scripts/autostart.sh`) that starts the VM
  when the home server boots. Cron can run before VirtualBox's `vboxdrv`
  module loads, so it retries every 10 s for up to 10 minutes; see
  `.cache/autostart.log`. Inside the VM, Docker and Tailscale start on boot,
  and Serve keeps its config, so the HTTPS URL comes back by itself.

## Before the first run

On the home server, from this directory:

```sh
terraform init
```

The scripts need `VBoxManage`, `xorriso`, `curl`, `rsync` and `ssh-keygen`.
They download the Ubuntu cloud image into `.cache/` and keep it for later
runs.

## Run it

```sh
terraform apply
```

The first run downloads the image, boots the VM, waits for cloud-init and
Docker, copies the repo to `/home/ubuntu/ram-connect`, writes
`~/.config/ram-connect/compose.env` (mode 600) with a fresh database
password and sealing key, then builds and starts the app. It prints the
SSH command and the local app URL when done.

The app is only on a home server's loopback and the VM's tailnet, not on the
public internet.

## Tailscale

Put a Tailscale auth key in `~/.config/ram-connect/tailscale-auth-key` on
the home server, mode 600:

```sh
install -m 600 /dev/null ~/.config/ram-connect/tailscale-auth-key
$EDITOR ~/.config/ram-connect/tailscale-auth-key
./scripts/tailscale-up.sh
```

The script defaults to SSH port 2222, this Terraform directory and the
`ram-connect` hostname, so it also works when run by hand. It reads the
key from the file, sends it to the VM over SSH stdin, runs `tailscale up`
with that hostname, turns on Tailscale Serve, and prints the HTTPS URL
(`https://<node>.<tailnet>.ts.net/`). The key is removed from the VM after
use and never goes into Terraform state or a command line.

For the owner's Alexa skill, `./scripts/alexa-funnel.sh` opens only
`POST /alexa` to the internet with Tailscale Funnel on port 8443 (Funnel
must be allowed for the node in the tailnet's policy). `off` closes it.
The rest of the app stays on the tailnet. Setup: `deploy/alexa/README.md`.

Inside the VM the app still speaks plain HTTP on 8080; Tailscale Serve
terminates HTTPS at the node's MagicDNS name. Tailscale issues and renews
the certificate automatically, so there is nothing to rotate. HTTPS
certificates must be enabled in the tailnet's DNS settings (they are for
this tailnet). No Funnel.

## Passkeys (Touch ID / Face ID)

Passkeys need the app's public HTTPS origin, so they work on the tailnet's
Serve URL, not the plain-HTTP test URL. On the VM, add the origin to
`~/.config/ram-connect/compose.env` (mode 600):

```sh
RAM_CONNECT_PUBLIC_URL=https://ram-connect.example.ts.net
```

Use the HTTPS Tailscale Serve URL, with a hostname. An IP address, including
`127.0.0.1`, is refused, and plain HTTP won't work. Then restart the app so it
picks up the change:

```sh
cd /home/ubuntu/ram-connect
sudo -n docker compose -f deploy/compose.yaml -f terraform/compose.always.yaml \
  --env-file /home/ubuntu/.config/ram-connect/compose.env up -d
```

The compose file forwards `RAM_CONNECT_PUBLIC_URL` to the app service. An empty
value turns passkeys off. Open the app at that same HTTPS address in the
browser; a passkey is bound to it.

## Fuel receipts (LM Studio)

Scanning a fuel receipt needs a vision model behind an OpenAI-compatible
API. The home server runs `google/gemma-4-12b` in LM Studio, on the CPU.
The VM is on
VirtualBox NAT, where `10.0.2.2` is the home server itself, so the app
reaches LM Studio there even while LM Studio listens only on localhost.
Add to `~/.config/ram-connect/compose.env` on the VM:

```sh
RAM_CONNECT_RECEIPT_READER_URL=http://10.0.2.2:1234/v1
# Only when it isn't google/gemma-4-12b:
RAM_CONNECT_RECEIPT_READER_MODEL=google/gemma-4-12b
```

Then restart the app as for passkeys. On the home server, LM Studio must
run on the CPU: with its Vulkan runtime on the NUC's Intel graphics,
reading an image froze the whole machine (Dec 11). Once, while LM Studio
runs:

```sh
~/.lmstudio/bin/lms runtime select llama.cpp-linux-x86_64-avx2
```

LM Studio is a desktop app and doesn't start at boot by itself. After a
restart, with the desktop logged in:

```sh
cd /opt/LM-Studio && DISPLAY=:0 XAUTHORITY=$(ls /run/user/1000/.mutter-Xwaylandauth.*) \
  nohup ./lm-studio --run-as-service >/tmp/lmstudio-service.log 2>&1 &
~/.lmstudio/bin/lms server start
~/.lmstudio/bin/lms load google/gemma-4-12b --gpu off --context-length 8192 --yes
```

On the CPU the 12B model reads a real pump's screen in about 45 s, using
about 8 GB of memory. The small `google/gemma-4-e2b` is faster (about
30 s) but misread a real pump's LCD digits (8803.12 for 88.03), so it
isn't used. Photos sent while LM Studio is off wait in the
database and are tried again for about an hour and a half. Empty turns
scanning off, and the app hides its buttons.

## After changing the app

```sh
terraform apply -var app_revision="$(date +%s)"
```

That copies the working tree again and rebuilds the image. You can also
run `./scripts/provision.sh` directly with the same environment.

## Destroy

```sh
terraform destroy
```

That powers off and deletes the VM, its disk and the app's Postgres data.
The cached Ubuntu image stays in `.cache/` for the next run.
