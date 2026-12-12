package provider

import (
	"context"
	"strings"

	"github.com/focusnetcloud/terraform-provider-fcs/internal/client"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type natEgressDefaultResource struct{ client *client.Client }

type natEgressDefaultModel struct {
	GatewayID types.String `tfsdk:"gateway_id"`
	Mode      types.String `tfsdk:"mode"`
}

func NewNATEgressDefaultResource() resource.Resource { return &natEgressDefaultResource{} }

func (r *natEgressDefaultResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_nat_gateway_egress_default"
}

func (r *natEgressDefaultResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Sets the egress default for the whole NAT gateway. Use a single Terraform resource address per gateway. Destroy releases Terraform management and leaves the configured mode in place.",
		Attributes: map[string]schema.Attribute{
			"gateway_id": natGatewayAttribute(),
			"mode":       natEgressModeAttribute("Default mode, allow or deny. State reflects the configuration confirmed by GET. Data-plane enforcement is outside this resource's scope."),
		},
	}
}

func natEgressModeAttribute(description string) schema.StringAttribute {
	return schema.StringAttribute{Required: true, Description: description, Validators: []validator.String{stringvalidator.OneOf("allow", "deny")}}
}

func (r *natEgressDefaultResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	configureNATClient(ctx, req.ProviderData, &resp.Diagnostics, &r.client)
}

func (r *natEgressDefaultResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.apply(ctx, req.Plan, &resp.State, "create", &resp.Diagnostics)
}

func (r *natEgressDefaultResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	r.apply(ctx, req.Plan, &resp.State, "update", &resp.Diagnostics)
}

func (r *natEgressDefaultResource) apply(ctx context.Context, plan tfsdk.Plan, state *tfsdk.State, phase string, diagnostics *diag.Diagnostics) {
	var model natEgressDefaultModel
	natStateDiagnostics(ctx, phase, diagnostics, plan.Get(ctx, &model))
	if diagnostics.HasError() {
		return
	}
	gatewayID, mode := model.GatewayID.ValueString(), model.Mode.ValueString()
	if _, err := r.client.PutEgressDefault(ctx, gatewayID, mode, client.NewNATIdempotencyKey()); err != nil {
		natRuleError(ctx, diagnostics, phase, "nat_egress_default_write_failed", "Could not set the egress default", err)
		return
	}
	configured, err := r.client.GetEgressDefault(ctx, gatewayID)
	if err != nil {
		natRuleError(ctx, diagnostics, phase, "nat_egress_default_read_failed", "Could not confirm the configured egress default", err)
		return
	}
	if configured.Mode != mode {
		natRuleError(ctx, diagnostics, phase, "nat_egress_default_conflict", "The confirmed egress default differs from the requested mode", nil)
		return
	}
	natStateDiagnostics(ctx, phase, diagnostics, state.Set(ctx, &model))
}

func (r *natEgressDefaultResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var model natEgressDefaultModel
	if !natReadRuleState(ctx, &req.State, &model, &resp.Diagnostics) {
		return
	}
	configured, err := r.client.GetEgressDefault(ctx, model.GatewayID.ValueString())
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		natRuleError(ctx, &resp.Diagnostics, "read", "nat_egress_default_read_failed", "Could not read the egress default", err)
		return
	}
	model.Mode = types.StringValue(configured.Mode)
	natStateDiagnostics(ctx, "read", &resp.Diagnostics, resp.State.Set(ctx, &model))
}

func (r *natEgressDefaultResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {
	// The default is gateway configuration. Destroy only releases management.
}

func (r *natEgressDefaultResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if strings.TrimSpace(req.ID) == "" || strings.Contains(req.ID, "/") {
		natRuleError(ctx, &resp.Diagnostics, "import", "nat_import_id_invalid", "Expected a gateway_id as the import ID", nil)
		return
	}
	configured, err := r.client.GetEgressDefault(ctx, req.ID)
	if err != nil {
		natRuleError(ctx, &resp.Diagnostics, "import", "nat_egress_default_read_failed", "Could not read the egress default", err)
		return
	}
	model := natEgressDefaultModel{GatewayID: types.StringValue(req.ID), Mode: types.StringValue(configured.Mode)}
	natStateDiagnostics(ctx, "import", &resp.Diagnostics, resp.State.Set(ctx, &model))
}
