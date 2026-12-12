package client

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hashicorp/terraform-plugin-log/tflog"
	"github.com/hashicorp/terraform-plugin-log/tflogtest"
)

func TestAPIErrorDecodesProblemJSON(t *testing.T) {
	err := apiError(409, []byte(`{"type":"about:blank","title":"Rule conflict","status":409,"detail":"A rule conflicts","instance":"/v1/nat-gateways/gw/egress-rules","code":"rule_conflict","correlation_id":"c-1"}`))
	if err.Code != "rule_conflict" || err.CorrelationID != "c-1" || err.Detail != "A rule conflicts" {
		t.Fatalf("API error = %+v", err)
	}
}

func TestAPIErrorDecodesWAFFieldCodes(t *testing.T) {
	err := apiError(422, []byte(`{"detail":{"code":"invalid_settings","message":"Invalid settings","errors":[{"path":"settings.ip_reputation","message":"Unavailable","code":"ip_reputation_unavailable"}]}}`))
	if err.Code != "invalid_settings" || err.Detail != "Invalid settings" || !reflect.DeepEqual(err.FieldCodes, []string{"ip_reputation_unavailable"}) {
		t.Fatalf("API error = %#v", err)
	}
}

func TestNATEventKeepsLoggerFieldsAndMapsErrorCode(t *testing.T) {
	var output bytes.Buffer
	ctx := tflogtest.RootLogger(context.Background(), &output)
	ctx = tflog.SetField(ctx, "service", "terraform-provider-fcs")
	ctx = tflog.SetField(ctx, "environment", "mock")
	code := NATErrorCode(&APIError{Code: "RULE_CONFLICT"}, "nat_request_failed")
	LogNATEvent(ctx, "create", "failed", code, "c-1", "NAT request rejected")
	line := strings.TrimSpace(output.String())
	for _, field := range []string{
		`"service":"terraform-provider-fcs"`, `"environment":"mock"`, `"phase":"create"`,
		`"result":"failed"`, `"error_code":"rule_conflict"`, `"correlation_id":"c-1"`, `"@level":"error"`,
	} {
		if strings.Count(line, field) != 1 {
			t.Errorf("expected one %s in %s", field, line)
		}
	}
}

func TestDoWithRetriesWithSameKeyAndIfMatch(t *testing.T) {
	for _, temporary := range []int{http.StatusServiceUnavailable, http.StatusConflict} {
		t.Run(http.StatusText(temporary), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var attempts []string
				transport := natRetryTransport(func(r *http.Request) (*http.Response, error) {
					defer r.Body.Close()
					body, err := io.ReadAll(r.Body)
					if err != nil {
						return nil, err
					}
					attempts = append(attempts, r.Header.Get("Idempotency-Key")+" "+r.Header.Get("If-Match")+" "+r.URL.RawQuery+" "+string(body))
					if len(attempts) == 1 {
						return &http.Response{StatusCode: temporary, Body: io.NopCloser(strings.NewReader(`{"code":"idempotency_in_progress"}`))}, nil
					}
					return &http.Response{
						StatusCode: http.StatusCreated,
						Header:     http.Header{"Location": {"/v1/nat-gateways/gw/operations/op"}},
						Body:       http.NoBody,
					}, nil
				})
				c, err := New("http://127.0.0.1", "mock", WithHTTPClient(&http.Client{Transport: transport}))
				if err != nil {
					t.Fatal(err)
				}
				status, _, headers, err := c.doWith(t.Context(), http.MethodPost, "/v1/nat-gateways/gw/ingress-rules", RequestOptions{
					IdempotencyKey: "01c7a6bb-2996-4464-b9d5-d4525bf85310",
					IfMatch:        `"3"`, Query: url.Values{"cluster_uuid": {"cl"}},
				}, map[string]string{"mode": "allow"})
				if err != nil || status != http.StatusCreated || headers.Get("Location") != "/v1/nat-gateways/gw/operations/op" || len(attempts) != 2 {
					t.Fatalf("result: HTTP %d, headers %v, error %v, attempts %d", status, headers, err, len(attempts))
				}
				for _, got := range attempts {
					if got != `01c7a6bb-2996-4464-b9d5-d4525bf85310 "3" cluster_uuid=cl {"mode":"allow"}` {
						t.Errorf("unexpected request: %s", got)
					}
				}
			})
		})
	}
}

type natRetryTransport func(*http.Request) (*http.Response, error)

func (f natRetryTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestDoWithWaitsOnIdempotencyInProgress(t *testing.T) {
	for _, tc := range []struct {
		name        string
		status      int
		requests    []int
		finalStatus int
	}{
		{"two conflicts", 409, []int{0, 2, 6}, 201},
		{"persistent conflict reaches the attempt limit", 409, []int{0, 2, 6, 12, 20, 30, 42, 56}, 409},
		{"server errors reach the same attempt limit", 503, []int{0, 2, 6, 12, 20, 30, 42, 56}, 503},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				var requests []int
				const key, ifMatch = "01c7a6bb-2996-4464-b9d5-d4525bf85310", `"3"`
				transport := natRetryTransport(func(req *http.Request) (*http.Response, error) {
					defer req.Body.Close()
					body, err := io.ReadAll(req.Body)
					if err != nil || string(body) != `{"mode":"allow"}` ||
						req.Header.Get("Idempotency-Key") != key || req.Header.Get("If-Match") != ifMatch {
						t.Errorf("replay changed key, If-Match or body: %s / %v", body, err)
					}
					requests = append(requests, int(time.Since(start).Seconds()))
					status, response := tc.status, `{"code":"idempotency_in_progress"}`
					if len(requests) >= len(tc.requests) && tc.finalStatus == http.StatusCreated {
						status, response = tc.finalStatus, `{"id":"rule"}`
					}
					return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(response))}, nil
				})
				c, err := New("http://127.0.0.1", "mock", WithHTTPClient(&http.Client{Transport: transport}))
				if err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
				defer cancel()
				status, response, _, err := c.doWith(ctx, http.MethodPost, "/rules", RequestOptions{IdempotencyKey: key, IfMatch: ifMatch}, map[string]string{"mode": "allow"})
				if err != nil || status != tc.finalStatus || !reflect.DeepEqual(requests, tc.requests) {
					t.Fatalf("HTTP %d, error %v, request times in seconds %v; want HTTP %d at %v", status, err, requests, tc.finalStatus, tc.requests)
				}
				if status == http.StatusConflict && apiError(status, response).Code != "idempotency_in_progress" {
					t.Errorf("final conflict lost its API error: %s", response)
				}
			})
		})
	}
}

func TestDoWithCancelsDuringIdempotencyWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		requests := 0
		transport := natRetryTransport(func(*http.Request) (*http.Response, error) {
			requests++
			return &http.Response{
				StatusCode: http.StatusConflict,
				Body:       io.NopCloser(strings.NewReader(`{"code":"idempotency_in_progress"}`)),
			}, nil
		})
		c, err := New("http://127.0.0.1", "mock", WithHTTPClient(&http.Client{Transport: transport}))
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		result := make(chan error, 1)
		go func() {
			_, _, _, err := c.doWith(ctx, http.MethodPost, "/rules", RequestOptions{IdempotencyKey: "key"}, nil)
			result <- err
		}()
		synctest.Wait()
		cancel()
		if err := <-result; !errors.Is(err, context.Canceled) || requests != 1 {
			t.Fatalf("expected cancellation after one request, got %v after %d requests", err, requests)
		}
	})
}
