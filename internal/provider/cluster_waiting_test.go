package provider

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	fwresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/focusnetcloud/terraform-provider-fcs/internal/client"
)

const capacityWaitClusterID = "0f8b4577-ea2a-4862-bcaf-adb472e006ea"

var capacityWaitCases = []struct {
	kind        string
	reason      string
	diagnostics string
	newResource func() fwresource.Resource
}{
	{"flex", "capacity", "Waiting for capacity. Provisioning will resume automatically.", NewFlexClusterResource},
	{"dedicated", "dedicated_id", "Waiting for a cluster ID. Provisioning will resume automatically.", NewDedicatedClusterResource},
}

func capacityWaitServer(t *testing.T, kind, reason, diagnostics string) (string, func(), *atomic.Int32) {
	t.Helper()
	const collection = "/v1/environments/env-wait/clusters"
	const item = collection + "/" + capacityWaitClusterID
	waiting := fmt.Sprintf(`{"id":%q,"kind":%q,"status":"provisioning","wait_reason":%q,"provisioning_diagnostics":%q}`,
		capacityWaitClusterID, kind, reason, diagnostics)
	sizing := `"vcpu":4,"ram_gb":8,"storage_gb":50`
	if kind == "dedicated" {
		sizing = `"cp_nodes":3,"cp_vcpu":4,"cp_ram_gb":8,"worker_nodes":0,"worker_vcpu":0,"worker_ram_gb":0,"pvc_storage_gb":100`
	}
	var active, deleted atomic.Bool
	var gets atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == collection:
			w.WriteHeader(http.StatusAccepted)
			fmt.Fprint(w, waiting)
		case r.Method == http.MethodGet && r.URL.Path == item && !deleted.Load():
			gets.Add(1)
			if active.Load() {
				fmt.Fprintf(w, `{"id":%q,"kind":%q,"status":"active","api_server_url":"https://203.0.113.10:6443","cluster_cidr":"10.42.0.0/16","service_cidr":"10.43.0.0/16",%s}`,
					capacityWaitClusterID, kind, sizing)
				return
			}
			fmt.Fprint(w, waiting)
		case r.Method == http.MethodDelete && r.URL.Path == item:
			deleted.Store(true)
			w.WriteHeader(http.StatusAccepted)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL, func() { active.Store(true) }, &gets
}

func TestClusterCreateEndetBeiWaitReason(t *testing.T) {
	for _, tc := range capacityWaitCases {
		t.Run(tc.kind, func(t *testing.T) {
			url, activate, gets := capacityWaitServer(t, tc.kind, tc.reason, tc.diagnostics)
			r := tc.newResource().(*clusterResource)
			var err error
			r.client, err = client.New(url, unitToken)
			if err != nil {
				t.Fatal(err)
			}
			r.cfg.defaultCreateTimeout = 100 * time.Millisecond
			r.pollInterval = waitTestInterval
			s := clusterSchema(t, r)
			attrs := map[string]tftypes.Value{"environment_id": tftypes.NewValue(tftypes.String, "env-wait")}
			if tc.kind == "dedicated" {
				for k, v := range requiredDedicatedSizing() {
					attrs[k] = v
				}
			}
			created := runClusterCreate(t, r, s, clusterValue(t, s, attrs))
			if created.Diagnostics.HasError() {
				t.Fatalf("create while waiting must succeed: %v", created.Diagnostics)
			}
			if count := gets.Load(); count != 1 {
				t.Fatalf("create must stop on the first GET reporting a wait, got %d GETs", count)
			}
			warnings := created.Diagnostics.Warnings()
			if len(warnings) != 1 || !containsAll(warnings[0].Detail(), "wait_reason="+tc.reason, tc.diagnostics) {
				t.Fatalf("expected one warning with %q and %q, got %v", tc.reason, tc.diagnostics, warnings)
			}
			if status := stateString(t, created.State, "status"); status != "waiting" {
				t.Fatalf("create status = %q, want waiting", status)
			}

			read := fwresource.ReadResponse{State: created.State}
			r.Read(context.Background(), fwresource.ReadRequest{State: created.State}, &read)
			if read.Diagnostics.HasError() || stateString(t, read.State, "status") != "waiting" {
				t.Fatalf("refresh while waiting must keep status=waiting: %v", read.Diagnostics)
			}
			activate()
			r.Read(context.Background(), fwresource.ReadRequest{State: read.State}, &read)
			if read.Diagnostics.HasError() {
				t.Fatalf("refresh after activation: %v", read.Diagnostics)
			}
			if status := stateString(t, read.State, "status"); status != "active" {
				t.Fatalf("refreshed status = %q, want active", status)
			}
		})
	}
}

func TestAccClusterCreateEndetBeiWaitReason(t *testing.T) {
	for _, tc := range capacityWaitCases {
		t.Run(tc.kind, func(t *testing.T) {
			url, activate, _ := capacityWaitServer(t, tc.kind, tc.reason, tc.diagnostics)
			name := "fcs_" + tc.kind + "_cluster.test"
			sizing := "vcpu = 4\nram_gb = 8\nstorage_gb = 50"
			vcpuAttribute := "vcpu"
			if tc.kind == "dedicated" {
				sizing = "cp_vcpu = 4\ncp_ram_gb = 8"
				vcpuAttribute = "cp_vcpu"
			}
			config := accProviderConfig(url, accToken) + fmt.Sprintf(`
resource "fcs_%s_cluster" "test" {
  environment_id = "env-wait"
  timeouts = { create = "2s" }
  %s
}
`, tc.kind, sizing)
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: protoV6Factories(),
				Steps: []resource.TestStep{
					{
						Config: config,
						Check: resource.ComposeAggregateTestCheckFunc(
							resource.TestCheckResourceAttr(name, "id", capacityWaitClusterID),
							resource.TestCheckResourceAttr(name, "status", "waiting"),
							resource.TestCheckResourceAttr(name, vcpuAttribute, "4"),
							resource.TestCheckResourceAttr(name, "provisioning_diagnostics", tc.diagnostics),
							resource.TestCheckNoResourceAttr(name, "api_server_url"),
							resource.TestCheckNoResourceAttr(name, "cluster_cidr"),
							resource.TestCheckNoResourceAttr(name, "service_cidr"),
							func(state *terraform.State) error {
								if res := state.RootModule().Resources[name]; res != nil && res.Primary != nil && !res.Primary.Tainted {
									return nil
								}
								return fmt.Errorf("%s must be tracked without taint", name)
							},
						),
					},
					{
						PreConfig:    activate,
						RefreshState: true,
						Check: resource.ComposeAggregateTestCheckFunc(
							resource.TestCheckResourceAttr(name, "id", capacityWaitClusterID),
							resource.TestCheckResourceAttr(name, "status", "active"),
							resource.TestCheckResourceAttr(name, vcpuAttribute, "4"),
							resource.TestCheckResourceAttr(name, "api_server_url", "https://203.0.113.10:6443"),
							resource.TestCheckResourceAttr(name, "cluster_cidr", "10.42.0.0/16"),
							resource.TestCheckResourceAttr(name, "service_cidr", "10.43.0.0/16"),
						),
					},
					{Config: config, PlanOnly: true},
				},
			})
		})
	}
}
