terraform {
  required_version = ">= 1.10"

  required_providers {
    fcs = {
      source = "focusnetcloud/fcs"
    }
  }
}

variable "fcs_endpoint" {
  type    = string
  default = "https://api.focusnet.de"
}

provider "fcs" {
  endpoint = var.fcs_endpoint
  # Export FCS_TOKEN instead of writing the tenant token into configuration.
}

# Push the image with Docker, Podman, Skopeo, ORAS or Crane before registering
# it. The FCS API resolves this tag once and stores the immutable digest.
resource "fcs_harbor_artifact" "application" {
  repository = "apps/example"
  reference  = "2026-07"
  kind       = "container"
}

output "application_image" {
  value = fcs_harbor_artifact.application.canonical_reference
}
