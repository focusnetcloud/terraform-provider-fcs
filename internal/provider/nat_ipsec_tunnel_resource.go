package provider

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"unicode/utf8"

	"github.com/focusnetcloud/terraform-provider-fcs/internal/client"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/listplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

const natIPsecTunnelType = "fcs_nat_gateway_ipsec_tunnel"

type natIPsecTunnelResource struct{ client *client.Client }

type natIPsecTunnelModel struct {
	natRuleScope
	Name             types.String   `tfsdk:"name"`
	Description      types.String   `tfsdk:"description"`
	RemotePeerIP     types.String   `tfsdk:"remote_peer_ip"`
	RemoteSubnets    []types.String `tfsdk:"remote_subnets"`
	LocalSubnets     []types.String `tfsdk:"local_subnets"`
	RemotePeerID     types.String   `tfsdk:"remote_peer_id"`
	LocalID          types.String   `tfsdk:"local_id"`
	IKEVersion       types.Int64    `tfsdk:"ike_version"`
	AuthMethod       types.String   `tfsdk:"auth_method"`
	Phase1Settings   types.String   `tfsdk:"phase1_settings"`
	Phase2Settings   types.String   `tfsdk:"phase2_settings"`
	Enabled          types.Bool     `tfsdk:"enabled"`
	PSK              types.String   `tfsdk:"psk"`
	PSKVersion       types.Int64    `tfsdk:"psk_version"`
	PSKConfigured    types.Bool     `tfsdk:"psk_configured"`
	ClusterBindingID types.String   `tfsdk:"cluster_binding_id"`
	Status           types.String   `tfsdk:"status"`
	LastHandshakeAt  types.String   `tfsdk:"last_handshake_at"`
}

func NewNATIPsecTunnelResource() resource.Resource { return &natIPsecTunnelResource{} }

func (r *natIPsecTunnelResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_nat_gateway_ipsec_tunnel"
}

func (r *natIPsecTunnelResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attrs := natRuleAttributes()
	attrs["name"] = natImmutableString(true, "Tunnel name.")
	attrs["description"] = natImmutableString(false, "Optional description.")
	attrs["remote_peer_ip"] = natImmutableString(true, "Address of the remote IPsec peer.")
	attrs["remote_subnets"] = schema.ListAttribute{
		Required: true, ElementType: types.StringType, Description: "Networks behind the remote peer.",
		PlanModifiers: []planmodifier.List{listplanmodifier.RequiresReplace()},
	}
	attrs["local_subnets"] = schema.ListAttribute{
		Required: true, ElementType: types.StringType, Description: "Networks behind the NAT gateway.",
		PlanModifiers: []planmodifier.List{listplanmodifier.RequiresReplace()},
	}
	attrs["remote_peer_id"] = natImmutableString(false, "Identity of the remote peer.")
	attrs["local_id"] = natImmutableString(false, "Local IPsec identity.")
	attrs["ike_version"] = schema.Int64Attribute{
		Optional: true, Computed: true, Default: int64default.StaticInt64(2), Description: "IKE version (1 or 2).",
		PlanModifiers: []planmodifier.Int64{int64planmodifier.RequiresReplace()},
	}
	authMethod := natImmutableString(false, "Authentication method: psk, rsa, or cert.")
	authMethod.Computed = true
	authMethod.Default = stringdefault.StaticString("psk")
	attrs["auth_method"] = authMethod
	attrs["phase1_settings"] = natImmutableString(false, "Phase 1 settings as a JSON object.")
	attrs["phase2_settings"] = natImmutableString(false, "Phase 2 settings as a JSON object.")
	attrs["enabled"] = schema.BoolAttribute{
		Optional: true, Computed: true, Default: booldefault.StaticBool(true), Description: "Whether the tunnel is enabled.",
		PlanModifiers: []planmodifier.Bool{boolplanmodifier.RequiresReplace()},
	}
	attrs["psk"] = schema.StringAttribute{
		Optional: true, WriteOnly: true, Sensitive: true,
		Description: "Pre-shared key for PSK authentication. Requires Terraform 1.11 or later. Supply it with an ephemeral variable.",
	}
	attrs["psk_version"] = schema.Int64Attribute{
		Optional: true, Description: "Required when creating a tunnel with a pre-shared key. Increment to replace the tunnel when rotating the key.",
		PlanModifiers: []planmodifier.Int64{int64planmodifier.RequiresReplaceIf(
			func(_ context.Context, req planmodifier.Int64Request, resp *int64planmodifier.RequiresReplaceIfFuncResponse) {
				resp.RequiresReplace = !req.StateValue.IsNull()
			}, "Requires replacement once the key version is recorded.", "Requires replacement once the key version is recorded.",
		)},
	}
	attrs["psk_configured"] = schema.BoolAttribute{Computed: true, Description: "Whether the API has a pre-shared key configured."}
	attrs["cluster_binding_id"] = schema.StringAttribute{Computed: true, Description: "Cluster binding ID when the tunnel is scoped to a binding."}
	attrs["status"] = schema.StringAttribute{Computed: true, Description: "Tunnel status reported by the API."}
	attrs["last_handshake_at"] = schema.StringAttribute{Computed: true, Description: "Time of the last handshake, when available."}
	resp.Schema = schema.Schema{
		Attributes: attrs,
		Description: "Manages an IPsec tunnel on a NAT gateway. Changes to tunnel configuration require replacement. " +
			"Import using gateway_id/id or gateway_id/cluster_uuid/id. Setting psk_version for the first time on an imported tunnel keeps its current key. " +
			"When importing, use the phase settings from the imported state or reproduce the same JSON with jsonencode to avoid a replacement due to formatting.",
	}
}

