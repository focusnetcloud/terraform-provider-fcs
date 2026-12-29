package provider

// Creating a resource that already exists must never adopt it: a later
// `terraform destroy` would delete something this configuration did not create.

import (
	"context"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/focusnetcloud/terraform-provider-fcs/internal/client"
	"github.com/focusnetcloud/terraform-provider-fcs/internal/mockapi"
)

func TestAccCreateExistingResourceFails(t *testing.T) {
	cases := []struct {
		name string
		// seed creates the resource outside Terraform and returns its ID and a
		// configuration that asks for the same one.
		seed  func(t *testing.T, c *client.Client, envID string) (string, string)
		count func(*mockapi.Server) int
	}{
		{
			name: "environment",
			seed: func(_ *testing.T, _ *client.Client, envID string) (string, string) {
				return envID, `
resource "fcs_environment" "test" {
  name = "lab-existing"
}
`
			},
			count: (*mockapi.Server).EnvironmentCount,
		},
		{
			name: "cluster",
			seed: func(t *testing.T, c *client.Client, envID string) (string, string) {
				cl, err := c.CreateCluster(context.Background(), envID, client.ClusterSpec{Kind: "namespace"})
				if err != nil {
					t.Fatalf("seed cluster: %v", err)
				}
				return cl.ID, `
resource "fcs_namespace" "test" {
  environment_id = "` + envID + `"
}
`
			},
			count: (*mockapi.Server).ClusterCount,
		},
		{
			name: "vm",
			seed: func(t *testing.T, c *client.Client, envID string) (string, string) {
				vm, err := c.CreateVm(context.Background(), envID, client.VmSpec{Image: "ubuntu-22.04", Name: "target"})
				if err != nil {
					t.Fatalf("seed vm: %v", err)
				}
				return vm.ID, `
resource "fcs_vm" "test" {
  environment_id = "` + envID + `"
  image          = "ubuntu-22.04"
  name           = "target"
}
`
			},
			count: (*mockapi.Server).VmCount,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := mockapi.New(accToken)
			defer srv.Close()
			c, err := client.New(srv.URL, accToken)
			if err != nil {
				t.Fatalf("client.New: %v", err)
			}
			env, err := c.CreateEnvironment(context.Background(), client.EnvironmentSpec{Name: "lab-existing"})
			if err != nil {
				t.Fatalf("seed environment: %v", err)
			}
			id, config := tc.seed(t, c, env.ID)

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: protoV6Factories(),
				Steps: []resource.TestStep{{
					Config: accProviderConfig(srv.URL, accToken) + config,
					// Terraform wraps long diagnostics, hence \s+.
					ExpectError: regexp.MustCompile(`(?s)` + id + `.*terraform\s+import`),
				}},
			})

			// The test case destroys whatever reached state: the resource
			// surviving proves nothing was stored.
			if got := tc.count(srv); got != 1 {
				t.Fatalf("existing %s must survive, count = %d", tc.name, got)
			}
		})
	}
}

func TestAccEnvironmentResourceImport(t *testing.T) {
	srv := mockapi.New(accToken)
	defer srv.Close()
	c, err := client.New(srv.URL, accToken)
	if err != nil {
		t.Fatalf("client.New: %v", err)
	}
	env, err := c.CreateEnvironment(context.Background(), client.EnvironmentSpec{Name: "lab-import"})
	if err != nil {
		t.Fatalf("seed environment: %v", err)
	}

	config := accProviderConfig(srv.URL, accToken) + `
resource "fcs_environment" "test" {
  name = "lab-import"
}
`
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6Factories(),
		Steps: []resource.TestStep{
			{
				Config:             config,
				ResourceName:       "fcs_environment.test",
				ImportState:        true,
				ImportStateId:      env.ID,
				ImportStatePersist: true,
			},
			{Config: config, PlanOnly: true},
		},
	})
}
