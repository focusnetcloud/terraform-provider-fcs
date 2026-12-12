package provider

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/hashicorp/terraform-plugin-log/tflogtest"
)

const (
	ingressTestPath = "/v1/nat-gateways/" + natTestGateway + "/ingress-default"
	ingressTestOp   = "9fc06ff5-e361-408d-a938-460d86578948"
)

func ingressTestOperation(w http.ResponseWriter, operation string, revision int64) {
	if revision == 0 {
		fmt.Fprintf(w, `{"id":%q,"done":true,"created_at":"2026-12-05T00:00:00Z","metadata":{"status":"active"},"response":{}}`, operation)
		return
	}
	fmt.Fprintf(w, `{"id":%q,"done":true,"created_at":"2026-12-05T00:00:00Z","metadata":{"status":"active"},"response":{"revision_id":"120542ba-0133-4f3d-b8cb-464988bd26ce","revision":%d,"status":"pending","policy_hash":"hash"}}`, operation, revision)
}

func ingressTestAccepted(w http.ResponseWriter, operation string) {
	w.Header().Set("Location", "/v1/nat-gateways/"+natTestGateway+"/operations/"+operation)
	w.WriteHeader(http.StatusAccepted)
	fmt.Fprintf(w, `{"id":%q,"done":false,"created_at":"2026-12-05T00:00:00Z","metadata":{"status":"pending"}}`, operation)
}

type ingressTestReadback struct {
	active, desired int64
	mode, status    string
}

func (s ingressTestReadback) write(w http.ResponseWriter) {
	fmt.Fprintf(w, `{"active_revision":%d,"desired_revision":%d,"mode":%q,"desired_status":%q}`, s.active, s.desired, s.mode, s.status)
}

func testIngressDefaultApply(t *testing.T, cluster string, operationRevision int64, replies []ingressTestReadback, wantError string) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		var writes, polls, operationReads int
		r := &natIngressDefaultResource{client: natTestRetryClient(t, func(w http.ResponseWriter, req *http.Request) {
			switch {
			case req.Method == http.MethodPut:
				natCheckRequest(t, req, ingressTestPath, cluster)
				body, err := io.ReadAll(req.Body)
				if err != nil || string(body) != `{"mode":"allow"}` {
					t.Errorf("unexpected mutation body %q, %v", body, err)
				}
				writes++
				ingressTestAccepted(w, ingressTestOp)
			case req.URL.Path == "/v1/nat-gateways/"+natTestGateway+"/operations/"+ingressTestOp:
				natCheckRequest(t, req, req.URL.Path, "")
				operationReads++
				ingressTestOperation(w, ingressTestOp, operationRevision)
			case req.Method == http.MethodGet && req.URL.Path == ingressTestPath:
				natCheckRequest(t, req, ingressTestPath, cluster)
				if polls == len(replies) {
					t.Error("unexpected extra ingress readback")
					w.WriteHeader(http.StatusForbidden)
					return
				}
				replies[polls].write(w)
				polls++
			default:
				t.Errorf("unexpected HTTP call %s %s", req.Method, req.URL.Path)
				w.WriteHeader(http.StatusForbidden)
			}
		})}
		attrs := map[string]any{"gateway_id": natTestGateway, "mode": "allow", "id": tftypes.UnknownValue}
		if cluster != "" {
			attrs["cluster_uuid"] = cluster
		}
		plan, s := natTestState(t, r, attrs)
		resp := resource.CreateResponse{State: tfsdk.State{Schema: s, Raw: tftypes.NewValue(plan.Raw.Type(), nil)}}
		var output bytes.Buffer
		ctx := tflogtest.RootLogger(t.Context(), &output)
		r.Create(ctx, resource.CreateRequest{Plan: tfsdk.Plan{Schema: s, Raw: plan.Raw}}, &resp)
		if writes != 1 || operationReads != 1 || polls != len(replies) {
			t.Errorf("expected 1 PUT, 1 operation read and %d status reads; got %d, %d, %d", len(replies), writes, operationReads, polls)
		}
		if wantError != "" {
			if !resp.Diagnostics.HasError() || !strings.Contains(resp.Diagnostics[0].Detail(), wantError) {
				t.Fatalf("expected error %q, got %v", wantError, resp.Diagnostics)
			}
			if strings.Count(output.String(), `"result":"failed"`) != 1 {
				t.Error("expected a structured failure in the raw log")
			}
			return
		}
		if resp.Diagnostics.HasError() {
			t.Fatal(resp.Diagnostics)
		}
		var mode string
		diags := resp.State.GetAttribute(ctx, path.Root("mode"), &mode)
		if diags.HasError() || mode != "allow" {
			t.Fatalf("mode = %q, %v", mode, diags)
		}
	})
}