func (r *natIPsecTunnelResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	configureNATClient(ctx, req.ProviderData, &resp.Diagnostics, &r.client)
}

func (r *natIPsecTunnelResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	// Check the key before Terraform creates or replaces the tunnel.
	if req.Plan.Raw.IsNull() || req.Plan.Raw.Equal(req.State.Raw) {
		return
	}
	if ipsecVersionAdoption(ctx, req.State, req.Plan, "plan", &resp.Diagnostics) || resp.Diagnostics.HasError() {
		return
	}
	var authMethod types.String
	natStateDiagnostics(ctx, "plan", &resp.Diagnostics, req.Plan.GetAttribute(ctx, path.Root("auth_method"), &authMethod))
	if resp.Diagnostics.HasError() || authMethod.IsUnknown() {
		return
	}
	ipsecPSK(ctx, req.Config, authMethod.ValueString(), "plan", &resp.Diagnostics)
	if !resp.Diagnostics.HasError() && req.State.Raw.IsNull() && authMethod.ValueString() == "psk" {
		versionPath := path.Root("psk_version")
		var version types.Int64
		natStateDiagnostics(ctx, "plan", &resp.Diagnostics, req.Plan.GetAttribute(ctx, versionPath, &version))
		if !resp.Diagnostics.HasError() && version.IsNull() {
			const message = "psk_version is required when psk is set"
			client.LogNATEvent(ctx, "plan", "failed", "nat_ipsec_psk_version_required", "", message)
			resp.Diagnostics.AddAttributeError(versionPath, "Missing IPsec key version", message)
		}
	}
}

func ipsecPSK(ctx context.Context, config tfsdk.Config, authMethod, phase string, diagnostics *diag.Diagnostics) types.String {
	var psk types.String
	natStateDiagnostics(ctx, phase, diagnostics, config.GetAttribute(ctx, path.Root("psk"), &psk))
	if diagnostics.HasError() || psk.IsUnknown() && phase == "plan" {
		return psk
	}
	value := psk.ValueString()
	var message string
	switch {
	case authMethod == "psk" && value == "":
		message = "PSK authentication requires a pre-shared key."
	case authMethod == "psk" && (utf8.RuneCountInString(value) < 16 || utf8.RuneCountInString(value) > 256 ||
		strings.TrimSpace(value) != value || strings.ContainsFunc(value, func(r rune) bool { return r < 32 || r == 127 })):
		message = "The key must contain 16 to 256 characters without surrounding whitespace or control characters."
	case authMethod != "psk" && value != "":
		message = "Provide a pre-shared key only for PSK authentication."
	}
	if message != "" {
		client.LogNATEvent(ctx, phase, "failed", "nat_ipsec_psk_invalid", "", "Invalid IPsec key configuration")
		diagnostics.AddAttributeError(path.Root("psk"), "Invalid IPsec key configuration", message)
	}
	return psk
}

