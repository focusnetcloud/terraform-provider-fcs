package provider

import (
	"context"
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ resource.Resource                = (*harborRobotAccountResource)(nil)
	_ resource.ResourceWithImportState = (*harborRobotAccountResource)(nil)
)

var (
	harborRobotNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,62}$`)
	uuidPattern            = regexp.MustCompile(
		`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[1-5][0-9a-fA-F]{3}-[89aAbB][0-9a-fA-F]{3}-[0-9a-fA-F]{12}$`,
	)
)

const harborRobotRetiredSummary = "fcs_harbor_robot_account is no longer supported"
const harborRobotRetiredDetail = harborRobotRetiredSummary + ": Harbor robot accounts are managed by the FCS Registry plugin " +
	"(portal: Registry > Robot accounts, API /v1/projects/{project_id}/robots). Remove this resource from your configuration."

// NewHarborRobotAccountResource returns fcs_harbor_robot_account.
func NewHarborRobotAccountResource() resource.Resource {
	return &harborRobotAccountResource{}
}

type harborRobotAccountResource struct{}

func (r *harborRobotAccountResource) Metadata(
	_ context.Context,
	req resource.MetadataRequest,
	resp *resource.MetadataResponse,
) {
	resp.TypeName = req.ProviderTypeName + "_harbor_robot_account"
}

func (r *harborRobotAccountResource) Schema(
	_ context.Context,
	_ resource.SchemaRequest,
	resp *resource.SchemaResponse,
) {
	resp.Schema = schema.Schema{
		Description:        "Removed in v0.11.0. Manage Harbor robot accounts in the FCS Registry plugin.",
		DeprecationMessage: harborRobotRetiredDetail,
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "FCS registry resource ID (UUID).",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"name": schema.StringAttribute{
				Required:    true,
				Description: "Tenant-local Robot Account name. Changing it creates a new account.",
				Validators: []validator.String{
					stringvalidator.LengthBetween(1, 63),
					stringvalidator.RegexMatches(
						harborRobotNamePattern,
						"must start with a lowercase letter or digit and contain only lowercase letters, digits, '.', '_' or '-'",
					),
				},
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"description": schema.StringAttribute{
				Optional:    true,
				Computed:    true,
				Default:     stringdefault.StaticString(""),
				Description: "Human-readable purpose of the account.",
			},
			"permission_profile": schema.StringAttribute{
				Required:    true,
				Description: "Fixed least-privilege profile: pull or push_pull.",
				Validators: []validator.String{
					stringvalidator.OneOf("pull", "push_pull"),
				},
			},
			"expires_in_days": schema.Int64Attribute{
				Optional:    true,
				Computed:    true,
				Default:     int64default.StaticInt64(90),
				Description: "Credential lifetime in days (1–365).",
				Validators: []validator.Int64{
					int64validator.Between(1, 365),
				},
			},
			"disabled": schema.BoolAttribute{
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(false),
				Description: "Disable the account without deleting it.",
			},
			"rotation_trigger": schema.StringAttribute{
				Optional: true,
				Description: "Arbitrary version marker. Changing this value rotates the secret in place. " +
					"The marker is provider-local and is never sent to Harbor.",
			},
			"project": schema.StringAttribute{
				Computed:    true,
				Description: "Tenant Harbor project derived by the API, e.g. t-8012.",
			},
			"registry": schema.StringAttribute{
				Computed:    true,
				Description: "Registry hostname.",
			},
			"username": schema.StringAttribute{
				Computed:    true,
				Description: "Full Harbor Robot Account username.",
			},
			"secret": schema.StringAttribute{
				Computed:    true,
				Sensitive:   true,
				Description: "One-time Robot Account secret. Null after import until rotation_trigger changes.",
			},
			"status": schema.StringAttribute{
				Computed:    true,
				Description: "FCS lifecycle status.",
			},
			"expires_at": schema.StringAttribute{
				Computed:    true,
				Description: "Server-reported expiry timestamp.",
			},
			"created_at": schema.StringAttribute{
				Computed:    true,
				Description: "Creation timestamp.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"updated_at": schema.StringAttribute{
				Computed:    true,
				Description: "Last update timestamp.",
			},
		},
	}
}

func (r *harborRobotAccountResource) Create(_ context.Context, _ resource.CreateRequest, resp *resource.CreateResponse) {
	resp.Diagnostics.AddError(harborRobotRetiredSummary, harborRobotRetiredDetail)
}

func (r *harborRobotAccountResource) Read(_ context.Context, _ resource.ReadRequest, resp *resource.ReadResponse) {
	resp.Diagnostics.AddWarning(harborRobotRetiredSummary, harborRobotRetiredDetail)
}

func (r *harborRobotAccountResource) Update(_ context.Context, _ resource.UpdateRequest, resp *resource.UpdateResponse) {
	resp.Diagnostics.AddError(harborRobotRetiredSummary, harborRobotRetiredDetail)
}

func (r *harborRobotAccountResource) Delete(ctx context.Context, _ resource.DeleteRequest, resp *resource.DeleteResponse) {
	resp.State.RemoveResource(ctx)
	resp.Diagnostics.AddWarning(harborRobotRetiredSummary, harborRobotRetiredDetail+
		" The robot account was NOT revoked by Terraform; revoke it in the Registry plugin if it is no longer needed.")
}

func (r *harborRobotAccountResource) ImportState(_ context.Context, _ resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resp.Diagnostics.AddError(harborRobotRetiredSummary, harborRobotRetiredDetail)
}

func nullableString(value string) types.String {
	if value == "" {
		return types.StringNull()
	}
	return types.StringValue(value)
}
