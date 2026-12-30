// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package resource_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"

	networksmodels "github.com/Zillaforge/cloud-sdk/models/vps/networks"
)

var (
	ansiEscapeRe = regexp.MustCompile(`\x1b\[[0-9;]*m`)
	whitespaceRe = regexp.MustCompile(`\s+`)
)

// normalizeTerraformOutput strips ANSI codes, box-drawing characters, and collapses
// whitespace so diagnostic substring assertions are resilient to CLI line wrapping.
func normalizeTerraformOutput(s string) string {
	s = ansiEscapeRe.ReplaceAllString(s, "")
	s = strings.NewReplacer("╷", " ", "│", " ", "╵", " ").Replace(s)
	return whitespaceRe.ReplaceAllString(s, " ")
}

func decodeJSONMap(t *testing.T, raw string) map[string]interface{} {
	t.Helper()
	var m map[string]interface{}
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatalf("unmarshal JSON %q: %v", raw, err)
	}
	return m
}

func assertZeroNetworkWrites(t *testing.T, api *mockVPSAPI) {
	t.Helper()
	for _, req := range api.snapshotRequests() {
		if strings.Contains(req.Path, "/networks") &&
			(req.Method == http.MethodPost || req.Method == http.MethodPut || req.Method == http.MethodDelete) {
			t.Fatalf("expected zero network write requests, saw %s %s", req.Method, req.Path)
		}
	}
}

func TestNetworkLoopback_Validate(t *testing.T) {
	t.Run("minimal resource block", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		tf.writeMainTF(`
resource "zillaforge_network" "net" {
  name        = "validate-net"
  cidr        = "10.10.0.0/24"
  description = "test network"
  gateway     = "10.10.0.1"
}
`)

		tf.mustRun("validate")
	})

	t.Run("published example resource.tf", func(t *testing.T) {
		examplePath := filepath.Join("..", "..", "..", "examples", "resources", "zillaforge_network", "resource.tf")
		exampleBytes, err := os.ReadFile(examplePath)
		if err != nil {
			t.Fatalf("read example %s: %v", examplePath, err)
		}

		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)
		tf.writeMainTF(string(exampleBytes))
		tf.mustRun("validate")
	})
}

// ---------------------------------------------------------------------------
// 3.3: Create and update tests
// ---------------------------------------------------------------------------

