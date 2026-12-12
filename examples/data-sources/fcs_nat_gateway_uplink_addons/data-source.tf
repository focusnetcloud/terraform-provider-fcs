data "fcs_nat_gateway_uplink_addons" "available" {
  gateway_id   = var.gateway_id
  cluster_uuid = var.cluster_uuid
}
