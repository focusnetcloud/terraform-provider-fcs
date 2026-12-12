package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"
)

const (
	ipsecTestPSK  = "mock-ipsec-write-only-value"
	ipsecTestPath = "/v1/nat-gateways/" + natTestGateway + "/ipsec-tunnels"
	ipsecEntry    = `{"id":"` + natTestRule + `","cluster_binding_id":null,"name":"test","description":null,"remote_peer_ip":"192.0.2.10","remote_subnets":["10.4.0.0/24"],"local_subnets":["10.5.0.0/24"],"remote_peer_id":null,"local_id":null,"ike_version":2,"auth_method":"psk","phase1_settings":{"lifetime":28800},"phase2_settings":null,"enabled":true,"psk_configured":true,"status":"pending","last_handshake_at":null}`
)

func TestAccIPsecPSKNeverInPlanOrState(t *testing.T) {
	testAccIPsec(t, false)
}

func TestIPsecPSKVersionChangeForcesReplace(t *testing.T) {
	testAccIPsec(t, true)
}

func TestAccIPsecImportAdoptsPSKVersion(t *testing.T) {
	t.Setenv("TF_VAR_tunnel_psk", ipsecTestPSK)
	const address = "fcs_nat_gateway_ipsec_tunnel.test"
	var deleted atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.Method {
		case http.MethodGet:
			natCheckRequest(t, req, ipsecTestPath, "")
			if deleted.Load() {
				io.WriteString(w, "[]")
				return
			}
			io.WriteString(w, "["+ipsecEntry+"]")
		case http.MethodDelete:
			natCheckRequest(t, req, ipsecTestPath+"/"+natTestRule, "")
			deleted.Store(true)
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected mutation %s during import or version adoption", req.Method)
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer server.Close()
	config := accIPsecConfig(server.URL, "1")
	withoutPSK := strings.Replace(config, "  psk             = var.tunnel_psk\n", "", 1)
	expectUpdate := plancheck.ExpectResourceAction(address, plancheck.ResourceActionUpdate)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6Factories(),
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{ipsecWriteOnlyVersion{}},
		Steps: []resource.TestStep{
			{Config: config, ResourceName: address, ImportState: true, ImportStateId: natTestGateway + "/" + natTestRule, ImportStatePersist: true},
			{Config: config, PlanOnly: true, ExpectNonEmptyPlan: true, ConfigPlanChecks: resource.ConfigPlanChecks{
				PostApplyPreRefresh: []plancheck.PlanCheck{expectUpdate, ipsecSecretAbsent{}},
			}},
			{
				Config:      strings.Replace(withoutPSK, "lifetime = 28800", "lifetime = 14400", 1),
				ExpectError: regexp.MustCompile("PSK authentication requires a pre-shared key"),
			},
			{
				Config: withoutPSK,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(address, "id", natTestRule),
					resource.TestCheckResourceAttr(address, "psk_version", "1"),
					resource.TestCheckResourceAttr(address, "psk_configured", "true"),
				),
				ConfigPlanChecks:  resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{expectUpdate}},
				ConfigStateChecks: []statecheck.StateCheck{ipsecSecretAbsent{}},
			},
		},
	})
	if !deleted.Load() {
		t.Error("expected Terraform to delete the imported tunnel during cleanup")
	}
}

