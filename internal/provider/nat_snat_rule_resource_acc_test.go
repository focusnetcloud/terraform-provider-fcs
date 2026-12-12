package provider

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

func TestAccSNATRule(t *testing.T) {
	const cidr = "10.0.0.5/32"
	config := `
resource "fcs_nat_gateway_snat_rule" "test" {
  gateway_id         = "` + natTestGateway + `"
  cluster_uuid       = "` + natTestCluster + `"
  internal_cidr      = "` + cidr + `"
  outbound_public_ip = "203.0.113.42"
}
`
	entry := strings.Replace(natSNATEntry, `"internal_cidr":"10.42.0.0/16"`, `"internal_cidr":"`+cidr+`"`, 1)
	accNATImmutableRule(t, "fcs_nat_gateway_snat_rule.test", natSNATPath, natTestCluster, entry, config)
}

func accNATImmutableRule(t *testing.T, address, rulePath, cluster, entry, config string) {
	t.Helper()
	var present atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.Method {
		case http.MethodGet:
			natCheckRequest(t, req, rulePath, cluster)
			if present.Load() {
				io.WriteString(w, "["+entry+"]")
			} else {
				io.WriteString(w, "[]")
			}
		case http.MethodPost:
			natCheckRequest(t, req, rulePath, cluster)
			if present.Swap(true) {
				t.Error("duplicate create")
			}
			w.WriteHeader(http.StatusCreated)
			io.WriteString(w, entry)
		case http.MethodDelete:
			natCheckRequest(t, req, rulePath+"/"+natTestRule, cluster)
			present.Store(false)
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected %s", req.Method)
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer srv.Close()
	config = accProviderConfig(srv.URL, accToken) + config
	importID := natTestGateway + "/" + natTestRule
	if cluster != "" {
		importID = natTestGateway + "/" + cluster + "/" + natTestRule
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6Factories(),
		Steps: []resource.TestStep{
			{Config: config, Check: resource.TestCheckResourceAttr(address, "id", natTestRule)},
			{Config: config, PlanOnly: true},
			{ResourceName: address, ImportState: true, ImportStateId: importID, ImportStateVerify: true},
		},
	})
	if present.Load() {
		t.Errorf("destroy did not delete %s", strings.TrimSuffix(address, ".test"))
	}
}
