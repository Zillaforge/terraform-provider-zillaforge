# List all volumes visible to the configured credentials
data "zillaforge_volumes" "all" {}

# Filter volumes with AND semantics (status matches case-insensitively)
data "zillaforge_volumes" "available_ssd" {
  type   = "SSD"
  status = "available"
}

output "available_ssd_ids" {
  value = [for v in data.zillaforge_volumes.available_ssd.volumes : v.id]
}
