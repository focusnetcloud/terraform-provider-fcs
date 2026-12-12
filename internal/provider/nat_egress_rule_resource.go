package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/focusnetcloud/terraform-provider-fcs/internal/client"
	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

const natEgressRuleType = "fcs_nat_gateway_egress_rule"

type natEgressRuleResource struct{ client *client.Client }

type natEgressRuleModel struct {
	natRuleScope
	Mode                 types.String `tfsdk:"mode"`
	SourceCIDR           types.String `tfsdk:"source_cidr"`
	SourcePortRange      types.String `tfsdk:"source_port_range"`
	DestinationCIDR      types.String `tfsdk:"destination_cidr"`
	DestinationPortRange types.String `tfsdk:"destination_port_range"`
	CIDROrDomain         types.String `tfsdk:"cidr_or_domain"`
	PortRange            types.String `tfsdk:"port_range"`
	Protocol             types.String `tfsdk:"protocol"`
	ScopeClusterID       types.String `tfsdk:"scope_cluster_id"`
	Priority             types.Int64  `tfsdk:"priority"`
	Description          types.String `tfsdk:"description"`
}

func NewNATEgressRuleResource() resource.Resource { return &natEgressRuleResource{} }

func (r *natEgressRuleResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_nat_gateway_egress_rule"
}

func (r *natEgressRuleResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attrs := natRuleAttributes()
	attrs["mode"] = natEgressModeAttribute("Rule mode, allow or deny.")
	attrs["source_cidr"] = natEgressString("Source IP or CIDR.", 253, natCanonicalNetwork{})
	attrs["source_port_range"] = natEgressString("Source port or ascending port range.", 20)
	attrs["destination_cidr"] = natEgressString("Destination IP or CIDR. Configure exactly one of destination_cidr and cidr_or_domain.", 253, natCanonicalNetwork{})
	attrs["destination_port_range"] = natEgressString("Destination port or ascending port range. Takes precedence over port_range.", 20)
	attrs["cidr_or_domain"] = natEgressString("Legacy alias for destination_cidr. Accepts an IP or CIDR.", 253, natCanonicalNetwork{allowDomain: true})
	attrs["port_range"] = natEgressString("Legacy alias for destination_port_range.", 20)
	attrs["scope_cluster_id"] = schema.StringAttribute{Optional: true, Description: "Cluster UUID to match. The API derives this scope from cluster_uuid on fabric gateways."}
	attrs["description"] = schema.StringAttribute{Optional: true, Description: "Optional description."}
	attrs["protocol"] = schema.StringAttribute{
		Optional: true, Computed: true, Default: stringdefault.StaticString("any"),
		Description: "Protocol, one of tcp, udp, icmp or any. Defaults to any.",
		Validators:  []validator.String{stringvalidator.OneOf("tcp", "udp", "icmp", "any")},
	}
	attrs["priority"] = schema.Int64Attribute{
		Optional: true, Computed: true, Default: int64default.StaticInt64(100),
		Description: "Priority from 1 to 1000. Defaults to 100.",
		Validators:  []validator.Int64{int64validator.Between(1, 1000)},
	}
	resp.Schema = schema.Schema{
		Attributes:  attrs,
		Description: "Manages an egress rule on a NAT gateway. To clear an existing optional source, port range, cluster match or description, Terraform replaces the rule because the API retains these fields on PATCH when they are null.",
	}
}

func natEgressString(description string, maxLength int, validators ...validator.String) schema.StringAttribute {
	return schema.StringAttribute{
		Optional: true, Description: description, Validators: append([]validator.String{stringvalidator.LengthAtMost(maxLength)}, validators...),
	}
}

func (r *natEgressRuleResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	configureNATClient(ctx, req.ProviderData, &resp.Diagnostics, &r.client)
}

func (r *natEgressRuleResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var model natEgressRuleModel
	natStateDiagnostics(ctx, "validate", &resp.Diagnostics, req.Config.Get(ctx, &model))
	if resp.Diagnostics.HasError() || model.DestinationCIDR.IsUnknown() || model.CIDROrDomain.IsUnknown() {
		return
	}
	if model.DestinationCIDR.IsNull() == model.CIDROrDomain.IsNull() ||
		(!model.DestinationCIDR.IsNull() && strings.TrimSpace(model.DestinationCIDR.ValueString()) == "") ||
		(!model.CIDROrDomain.IsNull() && strings.TrimSpace(model.CIDROrDomain.ValueString()) == "") {
		natRuleError(ctx, &resp.Diagnostics, "validate", "nat_egress_destination_invalid", "Configure exactly one non-empty destination_cidr or cidr_or_domain", nil)
	}
}

