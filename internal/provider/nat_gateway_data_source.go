package provider

import (
	"context"
	"errors"
	"net/http"

	"github.com/focusnetcloud/terraform-provider-fcs/internal/client"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type natGatewayDataSource struct{ client *client.Client }

type natGatewayData struct {
	GatewayID    types.String                  `tfsdk:"gateway_id"`
	Status       client.NATGatewayStatus       `tfsdk:"status"`
	Capabilities client.NATGatewayCapabilities `tfsdk:"capabilities"`
	Clusters     []client.NATGatewayCluster    `tfsdk:"clusters"`
	HA           *client.NATGatewayHA          `tfsdk:"ha"`
}

func NewNATGatewayDataSource() datasource.DataSource { return &natGatewayDataSource{} }

func (d *natGatewayDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_nat_gateway"
}

func (d *natGatewayDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	feature := schema.MapNestedAttribute{
		Computed: true,
		NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
			"enabled":        schema.BoolAttribute{Computed: true},
			"code":           schema.StringAttribute{Computed: true},
			"reason":         schema.StringAttribute{Computed: true},
			"required_addon": schema.StringAttribute{Computed: true},
		}},
	}
	site := schema.SingleNestedAttribute{Computed: true, Attributes: map[string]schema.Attribute{
		"site_id":      schema.StringAttribute{Computed: true},
		"display_name": schema.StringAttribute{Computed: true},
		"role":         schema.StringAttribute{Computed: true},
		"status":       schema.StringAttribute{Computed: true},
		"rules_synced": schema.BoolAttribute{Computed: true},
	}}
	stringList := schema.ListAttribute{Computed: true, ElementType: types.StringType}
	resp.Schema = schema.Schema{
		Description: "Reads a NAT gateway's status, features, cluster bindings, and high availability state.",
		Attributes: map[string]schema.Attribute{
			"gateway_id": schema.StringAttribute{Required: true, Description: "ID of the NAT gateway."},
			"status": schema.SingleNestedAttribute{Computed: true, Attributes: map[string]schema.Attribute{
				"phase":                  schema.StringAttribute{Computed: true},
				"last_reconcile_time":    schema.StringAttribute{Computed: true},
				"attached_cluster_count": schema.Int64Attribute{Computed: true},
				"public_prefix":          schema.StringAttribute{Computed: true},
				"egress_rules_applied":   schema.Int64Attribute{Computed: true},
				"port_forwards_applied":  schema.Int64Attribute{Computed: true},
				"snat_rules_applied":     schema.Int64Attribute{Computed: true},
			}},
			"capabilities": schema.SingleNestedAttribute{Computed: true, Attributes: map[string]schema.Attribute{
				"tenant_id":                   schema.Int64Attribute{Computed: true},
				"product_kinds":               stringList,
				"public_ips":                  stringList,
				"features":                    feature,
				"warnings":                    stringList,
				"gateway_connections_enabled": schema.BoolAttribute{Computed: true},
			}},
			"clusters": schema.ListNestedAttribute{Computed: true, NestedObject: schema.NestedAttributeObject{
				Attributes: map[string]schema.Attribute{
					"cluster_uuid":          schema.StringAttribute{Computed: true},
					"cluster_binding_id":    schema.StringAttribute{Computed: true, Description: "Binding ID used by connection rules."},
					"cluster_name":          schema.StringAttribute{Computed: true},
					"gateway_id":            schema.StringAttribute{Computed: true},
					"public_ip":             schema.StringAttribute{Computed: true},
					"public_prefix":         schema.StringAttribute{Computed: true},
					"additional_public_ips": stringList,
					"status":                schema.StringAttribute{Computed: true},
					"site_id":               schema.StringAttribute{Computed: true},
					"site_name":             schema.StringAttribute{Computed: true},
					"availability_mode":     schema.StringAttribute{Computed: true},
					"active_site_id":        schema.StringAttribute{Computed: true},
					"active_site_name":      schema.StringAttribute{Computed: true},
					"writable":              schema.BoolAttribute{Computed: true},
					"capabilities":          feature,
					"capability_warnings":   stringList,
				},
			}},
			"ha": schema.SingleNestedAttribute{Computed: true, Attributes: map[string]schema.Attribute{
				"gateway_id":        schema.StringAttribute{Computed: true},
				"status":            schema.StringAttribute{Computed: true},
				"availability_mode": schema.StringAttribute{Computed: true},
				"active_site":       site,
				"standby_site":      site,
				"failover_target":   site,
				"failover_possible": schema.BoolAttribute{Computed: true},
				"failover_reason":   schema.StringAttribute{Computed: true},
			}},
		},
	}
}

func (d *natGatewayDataSource) Configure(ctx context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	configureNATClient(ctx, req.ProviderData, &resp.Diagnostics, &d.client)
}

func (d *natGatewayDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var model natGatewayData
	natStateDiagnostics(ctx, "read", &resp.Diagnostics, req.Config.GetAttribute(ctx, path.Root("gateway_id"), &model.GatewayID))
	if resp.Diagnostics.HasError() {
		return
	}
	id := model.GatewayID.ValueString()
	if err := d.client.GetNATGatewayStatus(ctx, id, &model.Status); err != nil {
		natRuleError(ctx, &resp.Diagnostics, "read", "nat_gateway_status_failed", "Could not read NAT gateway status", err)
		return
	}
	if err := d.client.GetNATGatewayCapabilities(ctx, id, &model.Capabilities); err != nil {
		natRuleError(ctx, &resp.Diagnostics, "read", "nat_gateway_capabilities_failed", "Could not read NAT gateway capabilities", err)
		return
	}
	if err := d.client.GetNATGatewayClusters(ctx, id, &model.Clusters); err != nil {
		natRuleError(ctx, &resp.Diagnostics, "read", "nat_gateway_clusters_failed", "Could not read NAT gateway clusters", err)
		return
	}
	var ha client.NATGatewayHA
	if err := d.client.GetNATGatewayHA(ctx, id, &ha); err != nil {
		var apiErr *client.APIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusNotFound {
			natRuleError(ctx, &resp.Diagnostics, "read", "nat_gateway_ha_failed", "The NAT gateway HA view is unavailable", err)
			return
		}
		client.LogNATEvent(ctx, "read", "skipped", client.NATErrorCode(err, "nat_gateway_ha_not_found"), apiErr.CorrelationID, "This gateway has no HA view")
	} else {
		model.HA = &ha
	}
	natStateDiagnostics(ctx, "read", &resp.Diagnostics, resp.State.Set(ctx, &model))
}
