variable "tunnel_psk" {
  type      = string
  ephemeral = true
  sensitive = true
}

resource "fcs_nat_gateway_ipsec_tunnel" "example" {
  gateway_id     = var.gateway_id
  name           = "office-vpn"
  remote_peer_ip = "192.0.2.10"
  remote_subnets = ["10.40.0.0/24"]
  local_subnets  = ["10.50.0.0/24"]
  psk            = var.tunnel_psk
  psk_version    = 1
}
