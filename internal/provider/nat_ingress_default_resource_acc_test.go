package provider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

const (
	ingressOtherOp      = "99e4ff91-57b8-4efb-8e74-5c0ba5c74737"
	ingressOtherCluster = "8189a333-8df1-4ad0-898f-b3141d5e0485"
)

// ingressAccMocks model the stored result of each PUT and the shared active
// revision read by both resources once the service has reconciled.
type ingressAccMock struct {
	mu       sync.Mutex
	puts     int
	modes    map[string]string
	wantPuts int
	wafWrite bool
	ready    chan struct{}
}

func newIngressAccMock(t *testing.T, wantPuts int, wafWrite bool) (*httptest.Server, func()) {
	t.Helper()
	mock := &ingressAccMock{wantPuts: wantPuts, wafWrite: wafWrite, ready: make(chan struct{}), modes: make(map[string]string)}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch {
		case req.Method == http.MethodPut && req.URL.Path == ingressTestPath:
			cluster := req.URL.Query().Get("cluster_uuid")
			natCheckRequest(t, req, ingressTestPath, cluster)
			var body struct{ Mode string }
			if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
				t.Error("invalid ingress PUT")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			mock.mu.Lock()
			mock.puts++
			mock.modes[cluster] = body.Mode
			op := ingressTestOp
			if mock.puts == 2 {
				op = ingressOtherOp
			}
			if mock.puts == mock.wantPuts {
				close(mock.ready)
			}
			if mock.puts > mock.wantPuts {
				t.Error("unexpected extra ingress PUT")
			}
			mock.mu.Unlock()
			ingressTestAccepted(w, op)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/nat-gateways/"+natTestGateway+"/operations/"+ingressTestOp:
			ingressTestOperation(w, ingressTestOp, 5)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/nat-gateways/"+natTestGateway+"/operations/"+ingressOtherOp:
			ingressTestOperation(w, ingressOtherOp, 6)
		case req.Method == http.MethodGet && req.URL.Path == ingressTestPath:
			timer := time.NewTimer(2 * time.Second)
			defer timer.Stop()
			select {
			case <-mock.ready:
			case <-req.Context().Done():
				return
			case <-timer.C:
				t.Error("both PUTs must reach the service before readback completes")
				w.WriteHeader(http.StatusForbidden)
				return
			}
			mock.mu.Lock()
			defer mock.mu.Unlock()
			revision := int64(4 + mock.puts)
			if mock.wafWrite {
				revision++
			}
			(ingressTestReadback{revision, revision, mock.modes[req.URL.Query().Get("cluster_uuid")], "active"}).write(w)
		default:
			t.Errorf("unexpected request %s %s", req.Method, req.URL.Path)
			w.WriteHeader(http.StatusForbidden)
		}
	}))
	t.Cleanup(server.Close)
	checkWrites := func() {
		t.Helper()
		mock.mu.Lock()
		defer mock.mu.Unlock()
		if mock.puts != wantPuts {
			t.Errorf("got %d ingress PUTs, wanted %d", mock.puts, wantPuts)
		}
	}
	return server, checkWrites
}

func ingressAccResource(name, providerAlias, cluster, mode string) string {
	var settings strings.Builder
	if providerAlias != "" {
		fmt.Fprintf(&settings, "  provider = fcs.%s\n", providerAlias)
	}
	if cluster != "" {
		fmt.Fprintf(&settings, "  cluster_uuid = %q\n", cluster)
	}
	return fmt.Sprintf(`
resource "fcs_nat_gateway_ingress_default" %q {
  gateway_id = %q
  mode       = %q
%s}
`, name, natTestGateway, mode, settings.String())
}

func TestAccIngressDefaultWafTeardownBetweenPutAndReadback(t *testing.T) {
	server, checkWrites := newIngressAccMock(t, 1, true)
	config := accProviderConfig(server.URL, accToken) + ingressAccResource("test", "", "", "allow")
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6Factories(),
		Steps: []resource.TestStep{{
			Config: config,
			Check:  resource.TestCheckResourceAttr("fcs_nat_gateway_ingress_default.test", "mode", "allow"),
		}},
	})
	checkWrites()
}

func TestAccIngressDefaultTwoProviderAliasesSameGateway(t *testing.T) {
	for _, mode := range []string{"allow", "deny"} {
		t.Run(mode, func(t *testing.T) {
			server, checkWrites := newIngressAccMock(t, 2, false)
			config := accProviderConfig(server.URL, accToken)
			for _, alias := range []string{"first", "second"} {
				config += fmt.Sprintf(`
provider "fcs" {
  alias    = %q
  endpoint = %q
  token    = %q
}
`, alias, server.URL, accToken)
			}
			config += ingressAccResource("first", "first", "", "allow") + ingressAccResource("second", "second", "", mode)
			step := resource.TestStep{Config: config}
			if mode != "allow" {
				step.ExpectError = regexp.MustCompile("newer ingress revision is active with a different default mode")
			}
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: protoV6Factories(),
				Steps:                    []resource.TestStep{step},
			})
			checkWrites()
		})
	}
}

func TestAccIngressDefaultTwoBindingsSameGatewayShareSettledRevision(t *testing.T) {
	server, checkWrites := newIngressAccMock(t, 2, false)
	config := accProviderConfig(server.URL, accToken) +
		ingressAccResource("first", "", natTestCluster, "allow") +
		ingressAccResource("second", "", ingressOtherCluster, "deny")
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6Factories(),
		Steps: []resource.TestStep{{
			Config: config,
			Check: resource.ComposeTestCheckFunc(
				resource.TestCheckResourceAttr("fcs_nat_gateway_ingress_default.first", "mode", "allow"),
				resource.TestCheckResourceAttr("fcs_nat_gateway_ingress_default.second", "mode", "deny"),
			),
		}},
	})
	checkWrites()
}

func TestAccIngressDefaultImport(t *testing.T) {
	const address = "fcs_nat_gateway_ingress_default.test"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		natCheckRequest(t, req, ingressTestPath, natTestCluster)
		if req.Method != http.MethodGet {
			t.Errorf("import or destroy unexpectedly called %s", req.Method)
			w.WriteHeader(http.StatusForbidden)
			return
		}
		ingressTestReadback{5, 5, "allow", "active"}.write(w)
	}))
	defer server.Close()
	config := accProviderConfig(server.URL, accToken) + ingressAccResource("test", "", natTestCluster, "allow")
	id := natTestGateway + "/" + natTestCluster
	importConfig := config + fmt.Sprintf(`
import {
  to = %s
  id = %q
}
`, address, id)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6Factories(),
		Steps: []resource.TestStep{
			{Config: importConfig, Check: resource.TestCheckResourceAttr(address, "id", id)},
			{Config: config, PlanOnly: true},
		},
	})
}
