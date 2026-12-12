package provider

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"testing/synctest"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/hashicorp/terraform-plugin-log/tflogtest"

	"github.com/focusnetcloud/terraform-provider-fcs/internal/client"
)

const (
	natTestGateway = "7f991c65-dc5e-46b9-9b48-fba93015eff1"
	natTestCluster = "f75cc7b8-2b0a-4914-8066-0e22c60ecef3"
	natTestBinding = "1acdb2db-3cfb-4877-bafa-be8e02a40d43"
	natTestRule    = "fe3e14dc-3bfe-4f54-87ae-a2739b0ceb80"
	natSNATPath    = "/v1/nat-gateways/" + natTestGateway + "/snat-rules"
	natSNATEntry   = `{"id":"` + natTestRule + `","internal_cidr":"10.42.0.0/16","outbound_public_ip":"203.0.113.42","description":null,"cluster_binding_id":"` + natTestBinding + `"}`
)

var natKeyPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func natCheckRequest(t *testing.T, r *http.Request, requestPath, cluster string) {
	t.Helper()
	if r.URL.Path != requestPath || r.URL.Query().Get("cluster_uuid") != cluster || (cluster == "" && r.URL.Query().Has("cluster_uuid")) {
		t.Errorf("unexpected %s %s, expected path %s with cluster %q", r.Method, r.URL, requestPath, cluster)
	}
	if r.Method != http.MethodGet && !natKeyPattern.MatchString(r.Header.Get("Idempotency-Key")) {
		t.Error("write did not send a UUID v4 Idempotency-Key")
	}
}

func natTestClient(t *testing.T, handler http.HandlerFunc) *client.Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	c, err := client.New(srv.URL, unitToken)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

type natTestTransport http.HandlerFunc

func (handler natTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Body != nil {
		defer req.Body.Close()
	}
	w := httptest.NewRecorder()
	handler(w, req)
	resp := w.Result()
	// ResponseRecorder captures the short body but does not check Content-Length.
	if resp.ContentLength > int64(w.Body.Len()) {
		resp.Body = io.NopCloser(io.MultiReader(resp.Body, iotest.ErrReader(io.ErrUnexpectedEOF)))
	}
	return resp, nil
}

func natTestRetryClient(t *testing.T, handler natTestTransport) *client.Client {
	t.Helper()
	c, err := client.New("http://127.0.0.1", unitToken, client.WithHTTPClient(&http.Client{Transport: handler}))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func natTestState(t *testing.T, r resource.Resource, attrs map[string]any) (tfsdk.State, schema.Schema) {
	t.Helper()
	s := resource.SchemaResponse{}
	r.Schema(context.Background(), resource.SchemaRequest{}, &s)
	if s.Diagnostics.HasError() {
		t.Fatal(s.Diagnostics)
	}
	obj := environmentObjectType(t, s.Schema)
	values := make(map[string]tftypes.Value, len(obj.AttributeTypes))
	for name, typ := range obj.AttributeTypes {
		values[name] = tftypes.NewValue(typ, attrs[name])
	}
	return tfsdk.State{Schema: s.Schema, Raw: tftypes.NewValue(obj, values)}, s.Schema
}

func natTestCreate(t *testing.T, r resource.Resource, attrs map[string]any) resource.CreateResponse {
	t.Helper()
	plan, s := natTestState(t, r, attrs)
	resp := resource.CreateResponse{State: tfsdk.State{Schema: s, Raw: tftypes.NewValue(plan.Raw.Type(), nil)}}
	r.Create(context.Background(), resource.CreateRequest{Plan: tfsdk.Plan{Schema: s, Raw: plan.Raw}}, &resp)
	return resp
}

func natSNATAttrs(id any) map[string]any {
	return map[string]any{"gateway_id": natTestGateway, "cluster_uuid": natTestCluster, "id": id,
		"internal_cidr": "10.42.0.0/16", "outbound_public_ip": "203.0.113.42"}
}

func TestSNATCreateRefusesIdenticalExisting(t *testing.T) {
	r := &natSNATRuleResource{client: natTestClient(t, func(w http.ResponseWriter, req *http.Request) {
		natCheckRequest(t, req, natSNATPath, natTestCluster)
		if req.Method != http.MethodGet {
			t.Errorf("unexpected %s for existing SNAT rule", req.Method)
		}
		io.WriteString(w, "["+natSNATEntry+"]")
	})}
	assertNATDuplicate(t, natTestCreate(t, r, natSNATAttrs(tftypes.UnknownValue)))
}

func assertNATDuplicate(t *testing.T, resp resource.CreateResponse) {
	t.Helper()
	if !resp.State.Raw.IsNull() || !resp.Diagnostics.HasError() ||
		!strings.Contains(resp.Diagnostics[0].Detail(), natTestRule) || !strings.Contains(resp.Diagnostics[0].Detail(), "terraform import") {
		t.Fatalf("expected duplicate diagnostic and no state, got %v / %v", resp.Diagnostics, resp.State.Raw)
	}
}

func TestSNATCreateReportsServiceError(t *testing.T) {
	const detail = "Outbound-Public-IP gehört nicht zum ausgewählten NAT-Gateway."
	r := &natSNATRuleResource{client: natTestClient(t, func(w http.ResponseWriter, req *http.Request) {
		natCheckRequest(t, req, natSNATPath, natTestCluster)
		switch req.Method {
		case http.MethodGet:
			io.WriteString(w, "[]")
		case http.MethodPost:
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusConflict)
			io.WriteString(w, `{"type":"about:blank","title":"Conflict","status":409,"detail":"`+detail+`","instance":"`+natSNATPath+`","code":"conflict","correlation_id":"c-1"}`)
		default:
			t.Errorf("unexpected method %s", req.Method)
		}
	})}
	var log bytes.Buffer
	ctx := tflogtest.RootLogger(t.Context(), &log)
	plan, s := natTestState(t, r, natSNATAttrs(tftypes.UnknownValue))
	resp := resource.CreateResponse{State: tfsdk.State{Schema: s, Raw: tftypes.NewValue(plan.Raw.Type(), nil)}}
	r.Create(ctx, resource.CreateRequest{Plan: tfsdk.Plan{Schema: s, Raw: plan.Raw}}, &resp)
	if !resp.Diagnostics.HasError() || !strings.Contains(resp.Diagnostics[0].Detail(), detail) {
		t.Errorf("expected service detail in diagnostic, got %v", resp.Diagnostics)
	} else if strings.Contains(resp.Diagnostics[0].Detail(), "quota exhausted") {
		t.Errorf("expected a NAT-specific conflict diagnostic, got %s", resp.Diagnostics[0].Detail())
	}
	line := strings.TrimSpace(log.String())
	if !strings.Contains(line, detail) || strings.Count(line, `"error_code":"conflict"`) != 1 ||
		strings.Count(line, `"correlation_id":"c-1"`) != 1 || strings.Contains(line, "quota exhausted") {
		t.Errorf("expected service detail and structured fields in log, got %s", line)
	}
}

