package provider

import (
	"context"
	"encoding/json"

	"github.com/focusnetcloud/terraform-provider-fcs/internal/client"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

const natStaticRouteType = "fcs_nat_gateway_static_route"

type natStaticRouteResource struct{ client *client.Client }

type natStaticRouteModel struct {
	natRuleScope
	Subnet           types.String `tfsdk:"subnet"`
	NextHop          types.String `tfsdk:"next_hop"`
	Description      types.String `tfsdk:"description"`
	ClusterBindingID types.String `tfsdk:"cluster_binding_id"`
}

func NewNATStaticRouteResource() resource.Resource { return &natStaticRouteResource{} }

func (r *natStaticRouteResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_nat_gateway_static_route"
}

func (r *natStaticRouteResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attrs := natRuleAttributes()
	subnet := natImmutableString(true, "Destination network in CIDR notation.")
	subnet.Validators = []validator.String{natCanonicalNetwork{}}
	attrs["subnet"] = subnet
	attrs["next_hop"] = natImmutableString(true, "Next-hop IP address for the route.")
	attrs["description"] = natImmutableString(false, "Optional description.")
	attrs["cluster_binding_id"] = schema.StringAttribute{Computed: true, Description: "ID of the NAT gateway cluster binding, when set."}
	resp.Schema = schema.Schema{
		Attributes:  attrs,
		Description: "Manages a static route on a NAT gateway. Changes to the inputs require replacement.",
	}
}

func (r *natStaticRouteResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	configureNATClient(ctx, req.ProviderData, &resp.Diagnostics, &r.client)
}

func (r *natStaticRouteResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan natStaticRouteModel
	natStateDiagnostics(ctx, "create", &resp.Diagnostics, req.Plan.Get(ctx, &plan))
	if resp.Diagnostics.HasError() {
		return
	}
	scope := plan.scope()
	input := client.StaticRouteInput{
		Subnet:      plan.Subnet.ValueString(),
		NextHop:     plan.NextHop.ValueString(),
		Description: plan.Description.ValueStringPointer(),
	}
	if !natNoDuplicate(ctx, scope, r.client.ListStaticRoutesRaw, input, natStaticRouteType, &resp.Diagnostics) {
		return
	}
	created, err := r.client.CreateStaticRoute(ctx, scope.GatewayID, scope.ClusterUUID, input, client.NewNATIdempotencyKey())
	if err != nil {
		natRuleError(ctx, &resp.Diagnostics, "create", "nat_rule_create_failed", "Could not create the gateway rule", err)
		return
	}
	if created.ID == "" || created.Protected() {
		natRuleError(ctx, &resp.Diagnostics, "create", "nat_rule_invalid", "The response did not identify a customer-managed rule", nil)
		return
	}
	plan.ID = types.StringValue(created.ID)
	plan.ClusterBindingID = types.StringPointerValue(created.ClusterBindingID)
	natStateDiagnostics(ctx, "create", &resp.Diagnostics, resp.State.Set(ctx, &plan))
}

func (r *natStaticRouteResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var model natStaticRouteModel
	if !natReadRuleState(ctx, &req.State, &model, &resp.Diagnostics) {
		return
	}
	scope := model.scope()
	entry, absent := natFindOwnRule(ctx, scope, r.client.ListStaticRoutesRaw, "read", &resp.Diagnostics)
	if absent {
		resp.State.RemoveResource(ctx)
		return
	}
	if entry != nil {
		setNATStaticRouteState(ctx, &resp.State, scope, entry, "read", &resp.Diagnostics)
	}
}

func (r *natStaticRouteResource) Update(ctx context.Context, _ resource.UpdateRequest, resp *resource.UpdateResponse) {
	natRuleError(ctx, &resp.Diagnostics, "update", "nat_rule_replace_required", "All gateway rule inputs require replacement", nil)
}

func (r *natStaticRouteResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var model natStaticRouteModel
	natStateDiagnostics(ctx, "delete", &resp.Diagnostics, req.State.Get(ctx, &model))
	if !resp.Diagnostics.HasError() {
		natDeleteRule(ctx, model.scope(), r.client.ListStaticRoutesRaw, r.client.DeleteStaticRoute, &resp.Diagnostics)
	}
}

func (r *natStaticRouteResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	scope, entry := natImportRule(ctx, req.ID, r.client.ListStaticRoutesRaw, &resp.Diagnostics)
	if entry != nil {
		setNATStaticRouteState(ctx, &resp.State, scope, entry, "import", &resp.Diagnostics)
	}
}

func setNATStaticRouteState(ctx context.Context, state *tfsdk.State, scope natScope, entry json.RawMessage, phase string, diagnostics *diag.Diagnostics) {
	var rule client.StaticRoute
	if err := json.Unmarshal(entry, &rule); err != nil || rule.Subnet == "" || rule.NextHop == "" {
		natRuleError(ctx, diagnostics, phase, "nat_rule_invalid", "Could not decode the selected gateway rule", err)
		return
	}
	model := natStaticRouteModel{
		natRuleScope:     scope.state(),
		Subnet:           types.StringValue(rule.Subnet),
		NextHop:          types.StringValue(rule.NextHop),
		Description:      types.StringPointerValue(rule.Description),
		ClusterBindingID: types.StringPointerValue(rule.ClusterBindingID),
	}
	natStateDiagnostics(ctx, phase, diagnostics, state.Set(ctx, &model))
}
