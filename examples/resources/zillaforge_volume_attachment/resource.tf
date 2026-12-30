variable "server_id" {
  type        = string
  description = "UUID of an existing VPS server (or reference zillaforge_server.<name>.id)"
}

resource "zillaforge_volume" "data" {
  name = "app-data"
  type = "SSD"
  size = 50
}

resource "zillaforge_volume_attachment" "data" {
  server_id = var.server_id
  volume_id = zillaforge_volume.data.id

  timeouts {
    create = "10m"
    delete = "10m"
  }
}