func (r *natEgressRuleResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() || req.State.Raw.IsNull() {
		return
	}
	var prior, plan natEgressRuleModel
	natStateDiagnostics(ctx, "plan", &resp.Diagnostics, req.State.Get(ctx, &prior))
	natStateDiagnostics(ctx, "plan", &resp.Diagnostics, req.Plan.Get(ctx, &plan))
	if resp.Diagnostics.HasError() {
		return
	}
	for _, field := range []struct {
		name        string
		prior, plan types.String
	}{
		{"source_cidr", prior.SourceCIDR, plan.SourceCIDR},
		{"source_port_range", prior.SourcePortRange, plan.SourcePortRange},
		{"scope_cluster_id", prior.ScopeClusterID, plan.ScopeClusterID},
		{"description", prior.Description, plan.Description},
		{"destination_port_range", prior.DestinationPortRange, plan.DestinationPortRange},
		{"port_range", prior.PortRange, plan.PortRange},
	} {
		if field.prior.IsNull() || !field.plan.IsNull() {
			continue
		}
		if (field.name == "destination_port_range" || field.name == "port_range") &&
			(!plan.DestinationPortRange.IsNull() || !plan.PortRange.IsNull()) {
			continue // Switching the alias keeps a destination port configured.
		}
		resp.RequiresReplace = append(resp.RequiresReplace, path.Root(field.name))
	}
}

func (m natEgressRuleModel) input() client.EgressRuleInput {
	return client.EgressRuleInput{
		Mode: m.Mode.ValueString(), SourceCIDR: m.SourceCIDR.ValueStringPointer(), SourcePortRange: m.SourcePortRange.ValueStringPointer(),
		DestinationCIDR: m.DestinationCIDR.ValueStringPointer(), DestinationPortRange: m.DestinationPortRange.ValueStringPointer(),
		CIDROrDomain: m.CIDROrDomain.ValueStringPointer(), PortRange: m.PortRange.ValueStringPointer(),
		Protocol: m.Protocol.ValueString(), ScopeClusterID: m.ScopeClusterID.ValueStringPointer(), Priority: m.Priority.ValueInt64(),
		Description: m.Description.ValueStringPointer(),
	}
}

func egressPreferred(value, alias *string) *string {
	if value == nil || *value == "" {
		return alias
	}
	return value
}

func normalizedEgressPort(value *string) *string {
	if value == nil || *value == "" {
		return nil
	}
	normalized := strings.TrimSpace(*value)
	return &normalized
}

func egressComparison(input client.EgressRuleInput, scope natScope) map[string]any {
	cluster := input.ScopeClusterID
	if cluster == nil && scope.ClusterUUID != "" {
		cluster = &scope.ClusterUUID
	}
	return map[string]any{
		"mode": input.Mode, "protocol": input.Protocol, "priority": input.Priority, "description": input.Description,
		"source_cidr":            input.SourceCIDR,
		"source_port_range":      normalizedEgressPort(input.SourcePortRange),
		"destination_cidr":       egressPreferred(input.DestinationCIDR, input.CIDROrDomain),
		"destination_port_range": normalizedEgressPort(egressPreferred(input.DestinationPortRange, input.PortRange)),
		"scope_cluster_id":       cluster,
	}
}

func (r *natEgressRuleResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan natEgressRuleModel
	natStateDiagnostics(ctx, "create", &resp.Diagnostics, req.Plan.Get(ctx, &plan))
	if resp.Diagnostics.HasError() {
		return
	}
	scope, input := plan.scope(), plan.input()
	if !natNoDuplicate(ctx, scope, r.client.ListEgressRulesRaw, egressComparison(input, scope), natEgressRuleType, &resp.Diagnostics) {
		return
	}
	rule, status, err := r.client.CreateEgressRule(ctx, scope.GatewayID, scope.ClusterUUID, input, client.NewNATIdempotencyKey())
	if err != nil {
		natRuleError(ctx, &resp.Diagnostics, "create", "nat_egress_rule_create_failed", "Could not create the egress rule", err)
		return
	}
	if rule.ID == "" || rule.Protected() {
		natRuleError(ctx, &resp.Diagnostics, "create", "nat_egress_rule_invalid", "The response did not identify a customer-managed egress rule", nil)
		return
	}
	scope.ID = rule.ID
	if status == http.StatusOK {
		natDuplicate(ctx, &resp.Diagnostics, natEgressRuleType, scope)
		return
	}
	setNATEgressRuleState(ctx, &resp.State, plan, scope, rule, "create", &resp.Diagnostics)
}

func (r *natEgressRuleResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var model natEgressRuleModel
	if !natReadRuleState(ctx, &req.State, &model, &resp.Diagnostics) {
		return
	}
	scope := model.scope()
	entry, absent := natFindOwnRule(ctx, scope, r.client.ListEgressRulesRaw, "read", &resp.Diagnostics)
	if absent {
		resp.State.RemoveResource(ctx)
		return
	}
	if entry != nil {
		readNATEgressRuleState(ctx, &resp.State, model, scope, entry, "read", &resp.Diagnostics)
	}
}

