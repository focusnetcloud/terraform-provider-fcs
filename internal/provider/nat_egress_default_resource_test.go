package provider

import (
	"context"
	"net/http"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
)

func TestEgressDefaultSchemaHasNoClusterUUID(t *testing.T) {
	r := &natEgressDefaultResource{}
	var resp resource.SchemaResponse
	r.Schema(context.Background(), resource.SchemaRequest{}, &resp)
	attrs := resp.Schema.Attributes
	if len(attrs) != 2 {
		t.Fatalf("expected only gateway_id and mode; got %v", attrs)
	}
	gateway, isGateway := attrs["gateway_id"].(schema.StringAttribute)
	mode, isMode := attrs["mode"].(schema.StringAttribute)
	if !isGateway || !gateway.Required || len(gateway.PlanModifiers) != 1 || !isMode || !mode.Required {
		t.Fatal("expected required gateway_id with RequiresReplace and required mode")
	}
}

func TestEgressDefaultDestroyHasNoAPICall(t *testing.T) {
	r := &natEgressDefaultResource{client: natTestClient(t, func(w http.ResponseWriter, req *http.Request) {
		t.Errorf("destroy contacted the API: %s %s", req.Method, req.URL)
		w.WriteHeader(http.StatusMethodNotAllowed)
	})}
	state, _ := natTestState(t, r, map[string]any{"gateway_id": natTestGateway, "mode": "deny"})
	var resp resource.DeleteResponse
	r.Delete(context.Background(), resource.DeleteRequest{State: state}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
}
