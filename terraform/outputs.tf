output "vm_name" {
  value = var.vm_name
}

output "ssh_command" {
  description = "SSH into the VM from the home server."
  value       = "ssh -i ${abspath(path.module)}/.ssh/id_ed25519 -p ${var.ssh_port} ubuntu@127.0.0.1"
}

output "app_on_host" {
  description = "The app as seen from the home server before Tailscale."
  value       = "http://127.0.0.1:${var.app_port}/"
}

output "tailscale_key_file" {
  description = "Where the home server keeps the Tailscale auth key (mode 600)."
  value       = "~/.config/ram-connect/tailscale-auth-key"
}