func TestSNATLostResponseThenReapplyCreatesNoDuplicate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var posts int
		var key string
		r := &natSNATRuleResource{client: natTestRetryClient(t, func(w http.ResponseWriter, req *http.Request) {
			natCheckRequest(t, req, natSNATPath, natTestCluster)
			switch req.Method {
			case http.MethodGet:
				if posts == 0 {
					io.WriteString(w, "[]")
				} else {
					io.WriteString(w, "["+natSNATEntry+"]")
				}
			case http.MethodPost:
				posts++
				if posts == 1 {
					key = req.Header.Get("Idempotency-Key")
				}
				if req.Header.Get("Idempotency-Key") != key {
					t.Error("a second mutation was attempted")
				}
				w.Header().Set("Content-Length", "500")
				w.WriteHeader(http.StatusCreated)
				io.WriteString(w, `{`)
			default:
				t.Errorf("unexpected method %s", req.Method)
			}
		})}
		first := natTestCreate(t, r, natSNATAttrs(tftypes.UnknownValue))
		attempts := posts
		if !first.Diagnostics.HasError() || !first.State.Raw.IsNull() || attempts < 2 {
			t.Fatalf("expected failed create after replay and no state, got %v / %v / %d attempts", first.Diagnostics, first.State.Raw, attempts)
		}
		assertNATDuplicate(t, natTestCreate(t, r, natSNATAttrs(tftypes.UnknownValue)))
		if posts != attempts {
			t.Fatalf("reapply increased attempts from %d to %d", attempts, posts)
		}
	})
}

func TestSNATReadSurvivesBrokenForeignEntry(t *testing.T) {
	var deletes atomic.Int32
	r := &natSNATRuleResource{client: natTestClient(t, func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodDelete {
			natCheckRequest(t, req, natSNATPath+"/"+natTestRule, natTestCluster)
			deletes.Add(1)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		natCheckRequest(t, req, natSNATPath, natTestCluster)
		io.WriteString(w, `[{"id":7,"outbound_public_ip":[]},`+natSNATEntry+`]`)
	})}
	var log bytes.Buffer
	ctx := tflogtest.RootLogger(context.Background(), &log)
	attrs := natSNATAttrs(natTestRule)
	attrs["internal_cidr"] = "10.0.0.0/8"
	state, _ := natTestState(t, r, attrs)
	resp := resource.ReadResponse{State: state}
	r.Read(ctx, resource.ReadRequest{State: state}, &resp)
	var restored natSNATRuleModel
	if d := resp.State.Get(ctx, &restored); d.HasError() || restored.InternalCIDR.ValueString() != "10.42.0.0/16" || resp.Diagnostics.HasError() {
		t.Fatalf("read did not restore the own rule: %+v, %v, %v", restored, d, resp.Diagnostics)
	}
	if len(resp.Diagnostics) != 1 || !strings.Contains(resp.Diagnostics[0].Detail(), "7") ||
		strings.Count(log.String(), `"error_code":"foreign_entry_unreadable"`) != 1 || !strings.Contains(log.String(), "object_id=7") {
		t.Fatalf("expected warning with foreign ID, got %v / %s", resp.Diagnostics, log.String())
	}
	imported := resource.ImportStateResponse{State: state}
	r.ImportState(ctx, resource.ImportStateRequest{ID: natTestGateway + "/" + natTestCluster + "/" + natTestRule}, &imported)
	if imported.Diagnostics.HasError() {
		t.Fatal(imported.Diagnostics)
	}
	deleted := resource.DeleteResponse{State: state}
	r.Delete(ctx, resource.DeleteRequest{State: state}, &deleted)
	if deleted.Diagnostics.HasError() || deletes.Load() != 1 {
		t.Fatalf("expected one DELETE, got %d / %v", deletes.Load(), deleted.Diagnostics)
	}
}

