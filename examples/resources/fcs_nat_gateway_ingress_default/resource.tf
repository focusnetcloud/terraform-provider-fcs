resource "fcs_nat_gateway_ingress_default" "example" {
  gateway_id = var.gateway_id
  # Required for a fabric gateway. Omit for a gateway-wide default.
  cluster_uuid = var.cluster_uuid
  mode         = "deny"
}
