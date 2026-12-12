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

const natSNATRuleType = "fcs_nat_gateway_snat_rule"

type natSNATRuleResource struct{ client *client.Client }

type natSNATRuleModel struct {
	natRuleScope
	InternalCIDR     types.String `tfsdk:"internal_cidr"`
	OutboundPublicIP types.String `tfsdk:"outbound_public_ip"`
	Description      types.String `tfsdk:"description"`
	ClusterBindingID types.String `tfsdk:"cluster_binding_id"`
}

func NewNATSNATRuleResource() resource.Resource { return &natSNATRuleResource{} }

func (r *natSNATRuleResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_nat_gateway_snat_rule"
}

func (r *natSNATRuleResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attrs := natRuleAttributes()
	internalCIDR := natImmutableString(true, "Internal source network in CIDR notation.")
	internalCIDR.Validators = []validator.String{natCanonicalNetwork{}}
	attrs["internal_cidr"] = internalCIDR
	attrs["outbound_public_ip"] = natImmutableString(true, "Public source IP used by this rule.")
	attrs["description"] = natImmutableString(false, "Optional description.")
	attrs["cluster_binding_id"] = schema.StringAttribute{Computed: true, Description: "ID of the NAT gateway cluster binding, when set."}
	resp.Schema = schema.Schema{
		Attributes:  attrs,
		Description: "Manages a source NAT rule on a NAT gateway. Changes to the inputs require replacement.",
	}
}

func (r *natSNATRuleResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	configureNATClient(ctx, req.ProviderData, &resp.Diagnostics, &r.client)
}

func (r *natSNATRuleResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan natSNATRuleModel
	natStateDiagnostics(ctx, "create", &resp.Diagnostics, req.Plan.Get(ctx, &plan))
	if resp.Diagnostics.HasError() {
		return
	}
	scope := plan.scope()
	input := client.SNATRuleInput{
		InternalCIDR:     plan.InternalCIDR.ValueString(),
		OutboundPublicIP: plan.OutboundPublicIP.ValueString(),
		Description:      plan.Description.ValueStringPointer(),
	}
	comparison := input
	comparison.OutboundPublicIP = natIP(input.OutboundPublicIP)
	if !natNoDuplicate(ctx, scope, r.client.ListSNATRulesRaw, comparison, natSNATRuleType, &resp.Diagnostics) {
		return
	}
	created, err := r.client.CreateSNATRule(ctx, scope.GatewayID, scope.ClusterUUID, input, client.NewNATIdempotencyKey())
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

func (r *natSNATRuleResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var model natSNATRuleModel
	if !natReadRuleState(ctx, &req.State, &model, &resp.Diagnostics) {
		return
	}
	scope := model.scope()
	entry, absent := natFindOwnRule(ctx, scope, r.client.ListSNATRulesRaw, "read", &resp.Diagnostics)
	if absent {
		resp.State.RemoveResource(ctx)
		return
	}
	if entry != nil {
		setNATSNATRuleState(ctx, &resp.State, model, scope, entry, "read", &resp.Diagnostics)
	}
}

func (r *natSNATRuleResource) Update(ctx context.Context, _ resource.UpdateRequest, resp *resource.UpdateResponse) {
	natRuleError(ctx, &resp.Diagnostics, "update", "nat_rule_replace_required", "All gateway rule inputs require replacement", nil)
}

func (r *natSNATRuleResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var model natSNATRuleModel
	natStateDiagnostics(ctx, "delete", &resp.Diagnostics, req.State.Get(ctx, &model))
	if !resp.Diagnostics.HasError() {
		natDeleteRule(ctx, model.scope(), r.client.ListSNATRulesRaw, r.client.DeleteSNATRule, &resp.Diagnostics)
	}
}

func (r *natSNATRuleResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	scope, entry := natImportRule(ctx, req.ID, r.client.ListSNATRulesRaw, &resp.Diagnostics)
	if entry != nil {
		setNATSNATRuleState(ctx, &resp.State, natSNATRuleModel{}, scope, entry, "import", &resp.Diagnostics)
	}
}

func setNATSNATRuleState(ctx context.Context, state *tfsdk.State, prior natSNATRuleModel, scope natScope, entry json.RawMessage, phase string, diagnostics *diag.Diagnostics) {
	var rule client.SNATRule
	if err := json.Unmarshal(entry, &rule); err != nil || rule.InternalCIDR == "" || rule.OutboundPublicIP == "" {
		natRuleError(ctx, diagnostics, phase, "nat_rule_invalid", "Could not decode the selected gateway rule", err)
		return
	}
	model := natSNATRuleModel{
		natRuleScope:     scope.state(),
		InternalCIDR:     types.StringValue(rule.InternalCIDR),
		OutboundPublicIP: types.StringValue(rule.OutboundPublicIP),
		Description:      types.StringPointerValue(rule.Description),
		ClusterBindingID: types.StringPointerValue(rule.ClusterBindingID),
	}
	if natIP(prior.OutboundPublicIP.ValueString()) == rule.OutboundPublicIP {
		model.OutboundPublicIP = prior.OutboundPublicIP
	}
	natStateDiagnostics(ctx, phase, diagnostics, state.Set(ctx, &model))
}
