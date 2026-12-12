resource "fcs_nat_gateway_snat_rule" "example" {
  gateway_id         = "7f991c65-dc5e-46b9-9b48-fba93015eff1"
  internal_cidr      = "10.42.0.0/16"
  outbound_public_ip = "203.0.113.42"
}