func TestNetworkLoopback_CreateAndUpdate(t *testing.T) {
	t.Run("required-only with assigned router and empty follow-up plan", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		tf.writeMainTF(`
resource "zillaforge_network" "net" {
  name = "req-only-net"
  cidr = "10.10.0.0/24"
}
`)
		tf.mustRun("apply", "-auto-approve")

		reqBody := decodeJSONMap(t, api.lastRequestBody(http.MethodPost, "/networks"))
		if reqBody["name"] != "req-only-net" || reqBody["cidr"] != "10.10.0.0/24" {
			t.Fatalf("unexpected POST /networks body: %#v", reqBody)
		}
		for _, omitted := range []string{"description", "gateway", "router_id"} {
			if _, exists := reqBody[omitted]; exists {
				t.Fatalf("expected %q to be omitted from POST /networks, got: %#v", omitted, reqBody)
			}
		}

		attrs := tf.readState().findAttrs("zillaforge_network", "net")
		if attrs == nil {
			t.Fatal("expected network in state")
		}
		if attrs["id"] == "" || attrs["status"] != "ACTIVE" {
			t.Fatalf("unexpected id/status: %#v", attrs)
		}
		if attrs["gateway"] != "10.10.0.1" {
			t.Fatalf("expected platform-assigned gateway 10.10.0.1, got %#v", attrs["gateway"])
		}
		if rid, _ := attrs["router_id"].(string); rid == "" {
			t.Fatalf("expected platform-assigned router_id, got %#v", attrs["router_id"])
		}
		if attrs["description"] != nil {
			t.Fatalf("expected null description, got %#v", attrs["description"])
		}

		assertZeroDiffPlan(t, tf)
	})

	t.Run("required-only without assigned router and empty follow-up plan", func(t *testing.T) {
		api := newMockVPSAPI(t)
		api.networkAssignRouter = false
		tf := newTerraformCLI(t, api.server.URL)

		tf.writeMainTF(`
resource "zillaforge_network" "net" {
  name = "no-router-net"
  cidr = "10.11.0.0/24"
}
`)
		tf.mustRun("apply", "-auto-approve")

		attrs := tf.readState().findAttrs("zillaforge_network", "net")
		if attrs == nil {
			t.Fatal("expected network in state")
		}
		if attrs["router_id"] != nil {
			t.Fatalf("expected null router_id, got %#v", attrs["router_id"])
		}
		assertZeroDiffPlan(t, tf)
	})

	t.Run("all attributes sent and stored unchanged", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		tf.writeMainTF(`
resource "zillaforge_network" "net" {
  name        = "full-net"
  cidr        = "10.12.0.0/24"
  description = "production app network"
  gateway     = "10.12.0.254"
}
`)
		tf.mustRun("apply", "-auto-approve")

		reqBody := decodeJSONMap(t, api.lastRequestBody(http.MethodPost, "/networks"))
		if reqBody["name"] != "full-net" || reqBody["cidr"] != "10.12.0.0/24" ||
			reqBody["description"] != "production app network" || reqBody["gateway"] != "10.12.0.254" {
			t.Fatalf("unexpected POST /networks body: %#v", reqBody)
		}
		if _, exists := reqBody["router_id"]; exists {
			t.Fatalf("expected router_id omitted from POST /networks, got: %#v", reqBody)
		}

		attrs := tf.readState().findAttrs("zillaforge_network", "net")
		if attrs["name"] != "full-net" || attrs["cidr"] != "10.12.0.0/24" ||
			attrs["description"] != "production app network" || attrs["gateway"] != "10.12.0.254" {
			t.Fatalf("unexpected state attributes: %#v", attrs)
		}

		assertZeroDiffPlan(t, tf)
	})

	t.Run("create failures leave empty state with leftover advice and platform message", func(t *testing.T) {
		cases := []struct {
			name        string
			handler     func(w http.ResponseWriter)
			wantMessage string
		}{
			{
				name: "HTTP 403 not tenant admin",
				handler: func(w http.ResponseWriter) {
					writeVPSError(w, http.StatusForbidden, 15000003, "only tenant administrators can create networks")
				},
				wantMessage: "only tenant administrators can create networks",
			},
			{
				name: "HTTP 409 OpenStack router attachment failure",
				handler: func(w http.ResponseWriter) {
					writeVPSError(w, http.StatusConflict, 15000009, "(neutron) Bad router request: Cidr 10.13.0.0/24 overlaps")
				},
				wantMessage: "overlaps",
			},
			{
				name: "HTTP 503 service unavailable",
				handler: func(w http.ResponseWriter) {
					writeVPSError(w, http.StatusServiceUnavailable, 0, "upstream network service unavailable")
				},
				wantMessage: "upstream network service unavailable",
			},
			{
				name: "malformed 201 body",
				handler: func(w http.ResponseWriter) {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusCreated)
					_, _ = w.Write([]byte("{not-json"))
				},
				wantMessage: "",
			},
			{
				name: "201 success without ID",
				handler: func(w http.ResponseWriter) {
					writeJSON(w, http.StatusCreated, map[string]interface{}{
						"name": "missing-id",
						"cidr": "10.13.0.0/24",
					})
				},
				wantMessage: "without an ID",
			},
			{
				name: "connection closed after POST",
				handler: func(w http.ResponseWriter) {
					if hj, ok := w.(http.Hijacker); ok {
						conn, _, err := hj.Hijack()
						if err == nil {
							_ = conn.Close()
						}
					}
				},
				wantMessage: "",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				api := newMockVPSAPI(t)
				api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
					if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/networks") {
						tc.handler(w)
						return true
					}
					return false
				})
				tf := newTerraformCLI(t, api.server.URL)
				tf.writeMainTF(`
resource "zillaforge_network" "net" {
  name = "fail-net"
  cidr = "10.13.0.0/24"
}
`)
				code, out := tf.run("apply", "-auto-approve")
				if code == 0 {
					t.Fatalf("expected apply failure for %s, succeeded:\n%s", tc.name, out)
				}
				if got := tf.readState().resourceCount(); got != 0 {
					t.Fatalf("expected empty state after failed create (%s), got %d resources", tc.name, got)
				}
				if tc.name == "connection closed after POST" {
					if got := api.countRequests(http.MethodPost, "/networks"); got != 1 {
						t.Fatalf("expected exactly 1 POST /networks on connection close (no create retry), got %d", got)
					}
				}
				norm := normalizeTerraformOutput(out)
				if !strings.Contains(strings.ToLower(norm), "leftover") || !strings.Contains(strings.ToLower(norm), "router") {
					t.Fatalf("expected leftover network/router advice in error output for %s:\n%s", tc.name, out)
				}
				if tc.wantMessage != "" && !strings.Contains(norm, tc.wantMessage) {
					t.Fatalf("expected output for %s to contain %q:\n%s", tc.name, tc.wantMessage, out)
				}
			})
		}
	})

	t.Run("in-place name and description update keeps ID", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		tf.writeMainTF(`
resource "zillaforge_network" "net" {
  name        = "orig-net"
  cidr        = "10.14.0.0/24"
  description = "orig desc"
}
`)
		tf.mustRun("apply", "-auto-approve")
		origID, _ := tf.readState().findAttrs("zillaforge_network", "net")["id"].(string)
		api.resetRequests()

		tf.writeMainTF(`
resource "zillaforge_network" "net" {
  name        = "updated-net"
  cidr        = "10.14.0.0/24"
  description = "updated desc"
}
`)
		tf.mustRun("apply", "-auto-approve")

		if got := api.countRequests(http.MethodPut, "/networks/"+origID); got != 1 {
			t.Fatalf("expected 1 PUT /networks/%s, got %d", origID, got)
		}
		if got := api.countRequests(http.MethodPost, "/networks"); got != 0 {
			t.Fatalf("expected 0 POST /networks on in-place update, got %d", got)
		}
		if got := api.countRequests(http.MethodDelete, "/networks/"+origID); got != 0 {
			t.Fatalf("expected 0 DELETE /networks on in-place update, got %d", got)
		}

		attrs := tf.readState().findAttrs("zillaforge_network", "net")
		if attrs["id"] != origID || attrs["name"] != "updated-net" || attrs["description"] != "updated desc" {
			t.Fatalf("unexpected state after update: %#v", attrs)
		}
		assertZeroDiffPlan(t, tf)
	})

	t.Run("saved name-only plan with omitted description changed remotely before apply", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		tf.writeMainTF(`
resource "zillaforge_network" "net" {
  name        = "saved-plan-net"
  cidr        = "10.15.0.0/24"
  description = "initial desc"
}
`)
		tf.mustRun("apply", "-auto-approve")
		netID, _ := tf.readState().findAttrs("zillaforge_network", "net")["id"].(string)

		tf.writeMainTF(`
resource "zillaforge_network" "net" {
  name = "saved-plan-renamed"
  cidr = "10.15.0.0/24"
}
`)
		tf.mustRun("plan", "-out=tfplan")

		api.mu.Lock()
		api.networks[netID].Description = "changed externally before apply"
		api.mu.Unlock()
		api.resetRequests()

		tf.mustRun("apply", "tfplan")

		putBody := decodeJSONMap(t, api.lastRequestBody(http.MethodPut, "/networks/"+netID))
		if _, hasDesc := putBody["description"]; hasDesc {
			t.Fatalf("expected PUT to omit description, got: %#v", putBody)
		}
		if putBody["name"] != "saved-plan-renamed" {
			t.Fatalf("expected PUT name=saved-plan-renamed, got: %#v", putBody)
		}

		attrs := tf.readState().findAttrs("zillaforge_network", "net")
		if attrs["id"] != netID || attrs["name"] != "saved-plan-renamed" || attrs["description"] != "changed externally before apply" {
			t.Fatalf("unexpected state after saved-plan apply: %#v", attrs)
		}
		assertZeroDiffPlan(t, tf)
	})

	t.Run("saved name-only plan with router detached remotely before apply", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		tf.writeMainTF(`
resource "zillaforge_network" "net" {
  name = "router-detach-net"
  cidr = "10.16.0.0/24"
}
`)
		tf.mustRun("apply", "-auto-approve")
		netID, _ := tf.readState().findAttrs("zillaforge_network", "net")["id"].(string)
		if rid, _ := tf.readState().findAttrs("zillaforge_network", "net")["router_id"].(string); rid == "" {
			t.Fatal("expected initial router_id")
		}

		tf.writeMainTF(`
resource "zillaforge_network" "net" {
  name = "router-detach-renamed"
  cidr = "10.16.0.0/24"
}
`)
		tf.mustRun("plan", "-out=tfplan")

		api.mu.Lock()
		api.networks[netID].RouterID = ""
		api.mu.Unlock()

		tf.mustRun("apply", "tfplan")

		attrs := tf.readState().findAttrs("zillaforge_network", "net")
		if attrs["id"] != netID || attrs["name"] != "router-detach-renamed" {
			t.Fatalf("unexpected state after router detach apply: %#v", attrs)
		}
		if attrs["router_id"] != nil {
			t.Fatalf("expected router_id to be null after detachment, got %#v", attrs["router_id"])
		}
		assertZeroDiffPlan(t, tf)
	})
}

// ---------------------------------------------------------------------------
// 3.4: Plan-behavior tests
// ---------------------------------------------------------------------------

