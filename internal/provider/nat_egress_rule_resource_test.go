package provider

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

const (
	natEgressPath  = "/v1/nat-gateways/" + natTestGateway + "/egress-rules"
	natEgressEntry = `{"id":"` + natTestRule + `","mode":"allow","description":null,"source_cidr":null,"source_port_range":null,"destination_cidr":"198.51.100.0/24","cidr_or_domain":"198.51.100.0/24","destination_port_range":null,"port_range":null,"protocol":"any","scope_cluster_id":"` + natTestCluster + `","priority":100,"is_system_default":false}`
)

func TestEgressCreate200CreatesNoState(t *testing.T) {
	testEgressCreateStatus(t, http.StatusOK, false)
}

func TestEgressCreateLost200ThenRetry200CreatesNoState(t *testing.T) {
	testEgressCreateStatus(t, http.StatusOK, true)
}

func TestEgressCreateLost201ThenRetry201IsOwn(t *testing.T) {
	testEgressCreateStatus(t, http.StatusCreated, true)
}

func TestEgressCreateRefusesIdenticalExisting(t *testing.T) {
	r := &natEgressRuleResource{client: natTestClient(t, func(w http.ResponseWriter, req *http.Request) {
		natCheckRequest(t, req, natEgressPath, natTestCluster)
		if req.Method != http.MethodGet {
			t.Errorf("unexpected %s for the existing rule", req.Method)
		}
		io.WriteString(w, "["+natEgressEntry+"]")
	})}
	attrs := natEgressAttrs()
	delete(attrs, "destination_cidr")
	attrs["cidr_or_domain"] = "198.51.100.0/24"
	assertNATDuplicate(t, natTestCreate(t, r, attrs))
}

func natEgressAttrs() map[string]any {
	return map[string]any{"gateway_id": natTestGateway, "cluster_uuid": natTestCluster, "id": tftypes.UnknownValue,
		"mode": "allow", "destination_cidr": "198.51.100.0/24", "protocol": "any", "priority": int64(100)}
}

func testEgressCreateStatus(t *testing.T, status int, lost bool) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		posts := 0
		var key, firstBody string
		r := &natEgressRuleResource{client: natTestRetryClient(t, func(w http.ResponseWriter, req *http.Request) {
			natCheckRequest(t, req, natEgressPath, natTestCluster)
			if req.Method == http.MethodGet {
				io.WriteString(w, "[]")
				return
			}
			if req.Method != http.MethodPost {
				t.Errorf("unexpected %s", req.Method)
			}
			body, err := io.ReadAll(req.Body)
			if err != nil {
				t.Error(err)
			}
			posts++
			if posts == 1 {
				key, firstBody = req.Header.Get("Idempotency-Key"), string(body)
			}
			if req.Header.Get("Idempotency-Key") != key || string(body) != firstBody {
				t.Error("replay changed the request")
			}
			if lost && posts == 1 {
				w.Header().Set("Content-Length", "500")
				w.WriteHeader(status)
				io.WriteString(w, `{`)
				return
			}
			w.WriteHeader(status)
			io.WriteString(w, natEgressEntry)
		})}
		resp := natTestCreate(t, r, natEgressAttrs())
		if status == http.StatusOK {
			assertNATDuplicate(t, resp)
		} else {
			var state natEgressRuleModel
			if d := resp.State.Get(context.Background(), &state); d.HasError() || resp.Diagnostics.HasError() || state.ID.ValueString() != natTestRule {
				t.Fatalf("expected the new rule in state: %v / %v / %v", state, d, resp.Diagnostics)
			}
		}
		if (lost && posts != 2) || (!lost && posts != 1) {
			t.Fatalf("unexpected number of requests: %d", posts)
		}
	})
}

func TestEgressRuleRequiresOneDestination(t *testing.T) {
	r := &natEgressRuleResource{}
	for _, tc := range []struct {
		name         string
		cidr, legacy any
		invalid      bool
	}{
		{"neither", nil, nil, true},
		{"both", "198.51.100.0/24", "203.0.113.1/32", true},
		{"canonical", "198.51.100.0/24", nil, false},
		{"legacy", nil, "203.0.113.1/32", false},
		{"unknown", tftypes.UnknownValue, nil, false},
		{"empty", "", nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			attrs := natEgressAttrs()
			attrs["destination_cidr"], attrs["cidr_or_domain"] = tc.cidr, tc.legacy
			state, s := natTestState(t, r, attrs)
			var resp resource.ValidateConfigResponse
			r.ValidateConfig(context.Background(), resource.ValidateConfigRequest{Config: tfsdk.Config{Schema: s, Raw: state.Raw}}, &resp)
			if resp.Diagnostics.HasError() != tc.invalid {
				t.Fatalf("diagnostics = %v", resp.Diagnostics)
			}
		})
	}
}

func TestEgressRuleRejectsProtectedUpdate(t *testing.T) {
	r := &natEgressRuleResource{client: natTestClient(t, func(w http.ResponseWriter, req *http.Request) {
		natCheckRequest(t, req, natEgressPath, natTestCluster)
		if req.Method != http.MethodGet {
			t.Errorf("unexpected %s for the protected rule", req.Method)
		}
		io.WriteString(w, "["+strings.Replace(natEgressEntry, `"is_system_default":false`, `"is_system_default":true`, 1)+"]")
	})}
	attrs := natEgressAttrs()
	attrs["id"] = natTestRule
	state, s := natTestState(t, r, attrs)
	attrs["mode"] = "deny"
	plan, _ := natTestState(t, r, attrs)
	resp := resource.UpdateResponse{State: state}
	r.Update(context.Background(), resource.UpdateRequest{State: state, Plan: tfsdk.Plan{Schema: s, Raw: plan.Raw}}, &resp)
	if !resp.Diagnostics.HasError() {
		t.Fatal("expected protected-rule error")
	}
}

func TestEgressRuleRequiresReplaceToClearPort(t *testing.T) {
	r := &natEgressRuleResource{}
	attrs := natEgressAttrs()
	attrs["id"] = natTestRule
	attrs["destination_port_range"] = "443"
	state, s := natTestState(t, r, attrs)
	delete(attrs, "destination_port_range")
	for _, alias := range []any{nil, "8443"} {
		attrs["port_range"] = alias
		planState, _ := natTestState(t, r, attrs)
		plan := tfsdk.Plan{Schema: s, Raw: planState.Raw}
		resp := resource.ModifyPlanResponse{Plan: plan}
		r.ModifyPlan(context.Background(), resource.ModifyPlanRequest{State: state, Plan: plan}, &resp)
		if resp.Diagnostics.HasError() || (len(resp.RequiresReplace) != 0) != (alias == nil) {
			t.Fatalf("with port_range=%v: replacement=%v diagnostics=%v", alias, resp.RequiresReplace, resp.Diagnostics)
		}
	}
}
