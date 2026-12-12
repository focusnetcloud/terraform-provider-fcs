package client

import (
	"context"
	"encoding/json"
	"fmt"
)

// The inventory structs map the public NAT responses directly to read-only Terraform data.
type NATGateway struct {
	ID                   string  `json:"id" tfsdk:"id"`
	Status               string  `json:"status" tfsdk:"status"`
	DefaultPublicIP      *string `json:"default_public_ip" tfsdk:"default_public_ip"`
	AttachedClusterCount int64   `json:"attached_cluster_count" tfsdk:"attached_cluster_count"`
}

type NATGatewayStatus struct {
	Phase                *string `json:"phase" tfsdk:"phase"`
	LastReconcileTime    *string `json:"last_reconcile_time" tfsdk:"last_reconcile_time"`
	AttachedClusterCount int64   `json:"attached_cluster_count" tfsdk:"attached_cluster_count"`
	PublicPrefix         *string `json:"public_prefix" tfsdk:"public_prefix"`
	EgressRulesApplied   *int64  `json:"egress_rules_applied" tfsdk:"egress_rules_applied"`
	PortForwardsApplied  *int64  `json:"port_forwards_applied" tfsdk:"port_forwards_applied"`
	SNATRulesApplied     *int64  `json:"snat_rules_applied" tfsdk:"snat_rules_applied"`
}

type NATFeature struct {
	Enabled       bool    `json:"enabled" tfsdk:"enabled"`
	Code          string  `json:"code" tfsdk:"code"`
	Reason        string  `json:"reason" tfsdk:"reason"`
	RequiredAddon *string `json:"required_addon" tfsdk:"required_addon"`
}

type NATGatewayCapabilities struct {
	TenantID                  int64                 `json:"tenant_id" tfsdk:"tenant_id"`
	ProductKinds              []string              `json:"product_kinds" tfsdk:"product_kinds"`
	PublicIPs                 []string              `json:"public_ips" tfsdk:"public_ips"`
	Features                  map[string]NATFeature `json:"features" tfsdk:"features"`
	Warnings                  []string              `json:"warnings" tfsdk:"warnings"`
	GatewayConnectionsEnabled bool                  `json:"gateway_connections_enabled" tfsdk:"gateway_connections_enabled"`
}

type NATGatewayCluster struct {
	ClusterUUID         string                `json:"cluster_uuid" tfsdk:"cluster_uuid"`
	ClusterBindingID    string                `json:"cluster_binding_id" tfsdk:"cluster_binding_id"`
	ClusterName         string                `json:"cluster_name" tfsdk:"cluster_name"`
	GatewayID           string                `json:"gateway_id" tfsdk:"gateway_id"`
	PublicIP            string                `json:"public_ip" tfsdk:"public_ip"`
	PublicPrefix        string                `json:"public_prefix" tfsdk:"public_prefix"`
	AdditionalPublicIPs []string              `json:"additional_public_ips" tfsdk:"additional_public_ips"`
	Status              string                `json:"status" tfsdk:"status"`
	SiteID              *string               `json:"site_id" tfsdk:"site_id"`
	SiteName            *string               `json:"site_name" tfsdk:"site_name"`
	AvailabilityMode    string                `json:"availability_mode" tfsdk:"availability_mode"`
	ActiveSiteID        *string               `json:"active_site_id" tfsdk:"active_site_id"`
	ActiveSiteName      *string               `json:"active_site_name" tfsdk:"active_site_name"`
	Writable            bool                  `json:"writable" tfsdk:"writable"`
	Capabilities        map[string]NATFeature `json:"capabilities" tfsdk:"capabilities"`
	CapabilityWarnings  []string              `json:"capability_warnings" tfsdk:"capability_warnings"`
}

type NATGatewayHASite struct {
	SiteID      *string `json:"site_id" tfsdk:"site_id"`
	DisplayName *string `json:"display_name" tfsdk:"display_name"`
	Role        string  `json:"role" tfsdk:"role"`
	Status      string  `json:"status" tfsdk:"status"`
	RulesSynced bool    `json:"rules_synced" tfsdk:"rules_synced"`
}

type NATGatewayHA struct {
	GatewayID        string            `json:"gateway_id" tfsdk:"gateway_id"`
	Status           string            `json:"status" tfsdk:"status"`
	AvailabilityMode string            `json:"availability_mode" tfsdk:"availability_mode"`
	ActiveSite       *NATGatewayHASite `json:"active_site" tfsdk:"active_site"`
	StandbySite      *NATGatewayHASite `json:"standby_site" tfsdk:"standby_site"`
	FailoverTarget   *NATGatewayHASite `json:"failover_target" tfsdk:"failover_target"`
	FailoverPossible bool              `json:"failover_possible" tfsdk:"failover_possible"`
	FailoverReason   *string           `json:"failover_reason" tfsdk:"failover_reason"`
}

type NATUplinkAddon struct {
	ID       string  `json:"addon_id" tfsdk:"addon_id"`
	Type     string  `json:"addon_type" tfsdk:"addon_type"`
	Mbps     int64   `json:"mbps" tfsdk:"mbps"`
	Status   string  `json:"status" tfsdk:"status"`
	CancelAt *string `json:"cancel_at" tfsdk:"cancel_at"`
}

type NATUplinkOption struct {
	Type         string `json:"addon_type" tfsdk:"addon_type"`
	Mbps         int64  `json:"mbps" tfsdk:"mbps"`
	MonthlyCents int64  `json:"monthly_cents" tfsdk:"monthly_cents"`
}

type NATUplinkAddons struct {
	Addons  []NATUplinkAddon  `json:"addons" tfsdk:"addons"`
	Options []NATUplinkOption `json:"options" tfsdk:"options"`
}

func (c *Client) ListNATGateways(ctx context.Context) ([]NATGateway, error) {
	var out []NATGateway
	err := c.getNATInventory(ctx, "/v1/nat-gateways", "", &out)
	return out, err
}

func (c *Client) GetNATGatewayStatus(ctx context.Context, gatewayID string, out *NATGatewayStatus) error {
	return c.getNATInventory(ctx, natGatewayPath(gatewayID)+"/status", "", out)
}

func (c *Client) GetNATGatewayCapabilities(ctx context.Context, gatewayID string, out *NATGatewayCapabilities) error {
	return c.getNATInventory(ctx, natGatewayPath(gatewayID)+"/capabilities", "", out)
}

func (c *Client) GetNATGatewayClusters(ctx context.Context, gatewayID string, out *[]NATGatewayCluster) error {
	return c.getNATInventory(ctx, natGatewayPath(gatewayID)+"/clusters", "", out)
}

func (c *Client) GetNATGatewayHA(ctx context.Context, gatewayID string, out *NATGatewayHA) error {
	return c.getNATInventory(ctx, natGatewayPath(gatewayID)+"/ha", "", out)
}

func (c *Client) ListUplinkAddons(ctx context.Context, gatewayID, clusterUUID string) (NATUplinkAddons, error) {
	var out NATUplinkAddons
	err := c.getNATInventory(ctx, natGatewayPath(gatewayID)+"/uplink-addons", clusterUUID, &out)
	return out, err
}

func (c *Client) getNATInventory(ctx context.Context, path, clusterUUID string, out any) error {
	raw, err := c.listNATRules(ctx, path, clusterUUID)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("decoding NAT Gateway inventory: %w", err)
	}
	return nil
}