func TestNetworkLoopback_PlanBehavior(t *testing.T) {
	t.Run("name-only update with null gateway and null router_id does not replace", func(t *testing.T) {
		api := newMockVPSAPI(t)
		api.networkAssignRouter = false
		tf := newTerraformCLI(t, api.server.URL)

		// Seed a network with empty gateway and empty router_id, then import it.
		api.mu.Lock()
		netID := api.nextUUID('7')
		api.networks[netID] = &networksmodels.Network{
			ID:        netID,
			Name:      "no-gw-net",
			CIDR:      "10.20.0.0/24",
			Gateway:   "",
			RouterID:  "",
			ProjectID: testProjectID,
			Status:    "ACTIVE",
			CreatedAt: "2026-01-01T00:00:00Z",
		}
		api.mu.Unlock()

		tf.writeMainTF(`
resource "zillaforge_network" "net" {
  name = "no-gw-net"
  cidr = "10.20.0.0/24"
}
`)
		tf.mustRun("import", "zillaforge_network.net", netID)
		attrs := tf.readState().findAttrs("zillaforge_network", "net")
		if attrs["gateway"] != nil || attrs["router_id"] != nil {
			t.Fatalf("expected null gateway and router_id after import, got %#v", attrs)
		}
		api.resetRequests()

		tf.writeMainTF(`
resource "zillaforge_network" "net" {
  name = "no-gw-renamed"
  cidr = "10.20.0.0/24"
}
`)
		tf.mustRun("apply", "-auto-approve")

		if got := api.countRequests(http.MethodPut, "/networks/"+netID); got != 1 {
			t.Fatalf("expected 1 PUT /networks/%s, got %d", netID, got)
		}
		if got := api.countRequests(http.MethodPost, "/networks"); got != 0 {
			t.Fatalf("expected 0 POST /networks (no replacement), got %d", got)
		}
		if got := api.countRequests(http.MethodDelete, "/networks/"+netID); got != 0 {
			t.Fatalf("expected 0 DELETE /networks (no replacement), got %d", got)
		}
		after := tf.readState().findAttrs("zillaforge_network", "net")
		if after["id"] != netID || after["name"] != "no-gw-renamed" || after["gateway"] != nil || after["router_id"] != nil {
			t.Fatalf("unexpected state after in-place rename: %#v", after)
		}
	})

	t.Run("removing optional attributes alone yields empty plan; with rename updates in place keeping remote values", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		tf.writeMainTF(`
resource "zillaforge_network" "net" {
  name        = "opt-net"
  cidr        = "10.21.0.0/24"
  description = "keep-me"
  gateway     = "10.21.0.254"
}
`)
		tf.mustRun("apply", "-auto-approve")
		netID, _ := tf.readState().findAttrs("zillaforge_network", "net")["id"].(string)

		// Remove only description and gateway -> empty plan.
		tf.writeMainTF(`
resource "zillaforge_network" "net" {
  name = "opt-net"
  cidr = "10.21.0.0/24"
}
`)
		assertZeroDiffPlan(t, tf)
		attrs := tf.readState().findAttrs("zillaforge_network", "net")
		if attrs["description"] != "keep-me" || attrs["gateway"] != "10.21.0.254" {
			t.Fatalf("expected remote optional values kept, got %#v", attrs)
		}

		// Remove optional attributes together with a rename -> in-place update keeping remote values.
		api.resetRequests()
		tf.writeMainTF(`
resource "zillaforge_network" "net" {
  name = "opt-net-renamed"
  cidr = "10.21.0.0/24"
}
`)
		tf.mustRun("apply", "-auto-approve")

		if got := api.countRequests(http.MethodPut, "/networks/"+netID); got != 1 {
			t.Fatalf("expected 1 PUT, got %d", got)
		}
		if got := api.countRequests(http.MethodPost, "/networks"); got != 0 {
			t.Fatalf("expected 0 POST, got %d", got)
		}
		after := tf.readState().findAttrs("zillaforge_network", "net")
		if after["id"] != netID || after["name"] != "opt-net-renamed" ||
			after["description"] != "keep-me" || after["gateway"] != "10.21.0.254" {
			t.Fatalf("expected remote values preserved on rename, got %#v", after)
		}
		assertZeroDiffPlan(t, tf)
	})

	t.Run("changing cidr or gateway plans replacement", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		tf.writeMainTF(`
resource "zillaforge_network" "net" {
  name    = "replace-net"
  cidr    = "10.22.0.0/24"
  gateway = "10.22.0.1"
}
`)
		tf.mustRun("apply", "-auto-approve")
		origID, _ := tf.readState().findAttrs("zillaforge_network", "net")["id"].(string)

		// Change gateway -> plans replacement.
		tf.writeMainTF(`
resource "zillaforge_network" "net" {
  name    = "replace-net"
  cidr    = "10.22.0.0/24"
  gateway = "10.22.0.254"
}
`)
		code, out := tf.run("plan", "-detailed-exitcode")
		if code != 2 || !strings.Contains(normalizeTerraformOutput(out), "must be replaced") {
			t.Fatalf("expected replacement plan on gateway change (code=%d):\n%s", code, out)
		}

		// Change cidr -> plans replacement and apply yields new ID.
		tf.writeMainTF(`
resource "zillaforge_network" "net" {
  name    = "replace-net"
  cidr    = "10.23.0.0/24"
  gateway = "10.23.0.1"
}
`)
		code, out = tf.run("plan", "-detailed-exitcode")
		if code != 2 || !strings.Contains(normalizeTerraformOutput(out), "must be replaced") {
			t.Fatalf("expected replacement plan on cidr change (code=%d):\n%s", code, out)
		}
		tf.mustRun("apply", "-auto-approve")
		newID, _ := tf.readState().findAttrs("zillaforge_network", "net")["id"].(string)
		if newID == "" || newID == origID {
			t.Fatalf("expected new ID after cidr replacement, got old=%q new=%q", origID, newID)
		}
	})

	t.Run("external router_id change plans no action", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		tf.writeMainTF(`
resource "zillaforge_network" "net" {
  name = "ext-router-net"
  cidr = "10.24.0.0/24"
}
`)
		tf.mustRun("apply", "-auto-approve")
		netID, _ := tf.readState().findAttrs("zillaforge_network", "net")["id"].(string)

		api.mu.Lock()
		api.networks[netID].RouterID = "60000000-0000-4000-8000-999999999999"
		api.mu.Unlock()

		assertZeroDiffPlan(t, tf)
	})

	t.Run("unknown cidr on existing network plans replacement", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		tf.writeMainTF(`
resource "zillaforge_network" "net" {
  name = "unk-cidr-net"
  cidr = "10.25.0.0/24"
}
`)
		tf.mustRun("apply", "-auto-approve")

		tf.writeMainTF(`
resource "zillaforge_floating_ip" "trigger" {
  name = "trigger-fip"
}

resource "zillaforge_network" "net" {
  name = "unk-cidr-net"
  cidr = "${zillaforge_floating_ip.trigger.ip_address}/32"
}
`)
		code, out := tf.run("plan", "-detailed-exitcode")
		if code != 2 || !strings.Contains(normalizeTerraformOutput(out), "must be replaced") {
			t.Fatalf("expected replacement plan when cidr becomes unknown (code=%d):\n%s", code, out)
		}
	})

	t.Run("unknown gateway on existing network plans replacement", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		tf.writeMainTF(`
resource "zillaforge_network" "net" {
  name    = "unk-gw-net"
  cidr    = "10.28.0.0/24"
  gateway = "10.28.0.1"
}
`)
		tf.mustRun("apply", "-auto-approve")

		tf.writeMainTF(`
resource "zillaforge_floating_ip" "trigger" {
  name = "trigger-gw-fip"
}

resource "zillaforge_network" "net" {
  name    = "unk-gw-net"
  cidr    = "10.28.0.0/24"
  gateway = zillaforge_floating_ip.trigger.ip_address
}
`)
		tf.mustRun("plan", "-out=tfplan")
		planJSON := tf.mustRun("show", "-json", "tfplan")

		var parsed struct {
			ResourceChanges []struct {
				Address string `json:"address"`
				Change  struct {
					Actions      []string        `json:"actions"`
					ReplacePaths [][]interface{} `json:"replace_paths"`
				} `json:"change"`
			} `json:"resource_changes"`
		}
		if err := json.Unmarshal([]byte(planJSON), &parsed); err != nil {
			t.Fatalf("unmarshal plan JSON: %v", err)
		}

		found := false
		for _, rc := range parsed.ResourceChanges {
			if rc.Address != "zillaforge_network.net" {
				continue
			}
			found = true
			if !reflect.DeepEqual(rc.Change.Actions, []string{"delete", "create"}) {
				t.Fatalf("expected replace actions [delete create], got %v", rc.Change.Actions)
			}
			hasGatewayPath := false
			for _, rp := range rc.Change.ReplacePaths {
				if len(rp) == 1 && rp[0] == "gateway" {
					hasGatewayPath = true
					break
				}
			}
			if !hasGatewayPath {
				t.Fatalf("expected replace_paths to include [\"gateway\"], got %#v", rc.Change.ReplacePaths)
			}
		}
		if !found {
			t.Fatal("zillaforge_network.net not found in plan resource_changes")
		}
	})

	t.Run("applying new cidr with gateway and description removed omits both from POST and ends with empty plan", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		tf.writeMainTF(`
resource "zillaforge_network" "net" {
  name        = "replace-omit-net"
  cidr        = "10.26.0.0/24"
  description = "old desc"
  gateway     = "10.26.0.254"
}
`)
		tf.mustRun("apply", "-auto-approve")
		oldID, _ := tf.readState().findAttrs("zillaforge_network", "net")["id"].(string)
		api.resetRequests()

		tf.writeMainTF(`
resource "zillaforge_network" "net" {
  name = "replace-omit-net"
  cidr = "10.27.0.0/24"
}
`)
		tf.mustRun("apply", "-auto-approve")

		postBody := decodeJSONMap(t, api.lastRequestBody(http.MethodPost, "/networks"))
		if _, hasGW := postBody["gateway"]; hasGW {
			t.Fatalf("expected gateway omitted from replacement POST, got: %#v", postBody)
		}
		if _, hasDesc := postBody["description"]; hasDesc {
			t.Fatalf("expected description omitted from replacement POST, got: %#v", postBody)
		}

		attrs := tf.readState().findAttrs("zillaforge_network", "net")
		if attrs["id"] == oldID {
			t.Fatalf("expected replacement network ID, still got %s", oldID)
		}
		if attrs["gateway"] != "10.27.0.1" {
			t.Fatalf("expected new platform-assigned gateway 10.27.0.1, got %#v", attrs["gateway"])
		}
		if attrs["description"] != nil {
			t.Fatalf("expected null description on replacement network, got %#v", attrs["description"])
		}
		assertZeroDiffPlan(t, tf)
	})
}