func TestIngressDefaultSucceedsOnlyWhenOwnRevisionIsActive(t *testing.T) {
	testIngressDefaultApply(t, "", 5, []ingressTestReadback{{4, 5, "allow", "pending"}, {5, 6, "deny", "pending"}}, "")
}

func TestIngressDefaultNewerSettledRevisionWithSameModeSucceeds(t *testing.T) {
	for _, cluster := range []string{"", natTestCluster} {
		testIngressDefaultApply(t, cluster, 5, []ingressTestReadback{{6, 6, "allow", "active"}}, "")
	}
}

func TestIngressDefaultNewerRevisionWithOtherModeIsConflict(t *testing.T) {
	testIngressDefaultApply(t, "", 5, []ingressTestReadback{{6, 6, "deny", "active"}}, "newer ingress revision is active with a different default mode")
}

func TestIngressDefaultNewerRevisionStillPendingWaits(t *testing.T) {
	testIngressDefaultApply(t, "", 5, []ingressTestReadback{{6, 7, "allow", "pending"}, {7, 7, "allow", "active"}}, "")
}

func TestIngressDefaultNewerRevisionFailedIsError(t *testing.T) {
	testIngressDefaultApply(t, "", 5, []ingressTestReadback{{6, 6, "allow", "failed"}}, "data-path failure")
}

func TestIngressDefaultOperationWithoutRevisionIsError(t *testing.T) {
	testIngressDefaultApply(t, "", 0, nil, "nat_ingress_operation_revision_missing")
}

func TestIngressDefaultReadWarnsWhenPending(t *testing.T) {
	r := &natIngressDefaultResource{client: natTestClient(t, func(w http.ResponseWriter, req *http.Request) {
		natCheckRequest(t, req, ingressTestPath, natTestCluster)
		if req.Method != http.MethodGet {
			t.Errorf("unexpected %s", req.Method)
		}
		ingressTestReadback{6, 7, "allow", "pending"}.write(w)
	})}
	id := natTestGateway + "/" + natTestCluster
	state, _ := natTestState(t, r, map[string]any{"gateway_id": natTestGateway, "cluster_uuid": natTestCluster, "id": id, "mode": "deny"})
	resp := resource.ReadResponse{State: state}
	r.Read(t.Context(), resource.ReadRequest{State: state}, &resp)
	var mode string
	diags := resp.State.GetAttribute(t.Context(), path.Root("mode"), &mode)
	if resp.Diagnostics.HasError() || resp.Diagnostics.WarningsCount() != 1 || diags.HasError() || mode != "allow" {
		t.Fatalf("expected pending warning and configured mode allow, got %v and %q (%v)", resp.Diagnostics, mode, diags)
	}
}

func TestIngressDefaultDestroyHasNoAPICall(t *testing.T) {
	r := &natIngressDefaultResource{client: natTestClient(t, func(w http.ResponseWriter, req *http.Request) {
		t.Errorf("destroy unexpectedly called %s %s", req.Method, req.URL.Path)
		w.WriteHeader(http.StatusForbidden)
	})}
	resp := resource.DeleteResponse{}
	r.Delete(t.Context(), resource.DeleteRequest{}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
}
