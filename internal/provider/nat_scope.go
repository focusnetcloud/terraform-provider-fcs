package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"strings"

	"github.com/focusnetcloud/terraform-provider-fcs/internal/client"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type natScope struct{ GatewayID, ClusterUUID, ID string }

func parseNATImportID(raw string) (natScope, error) {
	parts := strings.Split(raw, "/")
	for _, part := range parts {
		if strings.TrimSpace(part) == "" {
			return natScope{}, errors.New("expected gateway_id/id or gateway_id/cluster_uuid/id")
		}
	}
	switch len(parts) {
	case 2:
		return natScope{GatewayID: parts[0], ID: parts[1]}, nil
	case 3:
		return natScope{GatewayID: parts[0], ClusterUUID: parts[1], ID: parts[2]}, nil
	default:
		return natScope{}, errors.New("expected gateway_id/id or gateway_id/cluster_uuid/id")
	}
}

func (s natScope) query() url.Values {
	if s.ClusterUUID == "" {
		return nil
	}
	return url.Values{"cluster_uuid": {s.ClusterUUID}}
}

func (s natScope) importID() string {
	if s.ClusterUUID == "" {
		return s.GatewayID + "/" + s.ID
	}
	return s.GatewayID + "/" + s.ClusterUUID + "/" + s.ID
}

func importHint(resourceType, importID string) string {
	return fmt.Sprintf("terraform import %s.example '%s'", resourceType, strings.ReplaceAll(importID, "'", "'\\''"))
}

// natRuleScope is the shared identity stored by the gateway rule resources.
type natRuleScope struct {
	GatewayID   types.String `tfsdk:"gateway_id"`
	ClusterUUID types.String `tfsdk:"cluster_uuid"`
	ID          types.String `tfsdk:"id"`
}

func (m natRuleScope) scope() natScope {
	return natScope{GatewayID: m.GatewayID.ValueString(), ClusterUUID: m.ClusterUUID.ValueString(), ID: m.ID.ValueString()}
}

func (s natScope) state() natRuleScope {
	return natRuleScope{
		GatewayID: types.StringValue(s.GatewayID), ClusterUUID: natClusterValue(s.ClusterUUID), ID: types.StringValue(s.ID),
	}
}

func natClusterValue(clusterUUID string) types.String {
	if clusterUUID == "" {
		return types.StringNull()
	}
	return types.StringValue(clusterUUID)
}

func natGatewayAttribute() schema.StringAttribute {
	attr := natImmutableString(true, "ID of the NAT gateway. Changing it requires replacement.")
	attr.Validators = []validator.String{stringvalidator.LengthAtLeast(1)}
	return attr
}

func natRuleAttributes() map[string]schema.Attribute {
	cluster := natImmutableString(false, "UUID of the cluster binding's cluster. Required on fabric gateways.")
	cluster.Validators = []validator.String{stringvalidator.LengthAtLeast(1)}
	return map[string]schema.Attribute{
		"gateway_id":   natGatewayAttribute(),
		"cluster_uuid": cluster,
		"id": schema.StringAttribute{
			Computed: true, Description: "ID of the rule on the NAT gateway.",
			PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
		},
	}
}

func natIP(value string) string {
	if address, err := netip.ParseAddr(value); err == nil {
		return address.String()
	}
	return value
}

func natNetwork(value string) string {
	text := strings.TrimSpace(value)
	if prefix, err := netip.ParsePrefix(text); err == nil {
		return prefix.Masked().String()
	}
	if address, err := netip.ParseAddr(text); err == nil {
		return netip.PrefixFrom(address, address.BitLen()).String()
	}
	return ""
}

type natCanonicalNetwork struct{ allowDomain bool }

func (natCanonicalNetwork) Description(context.Context) string {
	return "Use the canonical CIDR, with network bits only and /32 or /128 for a single host."
}

