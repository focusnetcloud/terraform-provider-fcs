package provider

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	fwschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

const harborRobotID = "11111111-2222-4333-8444-555555555555"

func retiredHarborRobotForTest(t *testing.T) (*harborRobotAccountResource, tfsdk.State) {
	t.Helper()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(func() {
		server.Close()
		if n := calls.Load(); n != 0 {
			t.Errorf("HTTP calls = %d, want 0", n)
		}
	})
	config := providerConfigValue(t, tftypes.NewValue(tftypes.String, server.URL), tftypes.NewValue(tftypes.String, "fcs_test"))
	providerResp := configure(t, config)
	if providerResp.Diagnostics.HasError() {
		t.Fatalf("provider configure: %v", providerResp.Diagnostics)
	}
	r := NewHarborRobotAccountResource()
	if configurable, ok := r.(resource.ResourceWithConfigure); ok {
		resp := resource.ConfigureResponse{}
		configurable.Configure(context.Background(), resource.ConfigureRequest{ProviderData: providerResp.ResourceData}, &resp)
		if resp.Diagnostics.HasError() {
			t.Fatalf("resource configure: %v", resp.Diagnostics)
		}
	}
	robot := r.(*harborRobotAccountResource)
	schema := harborRobotSchema(t, robot)
	raw := harborRobotValue(harborRobotObjectType(t, schema), map[string]tftypes.Value{
		"id":                 tftypes.NewValue(tftypes.String, harborRobotID),
		"name":               tftypes.NewValue(tftypes.String, "pipeline"),
		"permission_profile": tftypes.NewValue(tftypes.String, "pull"),
		"secret":             tftypes.NewValue(tftypes.String, "existing-test-value"),
	})
	return robot, tfsdk.State{Schema: schema, Raw: raw}
}

func TestHarborRobotCreateReportsRetirement(t *testing.T) {
	r, state := retiredHarborRobotForTest(t)
	plan := tfsdk.Plan{Schema: state.Schema, Raw: state.Raw}
	resp := resource.CreateResponse{State: state}
	r.Create(context.Background(), resource.CreateRequest{Plan: plan}, &resp)
	errs := resp.Diagnostics.Errors()
	if len(errs) != 1 || !strings.Contains(errs[0].Detail(), "Registry plugin") {
		t.Errorf("Create should report retirement with Registry plugin guidance, got %v", errs)
	}
}

func TestHarborRobotDeleteOnlyRemovesState(t *testing.T) {
	r, state := retiredHarborRobotForTest(t)
	resp := resource.DeleteResponse{State: state}
	r.Delete(context.Background(), resource.DeleteRequest{State: state}, &resp)
	if !resp.State.Raw.IsNull() {
		t.Error("Delete left the robot account in Terraform state")
	}
	warnings := resp.Diagnostics.Warnings()
	if resp.Diagnostics.HasError() || len(warnings) != 1 || !strings.Contains(warnings[0].Detail(), "was NOT revoked by Terraform") {
		t.Errorf("Delete should warn that the account was not revoked, got %v", resp.Diagnostics)
	}
}

func TestHarborRobotReadPreservesState(t *testing.T) {
	r, state := retiredHarborRobotForTest(t)
	resp := resource.ReadResponse{State: state}
	r.Read(context.Background(), resource.ReadRequest{State: state}, &resp)
	if !resp.State.Raw.Equal(state.Raw) {
		t.Error("Read changed the robot account state")
	}
	warnings := resp.Diagnostics.Warnings()
	if resp.Diagnostics.HasError() || len(warnings) != 1 || !strings.Contains(warnings[0].Detail(), "Registry plugin") {
		t.Errorf("Read should warn about the Registry plugin, got %v", resp.Diagnostics)
	}
}

