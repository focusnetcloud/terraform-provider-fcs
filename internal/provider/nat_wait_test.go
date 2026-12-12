package provider

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/focusnetcloud/terraform-provider-fcs/internal/client"
)

func TestWaitForNATOperation(t *testing.T) {
	const running = `{"id":"op","done":false,"created_at":"2026-12-05T00:00:00Z","metadata":{"status":"running"}}`
	for _, tc := range []struct {
		name, last, wantError string
	}{
		{"success", `{"id":"op","done":true,"metadata":{"status":"active"},"response":{"id":"rule","revision":4}}`, ""},
		{"completed", `{"id":"op","done":true,"metadata":{"status":"completed"},"response":{"id":"rule","revision":4}}`, ""},
		{"operation error", `{"id":"op","done":true,"metadata":{"status":"completed"},"error":{"code":"rule_conflict"}}`, "rule_conflict"},
		{"undocumented status", `{"id":"op","done":true,"metadata":{"status":"ok"}}`, `"ok"`},
		{"deadline", running, `last status "running"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/v1/nat-gateways/gw/operations/op" {
					t.Errorf("unexpected request %s %s", r.Method, r.URL)
				}
				if calls.Add(1) == 1 {
					io.WriteString(w, running)
					return
				}
				io.WriteString(w, tc.last)
			}))
			defer srv.Close()
			c, err := client.New(srv.URL, "mock")
			if err != nil {
				t.Fatal(err)
			}
			timeout := 2 * time.Second
			if tc.name == "deadline" {
				timeout = 250 * time.Millisecond
			}
			op, err := waitForNATOperation(context.Background(), c, "gw", "op", time.Millisecond, timeout)
			if tc.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantError) || !strings.Contains(err.Error(), "op") {
					t.Fatalf("error = %v; want operation ID and %s", err, tc.wantError)
				}
				return
			}
			if err != nil || op == nil || !op.Done || op.ResourceID != "rule" || op.Revision == nil || *op.Revision != 4 {
				t.Fatalf("operation = %+v, error = %v", op, err)
			}
		})
	}
}
