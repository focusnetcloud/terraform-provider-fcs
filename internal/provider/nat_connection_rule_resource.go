package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"strconv"
	"time"

	"github.com/focusnetcloud/terraform-provider-fcs/internal/client"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

const (
	natConnectionRuleType  = "fcs_nat_gateway_connection_rule"
	natRevisionWaitTimeout = 10 * time.Minute
)

type natConnectionRuleResource struct{ client *client.Client }

type natConnectionRuleModel struct {
	GatewayID    string       `tfsdk:"gateway_id"`
	ConnectionID string       `tfsdk:"connection_id"`
	ID           types.String `tfsdk:"id"`
	Action       types.String `tfsdk:"action"`
	Enabled      types.Bool   `tfsdk:"enabled"`
	client.ConnectionRuleInput
}

func NewNATConnectionRuleResource() resource.Resource { return &natConnectionRuleResource{} }

func (r *natConnectionRuleResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_nat_gateway_connection_rule"
}

func (r *natConnectionRuleResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manages a rule of an existing NAT gateway connection. Import using gateway_id/connection_id/rule_id. " +
			"Chain rules for the same connection with depends_on because HTTP 412 revision conflicts require a fresh plan.",
		Attributes: map[string]schema.Attribute{
			"gateway_id":    natGatewayAttribute(),
			"connection_id": natImmutableString(true, "ID of the NAT gateway connection."),
			"id": schema.StringAttribute{
				Computed: true, Description: "ID of the connection rule.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"direction":              schema.StringAttribute{Required: true, Description: "Direction of the rule, a_to_b or b_to_a."},
			"source_binding_id":      schema.StringAttribute{Required: true, Description: "Cluster binding ID on the source gateway."},
			"destination_binding_id": schema.StringAttribute{Required: true, Description: "Cluster binding ID on the destination gateway."},
			"source_cidr": schema.StringAttribute{
				Required: true, Description: "Canonical IPv4 CIDR of the source.",
				Validators: []validator.String{natCanonicalNetwork{}},
			},
			"destination_cidr": schema.StringAttribute{
				Required: true, Description: "Canonical IPv4 CIDR of the destination.",
				Validators: []validator.String{natCanonicalNetwork{}},
			},
			"protocol":               schema.StringAttribute{Required: true, Description: "Protocol: tcp, udp, icmp, or any."},
			"destination_port_start": schema.Int64Attribute{Optional: true, Description: "First destination port, for TCP or UDP."},
			"destination_port_end":   schema.Int64Attribute{Optional: true, Description: "Last destination port, for TCP or UDP."},
			"priority":               schema.Int64Attribute{Optional: true, Computed: true, Default: int64default.StaticInt64(100), Description: "Rule priority from 1 to 1000."},
			"description":            schema.StringAttribute{Optional: true, Description: "Optional rule description."},
			"action":                 schema.StringAttribute{Computed: true, Description: "Action reported by the API."},
			"enabled":                schema.BoolAttribute{Computed: true, Description: "Whether the API reports the rule as enabled."},
		},
	}
}

func (r *natConnectionRuleResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	configureNATClient(ctx, req.ProviderData, &resp.Diagnostics, &r.client)
}