func (v natCanonicalNetwork) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v natCanonicalNetwork) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	value := req.ConfigValue.ValueString()
	canonical := natNetwork(value)
	if canonical == "" {
		if v.allowDomain && !strings.Contains(value, "/") {
			return
		}
		client.LogNATEvent(ctx, "validate", "failed", "nat_network_invalid", "", "Invalid NAT network")
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid NAT network", v.Description(ctx))
		return
	}
	if canonical != value {
		client.LogNATEvent(ctx, "validate", "failed", "nat_network_noncanonical", "", "NAT network is not in canonical form")
		resp.Diagnostics.AddAttributeError(req.Path, "Non-canonical NAT network", fmt.Sprintf("Use %q instead.", canonical))
	}
}

func natImmutableString(required bool, description string) schema.StringAttribute {
	return schema.StringAttribute{
		Required: required, Optional: !required, Description: description,
		PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
	}
}

func configureNATClient(ctx context.Context, data any, diagnostics *diag.Diagnostics, target **client.Client) {
	if data == nil {
		return // Provider configuration is unavailable during validation.
	}
	c, ok := data.(*client.Client)
	if !ok {
		natRuleError(ctx, diagnostics, "configure", "nat_configure_failed", "Unexpected resource configuration", nil)
		return
	}
	*target = c
}

func natRuleError(ctx context.Context, diagnostics *diag.Diagnostics, phase, fallback, message string, err error) {
	code := client.NATErrorCode(err, fallback)
	var apiErr *client.APIError
	correlationID, metadata := "", ""
	if errors.As(err, &apiErr) {
		if apiErr.Detail != "" {
			message += ": " + apiErr.Detail
		}
		correlationID = apiErr.CorrelationID
		metadata = fmt.Sprintf(" (HTTP %d, code %s).", apiErr.StatusCode, code)
		if correlationID != "" {
			metadata += " Correlation ID: " + correlationID
		}
	} else if err != nil {
		message += ": " + err.Error()
	}
	client.LogNATEvent(ctx, phase, "failed", code, correlationID, message)
	diagnostics.AddError("NAT Gateway request failed", message+metadata)
}

func natStateDiagnostics(ctx context.Context, phase string, target *diag.Diagnostics, stateDiags diag.Diagnostics) {
	target.Append(stateDiags...)
	if stateDiags.HasError() {
		client.LogNATEvent(ctx, phase, "failed", "nat_state_failed", "", "Could not convert Terraform state or configuration")
	}
}

func natListWarnings(ctx context.Context, diagnostics *diag.Diagnostics, phase string, warnings []client.ListWarning) {
	for _, warning := range warnings {
		message := fmt.Sprintf("object_id=%s: %s", warning.ObjectID, warning.Reason)
		client.LogNATEvent(ctx, phase, "skipped", warning.Code, "", message)
		diagnostics.AddWarning("Unreadable foreign NAT Gateway list entry", message)
	}
}

type natRuleList func(context.Context, string, string) ([]byte, error)

func natFindOwnRule(ctx context.Context, scope natScope, list natRuleList, phase string, diagnostics *diag.Diagnostics) (entry json.RawMessage, absent bool) {
	raw, err := list(ctx, scope.GatewayID, scope.ClusterUUID)
	if client.IsNotFound(err) {
		return nil, true
	}
	if err != nil {
		natRuleError(ctx, diagnostics, phase, "nat_list_failed", "Could not list gateway rules", err)
		return nil, false
	}
	return natFindOwnRuleInList(ctx, raw, "id", scope.ID, phase, diagnostics)
}

func natFindOwnRuleInList(ctx context.Context, raw []byte, idField, id, phase string, diagnostics *diag.Diagnostics) (entry json.RawMessage, absent bool) {
	entry, found, incomplete, warnings, err := client.FindInList(raw, idField, id)
	natListWarnings(ctx, diagnostics, phase, warnings)
	if err != nil {
		natRuleError(ctx, diagnostics, phase, "nat_list_invalid", "Could not decode the gateway rule list", err)
		return nil, false
	}
	if !found {
		return nil, !incomplete
	}
	var ownership client.NATOwnership
	if err := json.Unmarshal(entry, &ownership); err != nil {
		natRuleError(ctx, diagnostics, phase, "nat_ownership_invalid", "Could not verify the selected rule's ownership", err)
		return nil, false
	}
	if ownership.Protected() {
		natRuleError(ctx, diagnostics, phase, "nat_rule_protected", "The selected rule is managed by the platform", nil)
		return nil, false
	}
	return entry, false
}

