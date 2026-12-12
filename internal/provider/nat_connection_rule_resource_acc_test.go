package provider

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

func TestAccConnectionRule(t *testing.T) {
	const address = "fcs_nat_gateway_connection_rule.test"
	var mu sync.Mutex
	revision, entry := int64(7), ""
	mutations := []string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		rulesPath := connTestPath + "/rules"
		if req.Method == http.MethodGet {
			switch req.URL.Path {
			case connTestPath:
				connTestReadback(w, revision, revision)
			case rulesPath:
				w.Header().Set("ETag", strconv.Quote(strconv.FormatInt(revision, 10)))
				if entry == "" {
					io.WriteString(w, "[]")
				} else {
					io.WriteString(w, `[{"rule_id":7},`+entry+"]")
				}
			default:
				t.Errorf("unexpected read %s", req.URL.Path)
				w.WriteHeader(404)
			}
			return
		}
		writePath := rulesPath
		if req.Method != http.MethodPost {
			writePath += "/" + natTestRule
		}
		natCheckRequest(t, req, writePath, "")
		if req.Header.Get("If-Match") != strconv.Quote(strconv.FormatInt(revision, 10)) {
			t.Errorf("unexpected If-Match for mutation: %q at revision %d", req.Header.Get("If-Match"), revision)
			w.WriteHeader(http.StatusPreconditionFailed)
			io.WriteString(w, connTestStale)
			return
		}
		revision++
		mutations = append(mutations, req.Method)
		switch req.Method {
		case http.MethodPost:
			entry = connTestRule
			w.WriteHeader(http.StatusCreated)
			io.WriteString(w, entry)
		case http.MethodPatch:
			entry = strings.Replace(connTestRule, `"priority":100`, `"priority":200`, 1)
			io.WriteString(w, entry)
		case http.MethodDelete:
			entry = ""
			fmt.Fprintf(w, `{"revision":%d,"status":"pending"}`, revision)
		default:
			t.Errorf("unexpected mutation %s", req.Method)
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer server.Close()
	config := func(priority int) string {
		return accProviderConfig(server.URL, accToken) + accConnectionRuleConfig("test", priority, "")
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6Factories(),
		Steps: []resource.TestStep{
			{Config: config(100), Check: resource.TestCheckResourceAttr(address, "id", natTestRule)},
			{Config: config(200), Check: resource.TestCheckResourceAttr(address, "priority", "200")},
			{Config: config(200), PlanOnly: true},
			{ResourceName: address, ImportState: true, ImportStateId: natTestGateway + "/" + connTestID + "/" + natTestRule, ImportStateVerify: true},
		},
	})
	mu.Lock()
	defer mu.Unlock()
	if entry != "" || strings.Join(mutations, ",") != "POST,PATCH,DELETE" {
		t.Errorf("expected create, update and destroy; mutations %v, rule remains %t", mutations, entry != "")
	}
}

func TestAccConnectionRuleTwoSequentialRulesInOneApply(t *testing.T) {
	const secondID = "7e8c92db-b79b-486a-82c7-17ab82325970"
	const rulesPath = connTestPath + "/rules"
	var mu sync.Mutex
	revision := int64(7)
	var mutations []string
	rules := map[string]json.RawMessage{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case req.Method == http.MethodGet && req.URL.Path == connTestPath:
			connTestReadback(w, revision, revision)
			return
		case req.Method == http.MethodGet && req.URL.Path == rulesPath:
			w.Header().Set("ETag", strconv.Quote(strconv.FormatInt(revision, 10)))
			entries := make([]json.RawMessage, 0, len(rules))
			for _, rule := range rules {
				entries = append(entries, rule)
			}
			json.NewEncoder(w).Encode(entries)
			return
		}
		if req.Header.Get("If-Match") != strconv.Quote(strconv.FormatInt(revision, 10)) {
			t.Errorf("unexpected If-Match for mutation: %q at revision %d", req.Header.Get("If-Match"), revision)
			w.WriteHeader(http.StatusPreconditionFailed)
			io.WriteString(w, connTestStale)
			return
		}
		mutations = append(mutations, req.Method)
		switch {
		case req.Method == http.MethodPost && req.URL.Path == rulesPath:
			var body struct{ Priority int }
			if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			id, entry := natTestRule, connTestRule
			revision++
			if body.Priority == 200 {
				id = secondID
				entry = strings.ReplaceAll(strings.ReplaceAll(connTestRule, natTestRule, secondID), `"priority":100`, `"priority":200`)
			} else if revision == 8 {
				// Another writer advances the connection before revision 8 can become active.
				revision++
			}
			rules[id] = json.RawMessage(entry)
			w.WriteHeader(http.StatusCreated)
			io.WriteString(w, entry)
		case req.Method == http.MethodDelete && strings.HasPrefix(req.URL.Path, rulesPath+"/"):
			delete(rules, strings.TrimPrefix(req.URL.Path, rulesPath+"/"))
			revision++
			fmt.Fprintf(w, `{"revision":%d,"status":"pending"}`, revision)
		default:
			t.Errorf("unexpected request %s %s", req.Method, req.URL.Path)
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer server.Close()
	config := accProviderConfig(server.URL, accToken) + accConnectionRuleConfig("first", 100, "") +
		accConnectionRuleConfig("second", 200, "depends_on = [fcs_nat_gateway_connection_rule.first]")
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: protoV6Factories(),
		Steps: []resource.TestStep{
			{Config: config, Check: resource.ComposeTestCheckFunc(
				resource.TestCheckResourceAttr("fcs_nat_gateway_connection_rule.first", "id", natTestRule),
				resource.TestCheckResourceAttr("fcs_nat_gateway_connection_rule.second", "id", secondID),
			)},
			{Config: config, PlanOnly: true},
		},
	})
	mu.Lock()
	defer mu.Unlock()
	if len(rules) != 0 || strings.Join(mutations, ",") != "POST,POST,DELETE,DELETE" {
		t.Errorf("expected two creates and two cleanup deletes; mutations %v, remaining rules %d", mutations, len(rules))
	}
}

func accConnectionRuleConfig(name string, priority int, dependency string) string {
	return fmt.Sprintf(`
resource "fcs_nat_gateway_connection_rule" %q {
  gateway_id             = %q
  connection_id          = %q
  direction              = "a_to_b"
  source_binding_id      = %q
  destination_binding_id = %q
  source_cidr            = "10.40.0.0/24"
  destination_cidr       = "10.50.0.0/24"
  protocol               = "tcp"
  priority               = %d
  %s
}
`, name, natTestGateway, connTestID, natTestBinding, connTestDest, priority, dependency)
}