func TestHarborRobotUpdateAndImportReportRetirement(t *testing.T) {
	r, state := retiredHarborRobotForTest(t)
	plan := tfsdk.Plan{Schema: state.Schema, Raw: state.Raw}
	update := resource.UpdateResponse{State: state}
	r.Update(context.Background(), resource.UpdateRequest{State: state, Plan: plan}, &update)
	if errs := update.Diagnostics.Errors(); len(errs) != 1 || !strings.Contains(errs[0].Detail(), "Registry plugin") {
		t.Errorf("Update should report retirement with Registry plugin guidance, got %v", errs)
	}

	imported := resource.ImportStateResponse{State: tfsdk.State{
		Schema: state.Schema, Raw: tftypes.NewValue(state.Raw.Type(), nil),
	}}
	r.ImportState(context.Background(), resource.ImportStateRequest{ID: harborRobotID}, &imported)
	if errs := imported.Diagnostics.Errors(); len(errs) != 1 || !strings.Contains(errs[0].Detail(), "Registry plugin") {
		t.Errorf("Import should report retirement with Registry plugin guidance, got %v", errs)
	}
	if !imported.State.Raw.IsNull() {
		t.Error("Import populated Terraform state")
	}
}

func harborRobotSchema(t *testing.T, r *harborRobotAccountResource) fwschema.Schema {
	t.Helper()
	resp := resource.SchemaResponse{}
	r.Schema(context.Background(), resource.SchemaRequest{}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("schema diagnostics: %v", resp.Diagnostics)
	}
	return resp.Schema
}

func harborRobotObjectType(t *testing.T, schema fwschema.Schema) tftypes.Object {
	t.Helper()
	objectType, ok := schema.Type().TerraformType(context.Background()).(tftypes.Object)
	if !ok {
		t.Fatal("schema type is not an object")
	}
	return objectType
}

func harborRobotValue(objectType tftypes.Object, attrs map[string]tftypes.Value) tftypes.Value {
	full := map[string]tftypes.Value{
		"id":                 tftypes.NewValue(tftypes.String, nil),
		"name":               tftypes.NewValue(tftypes.String, nil),
		"description":        tftypes.NewValue(tftypes.String, nil),
		"permission_profile": tftypes.NewValue(tftypes.String, nil),
		"expires_in_days":    tftypes.NewValue(tftypes.Number, nil),
		"disabled":           tftypes.NewValue(tftypes.Bool, nil),
		"rotation_trigger":   tftypes.NewValue(tftypes.String, nil),
		"project":            tftypes.NewValue(tftypes.String, nil),
		"registry":           tftypes.NewValue(tftypes.String, nil),
		"username":           tftypes.NewValue(tftypes.String, nil),
		"secret":             tftypes.NewValue(tftypes.String, nil),
		"status":             tftypes.NewValue(tftypes.String, nil),
		"expires_at":         tftypes.NewValue(tftypes.String, nil),
		"created_at":         tftypes.NewValue(tftypes.String, nil),
		"updated_at":         tftypes.NewValue(tftypes.String, nil),
	}
	for name, value := range attrs {
		full[name] = value
	}
	return tftypes.NewValue(objectType, full)
}

func TestHarborRobotSchemaProtectsSecretAndRegistersResource(t *testing.T) {
	r := NewHarborRobotAccountResource().(*harborRobotAccountResource)
	schema := harborRobotSchema(t, r)
	secret := schema.Attributes["secret"]
	if !secret.IsSensitive() || !secret.IsComputed() {
		t.Fatal("secret must be Sensitive and Computed")
	}
	if !schema.Attributes["name"].IsRequired() {
		t.Fatal("name must be required")
	}

	p := &fcsProvider{}
	found := false
	for _, factory := range p.Resources(context.Background()) {
		candidate := factory()
		resp := resource.MetadataResponse{}
		candidate.Metadata(context.Background(), resource.MetadataRequest{
			ProviderTypeName: "fcs",
		}, &resp)
		if resp.TypeName == "fcs_harbor_robot_account" {
			found = true
		}
	}
	if !found {
		t.Fatal("fcs_harbor_robot_account is not registered")
	}
}
