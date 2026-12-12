package provider

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
)

func TestAccEgressDefaultImport(t *testing.T) {
	var mu sync.Mutex
	mode := "deny"
	puts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		natCheckRequest(t, req, "/v1/nat-gateways/"+natTestGateway+"/egress-default", "")
		switch req.Method {
		case http.MethodGet:
		case http.MethodPut:
			var body struct {
				Mode string `json:"mode"`
			}
			if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			mode = body.Mode
			puts++
		default:
			t.Errorf("unexpected %s", req.Method)
		}
		io.WriteString(w, `{"mode":"`+mode+`"}`)
	}))
	defer srv.Close()

	const rule = `
locals {
  clusters = {
    first  = "` + natTestGateway + `"
    second = "` + natTestGateway + `"
  }
  gateway_ids = sort(distinct(values(local.clusters)))
}
resource "fcs_nat_gateway_egress_default" "gateway" {
  count      = length(local.gateway_ids)
  gateway_id = local.gateway_ids[count.index]
  mode       = "deny"
}
`
	const address = "fcs_nat_gateway_egress_default.gateway[0]"
	config := accProviderConfig(srv.URL, accToken) + rule
	// Import directly using the Terraform import block so the following plan
	// uses the imported state and can prove that it is already converged.
	importConfig := config + `
import {
  to = ` + address + `
  id = "` + natTestGateway + `"
}
`
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6Factories(),
		Steps: []resource.TestStep{
			{Config: importConfig, ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue(address, tfjsonpath.New("gateway_id"), knownvalue.StringExact(natTestGateway)),
			}},
			{Config: config, PlanOnly: true},
			{Config: strings.Replace(config, `mode       = "deny"`, `mode       = "allow"`, 1), ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue(address, tfjsonpath.New("mode"), knownvalue.StringExact("allow")),
			}},
		},
	})
	mu.Lock()
	defer mu.Unlock()
	if puts != 1 || mode != "allow" {
		t.Fatalf("expected one gateway address, one PUT, and destroy without effect; got %d PUTs and mode %q", puts, mode)
	}
}