func natNoDuplicate(ctx context.Context, scope natScope, list natRuleList, input any, resourceType string, diagnostics *diag.Diagnostics) bool {
	raw, err := list(ctx, scope.GatewayID, scope.ClusterUUID)
	if err != nil {
		natRuleError(ctx, diagnostics, "create", "nat_list_failed", "Could not list gateway rules before creation", err)
		return false
	}
	id, ok := natIdenticalRule(ctx, raw, "id", input, diagnostics)
	if id != "" {
		scope.ID = id
		natDuplicate(ctx, diagnostics, resourceType, scope)
		return false
	}
	return ok
}

func natIdenticalRule(ctx context.Context, raw []byte, idField string, input any, diagnostics *diag.Diagnostics) (string, bool) {
	encoded, err := json.Marshal(input)
	if err != nil {
		natRuleError(ctx, diagnostics, "create", "nat_comparison_invalid", "Could not encode input for the duplicate check", err)
		return "", false
	}
	var want map[string]any
	if err := json.Unmarshal(encoded, &want); err != nil {
		natRuleError(ctx, diagnostics, "create", "nat_comparison_invalid", "Could not decode input for the duplicate check", err)
		return "", false
	}
	id, _, warnings, err := client.FindIdentical(raw, idField, want)
	natListWarnings(ctx, diagnostics, "create", warnings)
	if err != nil {
		natRuleError(ctx, diagnostics, "create", "nat_list_invalid", "Could not compare gateway rules", err)
		return "", false
	}
	return id, true
}

func natDuplicate(ctx context.Context, diagnostics *diag.Diagnostics, resourceType string, scope natScope) {
	client.LogNATEvent(ctx, "create", "failed", "nat_rule_already_exists", "", "An identical NAT Gateway rule already exists")
	diagnostics.AddError("An identical NAT Gateway rule already exists", fmt.Sprintf("Rule %s already exists. Import it into the intended Terraform address, for example: %s", scope.ID, importHint(resourceType, scope.importID())))
}

func natDeleteRule(ctx context.Context, scope natScope, list natRuleList, deleteRule func(context.Context, string, string, string) error, diagnostics *diag.Diagnostics) {
	_, absent := natFindOwnRule(ctx, scope, list, "delete", diagnostics)
	if absent || diagnostics.HasError() {
		return
	}
	if err := deleteRule(ctx, scope.GatewayID, scope.ClusterUUID, scope.ID); err != nil {
		natRuleError(ctx, diagnostics, "delete", "nat_rule_delete_failed", "Could not delete the gateway rule", err)
	}
}

func natImportRule(ctx context.Context, id string, list natRuleList, diagnostics *diag.Diagnostics) (natScope, json.RawMessage) {
	scope, err := parseNATImportID(id)
	if err != nil {
		natRuleError(ctx, diagnostics, "import", "nat_import_id_invalid", err.Error(), nil)
		return scope, nil
	}
	entry, _ := natFindOwnRule(ctx, scope, list, "import", diagnostics)
	if entry == nil && !diagnostics.HasError() {
		natRuleError(ctx, diagnostics, "import", "nat_rule_not_found", "The selected rule could not be found in the gateway rule list", nil)
	}
	return scope, entry
}

func natReadRuleState(ctx context.Context, state *tfsdk.State, model any, diagnostics *diag.Diagnostics) bool {
	natStateDiagnostics(ctx, "read", diagnostics, state.Get(ctx, model))
	return !diagnostics.HasError()
}