// ---------------------------------------------------------------------------
// 3.5: Validation tests
// ---------------------------------------------------------------------------

func TestNetworkLoopback_Validation(t *testing.T) {
	rejectionCases := []struct {
		name        string
		hcl         string
		wantContain []string
	}{
		{
			name: "malformed CIDR",
			hcl: `
resource "zillaforge_network" "net" {
  name = "bad-cidr"
  cidr = "not-a-cidr"
}
`,
			wantContain: []string{"cidr", "Invalid IPv4 CIDR"},
		},
		{
			name: "IPv6 CIDR",
			hcl: `
resource "zillaforge_network" "net" {
  name = "ipv6-cidr"
  cidr = "2001:db8::/32"
}
`,
			wantContain: []string{"cidr", "IPv6"},
		},
		{
			name: "CIDR with host bits states expected network address",
			hcl: `
resource "zillaforge_network" "net" {
  name = "host-bits-cidr"
  cidr = "10.0.0.5/24"
}
`,
			wantContain: []string{"cidr", "10.0.0.0/24"},
		},
		{
			name: "malformed gateway",
			hcl: `
resource "zillaforge_network" "net" {
  name    = "bad-gw"
  cidr    = "10.0.0.0/24"
  gateway = "not-an-ip"
}
`,
			wantContain: []string{"gateway", "Invalid IPv4 Address"},
		},
		{
			name: "IPv6 gateway",
			hcl: `
resource "zillaforge_network" "net" {
  name    = "ipv6-gw"
  cidr    = "10.0.0.0/24"
  gateway = "2001:db8::1"
}
`,
			wantContain: []string{"gateway", "IPv6"},
		},
		{
			name: "gateway outside CIDR",
			hcl: `
resource "zillaforge_network" "net" {
  name    = "outside-gw"
  cidr    = "10.0.0.0/24"
  gateway = "10.0.1.1"
}
`,
			wantContain: []string{"gateway", "outside CIDR"},
		},
		{
			name: "empty name",
			hcl: `
resource "zillaforge_network" "net" {
  name = ""
  cidr = "10.0.0.0/24"
}
`,
			wantContain: []string{"name"},
		},
		{
			name: "empty description",
			hcl: `
resource "zillaforge_network" "net" {
  name        = "empty-desc"
  cidr        = "10.0.0.0/24"
  description = ""
}
`,
			wantContain: []string{"description"},
		},
		{
			name: "configured read-only router_id",
			hcl: `
resource "zillaforge_network" "net" {
  name      = "set-router"
  cidr      = "10.0.0.0/24"
  router_id = "60000000-0000-4000-8000-000000000001"
}
`,
			wantContain: []string{"router_id", "read-only"},
		},
	}

	for _, tc := range rejectionCases {
		t.Run(tc.name, func(t *testing.T) {
			api := newMockVPSAPI(t)
			tf := newTerraformCLI(t, api.server.URL)
			tf.writeMainTF(tc.hcl)

			code, out := tf.run("plan")
			if code == 0 {
				t.Fatalf("expected plan failure for %s, succeeded:\n%s", tc.name, out)
			}
			norm := normalizeTerraformOutput(out)
			for _, want := range tc.wantContain {
				if !strings.Contains(strings.ToLower(norm), strings.ToLower(want)) {
					t.Fatalf("expected output for %s to contain %q:\n%s", tc.name, want, out)
				}
			}
			assertZeroNetworkWrites(t, api)
		})
	}

	t.Run("unknown cidr and gateway pass planning", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		tf.writeMainTF(`
resource "zillaforge_floating_ip" "fip" {
  name = "unknown-src"
}

resource "zillaforge_network" "net" {
  name    = "unknown-vals"
  cidr    = "${zillaforge_floating_ip.fip.ip_address}/32"
  gateway = zillaforge_floating_ip.fip.ip_address
}
`)
		code, out := tf.run("plan", "-detailed-exitcode")
		if code != 2 {
			t.Fatalf("expected plan with unknown cidr/gateway to succeed with changes (code 2), got %d:\n%s", code, out)
		}
		assertZeroNetworkWrites(t, api)
	})

	t.Run("deferred invalid values fail during apply without POST", func(t *testing.T) {
		deferredCases := []struct {
			name        string
			hcl         string
			wantContain []string
		}{
			{
				name: "out-of-CIDR gateway",
				hcl: `
resource "zillaforge_floating_ip" "fip" {
  name = "deferred-gw-src"
}

resource "zillaforge_network" "net" {
  name    = "deferred-bad-gw"
  cidr    = "10.30.0.0/24"
  gateway = zillaforge_floating_ip.fip.ip_address
}
`,
				wantContain: []string{"gateway", "outside CIDR"},
			},
			{
				name: "malformed CIDR",
				hcl: `
resource "zillaforge_floating_ip" "fip" {
  name = "deferred-cidr-src"
}

resource "zillaforge_network" "net" {
  name = "deferred-bad-cidr"
  cidr = zillaforge_floating_ip.fip.id
}
`,
				wantContain: []string{"cidr", "Invalid IPv4 CIDR"},
			},
			{
				name: "CIDR with host bits",
				hcl: `
resource "zillaforge_floating_ip" "fip" {
  name = "deferred-hostbits-src"
}

resource "zillaforge_network" "net" {
  name = "deferred-hostbits-cidr"
  cidr = "${zillaforge_floating_ip.fip.ip_address}/24"
}
`,
				wantContain: []string{"cidr", "203.0.113.0/24"},
			},
			{
				name: "malformed gateway",
				hcl: `
resource "zillaforge_floating_ip" "fip" {
  name = "deferred-badgw-src"
}

resource "zillaforge_network" "net" {
  name    = "deferred-malformed-gw"
  cidr    = "10.30.0.0/24"
  gateway = zillaforge_floating_ip.fip.id
}
`,
				wantContain: []string{"gateway", "Invalid IPv4 Address"},
			},
		}

		for _, tc := range deferredCases {
			t.Run(tc.name, func(t *testing.T) {
				api := newMockVPSAPI(t)
				tf := newTerraformCLI(t, api.server.URL)
				tf.writeMainTF(tc.hcl)

				code, out := tf.run("plan", "-detailed-exitcode")
				if code != 2 {
					t.Fatalf("expected plan to pass while value is unknown (code 2), got %d:\n%s", code, out)
				}

				code, out = tf.run("apply", "-auto-approve")
				if code == 0 {
					t.Fatalf("expected apply to fail for deferred %s, succeeded:\n%s", tc.name, out)
				}
				norm := normalizeTerraformOutput(out)
				for _, want := range tc.wantContain {
					if !strings.Contains(strings.ToLower(norm), strings.ToLower(want)) {
						t.Fatalf("expected apply output for deferred %s to contain %q:\n%s", tc.name, want, out)
					}
				}
				assertZeroNetworkWrites(t, api)
			})
		}
	})
}

