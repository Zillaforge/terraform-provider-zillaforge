# Basic volume
resource "zillaforge_volume" "data" {
  name        = "app-data"
  description = "Primary application data volume"
  type        = "SSD"
  size        = 50

  timeouts {
    create = "10m"
    update = "10m"
    delete = "10m"
  }
}

output "volume_id" {
  value = zillaforge_volume.data.id
}

output "volume_status" {
  value = zillaforge_volume.data.status
}
