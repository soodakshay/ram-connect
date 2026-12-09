variable "vm_name" {
  description = "VirtualBox VM name and the guest's hostname."
  type        = string
  default     = "ram-connect"
}

variable "vm_cpus" {
  description = "Virtual CPUs for the VM."
  type        = number
  default     = 4
}

variable "vm_memory_mb" {
  description = "Memory for the VM in megabytes."
  type        = number
  default     = 4096
}

variable "vm_disk_gb" {
  description = "Size of the VM's disk. The Ubuntu cloud image grows into it."
  type        = number
  default     = 40
}

variable "ssh_port" {
  description = "Host port on 127.0.0.1 that forwards to the VM's SSH."
  type        = number
  default     = 2222
}

variable "app_port" {
  description = "Host port on 127.0.0.1 that forwards to the VM's app on 8080."
  type        = number
  default     = 8081
}

variable "tailscale_hostname" {
  description = "Hostname the VM asks Tailscale for."
  type        = string
  default     = "ram-connect"
}

variable "app_revision" {
  description = "Change this to re-run the app copy and Compose build."
  type        = string
  default     = "1"
}

variable "ubuntu_image_url" {
  description = "Ubuntu 24.04 cloud image, as a VirtualBox VMDK."
  type        = string
  default     = "https://cloud-images.ubuntu.com/noble/current/noble-server-cloudimg-amd64.vmdk"
}
