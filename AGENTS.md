# Working on the FCS Terraform provider

As of 2026-12-29, verified against the code

The provider translates Terraform plans into tenant-scoped FCS API calls and maps API responses back into state. The FCS API handles provisioning. Kubernetes workload deployment uses a separate provider, as shown in `examples/harbor-kubernetes/main.tf`.

## Where to start

| Topic | Path |
| --- | --- |
| Plugin entry point and provider registration | `main.go`, `internal/provider/provider.go` |
| Schemas, lifecycle handlers, import and state mapping | `internal/provider/` |
| HTTP transport, API errors and endpoint methods | `internal/client/` |
| Shared HTTP test server | `internal/mockapi/` |
| Terraform examples and documentation templates | `examples/`, `templates/` |
| Build, checks and documentation generation | `.github/workflows/test.yml`, `Makefile` |
| Release trigger and artifact configuration | `.github/workflows/release.yml`, `.goreleaser.yml`, `terraform-registry-manifest.json` |

## Workflows

1. For a provider change, start with the schema and registration in `internal/provider/`. Follow the handler into `internal/client/`, then check how it maps the response to Terraform state and handles import where supported.
2. Exercise lifecycle behavior with the local HTTP mock. See `internal/provider/environment_resource_acc_test.go` for the acceptance test pattern. If the change affects the rendered provider documentation, run `make docs` and include the regenerated files in `docs/`.

For standalone IaaS, follow `examples/iaas-vdc/main.tf` in order. Create the environment, add the vDC and its network, then pass both `vdc_id` and `network_id` to the VM.

## Delivery

Pull requests and pushes to `main`, including merges, trigger the build, test and docs jobs when changes extend beyond `README.md`. To start a release, push a `v*` tag. The release workflow checks Go modules, runs tests and scans for vulnerabilities. GoReleaser then publishes a GitHub release directly (`draft: false`) with ZIP archives, signed checksums and the Terraform Registry manifest. Verify Terraform Registry availability separately. Never move or reuse a published tag. If a release is wrong, publish a new version.

## Pitfalls

- Provider configuration must be known during planning. `endpoint` is required. `FCS_TOKEN` is the fallback when the `token` argument is empty. The HTTP client requires HTTPS outside loopback.
- Keep the existing-object behavior for each resource. Environment, cluster, VM and IaaS create calls reject HTTP 200 responses for existing objects. Published apps, environment ingress and egress, and Harbor registry bindings accept those responses, so destroy deletes the adopted object.
- Review the plan after importing an environment by ID. Leave `labels` and `ttl_seconds` unset because the API read model omits them. Setting them plans a replacement, which deletes the environment and its contents.
- Inspect the API object and the Terraform plan after a cluster or VM create timeout. The provider records the ID before polling and applying a replacement can delete the tracked object.
- Keep `fcs_cluster_kubeconfig` ephemeral. The retired `fcs_harbor_robot_account` drops Terraform state on destroy. Revoke the account in the Registry plugin when it is no longer needed.
- Use the mock for routine verification. Applying the configuration in `examples/full-smoke/` provisions real resources at the configured FCS API endpoint. Run it only with explicit approval and destroy the resources afterwards.

## Checks

CI selects Go from `go.mod` and runs the test jobs with Terraform 1.10 to 1.15.

```sh
go mod tidy
git diff --exit-code -- go.mod go.sum
go build -v ./...
go vet ./...
make vuln
gofmt -l .
go test ./... -timeout 120s
TF_ACC=1 go test ./internal/provider/ -v -timeout 10m
make docs
git status --porcelain docs
```

CI requires empty output from the format and docs status commands. The release workflow runs `go test ./... -timeout 10m` without `TF_ACC` and without the docs check, so wait for green checks on `main` before pushing a tag.
