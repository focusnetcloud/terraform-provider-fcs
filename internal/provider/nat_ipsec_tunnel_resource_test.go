package provider

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/hashicorp/terraform-plugin-log/tflog"
	"github.com/hashicorp/terraform-plugin-log/tflogtest"
)

func TestIPsecPlanLogsMissingPSKVersion(t *testing.T) {
	r := &natIPsecTunnelResource{}
	plan, s := natTestState(t, r, map[string]any{"auth_method": "psk"})
	config, _ := natTestState(t, r, map[string]any{"psk": ipsecTestPSK})
	var output bytes.Buffer
	ctx := tflogtest.RootLogger(t.Context(), &output)
	ctx = tflog.SetField(ctx, "service", "terraform-provider-fcs")
	ctx = tflog.SetField(ctx, "environment", "mock")
	var resp resource.ModifyPlanResponse
	r.ModifyPlan(ctx, resource.ModifyPlanRequest{
		State:  tfsdk.State{Schema: s, Raw: tftypes.NewValue(plan.Raw.Type(), nil)},
		Plan:   tfsdk.Plan{Schema: s, Raw: plan.Raw},
		Config: tfsdk.Config{Schema: s, Raw: config.Raw},
	}, &resp)
	if !resp.Diagnostics.HasError() || resp.Diagnostics[0].Detail() != "psk_version is required when psk is set" {
		t.Fatal("expected the missing psk_version diagnostic")
	}
	line := strings.TrimSpace(output.String())
	if strings.Contains(line, ipsecTestPSK) {
		t.Fatal("log contained the write-only value")
	}
	for _, field := range []string{
		`"service":"terraform-provider-fcs"`, `"environment":"mock"`, `"phase":"plan"`,
		`"result":"failed"`, `"error_code":"nat_ipsec_psk_version_required"`, `"@level":"error"`,
	} {
		if strings.Count(line, field) != 1 {
			t.Errorf("expected exactly one %s in the raw log", field)
		}
	}
}

func TestIPsecCreateDoesNotExposeKeyFromErrorResponse(t *testing.T) {
	r := &natIPsecTunnelResource{client: natTestClient(t, func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodGet {
			io.WriteString(w, "[]")
			return
		}
		w.WriteHeader(http.StatusUnprocessableEntity)
		fmt.Fprintf(w, `{"code":"REQUEST_INVALID","correlation_id":"c-1","detail":%q}`, ipsecTestPSK)
	})}
	plan, s := natTestState(t, r, map[string]any{"gateway_id": natTestGateway, "auth_method": "psk"})
	config, _ := natTestState(t, r, map[string]any{"gateway_id": natTestGateway, "auth_method": "psk", "psk": ipsecTestPSK})
	resp := resource.CreateResponse{State: tfsdk.State{Schema: s, Raw: tftypes.NewValue(plan.Raw.Type(), nil)}}
	var output bytes.Buffer
	ctx := tflogtest.RootLogger(t.Context(), &output)
	ctx = tflog.SetField(ctx, "service", "terraform-provider-fcs")
	ctx = tflog.SetField(ctx, "environment", "mock")
	r.Create(ctx, resource.CreateRequest{
		Plan: tfsdk.Plan{Schema: s, Raw: plan.Raw}, Config: tfsdk.Config{Schema: s, Raw: config.Raw},
	}, &resp)
	if !resp.Diagnostics.HasError() || strings.Contains(resp.Diagnostics[0].Detail(), ipsecTestPSK) {
		t.Fatal("expected a diagnostic without the write-only value")
	}
	line := strings.TrimSpace(output.String())
	if strings.Contains(line, ipsecTestPSK) {
		t.Fatal("log contained the write-only value")
	}
	for _, field := range []string{
		`"service":"terraform-provider-fcs"`, `"environment":"mock"`, `"phase":"create"`,
		`"result":"failed"`, `"error_code":"request_invalid"`, `"correlation_id":"c-1"`, `"@level":"error"`,
	} {
		if strings.Count(line, field) != 1 {
			t.Errorf("expected exactly one %s in the raw log", field)
		}
	}
}
