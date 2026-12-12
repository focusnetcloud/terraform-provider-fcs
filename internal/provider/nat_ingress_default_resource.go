package provider

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/focusnetcloud/terraform-provider-fcs/internal/client"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type natIngressDefaultResource struct{ client *client.Client }

type natIngressDefaultModel struct {
	natRuleScope
	Mode types.String `tfsdk:"mode"`
}

func NewNATIngressDefaultResource() resource.Resource { return &natIngressDefaultResource{} }

func (r *natIngressDefaultResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_nat_gateway_ingress_default"
}

func (r *natIngressDefaultResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attrs := natRuleAttributes()
	id := attrs["id"].(schema.StringAttribute)
	id.Description = "Gateway ID, optionally followed by /cluster_uuid."
	attrs["id"] = id
	attrs["mode"] = schema.StringAttribute{
		Required: true, Description: "Ingress default mode, allow or deny.",
		Validators: []validator.String{stringvalidator.OneOf("allow", "deny")},
	}
	resp.Schema = schema.Schema{
		Description: "Sets the ingress default for a NAT gateway or a cluster binding on a fabric gateway. " +
			"Use a single resource address for each scope. Import using gateway_id or gateway_id/cluster_uuid. " +
			"Destroy releases Terraform management and leaves the configured mode in place.",
		Attributes: attrs,
	}
}

func (r *natIngressDefaultResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	configureNATClient(ctx, req.ProviderData, &resp.Diagnostics, &r.client)
}

func (r *natIngressDefaultResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.apply(ctx, req.Plan, &resp.State, "create", &resp.Diagnostics)
}

func (r *natIngressDefaultResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	r.apply(ctx, req.Plan, &resp.State, "update", &resp.Diagnostics)
}

func (r *natIngressDefaultResource) apply(ctx context.Context, plan tfsdk.Plan, state *tfsdk.State, phase string, diagnostics *diag.Diagnostics) {
	var model natIngressDefaultModel
	natStateDiagnostics(ctx, phase, diagnostics, plan.Get(ctx, &model))
	if diagnostics.HasError() {
		return
	}
	scope, mode := model.scope(), model.Mode.ValueString()
	ctx, cancel := context.WithTimeout(ctx, natRevisionWaitTimeout)
	defer cancel()
	accepted, err := r.client.PutIngressDefault(ctx, scope.GatewayID, scope.ClusterUUID, mode, client.NewNATIdempotencyKey())
	if err != nil {
		natRuleError(ctx, diagnostics, phase, "nat_ingress_default_write_failed", "Could not set the ingress default", err)
		return
	}
	op, err := waitForNATOperation(ctx, r.client, scope.GatewayID, accepted.ID, defaultPollInterval, natRevisionWaitTimeout)
	if err != nil {
		natRuleError(ctx, diagnostics, phase, "nat_ingress_operation_failed", "Could not complete the ingress default operation", err)
		return
	}
	if op.Revision == nil || *op.Revision < 1 {
		const code = "nat_ingress_operation_revision_missing"
		client.LogNATEvent(ctx, phase, "failed", code, op.CorrelationID, "The completed ingress default operation did not identify its revision")
		diagnostics.AddError("NAT Gateway request failed", fmt.Sprintf("Operation %s completed without its ingress revision (%s).", op.ID, code))
		return
	}
	if err := waitForIngressRevision(ctx, r.client, scope, mode, *op.Revision); err != nil {
		natRuleError(ctx, diagnostics, phase, "nat_ingress_revision_unconfirmed", fmt.Sprintf("Could not confirm ingress operation %s", op.ID), err)
		return
	}
	model.ID = types.StringValue(ingressDefaultID(scope))
	natStateDiagnostics(ctx, phase, diagnostics, state.Set(ctx, &model))
}