func TestNATDeleteSurvivesBrokenForeignEntry(t *testing.T) {
	var deletes atomic.Int32
	r := &natSNATRuleResource{client: natTestClient(t, func(w http.ResponseWriter, req *http.Request) {
		switch req.Method {
		case http.MethodGet:
			natCheckRequest(t, req, natSNATPath, natTestCluster)
			io.WriteString(w, `[{"id":7}]`)
		case http.MethodDelete:
			natCheckRequest(t, req, natSNATPath+"/"+natTestRule, natTestCluster)
			deletes.Add(1)
			w.WriteHeader(http.StatusNotFound)
		default:
			t.Errorf("unexpected method %s", req.Method)
		}
	})}
	var log bytes.Buffer
	ctx := tflogtest.RootLogger(t.Context(), &log)
	state, _ := natTestState(t, r, natSNATAttrs(natTestRule))
	resp := resource.DeleteResponse{State: state}
	r.Delete(ctx, resource.DeleteRequest{State: state}, &resp)
	if resp.Diagnostics.HasError() || len(resp.Diagnostics) != 1 || deletes.Load() != 1 {
		t.Errorf("expected one scoped DELETE and only a warning, got %d DELETEs / %v", deletes.Load(), resp.Diagnostics)
	}
	line := strings.TrimSpace(log.String())
	if strings.Count(line, `"error_code":"foreign_entry_unreadable"`) != 1 ||
		!strings.Contains(line, "object_id=7: entry has no readable string ID") ||
		!strings.Contains(line, `"@level":"warn"`) {
		t.Errorf("expected a warning with object and reason, got %s", line)
	}
}

func TestSNATReadRemovesStateOnlyWhenAbsent(t *testing.T) {
	for _, tc := range []struct {
		name, body          string
		status              int
		removed, diagnostic bool
	}{
		{"absent", `[]`, 200, true, false},
		{"incomplete", `[{"id":7}]`, 200, false, true},
		{"unavailable", `{"code":"upstream_unavailable"}`, 503, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &natSNATRuleResource{client: natTestClient(t, func(w http.ResponseWriter, req *http.Request) {
				natCheckRequest(t, req, natSNATPath, natTestCluster)
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.body)
			})}
			state, _ := natTestState(t, r, natSNATAttrs(natTestRule))
			resp := resource.ReadResponse{State: state}
			r.Read(context.Background(), resource.ReadRequest{State: state}, &resp)
			if resp.State.Raw.IsNull() != tc.removed || (len(resp.Diagnostics) > 0) != tc.diagnostic || resp.Diagnostics.HasError() != (tc.status == 503) {
				t.Fatalf("state=%v diagnostics=%v", resp.State.Raw, resp.Diagnostics)
			}
		})
	}
}

func TestSNATImportRejectsSystemRule(t *testing.T) {
	for _, flag := range []string{`"is_system":true`, `"is_system_default":true`, `"managed_by":"service"`} {
		t.Run(flag, func(t *testing.T) {
			r := &natSNATRuleResource{client: natTestClient(t, func(w http.ResponseWriter, req *http.Request) {
				natCheckRequest(t, req, natSNATPath, "")
				io.WriteString(w, "["+strings.TrimSuffix(natSNATEntry, "}")+","+flag+"}]")
			})}
			state, s := natTestState(t, r, nil)
			resp := resource.ImportStateResponse{State: tfsdk.State{Schema: s, Raw: tftypes.NewValue(state.Raw.Type(), nil)}}
			r.ImportState(context.Background(), resource.ImportStateRequest{ID: natTestGateway + "/" + natTestRule}, &resp)
			if !resp.Diagnostics.HasError() || !resp.State.Raw.IsNull() {
				t.Fatalf("expected protected-rule error and no state, got %v / %v", resp.Diagnostics, resp.State.Raw)
			}
		})
	}
}
