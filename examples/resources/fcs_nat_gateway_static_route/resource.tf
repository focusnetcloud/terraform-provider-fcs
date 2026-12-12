resource "fcs_nat_gateway_static_route" "example" {
  gateway_id = "7f991c65-dc5e-46b9-9b48-fba93015eff1"
  subnet     = "10.50.0.0/24"
  next_hop   = "10.80.1.9"
}