func (r *natEgressRuleResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, prior natEgressRuleModel
	natStateDiagnostics(ctx, "update", &resp.Diagnostics, req.Plan.Get(ctx, &plan))
	natStateDiagnostics(ctx, "update", &resp.Diagnostics, req.State.Get(ctx, &prior))
	if resp.Diagnostics.HasError() {
		return
	}
	scope := prior.scope()
	entry, _ := natFindOwnRule(ctx, scope, r.client.ListEgressRulesRaw, "update", &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	if entry == nil {
		natRuleError(ctx, &resp.Diagnostics, "update", "nat_egress_rule_not_found", "The selected egress rule could not be found in the gateway rule list", nil)
		return
	}
	rule, err := r.client.UpdateEgressRule(ctx, scope.GatewayID, scope.ClusterUUID, scope.ID, plan.input(), client.NewNATIdempotencyKey())
	if err != nil {
		natRuleError(ctx, &resp.Diagnostics, "update", "nat_egress_rule_update_failed", "Could not update the egress rule", err)
		return
	}
	setNATEgressRuleState(ctx, &resp.State, plan, scope, rule, "update", &resp.Diagnostics)
}

func (r *natEgressRuleResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var model natEgressRuleModel
	natStateDiagnostics(ctx, "delete", &resp.Diagnostics, req.State.Get(ctx, &model))
	if !resp.Diagnostics.HasError() {
		natDeleteRule(ctx, model.scope(), r.client.ListEgressRulesRaw, r.client.DeleteEgressRule, &resp.Diagnostics)
	}
}

func (r *natEgressRuleResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	scope, entry := natImportRule(ctx, req.ID, r.client.ListEgressRulesRaw, &resp.Diagnostics)
	if entry != nil {
		readNATEgressRuleState(ctx, &resp.State, natEgressRuleModel{}, scope, entry, "import", &resp.Diagnostics)
	}
}

func readNATEgressRuleState(ctx context.Context, state *tfsdk.State, prior natEgressRuleModel, scope natScope, entry json.RawMessage, phase string, diagnostics *diag.Diagnostics) {
	var rule client.EgressRule
	if err := json.Unmarshal(entry, &rule); err != nil {
		natRuleError(ctx, diagnostics, phase, "nat_egress_rule_invalid", "Could not decode the selected egress rule", err)
		return
	}
	setNATEgressRuleState(ctx, state, prior, scope, &rule, phase, diagnostics)
}

func setNATEgressRuleState(ctx context.Context, state *tfsdk.State, prior natEgressRuleModel, scope natScope, rule *client.EgressRule, phase string, diagnostics *diag.Diagnostics) {
	destination := egressPreferred(rule.DestinationCIDR, rule.CIDROrDomain)
	if rule.ID != scope.ID || rule.Protected() || destination == nil || (rule.Mode != "allow" && rule.Mode != "deny") {
		natRuleError(ctx, diagnostics, phase, "nat_egress_rule_invalid", "Could not confirm the selected customer-managed egress rule", nil)
		return
	}
	model := natEgressRuleModel{
		natRuleScope: scope.state(), Mode: types.StringValue(rule.Mode), Protocol: types.StringValue(rule.Protocol), Priority: types.Int64Value(rule.Priority),
		Description: types.StringPointerValue(rule.Description), ScopeClusterID: types.StringPointerValue(rule.ScopeClusterID),
		SourceCIDR:      types.StringPointerValue(rule.SourceCIDR),
		SourcePortRange: egressPortState(prior.SourcePortRange, rule.SourcePortRange),
	}
	if prior.ScopeClusterID.IsNull() && model.ScopeClusterID.ValueString() == scope.ClusterUUID {
		model.ScopeClusterID = types.StringNull()
	}
	if rule.Protocol == "" {
		model.Protocol = types.StringValue("any")
	}
	if rule.Priority == 0 {
		model.Priority = types.Int64Value(100)
	}
	// The API returns both names for the same field. Preserve the selected
	// Terraform spelling, and use the canonical name for import.
	if prior.CIDROrDomain.IsNull() {
		model.DestinationCIDR = types.StringPointerValue(destination)
	} else {
		model.CIDROrDomain = types.StringPointerValue(destination)
	}
	port := egressPreferred(rule.DestinationPortRange, rule.PortRange)
	if prior.DestinationPortRange.IsNull() && !prior.PortRange.IsNull() {
		model.PortRange = egressPortState(prior.PortRange, port)
	} else {
		model.DestinationPortRange = egressPortState(prior.DestinationPortRange, port)
		model.PortRange = prior.PortRange
	}
	natStateDiagnostics(ctx, phase, diagnostics, state.Set(ctx, &model))
}

func egressPortState(prior types.String, port *string) types.String {
	if port != nil && !prior.IsNull() && strings.TrimSpace(prior.ValueString()) == *port {
		return prior
	}
	return types.StringPointerValue(port)
}
