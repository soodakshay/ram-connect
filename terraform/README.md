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
