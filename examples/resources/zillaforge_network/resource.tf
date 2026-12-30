# Basic network (platform assigns gateway and bonding router automatically)
resource "zillaforge_network" "basic" {
  name = "app-network"
  cidr = "10.10.0.0/24"
}

# Full network with explicit description and gateway
resource "zillaforge_network" "full" {
  name        = "backend-network"
  cidr        = "10.20.0.0/24"
  description = "Private network for backend services"
  gateway     = "10.20.0.254"
}

# Network attached to a server with create_before_destroy for safe CIDR/gateway replacement.
# Omit ip_address on network_attachment so the server can move to the replacement network
# in place. Quota must allow one extra network and router during the transition. If deleting
# the old network fails with HTTP 409 due to residual ports awaiting platform cleanup, run
# `terraform apply` again once cleanup finishes.
data "zillaforge_flavors" "available" {}

data "zillaforge_images" "ubuntu" {
  repository = "ubuntu"
}

resource "zillaforge_security_group" "web" {
  name = "web-sg"
}

resource "zillaforge_network" "app" {
  name = "managed-app-network"
  cidr = "10.30.0.0/24"

  lifecycle {
    create_before_destroy = true
  }
}

resource "zillaforge_server" "web" {
  name      = "web-01"
  flavor_id = data.zillaforge_flavors.available.flavors[0].id
  image_id  = data.zillaforge_images.ubuntu.images[0].id

  network_attachment {
    network_id         = zillaforge_network.app.id
    primary            = true
    security_group_ids = [zillaforge_security_group.web.id]
  }
}