func waitForIngressRevision(ctx context.Context, c *client.Client, scope natScope, mode string, expected int64) error {
	var last client.IngressDefault
	for {
		status, err := c.GetIngressDefault(ctx, scope.GatewayID, scope.ClusterUUID)
		if err != nil {
			if !client.IsRetryableReadError(err) {
				return err
			}
			client.LogNATEvent(ctx, "wait", "retrying", client.NATErrorCode(err, "nat_ingress_default_read_failed"), "", "Could not read the ingress default revision")
		} else {
			last = *status
			switch {
			case last.ActiveRevision != nil && *last.ActiveRevision == expected:
				return nil
			case last.DesiredStatus == "failed":
				return fmt.Errorf("service reports an ingress data-path failure (%s)", ingressRevisionDetails(last))
			case last.ActiveRevision != nil && *last.ActiveRevision > expected &&
				last.DesiredStatus == "active" && !ingressRevisionsDiffer(last):
				if last.Mode == mode {
					return nil
				}
				return fmt.Errorf("a newer ingress revision is active with a different default mode (%s). Refresh and plan again", ingressRevisionDetails(last))
			}
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("waiting for ingress revision %d (%s): %w", expected, ingressRevisionDetails(last), ctx.Err())
		case <-time.After(jitter(defaultPollInterval)):
		}
	}
}

func ingressRevisionsDiffer(s client.IngressDefault) bool {
	if s.ActiveRevision == nil || s.DesiredRevision == nil {
		return s.ActiveRevision != s.DesiredRevision
	}
	return *s.ActiveRevision != *s.DesiredRevision
}

func ingressRevisionDetails(s client.IngressDefault) string {
	label := func(revision *int64) string {
		if revision == nil {
			return "none"
		}
		return strconv.FormatInt(*revision, 10)
	}
	return fmt.Sprintf("active revision %s, desired revision %s", label(s.ActiveRevision), label(s.DesiredRevision))
}

func ingressDefaultID(scope natScope) string {
	if scope.ClusterUUID == "" {
		return scope.GatewayID
	}
	return scope.GatewayID + "/" + scope.ClusterUUID
}

func (r *natIngressDefaultResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var model natIngressDefaultModel
	if !natReadRuleState(ctx, &req.State, &model, &resp.Diagnostics) {
		return
	}
	r.read(ctx, model, &resp.State, "read", &resp.Diagnostics)
}

func (r *natIngressDefaultResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	gateway, cluster, hasCluster := strings.Cut(req.ID, "/")
	if strings.TrimSpace(gateway) == "" || (hasCluster && strings.TrimSpace(cluster) == "") || strings.Contains(cluster, "/") {
		natRuleError(ctx, &resp.Diagnostics, "import", "nat_import_id_invalid", "Expected gateway_id or gateway_id/cluster_uuid", nil)
		return
	}
	scope := natScope{GatewayID: gateway, ClusterUUID: cluster, ID: req.ID}
	r.read(ctx, natIngressDefaultModel{natRuleScope: scope.state()}, &resp.State, "import", &resp.Diagnostics)
}

func (r *natIngressDefaultResource) read(ctx context.Context, model natIngressDefaultModel, state *tfsdk.State, phase string, diagnostics *diag.Diagnostics) {
	scope := model.scope()
	status, err := r.client.GetIngressDefault(ctx, scope.GatewayID, scope.ClusterUUID)
	if phase == "read" && client.IsNotFound(err) {
		state.RemoveResource(ctx)
		return
	}
	if err != nil {
		natRuleError(ctx, diagnostics, phase, "nat_ingress_default_read_failed", "Could not read the ingress default", err)
		return
	}
	if ingressRevisionsDiffer(*status) {
		message := fmt.Sprintf("The ingress default change is pending (%s).", ingressRevisionDetails(*status))
		client.LogNATEvent(ctx, phase, "pending", "nat_ingress_revision_pending", "", message)
		diagnostics.AddWarning("Ingress default change is pending", message)
	}
	model.Mode = types.StringValue(status.Mode)
	natStateDiagnostics(ctx, phase, diagnostics, state.Set(ctx, &model))
}

func (r *natIngressDefaultResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {
	// Destroy releases Terraform management; the configured mode stays in place.
}