func (r *natConnectionRuleResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan natConnectionRuleModel
	natStateDiagnostics(ctx, "create", &resp.Diagnostics, req.Plan.Get(ctx, &plan))
	if resp.Diagnostics.HasError() {
		return
	}
	raw, etag, err := r.client.ListConnectionRules(ctx, plan.GatewayID, plan.ConnectionID)
	if err != nil {
		natRuleError(ctx, &resp.Diagnostics, "create", "nat_list_failed", "Could not list connection rules before creation", err)
		return
	}
	id, ok := natIdenticalRule(ctx, raw, "rule_id", plan.ConnectionRuleInput, &resp.Diagnostics)
	if !ok {
		return
	}
	if id != "" {
		natDuplicate(ctx, &resp.Diagnostics, natConnectionRuleType, natScope{GatewayID: plan.GatewayID, ClusterUUID: plan.ConnectionID, ID: id})
		return
	}
	target := connectionTargetRevision(ctx, etag, "create", &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	rule, err := r.client.CreateConnectionRule(ctx, plan.GatewayID, plan.ConnectionID, plan.ConnectionRuleInput, etag, client.NewNATIdempotencyKey())
	r.finishWrite(ctx, &resp.State, plan, rule, err, target, "create", &resp.Diagnostics)
}

func (r *natConnectionRuleResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var model natConnectionRuleModel
	if !natReadRuleState(ctx, &req.State, &model, &resp.Diagnostics) {
		return
	}
	rule, _, absent := r.readRule(ctx, model, "read", &resp.Diagnostics)
	if absent {
		resp.State.RemoveResource(ctx)
	} else if rule != nil {
		model.ConnectionRuleInput = rule.ConnectionRuleInput
		model.setObserved(rule)
		natStateDiagnostics(ctx, "read", &resp.Diagnostics, resp.State.Set(ctx, &model))
	}
}

func (r *natConnectionRuleResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var prior, plan natConnectionRuleModel
	natStateDiagnostics(ctx, "update", &resp.Diagnostics, req.State.Get(ctx, &prior))
	natStateDiagnostics(ctx, "update", &resp.Diagnostics, req.Plan.Get(ctx, &plan))
	if resp.Diagnostics.HasError() {
		return
	}
	rule, etag, _ := r.readRule(ctx, prior, "update", &resp.Diagnostics)
	if !checkConnectionRulePrior(ctx, prior, rule, "update", &resp.Diagnostics) {
		return
	}
	target := connectionTargetRevision(ctx, etag, "update", &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	updated, err := r.client.UpdateConnectionRule(ctx, prior.GatewayID, prior.ConnectionID, prior.ID.ValueString(), plan.ConnectionRuleInput, etag, client.NewNATIdempotencyKey())
	plan.ID = prior.ID
	r.finishWrite(ctx, &resp.State, plan, updated, err, target, "update", &resp.Diagnostics)
}

func (r *natConnectionRuleResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var model natConnectionRuleModel
	natStateDiagnostics(ctx, "delete", &resp.Diagnostics, req.State.Get(ctx, &model))
	if resp.Diagnostics.HasError() {
		return
	}
	rule, etag, absent := r.readRule(ctx, model, "delete", &resp.Diagnostics)
	if absent || resp.Diagnostics.HasError() {
		return
	}
	if rule != nil && !checkConnectionRulePrior(ctx, model, rule, "delete", &resp.Diagnostics) {
		return
	}
	// If the list is incomplete, let the API check the exact rule ID under If-Match.
	target := connectionTargetRevision(ctx, etag, "delete", &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.client.DeleteConnectionRule(ctx, model.GatewayID, model.ConnectionID, model.ID.ValueString(), etag, client.NewNATIdempotencyKey())
	if client.IsNotFound(err) {
		return
	}
	if err != nil {
		connectionWriteError(ctx, "delete", &resp.Diagnostics, err)
		return
	}
	r.wait(ctx, model, target, "delete", &resp.Diagnostics)
}

func (r *natConnectionRuleResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	scope, err := parseNATImportID(req.ID)
	if err != nil || scope.ClusterUUID == "" {
		natRuleError(ctx, &resp.Diagnostics, "import", "nat_import_id_invalid", "Expected gateway_id/connection_id/rule_id", nil)
		return
	}
	model := natConnectionRuleModel{GatewayID: scope.GatewayID, ConnectionID: scope.ClusterUUID, ID: types.StringValue(scope.ID)}
	rule, _, _ := r.readRule(ctx, model, "import", &resp.Diagnostics)
	if rule == nil {
		if !resp.Diagnostics.HasError() {
			natRuleError(ctx, &resp.Diagnostics, "import", "nat_rule_not_found", "The selected connection rule could not be found", nil)
		}
		return
	}
	model.ConnectionRuleInput = rule.ConnectionRuleInput
	model.setObserved(rule)
	natStateDiagnostics(ctx, "import", &resp.Diagnostics, resp.State.Set(ctx, &model))
}

func (r *natConnectionRuleResource) readRule(ctx context.Context, model natConnectionRuleModel, phase string, diagnostics *diag.Diagnostics) (*client.ConnectionRule, string, bool) {
	raw, etag, err := r.client.ListConnectionRules(ctx, model.GatewayID, model.ConnectionID)
	if client.IsNotFound(err) {
		return nil, "", true
	}
	if err != nil {
		natRuleError(ctx, diagnostics, phase, "nat_list_failed", "Could not list connection rules", err)
		return nil, "", false
	}
	entry, absent := natFindOwnRuleInList(ctx, raw, "rule_id", model.ID.ValueString(), phase, diagnostics)
	if entry == nil {
		return nil, etag, absent
	}
	var rule client.ConnectionRule
	if err := json.Unmarshal(entry, &rule); err != nil || !validConnectionRule(model, &rule) {
		natRuleError(ctx, diagnostics, phase, "nat_rule_invalid", "Could not decode the selected connection rule", err)
		return nil, "", false
	}
	return &rule, etag, false
}

func validConnectionRule(model natConnectionRuleModel, rule *client.ConnectionRule) bool {
	return rule.RuleID != "" && (model.ID.ValueString() == "" || rule.RuleID == model.ID.ValueString()) &&
		rule.ConnectionID == model.ConnectionID && !rule.Protected() && rule.Action != "" && rule.Enabled != nil
}

func (m *natConnectionRuleModel) setObserved(rule *client.ConnectionRule) {
	m.ID = types.StringValue(rule.RuleID)
	m.Action = types.StringValue(rule.Action)
	m.Enabled = types.BoolPointerValue(rule.Enabled)
}

func checkConnectionRulePrior(ctx context.Context, prior natConnectionRuleModel, rule *client.ConnectionRule, phase string, diagnostics *diag.Diagnostics) bool {
	if diagnostics.HasError() {
		return false
	}
	if rule == nil || !reflect.DeepEqual(prior.ConnectionRuleInput, rule.ConnectionRuleInput) ||
		prior.Action.ValueString() != rule.Action || !prior.Enabled.Equal(types.BoolPointerValue(rule.Enabled)) {
		natRuleError(ctx, diagnostics, phase, "nat_connection_rule_changed", "The connection rule changed since planning. Refresh and plan again", nil)
		return false
	}
	return true
}

func connectionTargetRevision(ctx context.Context, etag, phase string, diagnostics *diag.Diagnostics) int64 {
	if len(etag) >= 3 && etag[0] == '"' && etag[len(etag)-1] == '"' {
		revision, err := strconv.ParseInt(etag[1:len(etag)-1], 10, 64)
		if err == nil && revision > 0 && revision < math.MaxInt64 && etag == strconv.Quote(strconv.FormatInt(revision, 10)) {
			return revision + 1
		}
	}
	natRuleError(ctx, diagnostics, phase, "nat_connection_etag_invalid", "The connection rule list did not return a usable strong ETag", nil)
	return 0
}

func (r *natConnectionRuleResource) finishWrite(ctx context.Context, state *tfsdk.State, model natConnectionRuleModel, rule *client.ConnectionRule, err error, target int64, phase string, diagnostics *diag.Diagnostics) {
	if err != nil {
		connectionWriteError(ctx, phase, diagnostics, err)
		return
	}
	if !validConnectionRule(model, rule) {
		natRuleError(ctx, diagnostics, phase, "nat_rule_invalid", "The response did not identify the expected customer-managed connection rule", nil)
		return
	}
	model.setObserved(rule)
	natStateDiagnostics(ctx, phase, diagnostics, state.Set(ctx, &model))
	if !diagnostics.HasError() {
		r.wait(ctx, model, target, phase, diagnostics)
	}
}

func connectionWriteError(ctx context.Context, phase string, diagnostics *diag.Diagnostics, err error) {
	message := "Could not change the connection rule"
	switch client.NATErrorCode(err, "") {
	case "stale_revision":
		message = "The connection revision changed. Refresh and plan again"
	case "if_match_required":
		message = "The API rejected the provider's revision precondition (provider error)"
	}
	natRuleError(ctx, diagnostics, phase, "nat_connection_write_failed", message, err)
}

func (r *natConnectionRuleResource) wait(ctx context.Context, model natConnectionRuleModel, target int64, phase string, diagnostics *diag.Diagnostics) {
	if err := waitForConnectionRevision(ctx, r.client, model.GatewayID, model.ConnectionID, target, defaultPollInterval, natRevisionWaitTimeout); err != nil {
		natRuleError(ctx, diagnostics, phase, "nat_connection_revision_unconfirmed", "Could not confirm the connection rule change", err)
	}
}

func waitForConnectionRevision(ctx context.Context, c *client.Client, gatewayID, connectionID string, target int64, interval, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for {
		connection, err := c.GetConnection(ctx, gatewayID, connectionID)
		if err != nil {
			if !client.IsRetryableReadError(err) {
				return err
			}
			client.LogNATEvent(ctx, "wait", "retrying", client.NATErrorCode(err, "nat_connection_read_failed"), "", "Could not read the connection revision")
		} else {
			active := *connection.ActiveRevision
			switch {
			case active >= target:
				return nil
			case connection.Status == "failed":
				code := "nat_connection_apply_failed"
				if connection.LastErrorCode != nil {
					code = client.NATErrorCode(&client.APIError{Code: *connection.LastErrorCode}, code)
				}
				return fmt.Errorf("connection %s failed to activate revision %d (active %d, code %s)", connectionID, target, active, code)
			case connection.Status == "destroyed" || connection.Status == "decommissioning":
				return fmt.Errorf("connection %s cannot confirm revision %d (active %d, desired %d). Refresh and plan again", connectionID, target, active, connection.DesiredRevision)
			}
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("waiting for connection %s revision %d: %w", connectionID, target, ctx.Err())
		case <-time.After(jitter(interval)):
		}
	}
}