func testAccIPsec(t *testing.T, rotate bool) {
	t.Helper()
	t.Setenv("TF_VAR_tunnel_psk", ipsecTestPSK)
	const address = "fcs_nat_gateway_ipsec_tunnel.test"
	var present atomic.Bool
	var creates atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.Method {
		case http.MethodGet:
			natCheckRequest(t, req, ipsecTestPath, "")
			if present.Load() {
				io.WriteString(w, "["+ipsecEntry+"]")
			} else {
				io.WriteString(w, "[]")
			}
		case http.MethodPost:
			natCheckRequest(t, req, ipsecTestPath, "")
			var body struct {
				PSK string `json:"psk"`
			}
			if err := json.NewDecoder(req.Body).Decode(&body); err != nil || body.PSK != ipsecTestPSK {
				t.Error("POST body did not carry the configured write-only value")
			}
			if present.Swap(true) {
				t.Error("duplicate POST")
			}
			creates.Add(1)
			w.WriteHeader(http.StatusCreated)
			io.WriteString(w, ipsecEntry)
		case http.MethodDelete:
			natCheckRequest(t, req, ipsecTestPath+"/"+natTestRule, "")
			present.Store(false)
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected method %s", req.Method)
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer server.Close()
	config := func(version string) string { return accIPsecConfig(server.URL, version) }
	steps := []resource.TestStep{{
		Config:      strings.Replace(config("1"), "  psk_version     = 1\n", "", 1),
		PlanOnly:    true,
		ExpectError: regexp.MustCompile("psk_version is required when psk is set"),
	}, {
		Config: config("1"),
		Check: resource.ComposeTestCheckFunc(
			resource.TestCheckResourceAttr(address, "id", natTestRule),
			resource.TestCheckResourceAttr(address, "psk_version", "1"),
			resource.TestCheckResourceAttr(address, "psk_configured", "true"),
		),
		ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
			plancheck.ExpectResourceAction(address, plancheck.ResourceActionCreate),
			ipsecSecretAbsent{},
		}},
		ConfigStateChecks: []statecheck.StateCheck{ipsecSecretAbsent{}},
	}}
	wantCreates := int32(1)
	if rotate {
		wantCreates++
		steps = append(steps, resource.TestStep{
			Config:      strings.Replace(config("2"), "  psk             = var.tunnel_psk\n", "", 1),
			ExpectError: regexp.MustCompile("PSK authentication requires a pre-shared key"),
		})
		steps = append(steps, resource.TestStep{
			Config: config("2"),
			ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
				plancheck.ExpectResourceAction(address, plancheck.ResourceActionReplace),
				ipsecSecretAbsent{},
			}},
			ConfigStateChecks: []statecheck.StateCheck{ipsecSecretAbsent{}},
		})
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6Factories(),
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{ipsecWriteOnlyVersion{}},
		Steps:                    steps,
	})
	if creates.Load() != wantCreates || present.Load() {
		t.Errorf("expected %d tunnel creations and no remaining tunnel; got %d creations, present=%t", wantCreates, creates.Load(), present.Load())
	}
}

func accIPsecConfig(endpoint, version string) string {
	return accProviderConfig(endpoint, accToken) + `
variable "tunnel_psk" {
  type      = string
  ephemeral = true
  sensitive = true
}

resource "fcs_nat_gateway_ipsec_tunnel" "test" {
  gateway_id      = "` + natTestGateway + `"
  name            = "test"
  remote_peer_ip  = "192.0.2.10"
  remote_subnets  = ["10.4.0.0/24"]
  local_subnets   = ["10.5.0.0/24"]
  phase1_settings = jsonencode({ lifetime = 28800 })
  psk             = var.tunnel_psk
  psk_version     = ` + version + `
}
`
}

type ipsecWriteOnlyVersion struct{}

func (ipsecWriteOnlyVersion) CheckTerraformVersion(_ context.Context, req tfversion.CheckTerraformVersionRequest, resp *tfversion.CheckTerraformVersionResponse) {
	if req.TerraformVersion.Core().LessThan(tfversion.Version1_11_0) {
		resp.Skip = "requires Terraform >= 1.11 for write-only"
	}
}

type ipsecSecretAbsent struct{}

func (ipsecSecretAbsent) CheckPlan(_ context.Context, req plancheck.CheckPlanRequest, resp *plancheck.CheckPlanResponse) {
	resp.Error = checkIPsecSecretAbsent(req.Plan)
}

func (ipsecSecretAbsent) CheckState(_ context.Context, req statecheck.CheckStateRequest, resp *statecheck.CheckStateResponse) {
	resp.Error = checkIPsecSecretAbsent(req.State)
}

func checkIPsecSecretAbsent(value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("encoding Terraform JSON: %w", err)
	}
	if bytes.Contains(raw, []byte(ipsecTestPSK)) {
		return errors.New("Terraform JSON contains the write-only value")
	}
	return nil
}
