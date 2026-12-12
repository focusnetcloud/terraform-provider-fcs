package provider

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/hashicorp/terraform-plugin-log/tflogtest"
)

func TestNATNetworkAttributesRequireCanonicalSpelling(t *testing.T) {
	for _, tc := range []struct {
		resource                resource.Resource
		field, input, canonical string
	}{
		{&natStaticRouteResource{}, "subnet", "10.50.0.19/24", "10.50.0.0/24"},
		{&natStaticRouteResource{}, "subnet", "10.50.0.19", "10.50.0.19/32"},
		{&natEgressRuleResource{}, "source_cidr", "2001:DB8::9/64", "2001:db8::/64"},
		{&natEgressRuleResource{}, "destination_cidr", "2001:DB8::9", "2001:db8::9/128"},
		{&natEgressRuleResource{}, "cidr_or_domain", "198.51.100.73", "198.51.100.73/32"},
		{&natSNATRuleResource{}, "internal_cidr", "10.0.0.5", "10.0.0.5/32"},
		{&natSNATRuleResource{}, "internal_cidr", "2001:DB8::/64", "2001:db8::/64"},
	} {
		t.Run(tc.field+"/"+tc.input, func(t *testing.T) {
			var log bytes.Buffer
			ctx := tflogtest.RootLogger(t.Context(), &log)
			var s resource.SchemaResponse
			tc.resource.Schema(ctx, resource.SchemaRequest{}, &s)
			attr := s.Schema.Attributes[tc.field].(schema.StringAttribute)
			validate := func(value types.String) validator.StringResponse {
				var resp validator.StringResponse
				for _, v := range attr.Validators {
					v.ValidateString(ctx, validator.StringRequest{Path: path.Root(tc.field), ConfigValue: value}, &resp)
				}
				return resp
			}
			invalid := validate(types.StringValue(tc.input))
			if !invalid.Diagnostics.HasError() || !strings.Contains(invalid.Diagnostics[0].Detail(), tc.canonical) {
				t.Errorf("expected diagnostic suggesting %s, got %v", tc.canonical, invalid.Diagnostics)
			}
			if strings.Count(log.String(), `"error_code":"nat_network_noncanonical"`) != 1 {
				t.Errorf("expected structured validation error, got %s", log.String())
			}
			for _, value := range []types.String{types.StringValue(tc.canonical), types.StringNull(), types.StringUnknown()} {
				if got := validate(value); got.Diagnostics.HasError() {
					t.Errorf("unexpected diagnostics for %v: %v", value, got.Diagnostics)
				}
			}
		})
	}
}

func TestNATStaticRouteRefusesIdenticalExisting(t *testing.T) {
	r := &natStaticRouteResource{client: natTestClient(t, func(w http.ResponseWriter, req *http.Request) {
		natCheckRequest(t, req, "/v1/nat-gateways/"+natTestGateway+"/static-routes", "")
		if req.Method != http.MethodGet {
			t.Errorf("unexpected %s for the existing route", req.Method)
		}
		io.WriteString(w, `[{"id":"`+natTestRule+`","subnet":"10.50.0.0/24","next_hop":"10.80.1.9","description":null}]`)
	})}
	assertNATDuplicate(t, natTestCreate(t, r, map[string]any{
		"gateway_id": natTestGateway, "id": tftypes.UnknownValue, "subnet": "10.50.0.0/24", "next_hop": "10.80.1.9",
	}))
}
