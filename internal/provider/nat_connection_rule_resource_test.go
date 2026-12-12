package provider

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/focusnetcloud/terraform-provider-fcs/internal/client"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/hashicorp/terraform-plugin-log/tflogtest"
)

const (
	connTestID    = "d197431d-dd05-4d23-8c20-ce20bd42cb68"
	connTestPeer  = "5cf0a864-f184-40aa-a8f7-26d67d640061"
	connTestDest  = "bd4acbc6-bed5-452c-8a38-d13188e977fc"
	connTestPath  = "/v1/nat-gateways/" + natTestGateway + "/connections/" + connTestID
	connTestRule  = `{"rule_id":"` + natTestRule + `","connection_id":"` + connTestID + `","direction":"a_to_b","source_binding_id":"` + natTestBinding + `","destination_binding_id":"` + connTestDest + `","source_cidr":"10.40.0.0/24","destination_cidr":"10.50.0.0/24","protocol":"tcp","destination_port_start":null,"destination_port_end":null,"priority":100,"description":null,"action":"allow","enabled":true}`
	connTestStale = `{"type":"urn:fcs:problem:stale-revision","title":"Netzwerkanfrage fehlgeschlagen","status":412,"detail":"Netzwerkanfrage fehlgeschlagen.","instance":"` + connTestPath + `/rules","code":"stale_revision","correlation_id":"c-1"}`
)

func connTestAttrs(id any) map[string]any {
	return map[string]any{
		"gateway_id": natTestGateway, "connection_id": connTestID, "id": id, "direction": "a_to_b",
		"source_binding_id": natTestBinding, "destination_binding_id": connTestDest,
		"source_cidr": "10.40.0.0/24", "destination_cidr": "10.50.0.0/24", "protocol": "tcp", "priority": int64(100),
		"action": "allow", "enabled": true,
	}
}

func connTestReadback(w http.ResponseWriter, desired, active int64) {
	status := "active"
	if desired != active {
		status = "pending"
	}
	w.Header().Set("ETag", fmt.Sprintf(`"%d"`, desired))
	fmt.Fprintf(w, `{"connection_id":%q,"gateway_a_id":%q,"gateway_b_id":%q,"status":%q,"generation":1,"desired_revision":%d,"active_revision":%d,"last_error_code":null}`,
		connTestID, natTestGateway, connTestPeer, status, desired, active)
}

func TestConnectionRuleSendsUnchangedStrongETag(t *testing.T) {
	const etag = `"123456789"`
	c := natTestClient(t, func(w http.ResponseWriter, req *http.Request) {
		natCheckRequest(t, req, connTestPath+"/rules/"+natTestRule, "")
		if req.Method != http.MethodPatch || req.Header.Get("If-Match") != etag {
			t.Errorf("unexpected method or If-Match: %s %q", req.Method, req.Header.Get("If-Match"))
		}
		io.WriteString(w, connTestRule)
	})
	got, err := c.UpdateConnectionRule(t.Context(), natTestGateway, connTestID, natTestRule,
		client.ConnectionRuleInput{}, etag, "01c7a6bb-2996-4464-b9d5-d4525bf85310")
	if err != nil || got.RuleID != natTestRule {
		t.Fatalf("update result: %v / %v", got, err)
	}
}

func TestConnectionRuleCreateStoresIDAndWaitsForIfMatchPlusOne(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var reads int64
		var resp resource.CreateResponse
		r := &natConnectionRuleResource{client: natTestRetryClient(t, func(w http.ResponseWriter, req *http.Request) {
			switch {
			case req.Method == http.MethodGet && req.URL.Path == connTestPath+"/rules":
				w.Header().Set("ETag", `"7"`)
				io.WriteString(w, "[]")
			case req.Method == http.MethodPost && req.URL.Path == connTestPath+"/rules":
				natCheckRequest(t, req, connTestPath+"/rules", "")
				if req.Header.Get("If-Match") != `"7"` {
					t.Errorf("unexpected If-Match %q", req.Header.Get("If-Match"))
				}
				w.WriteHeader(http.StatusCreated)
				io.WriteString(w, connTestRule)
			case req.Method == http.MethodGet && req.URL.Path == connTestPath:
				var id string
				diags := resp.State.GetAttribute(req.Context(), path.Root("id"), &id)
				if diags.HasError() || id != natTestRule {
					t.Errorf("rule ID was not recorded before waiting: %q, %v", id, diags)
				}
				connTestReadback(w, 8, 7+reads)
				reads++
			default:
				t.Errorf("unexpected request %s %s", req.Method, req.URL.Path)
				w.WriteHeader(404)
			}
		})}
		plan, s := natTestState(t, r, connTestAttrs(tftypes.UnknownValue))
		resp.State = tfsdk.State{Schema: s, Raw: tftypes.NewValue(plan.Raw.Type(), nil)}
		r.Create(t.Context(), resource.CreateRequest{Plan: tfsdk.Plan{Schema: s, Raw: plan.Raw}}, &resp)
		if resp.Diagnostics.HasError() || reads != 2 {
			t.Fatalf("expected success after two readbacks, got %v and %d reads", resp.Diagnostics, reads)
		}
	})
}

