package provider

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/focusnetcloud/terraform-provider-fcs/internal/client"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/hashicorp/terraform-plugin-log/tflogtest"
)

func TestNATGatewayDataSourceMapsClusters(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusNotFound, http.StatusServiceUnavailable} {
		t.Run(http.StatusText(status), func(t *testing.T) { testNATGatewayDataSource(t, status) })
	}
}

func testNATGatewayDataSource(t *testing.T, haStatus int) {
	t.Helper()
	const gw = "96090068-437c-4e31-bdc8-a58d1a41cd1c"
	want := []string{"1e60aec8-ea70-4bfc-9169-62a48f695a85", "d022fb06-2cde-4d15-9d8c-a9e155bab235"}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected method %s", r.Method)
			w.WriteHeader(405)
			return
		}
		switch r.URL.Path {
		case "/v1/nat-gateways/" + gw + "/status":
			fmt.Fprint(w, `{"phase":"active","attached_cluster_count":2}`)
		case "/v1/nat-gateways/" + gw + "/capabilities":
			fmt.Fprint(w, `{"tenant_id":7002,"product_kinds":[],"public_ips":[],"features":{},"warnings":[],"gateway_connections_enabled":true}`)
		case "/v1/nat-gateways/" + gw + "/clusters":
			fmt.Fprint(w, "[")
			for i, binding := range want {
				if i != 0 {
					fmt.Fprint(w, ",")
				}
				fmt.Fprintf(w, `{"cluster_uuid":"30000000-0000-4000-8000-%012d","cluster_binding_id":%q,"cluster_name":"test-%d","gateway_id":%q,"public_ip":"192.0.2.1","public_prefix":"192.0.2.0/28","additional_public_ips":[],"status":"active","availability_mode":"single_site","writable":true,"capabilities":{},"capability_warnings":[]}`, i, binding, i, gw)
			}
			fmt.Fprint(w, "]")
		case "/v1/nat-gateways/" + gw + "/ha":
			if haStatus != http.StatusOK {
				w.Header().Set("Content-Type", "application/problem+json")
			}
			switch haStatus {
			case http.StatusNotFound:
				w.WriteHeader(haStatus)
				fmt.Fprintf(w, `{"type":"urn:fcs:problem:gateway-not-found","title":"Ressource nicht gefunden","status":404,"detail":"Ressource nicht gefunden.","instance":%q,"code":"gateway_not_found","correlation_id":"c-1"}`, r.URL.Path)
			case http.StatusServiceUnavailable:
				w.WriteHeader(haStatus)
				fmt.Fprintf(w, `{"type":"urn:fcs:problem:gateway-ha-unavailable","title":"Dienst vorübergehend nicht verfügbar","status":503,"detail":"Dienst vorübergehend nicht verfügbar.","instance":%q,"code":"gateway_ha_unavailable","correlation_id":"c-1"}`, r.URL.Path)
			default:
				fmt.Fprintf(w, `{"gateway_id":%q,"status":"active","availability_mode":"single_site","active_site":null,"standby_site":null,"failover_target":null,"failover_possible":false,"failover_reason":null}`, gw)
			}
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	c, err := client.New(server.URL, unitToken)
	if err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	ctx := tflogtest.RootLogger(t.Context(), &output)
	d := &natGatewayDataSource{client: c}
	var sr datasource.SchemaResponse
	d.Schema(ctx, datasource.SchemaRequest{}, &sr)
	object := sr.Schema.Type().TerraformType(ctx).(tftypes.Object)
	values := make(map[string]tftypes.Value, len(object.AttributeTypes))
	for key, typ := range object.AttributeTypes {
		values[key] = tftypes.NewValue(typ, nil)
	}
	values["gateway_id"] = tftypes.NewValue(tftypes.String, gw)
	req := datasource.ReadRequest{Config: tfsdk.Config{Schema: sr.Schema, Raw: tftypes.NewValue(object, values)}}
	resp := datasource.ReadResponse{State: tfsdk.State{Schema: sr.Schema}}
	d.Read(ctx, req, &resp)
	if haStatus == http.StatusServiceUnavailable {
		if !resp.Diagnostics.HasError() || !strings.Contains(resp.Diagnostics[0].Detail(), "HA view is unavailable") {
			t.Fatalf("expected a diagnostic about the unavailable HA view, got %v", resp.Diagnostics)
		}
		for _, field := range []string{`"error_code":"gateway_ha_unavailable"`, `"phase":"read"`, `"result":"failed"`, `"correlation_id":"c-1"`} {
			if strings.Count(output.String(), field) != 1 {
				t.Errorf("expected exactly one %s in the raw log", field)
			}
		}
		return
	}
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	var phase string
	if diags := resp.State.GetAttribute(ctx, path.Root("status").AtName("phase"), &phase); diags.HasError() || phase != "active" {
		t.Fatalf("status phase %q, want active (%v)", phase, diags)
	}
	var capability bool
	if diags := resp.State.GetAttribute(ctx, path.Root("capabilities").AtName("gateway_connections_enabled"), &capability); diags.HasError() || !capability {
		t.Fatalf("gateway connections enabled %t, want true (%v)", capability, diags)
	}
	for i, id := range want {
		var got string
		diags := resp.State.GetAttribute(ctx, path.Root("clusters").AtListIndex(i).AtName("cluster_binding_id"), &got)
		if diags.HasError() || got != id {
			t.Fatalf("cluster %d: binding %q, want %q (%v)", i, got, id, diags)
		}
	}
	var ha types.Object
	diags := resp.State.GetAttribute(ctx, path.Root("ha"), &ha)
	if diags.HasError() || ha.IsNull() != (haStatus == http.StatusNotFound) {
		t.Fatalf("unexpected HA state for HTTP %d: %v (%v)", haStatus, ha, diags)
	}
	if haStatus == http.StatusNotFound {
		for _, field := range []string{`"error_code":"gateway_not_found"`, `"phase":"read"`, `"result":"skipped"`, `"correlation_id":"c-1"`} {
			if strings.Count(output.String(), field) != 1 {
				t.Errorf("expected exactly one %s in the raw log", field)
			}
		}
	}
}
