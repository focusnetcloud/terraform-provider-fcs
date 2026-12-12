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
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
)

func TestAccEgressRule(t *testing.T) {
	var mu sync.Mutex
	var entry string
	patches := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		path := natEgressPath
		if req.Method == http.MethodPatch || req.Method == http.MethodDelete {
			path += "/" + natTestRule
		}
		natCheckRequest(t, req, path, natTestCluster)
		switch req.Method {
		case http.MethodGet:
			io.WriteString(w, "["+entry+"]")
		case http.MethodPost, http.MethodPatch:
			var body struct {
				Mode            string `json:"mode"`
				DestinationCIDR string `json:"destination_cidr"`
			}
			if err := json.NewDecoder(req.Body).Decode(&body); err != nil || body.DestinationCIDR != "198.51.100.0/24" {
				t.Errorf("unexpected payload %+v: %v", body, err)
			}
			entry = strings.Replace(natEgressEntry, `"mode":"allow"`, `"mode":"`+body.Mode+`"`, 1)
			if req.Method == http.MethodPost {
				w.WriteHeader(http.StatusCreated)
			} else {
				patches++
			}
			io.WriteString(w, entry)
		case http.MethodDelete:
			entry = ""
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected %s", req.Method)
		}
	}))
	defer srv.Close()
	config := func(mode string) string {
		return accProviderConfig(srv.URL, accToken) + `
resource "fcs_nat_gateway_egress_rule" "test" {
  gateway_id       = "` + natTestGateway + `"
  cluster_uuid     = "` + natTestCluster + `"
  mode             = "` + mode + `"
  destination_cidr = "198.51.100.0/24"
}
`
	}
	const address = "fcs_nat_gateway_egress_rule.test"
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6Factories(),
		Steps: []resource.TestStep{
			{Config: config("allow"), Check: resource.TestCheckResourceAttr(address, "id", natTestRule)},
			{Config: config("allow"), PlanOnly: true},
			{Config: config("deny"), ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(address, plancheck.ResourceActionUpdate)},
			}, Check: resource.TestCheckResourceAttr(address, "mode", "deny")},
			{Config: config("deny"), PlanOnly: true},
			{ResourceName: address, ImportState: true, ImportStateId: natTestGateway + "/" + natTestCluster + "/" + natTestRule,
				ImportStateVerify: true},
		},
	})
	mu.Lock()
	defer mu.Unlock()
	if patches != 1 || entry != "" {
		t.Fatalf("expected one PATCH and successful destroy, got %d patches / %q", patches, entry)
	}
}