func TestConnectionRule412IsConflictNotRetried(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var attempts int
		r := &natConnectionRuleResource{client: natTestRetryClient(t, func(w http.ResponseWriter, req *http.Request) {
			if req.Method == http.MethodGet {
				w.Header().Set("ETag", `"7"`)
				io.WriteString(w, "[]")
				return
			}
			attempts++
			w.WriteHeader(http.StatusPreconditionFailed)
			io.WriteString(w, connTestStale)
		})}
		var output bytes.Buffer
		ctx := tflogtest.RootLogger(t.Context(), &output)
		plan, s := natTestState(t, r, connTestAttrs(tftypes.UnknownValue))
		resp := resource.CreateResponse{State: tfsdk.State{Schema: s, Raw: tftypes.NewValue(plan.Raw.Type(), nil)}}
		r.Create(ctx, resource.CreateRequest{Plan: tfsdk.Plan{Schema: s, Raw: plan.Raw}}, &resp)
		if attempts != 1 || !resp.Diagnostics.HasError() || !strings.Contains(resp.Diagnostics[0].Detail(), "stale_revision") {
			t.Fatalf("expected one attempt and stale_revision, got %d attempts / %v", attempts, resp.Diagnostics)
		}
		for _, field := range []string{`"error_code":"stale_revision"`, `"phase":"create"`, `"result":"failed"`, `"correlation_id":"c-1"`} {
			if strings.Count(output.String(), field) != 1 {
				t.Errorf("expected exactly one %s in the raw log", field)
			}
		}
	})
}

func TestConnectionRuleUpdateRefusesWhenOwnRuleChangedSincePlan(t *testing.T) {
	for _, method := range []string{http.MethodPatch, http.MethodDelete} {
		t.Run(method, func(t *testing.T) {
			r := &natConnectionRuleResource{client: natTestRetryClient(t, func(w http.ResponseWriter, req *http.Request) {
				if req.Method != http.MethodGet {
					t.Errorf("unexpected mutation %s of a changed rule", req.Method)
					w.WriteHeader(http.StatusForbidden)
					return
				}
				w.Header().Set("ETag", `"7"`)
				io.WriteString(w, `[{"rule_id":7},`+strings.Replace(connTestRule, `"priority":100`, `"priority":101`, 1)+"]")
			})}
			state, s := natTestState(t, r, connTestAttrs(natTestRule))
			if method == http.MethodPatch {
				resp := resource.UpdateResponse{State: state}
				r.Update(t.Context(), resource.UpdateRequest{State: state, Plan: tfsdk.Plan{Schema: s, Raw: state.Raw}}, &resp)
				if !resp.Diagnostics.HasError() {
					t.Fatal("expected update conflict")
				}
				return
			}
			resp := resource.DeleteResponse{State: state}
			r.Delete(t.Context(), resource.DeleteRequest{State: state}, &resp)
			if !resp.Diagnostics.HasError() {
				t.Fatal("expected delete conflict")
			}
		})
	}
}

func TestConnectionRuleWaitsForTargetRevisionOnConnection(t *testing.T) {
	for _, tc := range []struct {
		name        string
		desired     int64
		finalActive int64
		wantReads   int
	}{{"target", 8, 8, 2}, {"superseded", 9, 9, 3}} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var reads int
				c := natTestRetryClient(t, func(w http.ResponseWriter, req *http.Request) {
					if req.URL.Path != connTestPath || req.Method != http.MethodGet {
						t.Errorf("unexpected read %s %s", req.Method, req.URL.Path)
					}
					reads++
					if reads == 1 {
						connTestReadback(w, 8, 7)
						return
					}
					if tc.desired == 9 && reads == 2 {
						connTestReadback(w, 9, 7)
						return
					}
					connTestReadback(w, tc.desired, tc.finalActive)
				})
				err := waitForConnectionRevision(context.Background(), c, natTestGateway, connTestID, 8, time.Second, time.Minute)
				if err != nil || reads != tc.wantReads {
					t.Fatalf("wait returned %v after %d reads, want success after %d reads", err, reads, tc.wantReads)
				}
			})
		})
	}
}

func TestConnectionRuleDeleteSurvivesUnreadableForeignEntry(t *testing.T) {
	var deletes int
	r := &natConnectionRuleResource{client: natTestRetryClient(t, func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodGet {
			natCheckRequest(t, req, connTestPath+"/rules", "")
			w.Header().Set("ETag", `"7"`)
			io.WriteString(w, `[{"rule_id":7}]`)
			return
		}
		deletes++
		natCheckRequest(t, req, connTestPath+"/rules/"+natTestRule, "")
		if req.Method != http.MethodDelete || req.Header.Get("If-Match") != `"7"` {
			t.Errorf("unexpected mutation: %s %s", req.Method, req.Header.Get("If-Match"))
		}
		w.WriteHeader(http.StatusNotFound)
		io.WriteString(w, `{"code":"network_object_not_found"}`)
	})}
	state, _ := natTestState(t, r, connTestAttrs(natTestRule))
	resp := resource.DeleteResponse{State: state}
	var output bytes.Buffer
	ctx := tflogtest.RootLogger(t.Context(), &output)
	r.Delete(ctx, resource.DeleteRequest{State: state}, &resp)
	if deletes != 1 || resp.Diagnostics.HasError() || resp.Diagnostics.WarningsCount() != 1 {
		t.Fatalf("expected one delete attempt and only a warning, got %d attempts / %v", deletes, resp.Diagnostics)
	}
	if strings.Count(output.String(), `"error_code":"foreign_entry_unreadable"`) != 1 ||
		!strings.Contains(output.String(), "object_id=7") {
		t.Error("expected a single warning about the unreadable entry in the raw log")
	}
}
