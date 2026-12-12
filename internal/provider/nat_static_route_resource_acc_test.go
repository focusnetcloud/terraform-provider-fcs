package provider

import (
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

const (
	natStaticRoutePath   = "/v1/nat-gateways/" + natTestGateway + "/static-routes"
	natStaticRouteEntry  = `{"id":"` + natTestRule + `","subnet":"10.50.0.0/24","next_hop":"10.80.1.9","description":null,"cluster_binding_id":null}`
	natStaticRouteConfig = `
resource "fcs_nat_gateway_static_route" "test" {
  gateway_id = "` + natTestGateway + `"
  subnet     = "10.50.0.0/24"
  next_hop   = "10.80.1.9"
}
`
)

func TestAccNATStaticRoute(t *testing.T) {
	accNATImmutableRule(t, "fcs_nat_gateway_static_route.test", natStaticRoutePath, "", natStaticRouteEntry, natStaticRouteConfig)
}

func TestAccNATStaticRouteImportFollowUpPlan(t *testing.T) {
	var deleted atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.Method {
		case http.MethodGet:
			natCheckRequest(t, req, natStaticRoutePath, "")
			if deleted.Load() {
				io.WriteString(w, "[]")
			} else {
				io.WriteString(w, "["+natStaticRouteEntry+"]")
			}
		case http.MethodDelete:
			natCheckRequest(t, req, natStaticRoutePath+"/"+natTestRule, "")
			deleted.Store(true)
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected %s for the existing route", req.Method)
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer srv.Close()
	config := accProviderConfig(srv.URL, accToken) + natStaticRouteConfig
	const address = "fcs_nat_gateway_static_route.test"
	importConfig := config + `
import {
  to = ` + address + `
  id = "` + natTestGateway + "/" + natTestRule + `"
}
`
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6Factories(),
		Steps: []resource.TestStep{
			{Config: strings.Replace(config, "10.50.0.0/24", "10.50.0.19/24", 1), PlanOnly: true, ExpectError: regexp.MustCompile(`10\.50\.0\.0/24`)},
			{Config: config, ExpectError: regexp.MustCompile(`terraform import`)},
			{Config: importConfig, Check: resource.TestCheckResourceAttr(address, "id", natTestRule)},
			{Config: config, PlanOnly: true},
		},
	})
}
