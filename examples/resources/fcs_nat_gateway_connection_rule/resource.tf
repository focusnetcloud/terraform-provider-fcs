resource "fcs_nat_gateway_connection_rule" "example" {
  gateway_id             = var.gateway_id
  connection_id          = var.connection_id
  direction              = "a_to_b"
  source_binding_id      = var.source_binding_id
  destination_binding_id = var.destination_binding_id
  source_cidr            = "10.40.0.0/24"
  destination_cidr       = "10.50.0.0/24"
  protocol               = "tcp"
  destination_port_start = 443
  destination_port_end   = 443
}