// ---------------------------------------------------------------------------
// 3.6: Delete, drift, and import tests
// ---------------------------------------------------------------------------

func TestNetworkLoopback_DeleteDriftAndImport(t *testing.T) {
	t.Run("delete 409 keeps state and returns platform message", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		tf.writeMainTF(`
resource "zillaforge_network" "net" {
  name = "in-use-net"
  cidr = "10.40.0.0/24"
}
`)
		tf.mustRun("apply", "-auto-approve")
		netID, _ := tf.readState().findAttrs("zillaforge_network", "net")["id"].(string)

		api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method == http.MethodDelete && strings.HasSuffix(r.URL.Path, "/networks/"+netID) {
				writeVPSError(w, http.StatusConflict, 15000009, "ports still attached to network")
				return true
			}
			return false
		})

		code, out := tf.run("destroy", "-auto-approve")
		if code == 0 {
			t.Fatalf("expected destroy failure on 409, succeeded:\n%s", out)
		}
		if !strings.Contains(normalizeTerraformOutput(out), "ports still attached to network") {
			t.Fatalf("expected platform 409 message in output:\n%s", out)
		}
		if tf.readState().findAttrs("zillaforge_network", "net") == nil {
			t.Fatal("expected network preserved in state after DELETE 409")
		}
	})

	t.Run("refresh handles DELETING, ERROR, and DELETED statuses", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		tf.writeMainTF(`
resource "zillaforge_network" "net" {
  name = "status-net"
  cidr = "10.41.0.0/24"
}
`)
		tf.mustRun("apply", "-auto-approve")
		netID, _ := tf.readState().findAttrs("zillaforge_network", "net")["id"].(string)

		// DELETING stays in state without error.
		api.mu.Lock()
		api.networks[netID].Status = "DELETING"
		api.mu.Unlock()
		tf.mustRun("apply", "-refresh-only", "-auto-approve")
		attrs := tf.readState().findAttrs("zillaforge_network", "net")
		if attrs == nil || attrs["status"] != "DELETING" {
			t.Fatalf("expected DELETING network to remain in state, got %#v", attrs)
		}

		// ERROR stays in state without replacement.
		api.mu.Lock()
		api.networks[netID].Status = "ERROR"
		api.mu.Unlock()
		tf.mustRun("apply", "-refresh-only", "-auto-approve")
		attrs = tf.readState().findAttrs("zillaforge_network", "net")
		if attrs == nil || attrs["status"] != "ERROR" {
			t.Fatalf("expected ERROR network to remain in state, got %#v", attrs)
		}
		assertZeroDiffPlan(t, tf)

		// DELETED is removed from state without error and next plan proposes create.
		api.mu.Lock()
		api.networks[netID].Status = "DELETED"
		api.mu.Unlock()
		tf.mustRun("apply", "-refresh-only", "-auto-approve")
		if tf.readState().resourceCount() != 0 {
			t.Fatalf("expected DELETED network removed from state, got %d resources", tf.readState().resourceCount())
		}
		code, out := tf.run("plan", "-detailed-exitcode")
		if code != 2 || !strings.Contains(normalizeTerraformOutput(out), "1 to add") {
			t.Fatalf("expected next plan to propose creating network (code=%d):\n%s", code, out)
		}
	})

	t.Run("empty and mismatched-ID 200 responses on read and update keep state", func(t *testing.T) {
		for _, badCase := range []struct {
			name string
			body interface{}
		}{
			{name: "empty_200", body: map[string]interface{}{}},
			{name: "mismatched_ID_200", body: &networksmodels.Network{
				ID:     "70000000-0000-4000-8000-999999999999",
				Name:   "wrong-net",
				CIDR:   "10.99.0.0/24",
				Status: "DELETED", // Even if status is DELETED, mismatched ID must fail and keep state!
			}},
		} {
			t.Run("Read_"+badCase.name, func(t *testing.T) {
				api := newMockVPSAPI(t)
				tf := newTerraformCLI(t, api.server.URL)

				tf.writeMainTF(`
resource "zillaforge_network" "net" {
  name = "id-check-read"
  cidr = "10.42.0.0/24"
}
`)
				tf.mustRun("apply", "-auto-approve")
				netID, _ := tf.readState().findAttrs("zillaforge_network", "net")["id"].(string)

				api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
					if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/networks/"+netID) {
						writeJSON(w, http.StatusOK, badCase.body)
						return true
					}
					return false
				})

				code, out := tf.run("apply", "-refresh-only", "-auto-approve")
				if code == 0 {
					t.Fatalf("expected Read error for %s, succeeded:\n%s", badCase.name, out)
				}
				attrs := tf.readState().findAttrs("zillaforge_network", "net")
				if attrs == nil || attrs["id"] != netID || attrs["name"] != "id-check-read" {
					t.Fatalf("expected state preserved on bad Read (%s), got %#v", badCase.name, attrs)
				}
			})

			t.Run("Update_"+badCase.name, func(t *testing.T) {
				api := newMockVPSAPI(t)
				tf := newTerraformCLI(t, api.server.URL)

				tf.writeMainTF(`
resource "zillaforge_network" "net" {
  name = "id-check-upd"
  cidr = "10.43.0.0/24"
}
`)
				tf.mustRun("apply", "-auto-approve")
				netID, _ := tf.readState().findAttrs("zillaforge_network", "net")["id"].(string)

				tf.writeMainTF(`
resource "zillaforge_network" "net" {
  name = "id-check-upd-2"
  cidr = "10.43.0.0/24"
}
`)
				api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
					if r.Method == http.MethodPut && strings.HasSuffix(r.URL.Path, "/networks/"+netID) {
						writeJSON(w, http.StatusOK, badCase.body)
						return true
					}
					return false
				})

				code, out := tf.run("apply", "-auto-approve")
				if code == 0 {
					t.Fatalf("expected Update error for %s, succeeded:\n%s", badCase.name, out)
				}
				attrs := tf.readState().findAttrs("zillaforge_network", "net")
				if attrs == nil || attrs["id"] != netID || attrs["name"] != "id-check-upd" {
					t.Fatalf("expected state preserved on bad Update (%s), got %#v", badCase.name, attrs)
				}
			})
		}
	})

	t.Run("read errors (400, 401, 403, 503, connection close) return Read Error, preserve network state, and perform zero writes", func(t *testing.T) {
		cases := []struct {
			name    string
			handler func(w http.ResponseWriter)
		}{
			{
				name: "HTTP_400",
				handler: func(w http.ResponseWriter) {
					writeVPSError(w, http.StatusBadRequest, 15000002, "bad request on network read")
				},
			},
			{
				name: "HTTP_401",
				handler: func(w http.ResponseWriter) {
					writeVPSError(w, http.StatusUnauthorized, 0, "unauthorized network read")
				},
			},
			{
				name: "HTTP_403",
				handler: func(w http.ResponseWriter) {
					writeVPSError(w, http.StatusForbidden, 0, "forbidden network read")
				},
			},
			{
				name: "HTTP_503",
				handler: func(w http.ResponseWriter) {
					writeVPSError(w, http.StatusServiceUnavailable, 0, "network service unavailable")
				},
			},
			{
				name: "connection_close",
				handler: func(w http.ResponseWriter) {
					if hj, ok := w.(http.Hijacker); ok {
						conn, _, err := hj.Hijack()
						if err == nil {
							_ = conn.Close()
						}
					}
				},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				api := newMockVPSAPI(t)
				tf := newTerraformCLI(t, api.server.URL)

				tf.writeMainTF(`
resource "zillaforge_network" "net" {
  name        = "read-err-net"
  cidr        = "10.48.0.0/24"
  description = "stable desc"
  gateway     = "10.48.0.254"
}
`)
				tf.mustRun("apply", "-auto-approve")
				before := tf.readState().findAttrs("zillaforge_network", "net")
				netID, _ := before["id"].(string)
				api.resetRequests()

				api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
					if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/networks/"+netID) {
						tc.handler(w)
						return true
					}
					return false
				})

				code, out := tf.run("apply", "-refresh-only", "-auto-approve")
				if code == 0 {
					t.Fatalf("expected Read error on %s, succeeded:\n%s", tc.name, out)
				}
				norm := normalizeTerraformOutput(out)
				if !strings.Contains(norm, "Read Error") || !strings.Contains(norm, netID) {
					t.Fatalf("expected Read Error naming network %s on %s:\n%s", netID, tc.name, out)
				}

				after := tf.readState().findAttrs("zillaforge_network", "net")
				if after == nil {
					t.Fatalf("expected network preserved in state on %s", tc.name)
				}
				for _, field := range []string{"id", "name", "cidr", "description", "gateway", "router_id", "status"} {
					if !reflect.DeepEqual(after[field], before[field]) {
						t.Fatalf("state field %q changed on %s: before=%#v after=%#v", field, tc.name, before[field], after[field])
					}
				}
				assertZeroNetworkWrites(t, api)
			})
		}
	})

	t.Run("external rename plans in-place update restoring configured name", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		tf.writeMainTF(`
resource "zillaforge_network" "net" {
  name = "desired-name"
  cidr = "10.44.0.0/24"
}
`)
		tf.mustRun("apply", "-auto-approve")
		netID, _ := tf.readState().findAttrs("zillaforge_network", "net")["id"].(string)

		api.mu.Lock()
		api.networks[netID].Name = "drifted-name"
		api.mu.Unlock()
		api.resetRequests()

		code, out := tf.run("plan", "-detailed-exitcode")
		norm := normalizeTerraformOutput(out)
		if code != 2 || !strings.Contains(norm, "will be updated in-place") || strings.Contains(norm, "must be replaced") {
			t.Fatalf("expected in-place update plan after external rename (code=%d):\n%s", code, out)
		}

		tf.mustRun("apply", "-auto-approve")
		attrs := tf.readState().findAttrs("zillaforge_network", "net")
		if attrs["id"] != netID || attrs["name"] != "desired-name" {
			t.Fatalf("expected configured name restored with same id, got %#v", attrs)
		}
	})

	t.Run("import succeeds with empty follow-up plan", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		api.mu.Lock()
		netID := api.nextUUID('7')
		routerID := api.nextUUID('6')
		api.networks[netID] = &networksmodels.Network{
			ID:          netID,
			Name:        "imported-net",
			Description: "existing desc",
			CIDR:        "10.45.0.0/24",
			Gateway:     "10.45.0.1",
			RouterID:    routerID,
			ProjectID:   testProjectID,
			Status:      "ACTIVE",
			CreatedAt:   "2026-01-01T00:00:00Z",
		}
		api.mu.Unlock()

		tf.writeMainTF(`
resource "zillaforge_network" "net" {
  name        = "imported-net"
  cidr        = "10.45.0.0/24"
  description = "existing desc"
  gateway     = "10.45.0.1"
}
`)
		tf.mustRun("import", "zillaforge_network.net", netID)

		attrs := tf.readState().findAttrs("zillaforge_network", "net")
		if attrs["id"] != netID || attrs["router_id"] != routerID || attrs["status"] != "ACTIVE" {
			t.Fatalf("unexpected imported attributes: %#v", attrs)
		}
		assertZeroDiffPlan(t, tf)
	})

	t.Run("import rejects default network, empty 200, and mismatched ID with empty state", func(t *testing.T) {
		t.Run("default network", func(t *testing.T) {
			api := newMockVPSAPI(t)
			tf := newTerraformCLI(t, api.server.URL)

			api.mu.Lock()
			defID := api.nextUUID('7')
			api.networks[defID] = &networksmodels.Network{
				ID:        defID,
				Name:      "default",
				CIDR:      "10.0.0.0/24",
				Gateway:   "10.0.0.1",
				IsDefault: true,
				ProjectID: testProjectID,
				Status:    "ACTIVE",
			}
			api.mu.Unlock()

			tf.writeMainTF(`
resource "zillaforge_network" "net" {
  name = "default"
  cidr = "10.0.0.0/24"
}
`)
			code, out := tf.run("import", "zillaforge_network.net", defID)
			if code == 0 {
				t.Fatalf("expected default network import to fail, succeeded:\n%s", out)
			}
			norm := normalizeTerraformOutput(out)
			if !strings.Contains(norm, "data.zillaforge_networks") || !strings.Contains(strings.ToLower(norm), "modify") {
				t.Fatalf("expected error explaining platform disallows modifying default network and pointing to data.zillaforge_networks:\n%s", out)
			}
			if tf.readState().resourceCount() != 0 {
				t.Fatalf("expected empty state after rejected default network import, got %d", tf.readState().resourceCount())
			}
		})

		for _, badImport := range []struct {
			name string
			body interface{}
		}{
			{name: "empty_200", body: map[string]interface{}{}},
			{name: "mismatched_ID_200", body: &networksmodels.Network{
				ID:     "70000000-0000-4000-8000-888888888888",
				Name:   "other-net",
				CIDR:   "10.98.0.0/24",
				Status: "ACTIVE",
			}},
		} {
			t.Run(badImport.name, func(t *testing.T) {
				api := newMockVPSAPI(t)
				tf := newTerraformCLI(t, api.server.URL)
				targetID := "70000000-0000-4000-8000-123456789012"

				api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
					if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/networks/"+targetID) {
						writeJSON(w, http.StatusOK, badImport.body)
						return true
					}
					return false
				})

				tf.writeMainTF(`
resource "zillaforge_network" "net" {
  name = "bad-import"
  cidr = "10.46.0.0/24"
}
`)
				code, out := tf.run("import", "zillaforge_network.net", targetID)
				if code == 0 {
					t.Fatalf("expected import failure for %s, succeeded:\n%s", badImport.name, out)
				}
				if tf.readState().resourceCount() != 0 {
					t.Fatalf("expected empty state after failed import (%s), got %d", badImport.name, tf.readState().resourceCount())
				}
			})
		}
	})

	t.Run("server referencing managed network creates and destroys in dependency order", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		tf.writeMainTF(fmt.Sprintf(`
resource "zillaforge_network" "net" {
  name = "srv-dep-net"
  cidr = "10.47.0.0/24"
}

resource "zillaforge_server" "srv" {
  name      = "dep-srv"
  flavor_id = %q
  image_id  = %q
  network_attachment {
    network_id         = zillaforge_network.net.id
    primary            = true
    security_group_ids = [%q]
  }
}
`, testFlavorID, testImageID, testSGID))

		tf.mustRun("apply", "-auto-approve")

		reqs := api.snapshotRequests()
		netPostIdx, srvPostIdx := -1, -1
		for i, req := range reqs {
			if req.Method == http.MethodPost && strings.HasSuffix(req.Path, "/networks") && netPostIdx == -1 {
				netPostIdx = i
			}
			if req.Method == http.MethodPost && strings.HasSuffix(req.Path, "/servers") && srvPostIdx == -1 {
				srvPostIdx = i
			}
		}
		if netPostIdx == -1 || srvPostIdx == -1 || netPostIdx > srvPostIdx {
			t.Fatalf("expected POST /networks before POST /servers, got netIdx=%d srvIdx=%d", netPostIdx, srvPostIdx)
		}

		st := tf.readState()
		netID, _ := st.findAttrs("zillaforge_network", "net")["id"].(string)
		srvID, _ := st.findAttrs("zillaforge_server", "srv")["id"].(string)
		api.resetRequests()

		tf.mustRun("destroy", "-auto-approve")

		reqs = api.snapshotRequests()
		srvDelIdx, netDelIdx := -1, -1
		for i, req := range reqs {
			if req.Method == http.MethodDelete && strings.HasSuffix(req.Path, "/servers/"+srvID) && srvDelIdx == -1 {
				srvDelIdx = i
			}
			if req.Method == http.MethodDelete && strings.HasSuffix(req.Path, "/networks/"+netID) && netDelIdx == -1 {
				netDelIdx = i
			}
		}
		if srvDelIdx == -1 || netDelIdx == -1 || srvDelIdx > netDelIdx {
			t.Fatalf("expected DELETE /servers/%s before DELETE /networks/%s, got srvIdx=%d netIdx=%d", srvID, netID, srvDelIdx, netDelIdx)
		}
		if tf.readState().resourceCount() != 0 {
			t.Fatalf("expected empty state after destroy, got %d", tf.readState().resourceCount())
		}
	})
}

