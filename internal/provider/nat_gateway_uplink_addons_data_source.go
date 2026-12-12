package provider

import (
	"context"

	"github.com/focusnetcloud/terraform-provider-fcs/internal/client"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type natGatewayUplinkAddonsDataSource struct{ client *client.Client }

func NewNATGatewayUplinkAddonsDataSource() datasource.DataSource {
	return &natGatewayUplinkAddonsDataSource{}
}

func (d *natGatewayUplinkAddonsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_nat_gateway_uplink_addons"
}

func (d *natGatewayUplinkAddonsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Reads booked and available uplink bandwidth add-ons for a cluster at a NAT gateway.",
		Attributes: map[string]schema.Attribute{
			"gateway_id":   schema.StringAttribute{Required: true, Description: "ID of the NAT gateway."},
			"cluster_uuid": schema.StringAttribute{Required: true, Description: "UUID of a cluster bound to the gateway."},
			"addons": schema.ListNestedAttribute{Computed: true, NestedObject: schema.NestedAttributeObject{
				Attributes: map[string]schema.Attribute{
					"addon_id":   schema.StringAttribute{Computed: true},
					"addon_type": schema.StringAttribute{Computed: true},
					"mbps":       schema.Int64Attribute{Computed: true},
					"status":     schema.StringAttribute{Computed: true},
					"cancel_at":  schema.StringAttribute{Computed: true},
				},
			}},
			"options": schema.ListNestedAttribute{Computed: true, NestedObject: schema.NestedAttributeObject{
				Attributes: map[string]schema.Attribute{
					"addon_type":    schema.StringAttribute{Computed: true},
					"mbps":          schema.Int64Attribute{Computed: true},
					"monthly_cents": schema.Int64Attribute{Computed: true, Description: "Net monthly price in euro cents."},
				},
			}},
		},
	}
}

func (d *natGatewayUplinkAddonsDataSource) Configure(ctx context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	configureNATClient(ctx, req.ProviderData, &resp.Diagnostics, &d.client)
}

func (d *natGatewayUplinkAddonsDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var model struct {
		GatewayID   types.String `tfsdk:"gateway_id"`
		ClusterUUID types.String `tfsdk:"cluster_uuid"`
		client.NATUplinkAddons
	}
	natStateDiagnostics(ctx, "read", &resp.Diagnostics, req.Config.GetAttribute(ctx, path.Root("gateway_id"), &model.GatewayID))
	natStateDiagnostics(ctx, "read", &resp.Diagnostics, req.Config.GetAttribute(ctx, path.Root("cluster_uuid"), &model.ClusterUUID))
	if resp.Diagnostics.HasError() {
		return
	}
	addons, err := d.client.ListUplinkAddons(ctx, model.GatewayID.ValueString(), model.ClusterUUID.ValueString())
	if err != nil {
		natRuleError(ctx, &resp.Diagnostics, "read", "nat_uplink_addons_failed", "Could not list NAT gateway uplink add-ons", err)
		return
	}
	model.NATUplinkAddons = addons
	natStateDiagnostics(ctx, "read", &resp.Diagnostics, resp.State.Set(ctx, &model))
}
