provider "barknode" {
  api_url       = "https://barknode.example.com"
  client_id     = var.barknode_client_id
  client_secret = var.barknode_client_secret
  # workspace_id is optional — auto-detected from default workspace if omitted
}
