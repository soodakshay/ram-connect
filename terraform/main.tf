terraform {
  required_version = ">= 1.0"

  required_providers {
    null = {
      source  = "hashicorp/null"
      version = "~> 3.2"
    }
  }
}

locals {
  app_dir = abspath("${path.module}/..")
  scripts = "${path.module}/scripts"

  common_env = {
    VM_NAME            = var.vm_name
    VM_CPUS            = tostring(var.vm_cpus)
    VM_MEMORY_MB       = tostring(var.vm_memory_mb)
    VM_DISK_GB         = tostring(var.vm_disk_gb)
    SSH_PORT           = tostring(var.ssh_port)
    APP_PORT           = tostring(var.app_port)
    TAILSCALE_HOSTNAME = var.tailscale_hostname
    TF_DIR             = abspath(path.module)
    APP_DIR            = local.app_dir
    UBUNTU_IMAGE_URL   = var.ubuntu_image_url
  }
}

resource "null_resource" "vm" {
  triggers = {
    vm_name        = var.vm_name
    destroy_script = "${local.scripts}/destroy-vm.sh"
    tf_dir         = abspath(path.module)
  }

  provisioner "local-exec" {
    command     = "${local.scripts}/create-vm.sh"
    environment = local.common_env
  }

  provisioner "local-exec" {
    when    = destroy
    command = self.triggers.destroy_script
    environment = {
      VM_NAME = self.triggers.vm_name
      TF_DIR  = self.triggers.tf_dir
    }
  }
}

# Starts the VM whenever the host boots (a host crontab @reboot entry).
resource "null_resource" "autostart" {
  depends_on = [null_resource.vm]

  triggers = {
    vm_name = var.vm_name
    tf_dir  = abspath(path.module)
    script  = abspath("${local.scripts}/autostart.sh")
    hash    = filesha256("${local.scripts}/autostart.sh")
  }

  provisioner "local-exec" {
    command     = "${self.triggers.script} enable"
    environment = local.common_env
  }

  provisioner "local-exec" {
    when    = destroy
    command = "${self.triggers.script} disable"
    environment = {
      VM_NAME = self.triggers.vm_name
      TF_DIR  = self.triggers.tf_dir
    }
  }
}

resource "null_resource" "app" {
  depends_on = [null_resource.vm]

  triggers = {
    vm_name  = var.vm_name
    revision = var.app_revision
  }

  provisioner "local-exec" {
    command     = "${local.scripts}/provision.sh"
    environment = local.common_env
  }
}