func (r *natIPsecTunnelResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan natIPsecTunnelModel
	natStateDiagnostics(ctx, "create", &resp.Diagnostics, req.Plan.Get(ctx, &plan))
	if resp.Diagnostics.HasError() {
		return
	}
	input := client.IPsecTunnelInput{
		Name: plan.Name.ValueString(), Description: plan.Description.ValueStringPointer(),
		RemotePeerIP:  natIP(plan.RemotePeerIP.ValueString()),
		RemoteSubnets: ipsecSubnetStrings(plan.RemoteSubnets), LocalSubnets: ipsecSubnetStrings(plan.LocalSubnets),
		RemotePeerID: plan.RemotePeerID.ValueStringPointer(), LocalID: plan.LocalID.ValueStringPointer(),
		IKEVersion: plan.IKEVersion.ValueInt64(), AuthMethod: plan.AuthMethod.ValueString(),
		Enabled: plan.Enabled.ValueBool(),
	}
	for _, setting := range []struct {
		value types.String
		wire  *json.RawMessage
	}{{plan.Phase1Settings, &input.Phase1Settings}, {plan.Phase2Settings, &input.Phase2Settings}} {
		if setting.value.IsNull() {
			continue
		}
		if _, err := ipsecSettings(setting.value.ValueString()); err != nil {
			natRuleError(ctx, &resp.Diagnostics, "create", "nat_ipsec_settings_invalid", "Phase settings must be JSON objects", nil)
			return
		}
		*setting.wire = json.RawMessage(setting.value.ValueString())
	}
	scope := plan.scope()
	if !natNoDuplicate(ctx, scope, r.client.ListIPsecTunnelsRaw, input, natIPsecTunnelType, &resp.Diagnostics) {
		return
	}
	psk := ipsecPSK(ctx, req.Config, input.AuthMethod, "create", &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	tunnel, err := r.client.CreateIPsecTunnel(ctx, scope.GatewayID, scope.ClusterUUID, input, psk.ValueStringPointer(), client.NewNATIdempotencyKey())
	if err != nil {
		natRuleError(ctx, &resp.Diagnostics, "create", "nat_ipsec_create_failed", "Could not create the IPsec tunnel", err)
		return
	}
	if tunnel.ID == "" || tunnel.Protected() {
		natRuleError(ctx, &resp.Diagnostics, "create", "nat_ipsec_invalid", "The response did not identify a customer-managed tunnel", nil)
		return
	}
	plan.ID = types.StringValue(tunnel.ID)
	plan.setObserved(tunnel)
	natStateDiagnostics(ctx, "create", &resp.Diagnostics, resp.State.Set(ctx, &plan))
}

func (r *natIPsecTunnelResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var prior natIPsecTunnelModel
	if !natReadRuleState(ctx, &req.State, &prior, &resp.Diagnostics) {
		return
	}
	scope := prior.scope()
	entry, absent := natFindOwnRule(ctx, scope, r.client.ListIPsecTunnelsRaw, "read", &resp.Diagnostics)
	if absent {
		resp.State.RemoveResource(ctx)
		return
	}
	if entry != nil {
		setNATIPsecTunnelState(ctx, &resp.State, prior, scope, entry, "read", &resp.Diagnostics)
	}
}

func (r *natIPsecTunnelResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if !ipsecVersionAdoption(ctx, req.State, req.Plan, "update", &resp.Diagnostics) {
		if !resp.Diagnostics.HasError() {
			natRuleError(ctx, &resp.Diagnostics, "update", "nat_ipsec_replace_required", "Tunnel configuration changes require replacement", nil)
		}
		return
	}
	versionPath := path.Root("psk_version")
	var version types.Int64
	natStateDiagnostics(ctx, "update", &resp.Diagnostics, req.Plan.GetAttribute(ctx, versionPath, &version))
	if !resp.Diagnostics.HasError() {
		resp.State = req.State
		natStateDiagnostics(ctx, "update", &resp.Diagnostics, resp.State.SetAttribute(ctx, versionPath, version))
	}
}

func ipsecVersionAdoption(ctx context.Context, state tfsdk.State, plan tfsdk.Plan, phase string, diagnostics *diag.Diagnostics) bool {
	if state.Raw.IsNull() {
		return false
	}
	var prior, planned map[string]tftypes.Value
	if state.Raw.As(&prior) != nil || plan.Raw.As(&planned) != nil {
		natRuleError(ctx, diagnostics, phase, "nat_state_failed", "Could not compare the IPsec tunnel state and plan", nil)
		return false
	}
	version := planned["psk_version"]
	if !prior["psk_version"].IsNull() || version.IsNull() || !version.IsKnown() {
		return false
	}
	for name, value := range planned {
		switch name {
		case "psk_version", "psk_configured", "cluster_binding_id", "status", "last_handshake_at":
			// Computed observations can be unknown in an update plan.
		default:
			if !value.Equal(prior[name]) {
				return false
			}
		}
	}
	return true
}

func (r *natIPsecTunnelResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var model natIPsecTunnelModel
	natStateDiagnostics(ctx, "delete", &resp.Diagnostics, req.State.Get(ctx, &model))
	if !resp.Diagnostics.HasError() {
		natDeleteRule(ctx, model.scope(), r.client.ListIPsecTunnelsRaw, r.client.DeleteIPsecTunnel, &resp.Diagnostics)
	}
}

func (r *natIPsecTunnelResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	scope, entry := natImportRule(ctx, req.ID, r.client.ListIPsecTunnelsRaw, &resp.Diagnostics)
	if entry != nil {
		setNATIPsecTunnelState(ctx, &resp.State, natIPsecTunnelModel{}, scope, entry, "import", &resp.Diagnostics)
	}
}

func (m *natIPsecTunnelModel) setObserved(tunnel *client.IPsecTunnel) {
	m.PSK = types.StringNull()
	m.PSKConfigured = types.BoolValue(tunnel.PSKConfigured)
	m.ClusterBindingID = types.StringPointerValue(tunnel.ClusterBindingID)
	m.Status = types.StringValue(tunnel.Status)
	m.LastHandshakeAt = types.StringPointerValue(tunnel.LastHandshakeAt)
}

func setNATIPsecTunnelState(ctx context.Context, state *tfsdk.State, prior natIPsecTunnelModel, scope natScope, entry json.RawMessage, phase string, diagnostics *diag.Diagnostics) {
	var tunnel client.IPsecTunnel
	if err := json.Unmarshal(entry, &tunnel); err != nil || tunnel.RemotePeerIP == "" || tunnel.Status == "" {
		natRuleError(ctx, diagnostics, phase, "nat_ipsec_invalid", "Could not decode the selected IPsec tunnel", nil)
		return
	}
	model := natIPsecTunnelModel{
		natRuleScope: scope.state(),
		Name:         types.StringValue(tunnel.Name), Description: types.StringPointerValue(tunnel.Description),
		RemotePeerIP:  types.StringValue(tunnel.RemotePeerIP),
		RemoteSubnets: ipsecSubnetValues(tunnel.RemoteSubnets), LocalSubnets: ipsecSubnetValues(tunnel.LocalSubnets),
		RemotePeerID: types.StringPointerValue(tunnel.RemotePeerID), LocalID: types.StringPointerValue(tunnel.LocalID),
		IKEVersion: types.Int64Value(tunnel.IKEVersion), AuthMethod: types.StringValue(tunnel.AuthMethod),
		Enabled: types.BoolValue(tunnel.Enabled), PSKVersion: prior.PSKVersion,
	}
	if natIP(prior.RemotePeerIP.ValueString()) == tunnel.RemotePeerIP {
		model.RemotePeerIP = prior.RemotePeerIP
	}
	var err error
	model.Phase1Settings, err = ipsecSettingsState(tunnel.Phase1Settings, prior.Phase1Settings)
	if err == nil {
		model.Phase2Settings, err = ipsecSettingsState(tunnel.Phase2Settings, prior.Phase2Settings)
	}
	if err != nil {
		natRuleError(ctx, diagnostics, phase, "nat_ipsec_settings_invalid", "The tunnel response contains invalid phase settings", nil)
		return
	}
	model.setObserved(&tunnel)
	natStateDiagnostics(ctx, phase, diagnostics, state.Set(ctx, &model))
}

func ipsecSubnetStrings(values []types.String) []string {
	out := make([]string, len(values))
	for i, value := range values {
		out[i] = value.ValueString()
	}
	return out
}

func ipsecSubnetValues(values []string) []types.String {
	out := make([]types.String, len(values))
	for i, value := range values {
		out[i] = types.StringValue(value)
	}
	return out
}

func ipsecSettings(value string) (map[string]any, error) {
	var object map[string]any
	if !json.Valid([]byte(value)) {
		return nil, errors.New("invalid JSON")
	}
	decoder := json.NewDecoder(strings.NewReader(value))
	decoder.UseNumber()
	if err := decoder.Decode(&object); err != nil || object == nil {
		return nil, errors.New("expected a JSON object")
	}
	return object, nil
}

func ipsecSettingsState(raw json.RawMessage, prior types.String) (types.String, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return types.StringNull(), nil
	}
	object, err := ipsecSettings(string(raw))
	if err != nil {
		return types.StringNull(), err
	}
	old, err := ipsecSettings(prior.ValueString())
	if err == nil && reflect.DeepEqual(old, object) {
		return prior, nil
	}
	encoded, err := json.Marshal(object)
	return types.StringValue(string(encoded)), err
}
