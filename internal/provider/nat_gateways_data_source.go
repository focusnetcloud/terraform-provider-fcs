package provider

import (
	"context"

	"github.com/focusnetcloud/terraform-provider-fcs/internal/client"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
)

type natGatewaysDataSource struct{ client *client.Client }

func NewNATGatewaysDataSource() datasource.DataSource { return &natGatewaysDataSource{} }

func (d *natGatewaysDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_nat_gateways"
}

func (d *natGatewaysDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Lists the NAT gateways visible to the authenticated customer.",
		Attributes: map[string]schema.Attribute{
			"gateways": schema.ListNestedAttribute{Computed: true, NestedObject: schema.NestedAttributeObject{
				Attributes: map[string]schema.Attribute{
					"id":                     schema.StringAttribute{Computed: true},
					"status":                 schema.StringAttribute{Computed: true},
					"default_public_ip":      schema.StringAttribute{Computed: true},
					"attached_cluster_count": schema.Int64Attribute{Computed: true},
				},
			}},
		},
	}
}

func (d *natGatewaysDataSource) Configure(ctx context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	configureNATClient(ctx, req.ProviderData, &resp.Diagnostics, &d.client)
}

func (d *natGatewaysDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	gateways, err := d.client.ListNATGateways(ctx)
	if err != nil {
		natRuleError(ctx, &resp.Diagnostics, "read", "nat_gateway_list_failed", "Could not list NAT gateways", err)
		return
	}
	model := struct {
		Gateways []client.NATGateway `tfsdk:"gateways"`
	}{Gateways: gateways}
	natStateDiagnostics(ctx, "read", &resp.Diagnostics, resp.State.Set(ctx, &model))
}
