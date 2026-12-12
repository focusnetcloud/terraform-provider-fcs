resource "fcs_nat_gateway_egress_rule" "example" {
  gateway_id             = "7f991c65-dc5e-46b9-9b48-fba93015eff1"
  mode                   = "allow"
  destination_cidr       = "198.51.100.0/24"
  destination_port_range = "443"
  protocol               = "tcp"
}