// ---------------------------------------------------------------------------
// 3.7: Replacing a network with an attached server
// ---------------------------------------------------------------------------

func TestNetworkLoopback_ReplaceWithAttachedServer(t *testing.T) {
	t.Run("create_before_destroy moves server without ip_address in place and deletes old network", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		configForCIDR := func(cidr string) string {
			return fmt.Sprintf(`
resource "zillaforge_network" "net" {
  name = "cbd-net"
  cidr = %q

  lifecycle {
    create_before_destroy = true
  }
}

resource "zillaforge_server" "srv" {
  name      = "cbd-srv"
  flavor_id = %q
  image_id  = %q
  network_attachment {
    network_id         = zillaforge_network.net.id
    primary            = true
    security_group_ids = [%q]
  }
}
`, cidr, testFlavorID, testImageID, testSGID)
		}

		tf.writeMainTF(configForCIDR("10.50.0.0/24"))
		tf.mustRun("apply", "-auto-approve")

		before := tf.readState()
		oldNetID, _ := before.findAttrs("zillaforge_network", "net")["id"].(string)
		srvID, _ := before.findAttrs("zillaforge_server", "srv")["id"].(string)
		api.resetRequests()

		tf.writeMainTF(configForCIDR("10.51.0.0/24"))
		tf.mustRun("apply", "-auto-approve")

		after := tf.readState()
		newNetID, _ := after.findAttrs("zillaforge_network", "net")["id"].(string)
		afterSrvID, _ := after.findAttrs("zillaforge_server", "srv")["id"].(string)

		if newNetID == "" || newNetID == oldNetID {
			t.Fatalf("expected new network ID, got old=%q new=%q", oldNetID, newNetID)
		}
		if afterSrvID != srvID {
			t.Fatalf("expected server to move in place with same ID %q, got %q", srvID, afterSrvID)
		}
		if got := api.countRequests(http.MethodDelete, "/servers/"+srvID); got != 0 {
			t.Fatalf("expected 0 server DELETEs, got %d", got)
		}
		if got := api.countRequests(http.MethodDelete, "/networks/"+oldNetID); got != 1 {
			t.Fatalf("expected 1 DELETE for old network %s, got %d", oldNetID, got)
		}

		nics := mustSlice(t, after.findAttrs("zillaforge_server", "srv")["network_attachment"])
		if len(nics) != 1 || mustMap(t, nics[0])["network_id"] != newNetID {
			t.Fatalf("expected server attached to new network %s, got %#v", newNetID, nics)
		}
		assertZeroDiffPlan(t, tf)
	})

	t.Run("default order fails with 409 and keeps old network in state", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		configForCIDR := func(cidr string) string {
			return fmt.Sprintf(`
resource "zillaforge_network" "net" {
  name = "default-order-net"
  cidr = %q
}

resource "zillaforge_server" "srv" {
  name      = "default-order-srv"
  flavor_id = %q
  image_id  = %q
  network_attachment {
    network_id         = zillaforge_network.net.id
    primary            = true
    security_group_ids = [%q]
  }
}
`, cidr, testFlavorID, testImageID, testSGID)
		}

		tf.writeMainTF(configForCIDR("10.52.0.0/24"))
		tf.mustRun("apply", "-auto-approve")

		oldNetID, _ := tf.readState().findAttrs("zillaforge_network", "net")["id"].(string)

		tf.writeMainTF(configForCIDR("10.53.0.0/24"))
		code, out := tf.run("apply", "-auto-approve")
		if code == 0 {
			t.Fatalf("expected replacement without create_before_destroy to fail with 409, succeeded:\n%s", out)
		}
		if !strings.Contains(normalizeTerraformOutput(out), "409") {
			t.Fatalf("expected HTTP 409 in output:\n%s", out)
		}
		attrs := tf.readState().findAttrs("zillaforge_network", "net")
		if attrs == nil || attrs["id"] != oldNetID {
			t.Fatalf("expected old network %s preserved in state, got %#v", oldNetID, attrs)
		}
	})

	t.Run("leftover-port 409 after server moves resolves on second apply without changing server or new network", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		configForCIDR := func(cidr string) string {
			return fmt.Sprintf(`
resource "zillaforge_network" "net" {
  name = "residual-port-net"
  cidr = %q

  lifecycle {
    create_before_destroy = true
  }
}

resource "zillaforge_server" "srv" {
  name      = "residual-port-srv"
  flavor_id = %q
  image_id  = %q
  network_attachment {
    network_id         = zillaforge_network.net.id
    primary            = true
    security_group_ids = [%q]
  }
}
`, cidr, testFlavorID, testImageID, testSGID)
		}

		tf.writeMainTF(configForCIDR("10.54.0.0/24"))
		tf.mustRun("apply", "-auto-approve")

		before := tf.readState()
		oldNetID, _ := before.findAttrs("zillaforge_network", "net")["id"].(string)
		srvID, _ := before.findAttrs("zillaforge_server", "srv")["id"].(string)

		// Fail the first DELETE on oldNetID with 409 to simulate leftover Neutron port cleanup delay.
		var blockedOnce atomic.Bool
		api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method == http.MethodDelete && strings.HasSuffix(r.URL.Path, "/networks/"+oldNetID) && !blockedOnce.Swap(true) {
				writeVPSError(w, http.StatusConflict, 15000009, "residual ports awaiting cleanup on old network")
				return true
			}
			return false
		})

		tf.writeMainTF(configForCIDR("10.55.0.0/24"))
		code, out := tf.run("apply", "-auto-approve")
		if code == 0 {
			t.Fatalf("expected first apply to fail with leftover-port 409, succeeded:\n%s", out)
		}
		if !strings.Contains(normalizeTerraformOutput(out), "residual ports awaiting cleanup on old network") {
			t.Fatalf("expected platform 409 message in first apply output:\n%s", out)
		}

		mid := tf.readState()
		midSrvID, _ := mid.findAttrs("zillaforge_server", "srv")["id"].(string)
		if midSrvID != srvID {
			t.Fatalf("expected server ID unchanged %q after first apply, got %q", srvID, midSrvID)
		}
		var newNetID string
		for _, inst := range mid.findInstances("zillaforge_network", "net") {
			id, _ := inst.Attributes["id"].(string)
			if id != oldNetID && id != "" {
				newNetID = id
			}
		}
		if newNetID == "" {
			t.Fatalf("expected new network instance in state alongside deposed old network, got: %#v", mid.findInstances("zillaforge_network", "net"))
		}

		// Second apply after ports clear deletes oldNetID without touching server or newNetID.
		api.setOverride(nil)
		api.resetRequests()

		tf.mustRun("apply", "-auto-approve")

		if got := api.countRequests(http.MethodDelete, "/networks/"+oldNetID); got != 1 {
			t.Fatalf("expected second apply to DELETE old network %s once, got %d", oldNetID, got)
		}
		if got := api.countRequests(http.MethodPost, "/networks"); got != 0 {
			t.Fatalf("expected 0 network POSTs on second apply, got %d", got)
		}
		if got := api.countRequests(http.MethodPut, "/networks/"+newNetID); got != 0 {
			t.Fatalf("expected 0 network PUTs on second apply, got %d", got)
		}
		if got := api.countRequests(http.MethodPost, "/servers"); got != 0 {
			t.Fatalf("expected 0 server POSTs on second apply, got %d", got)
		}
		if got := api.countRequests(http.MethodPut, "/servers/"+srvID); got != 0 {
			t.Fatalf("expected 0 server PUTs on second apply, got %d", got)
		}
		if got := api.countRequests(http.MethodDelete, "/servers/"+srvID); got != 0 {
			t.Fatalf("expected 0 server DELETEs on second apply, got %d", got)
		}

		final := tf.readState()
		if final.findAttrs("zillaforge_network", "net")["id"] != newNetID {
			t.Fatalf("expected final network ID %s, got %#v", newNetID, final.findAttrs("zillaforge_network", "net"))
		}
		if final.findAttrs("zillaforge_server", "srv")["id"] != srvID {
			t.Fatalf("expected final server ID %s, got %#v", srvID, final.findAttrs("zillaforge_server", "srv"))
		}
		assertZeroDiffPlan(t, tf)
	})
}
