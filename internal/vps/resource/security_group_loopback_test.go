// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package resource_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	sgmodels "github.com/Zillaforge/cloud-sdk/models/vps/securitygroups"
)

func sgSystemRuleIDs(api *mockVPSAPI, sgID string) map[string]bool {
	api.mu.Lock()
	defer api.mu.Unlock()
	out := make(map[string]bool)
	sg, ok := api.securityGroups[sgID]
	if !ok {
		return out
	}
	for _, r := range sg.Rules {
		if mockIsVPSSystemRule(r) {
			out[r.ID] = true
		}
	}
	return out
}

func assertZeroSystemRuleDeletes(t *testing.T, api *mockVPSAPI, sgID string, sysRuleIDs map[string]bool) {
	t.Helper()
	if len(sysRuleIDs) != 2 {
		t.Fatalf("expected 2 system rule IDs on SG %s, got %d: %v", sgID, len(sysRuleIDs), sysRuleIDs)
	}
	for _, req := range api.snapshotRequests() {
		if req.Method != http.MethodDelete {
			continue
		}
		for ruleID := range sysRuleIDs {
			if strings.HasSuffix(req.Path, "/security_groups/"+sgID+"/rules/"+ruleID) {
				t.Fatalf("unexpected DELETE request for VPS system rule %s: %s %s", ruleID, req.Method, req.Path)
			}
		}
	}
}

func mustSlice(t *testing.T, v interface{}) []interface{} {
	t.Helper()
	s, ok := v.([]interface{})
	if !ok {
		t.Fatalf("expected []interface{}, got %T (%#v)", v, v)
	}
	return s
}

func mustMap(t *testing.T, v interface{}) map[string]interface{} {
	t.Helper()
	m, ok := v.(map[string]interface{})
	if !ok {
		t.Fatalf("expected map[string]interface{}, got %T (%#v)", v, v)
	}
	return m
}

func ruleSliceLen(t *testing.T, attrs map[string]interface{}, key string) int {
	t.Helper()
	raw, exists := attrs[key]
	if !exists || raw == nil {
		return 0
	}
	slice, ok := raw.([]interface{})
	if !ok {
		t.Fatalf("expected %s to be a slice or nil, got %T (%#v)", key, raw, raw)
	}
	return len(slice)
}

func assertZeroDiffPlan(t *testing.T, tf *terraformCLI) {
	t.Helper()
	code, out := tf.run("plan", "-detailed-exitcode")
	if code != 0 {
		t.Fatalf("expected zero-diff plan (exit 0), got exit %d:\n%s", code, out)
	}
}

// ---------------------------------------------------------------------------
// (a) Create with 0 rules and with user rules + plan -detailed-exitcode
// ---------------------------------------------------------------------------

func TestSecurityGroupSystemRulesLoopback_CreateAndZeroDiff(t *testing.T) {
	t.Run("create with zero rules excludes auto-inserted system rules", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		tf.writeMainTF(`
resource "zillaforge_security_group" "empty" {
  name        = "sg-zero-rules"
  description = "zero user rules"
}
`)
		tf.mustRun("apply", "-auto-approve")

		attrs := tf.readState().findAttrs("zillaforge_security_group", "empty")
		if attrs == nil {
			t.Fatal("expected security group in state")
		}
		sgID, _ := attrs["id"].(string)
		if got := ruleSliceLen(t, attrs, "ingress_rule"); got != 0 {
			t.Fatalf("expected 0 ingress_rule in state, got %d", got)
		}
		if got := ruleSliceLen(t, attrs, "egress_rule"); got != 0 {
			t.Fatalf("expected 0 egress_rule in state, got %d", got)
		}

		// Confirm mock VPS really holds the 2 mandatory system rules.
		if sysIDs := sgSystemRuleIDs(api, sgID); len(sysIDs) != 2 {
			t.Fatalf("expected 2 system rules on VPS, got %d", len(sysIDs))
		}

		assertZeroDiffPlan(t, tf)
	})

	t.Run("create with dynamic empty egress_rule list preserves zero-rule representation", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		tf.writeMainTF(`
locals {
  empty_egress = []
}

resource "zillaforge_security_group" "dyn_empty" {
  name = "sg-dynamic-empty"

  dynamic "egress_rule" {
    for_each = local.empty_egress
    content {
      protocol         = egress_rule.value.protocol
      port_range       = egress_rule.value.port_range
      destination_cidr = egress_rule.value.destination_cidr
    }
  }
}
`)
		tf.mustRun("apply", "-auto-approve")

		attrs := tf.readState().findAttrs("zillaforge_security_group", "dyn_empty")
		if got := ruleSliceLen(t, attrs, "egress_rule"); got != 0 {
			t.Fatalf("expected 0 egress_rule in state, got %d", got)
		}
		assertZeroDiffPlan(t, tf)
	})

	t.Run("create with user ingress and egress rules filters system rules cleanly", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		tf.writeMainTF(`
resource "zillaforge_security_group" "user" {
  name        = "sg-user-rules"
  description = "user configured rules"

  ingress_rule {
    protocol    = "tcp"
    port_range  = "22"
    source_cidr = "10.0.0.0/8"
  }

  egress_rule {
    protocol         = "any"
    port_range       = "all"
    destination_cidr = "0.0.0.0/0"
  }
}
`)
		tf.mustRun("apply", "-auto-approve")

		attrs := tf.readState().findAttrs("zillaforge_security_group", "user")
		sgID, _ := attrs["id"].(string)
		if got := ruleSliceLen(t, attrs, "ingress_rule"); got != 1 {
			t.Fatalf("expected 1 ingress_rule in state, got %d", got)
		}
		if got := ruleSliceLen(t, attrs, "egress_rule"); got != 1 {
			t.Fatalf("expected 1 user egress_rule in state, got %d", got)
		}
		egress0 := mustMap(t, mustSlice(t, attrs["egress_rule"])[0])
		if egress0["protocol"] != "any" || egress0["port_range"] != "all" || egress0["destination_cidr"] != "0.0.0.0/0" {
			t.Fatalf("unexpected user egress_rule in state: %#v", egress0)
		}

		api.mu.Lock()
		remoteCount := len(api.securityGroups[sgID].Rules)
		api.mu.Unlock()
		if remoteCount != 4 {
			t.Fatalf("expected 4 remote rules (2 user + 2 system), got %d", remoteCount)
		}

		assertZeroDiffPlan(t, tf)
	})
}

// ---------------------------------------------------------------------------
// (b) Update: add/modify/remove rules (including last user egress_rule),
//     explicit description-only update, and rule-only update with omitted description
// ---------------------------------------------------------------------------

func TestSecurityGroupSystemRulesLoopback_Update(t *testing.T) {
	t.Run("add modify and remove rules including last user egress_rule without deleting system rules", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		// Step 1: initial create with 1 ingress and 1 egress rule
		tf.writeMainTF(`
resource "zillaforge_security_group" "sg" {
  name        = "sg-update-lifecycle"
  description = "v1"

  ingress_rule {
    protocol    = "tcp"
    port_range  = "22"
    source_cidr = "10.0.0.0/8"
  }

  egress_rule {
    protocol         = "any"
    port_range       = "all"
    destination_cidr = "0.0.0.0/0"
  }
}
`)
		tf.mustRun("apply", "-auto-approve")
		sgID, _ := tf.readState().findAttrs("zillaforge_security_group", "sg")["id"].(string)
		sysIDs := sgSystemRuleIDs(api, sgID)

		// Step 2: add ingress + modify egress rule
		api.resetRequests()
		tf.writeMainTF(`
resource "zillaforge_security_group" "sg" {
  name        = "sg-update-lifecycle"
  description = "v1"

  ingress_rule {
    protocol    = "tcp"
    port_range  = "22"
    source_cidr = "10.0.0.0/8"
  }

  ingress_rule {
    protocol    = "tcp"
    port_range  = "443"
    source_cidr = "0.0.0.0/0"
  }

  egress_rule {
    protocol         = "tcp"
    port_range       = "443"
    destination_cidr = "10.0.0.0/8"
  }
}
`)
		tf.mustRun("apply", "-auto-approve")
		assertZeroSystemRuleDeletes(t, api, sgID, sysIDs)
		assertZeroDiffPlan(t, tf)

		// Step 3: remove the last user egress_rule
		api.resetRequests()
		tf.writeMainTF(`
resource "zillaforge_security_group" "sg" {
  name        = "sg-update-lifecycle"
  description = "v1"

  ingress_rule {
    protocol    = "tcp"
    port_range  = "443"
    source_cidr = "0.0.0.0/0"
  }
}
`)
		tf.mustRun("apply", "-auto-approve")
		assertZeroSystemRuleDeletes(t, api, sgID, sysIDs)

		attrs := tf.readState().findAttrs("zillaforge_security_group", "sg")
		if got := ruleSliceLen(t, attrs, "ingress_rule"); got != 1 {
			t.Fatalf("expected 1 ingress_rule after removal, got %d", got)
		}
		if got := ruleSliceLen(t, attrs, "egress_rule"); got != 0 {
			t.Fatalf("expected 0 egress_rule after removing last user egress rule, got %d", got)
		}
		if len(sgSystemRuleIDs(api, sgID)) != 2 {
			t.Fatal("expected both system rules to remain on VPS")
		}
		assertZeroDiffPlan(t, tf)

		// Step 4: explicit description-only update (including clearing with explicit "")
		api.resetRequests()
		tf.writeMainTF(`
resource "zillaforge_security_group" "sg" {
  name        = "sg-update-lifecycle"
  description = "v2 updated"

  ingress_rule {
    protocol    = "tcp"
    port_range  = "443"
    source_cidr = "0.0.0.0/0"
  }
}
`)
		tf.mustRun("apply", "-auto-approve")
		assertZeroSystemRuleDeletes(t, api, sgID, sysIDs)
		if got := api.countRequests(http.MethodPut, "/security_groups/"+sgID); got != 1 {
			t.Fatalf("expected 1 PUT /security_groups/%s for description update, got %d", sgID, got)
		}
		if desc, _ := tf.readState().findAttrs("zillaforge_security_group", "sg")["description"].(string); desc != "v2 updated" {
			t.Fatalf("expected state description 'v2 updated', got %q", desc)
		}
		assertZeroDiffPlan(t, tf)

		// Explicit description = "" clears description
		api.resetRequests()
		tf.writeMainTF(`
resource "zillaforge_security_group" "sg" {
  name        = "sg-update-lifecycle"
  description = ""

  ingress_rule {
    protocol    = "tcp"
    port_range  = "443"
    source_cidr = "0.0.0.0/0"
  }
}
`)
		tf.mustRun("apply", "-auto-approve")
		assertZeroSystemRuleDeletes(t, api, sgID, sysIDs)
		if got := api.countRequests(http.MethodPut, "/security_groups/"+sgID); got != 1 {
			t.Fatalf("expected 1 PUT /security_groups/%s when explicitly setting description=\"\", got %d", sgID, got)
		}
		api.mu.Lock()
		remoteDesc := api.securityGroups[sgID].Description
		api.mu.Unlock()
		if remoteDesc != "" {
			t.Fatalf("expected remote description cleared to \"\", got %q", remoteDesc)
		}
		if stateDesc, _ := tf.readState().findAttrs("zillaforge_security_group", "sg")["description"].(string); stateDesc != "" {
			t.Fatalf("expected state description cleared to \"\", got %q", stateDesc)
		}
	})

	t.Run("rule-only update with omitted description preserves existing non-empty VPS description", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		// Seed SG with non-empty description on VPS and import with HCL omitting description.
		const fixedID = "55555555-5555-4555-8555-555555555501"
		api.mu.Lock()
		sysRules := api.newMockVPSSystemRulesLocked()
		api.securityGroups[fixedID] = &sgmodels.SecurityGroup{
			ID:          fixedID,
			Name:        "sg-preserve-desc",
			Description: "existing remote description",
			ProjectID:   testProjectID,
			Rules: append(sysRules, sgmodels.SecurityGroupRule{
				ID:         api.nextUUID('f'),
				Direction:  sgmodels.DirectionIngress,
				Protocol:   sgmodels.ProtocolTCP,
				PortMin:    22,
				PortMax:    22,
				RemoteCIDR: "10.0.0.0/8",
			}),
			CreatedAt: "2026-01-01T00:00:00Z",
		}
		api.mu.Unlock()
		sysIDs := sgSystemRuleIDs(api, fixedID)

		tf.writeMainTF(`
resource "zillaforge_security_group" "sg" {
  name = "sg-preserve-desc"

  ingress_rule {
    protocol    = "tcp"
    port_range  = "22"
    source_cidr = "10.0.0.0/8"
  }
}
`)
		tf.mustRun("import", "zillaforge_security_group.sg", fixedID)
		assertZeroDiffPlan(t, tf)

		// Now perform a rule-only update while HCL still omits description.
		api.resetRequests()
		tf.writeMainTF(`
resource "zillaforge_security_group" "sg" {
  name = "sg-preserve-desc"

  ingress_rule {
    protocol    = "tcp"
    port_range  = "22"
    source_cidr = "10.0.0.0/8"
  }

  ingress_rule {
    protocol    = "tcp"
    port_range  = "80"
    source_cidr = "0.0.0.0/0"
  }
}
`)
		tf.mustRun("apply", "-auto-approve")

		if got := api.countRequests(http.MethodPut, "/security_groups/"+fixedID); got != 0 {
			t.Fatalf("expected 0 PUT /security_groups/%s calls when description is omitted, got %d", fixedID, got)
		}
		assertZeroSystemRuleDeletes(t, api, fixedID, sysIDs)

		api.mu.Lock()
		remoteDesc := api.securityGroups[fixedID].Description
		api.mu.Unlock()
		if remoteDesc != "existing remote description" {
			t.Fatalf("expected remote description preserved, got %q", remoteDesc)
		}
		if stateDesc, _ := tf.readState().findAttrs("zillaforge_security_group", "sg")["description"].(string); stateDesc != "existing remote description" {
			t.Fatalf("expected state description preserved, got %q", stateDesc)
		}
		assertZeroDiffPlan(t, tf)
	})
}

// ---------------------------------------------------------------------------
// (c) Update user-rule delete error branches: 404 ignored vs non-404 fail-fast
// ---------------------------------------------------------------------------

func TestSecurityGroupSystemRulesLoopback_UpdateDeleteErrors(t *testing.T) {
	t.Run("ignores confirmed HTTP 404 when a non-system rule vanishes out-of-band during Update", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		tf.writeMainTF(`
resource "zillaforge_security_group" "sg" {
  name = "sg-del-404"

  ingress_rule {
    protocol    = "tcp"
    port_range  = "22"
    source_cidr = "10.0.0.0/8"
  }

  ingress_rule {
    protocol    = "tcp"
    port_range  = "80"
    source_cidr = "0.0.0.0/0"
  }
}
`)
		tf.mustRun("apply", "-auto-approve")
		sgID, _ := tf.readState().findAttrs("zillaforge_security_group", "sg")["id"].(string)
		sysIDs := sgSystemRuleIDs(api, sgID)

		// Find first non-system rule ID to vanish between Update's GET and DELETE.
		var vanishedRuleID string
		api.mu.Lock()
		for _, r := range api.securityGroups[sgID].Rules {
			if !mockIsVPSSystemRule(r) {
				vanishedRuleID = r.ID
				break
			}
		}
		api.mu.Unlock()
		if vanishedRuleID == "" {
			t.Fatal("expected at least one non-system rule")
		}

		api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method == http.MethodDelete && strings.HasSuffix(r.URL.Path, "/security_groups/"+sgID+"/rules/"+vanishedRuleID) {
				// Remove from mock to mirror out-of-band deletion, then return confirmed 404.
				api.mu.Lock()
				sg := api.securityGroups[sgID]
				for i, rule := range sg.Rules {
					if rule.ID == vanishedRuleID {
						sg.Rules = append(sg.Rules[:i], sg.Rules[i+1:]...)
						break
					}
				}
				api.mu.Unlock()
				writeVPSNotFound(w, "security group rule already removed out-of-band")
				return true
			}
			return false
		})

		api.resetRequests()
		tf.writeMainTF(`
resource "zillaforge_security_group" "sg" {
  name = "sg-del-404"

  ingress_rule {
    protocol    = "tcp"
    port_range  = "443"
    source_cidr = "0.0.0.0/0"
  }
}
`)
		tf.mustRun("apply", "-auto-approve")
		api.setOverride(nil)

		assertZeroSystemRuleDeletes(t, api, sgID, sysIDs)
		if got := api.countRequests(http.MethodPost, "/security_groups/"+sgID+"/rules"); got != 1 {
			t.Fatalf("expected 1 recreated rule POST after ignoring 404, got %d", got)
		}
		attrs := tf.readState().findAttrs("zillaforge_security_group", "sg")
		if got := ruleSliceLen(t, attrs, "ingress_rule"); got != 1 {
			t.Fatalf("expected 1 ingress_rule in final state, got %d", got)
		}
		in0 := mustMap(t, mustSlice(t, attrs["ingress_rule"])[0])
		if in0["port_range"] != "443" {
			t.Fatalf("expected port_range 443, got %#v", in0)
		}
		assertZeroDiffPlan(t, tf)
	})

	t.Run("fails fast on non-404 delete error on second non-system rule without calling POST and converges after clearing fault", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		tf.writeMainTF(`
resource "zillaforge_security_group" "sg" {
  name = "sg-del-409"

  ingress_rule {
    protocol    = "tcp"
    port_range  = "22"
    source_cidr = "10.0.0.0/8"
  }

  ingress_rule {
    protocol    = "tcp"
    port_range  = "80"
    source_cidr = "0.0.0.0/0"
  }
}
`)
		tf.mustRun("apply", "-auto-approve")
		sgID, _ := tf.readState().findAttrs("zillaforge_security_group", "sg")["id"].(string)
		sysIDs := sgSystemRuleIDs(api, sgID)

		var userRuleIDs []string
		api.mu.Lock()
		for _, r := range api.securityGroups[sgID].Rules {
			if !mockIsVPSSystemRule(r) {
				userRuleIDs = append(userRuleIDs, r.ID)
			}
		}
		api.mu.Unlock()
		if len(userRuleIDs) != 2 {
			t.Fatalf("expected 2 non-system rules, got %d", len(userRuleIDs))
		}
		firstRuleID := userRuleIDs[0]
		secondRuleID := userRuleIDs[1]

		// Fail deletion of the second non-system rule with HTTP 409 Conflict after first succeeds.
		api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method == http.MethodDelete && strings.HasSuffix(r.URL.Path, "/security_groups/"+sgID+"/rules/"+secondRuleID) {
				writeVPSError(w, http.StatusConflict, 15000009, "injected conflict deleting user rule")
				return true
			}
			return false
		})

		api.resetRequests()
		tf.writeMainTF(`
resource "zillaforge_security_group" "sg" {
  name = "sg-del-409"

  ingress_rule {
    protocol    = "tcp"
    port_range  = "443"
    source_cidr = "0.0.0.0/0"
  }
}
`)
		code, out := tf.run("apply", "-auto-approve")
		if code == 0 {
			t.Fatalf("expected apply to fail on HTTP 409 rule delete, succeeded:\n%s", out)
		}
		if !strings.Contains(out, "Failed to Delete Security Group Rule") {
			t.Fatalf("expected 'Failed to Delete Security Group Rule' diagnostic, got:\n%s", out)
		}
		if got := api.countRequests(http.MethodDelete, "/security_groups/"+sgID+"/rules/"+firstRuleID); got != 1 {
			t.Fatalf("expected first user rule DELETE count=1, got %d", got)
		}
		if got := api.countRequests(http.MethodDelete, "/security_groups/"+sgID+"/rules/"+secondRuleID); got != 1 {
			t.Fatalf("expected second user rule DELETE count=1, got %d", got)
		}
		assertZeroSystemRuleDeletes(t, api, sgID, sysIDs)
		if got := api.countRequests(http.MethodPost, "/security_groups/"+sgID+"/rules"); got != 0 {
			t.Fatalf("expected 0 rule POST calls after delete failure, got %d", got)
		}

		// Clear fault and verify subsequent refresh/apply converges cleanly.
		api.setOverride(nil)
		api.resetRequests()
		tf.mustRun("apply", "-auto-approve")
		assertZeroSystemRuleDeletes(t, api, sgID, sysIDs)

		attrs := tf.readState().findAttrs("zillaforge_security_group", "sg")
		if got := ruleSliceLen(t, attrs, "ingress_rule"); got != 1 {
			t.Fatalf("expected 1 ingress_rule after convergence, got %d", got)
		}
		in0 := mustMap(t, mustSlice(t, attrs["ingress_rule"])[0])
		if in0["port_range"] != "443" {
			t.Fatalf("expected converged port_range 443, got %#v", in0)
		}
		assertZeroDiffPlan(t, tf)
	})
}

// ---------------------------------------------------------------------------
// (d) Import with fixed UUID for interleaved multi-user-rule SG & system-only SG
// ---------------------------------------------------------------------------

func TestSecurityGroupSystemRulesLoopback_Import(t *testing.T) {
	t.Run("import interleaved multi-user-rule SG excludes system rules and yields zero-diff plan", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		const fixedID = "55555555-5555-4555-8555-555555555510"
		api.mu.Lock()
		sysRules := api.newMockVPSSystemRulesLocked()
		api.securityGroups[fixedID] = &sgmodels.SecurityGroup{
			ID:          fixedID,
			Name:        "sg-import-interleaved",
			Description: "imported multi-rule SG",
			ProjectID:   testProjectID,
			Rules: []sgmodels.SecurityGroupRule{
				sysRules[0], // cloud-init
				{
					ID:         api.nextUUID('f'),
					Direction:  sgmodels.DirectionIngress,
					Protocol:   sgmodels.ProtocolTCP,
					PortMin:    22,
					PortMax:    22,
					RemoteCIDR: "10.0.0.0/8",
				},
				{
					ID:         api.nextUUID('f'),
					Direction:  sgmodels.DirectionEgress,
					Protocol:   sgmodels.ProtocolAny,
					PortMin:    0,
					PortMax:    0,
					RemoteCIDR: "0.0.0.0/0",
				},
				sysRules[1], // DHCP
				{
					ID:         api.nextUUID('f'),
					Direction:  sgmodels.DirectionIngress,
					Protocol:   sgmodels.ProtocolTCP,
					PortMin:    443,
					PortMax:    443,
					RemoteCIDR: "0.0.0.0/0",
				},
				{
					ID:         api.nextUUID('f'),
					Direction:  sgmodels.DirectionEgress,
					Protocol:   sgmodels.ProtocolTCP,
					PortMin:    8443,
					PortMax:    8443,
					RemoteCIDR: "10.0.0.0/8",
				},
			},
			CreatedAt: "2026-01-01T00:00:00Z",
		}
		api.mu.Unlock()

		tf.writeMainTF(`
resource "zillaforge_security_group" "imported" {
  name        = "sg-import-interleaved"
  description = "imported multi-rule SG"

  ingress_rule {
    protocol    = "tcp"
    port_range  = "22"
    source_cidr = "10.0.0.0/8"
  }

  ingress_rule {
    protocol    = "tcp"
    port_range  = "443"
    source_cidr = "0.0.0.0/0"
  }

  egress_rule {
    protocol         = "any"
    port_range       = "all"
    destination_cidr = "0.0.0.0/0"
  }

  egress_rule {
    protocol         = "tcp"
    port_range       = "8443"
    destination_cidr = "10.0.0.0/8"
  }
}
`)
		tf.mustRun("import", "zillaforge_security_group.imported", fixedID)

		attrs := tf.readState().findAttrs("zillaforge_security_group", "imported")
		if attrs == nil {
			t.Fatal("expected imported security group in state")
		}
		if got := ruleSliceLen(t, attrs, "ingress_rule"); got != 2 {
			t.Fatalf("expected 2 imported ingress rules, got %d", got)
		}
		if got := ruleSliceLen(t, attrs, "egress_rule"); got != 2 {
			t.Fatalf("expected 2 imported user egress rules (system rules excluded), got %d", got)
		}
		assertZeroDiffPlan(t, tf)
	})

	t.Run("import system-rules-only SG yields empty rules and zero-diff plan", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		const fixedID = "55555555-5555-4555-8555-555555555511"
		api.mu.Lock()
		api.securityGroups[fixedID] = &sgmodels.SecurityGroup{
			ID:          fixedID,
			Name:        "sg-import-sysonly",
			Description: "only system rules",
			ProjectID:   testProjectID,
			Rules:       api.newMockVPSSystemRulesLocked(),
			CreatedAt:   "2026-01-01T00:00:00Z",
		}
		api.mu.Unlock()

		tf.writeMainTF(`
resource "zillaforge_security_group" "sysonly" {
  name        = "sg-import-sysonly"
  description = "only system rules"
}
`)
		tf.mustRun("import", "zillaforge_security_group.sysonly", fixedID)

		attrs := tf.readState().findAttrs("zillaforge_security_group", "sysonly")
		if got := ruleSliceLen(t, attrs, "ingress_rule"); got != 0 {
			t.Fatalf("expected 0 imported ingress rules, got %d", got)
		}
		if got := ruleSliceLen(t, attrs, "egress_rule"); got != 0 {
			t.Fatalf("expected 0 imported egress rules, got %d", got)
		}
		assertZeroDiffPlan(t, tf)
	})
}

// ---------------------------------------------------------------------------
// (e) Refreshing legacy state with system rules + genuine out-of-band user drift
// ---------------------------------------------------------------------------

func TestSecurityGroupSystemRulesLoopback_LegacyStateRefreshAndDrift(t *testing.T) {
	api := newMockVPSAPI(t)
	tf := newTerraformCLI(t, api.server.URL)

	tf.writeMainTF(`
resource "zillaforge_security_group" "sg" {
  name        = "sg-legacy-refresh"
  description = "legacy state test"

  ingress_rule {
    protocol    = "tcp"
    port_range  = "22"
    source_cidr = "10.0.0.0/8"
  }

  egress_rule {
    protocol         = "any"
    port_range       = "all"
    destination_cidr = "0.0.0.0/0"
  }

  egress_rule {
    protocol         = "tcp"
    port_range       = "443"
    destination_cidr = "10.0.0.0/8"
  }
}
`)
	tf.mustRun("apply", "-auto-approve")
	sgID, _ := tf.readState().findAttrs("zillaforge_security_group", "sg")["id"].(string)

	// Reorder mock VPS egress rules so VPS returns user rules B then A (reverse of HCL/state A then B)
	// interleaved with system rules, simulating API reordering during an upgrade refresh.
	api.mu.Lock()
	var sysRules, ingressRules, userEgressRules []sgmodels.SecurityGroupRule
	for _, r := range api.securityGroups[sgID].Rules {
		switch {
		case mockIsVPSSystemRule(r):
			sysRules = append(sysRules, r)
		case r.Direction == sgmodels.DirectionIngress:
			ingressRules = append(ingressRules, r)
		default:
			userEgressRules = append(userEgressRules, r)
		}
	}
	if len(sysRules) != 2 || len(userEgressRules) != 2 {
		api.mu.Unlock()
		t.Fatalf("expected 2 system rules and 2 user egress rules, got sys=%d userEgress=%d", len(sysRules), len(userEgressRules))
	}
	api.securityGroups[sgID].Rules = []sgmodels.SecurityGroupRule{
		sysRules[0],        // cloud-init
		userEgressRules[1], // B: tcp/443 -> 10.0.0.0/8
		sysRules[1],        // DHCP
		userEgressRules[0], // A: any/all -> 0.0.0.0/0
	}
	api.securityGroups[sgID].Rules = append(api.securityGroups[sgID].Rules, ingressRules...)
	api.mu.Unlock()

	// Inject the two VPS system rules into terraform.tfstate interleaved with user rules A then B
	// to simulate a legacy state file created by an older provider version.
	statePath := filepath.Join(tf.workDir, "terraform.tfstate")
	rawBytes, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatalf("read state file: %v", err)
	}
	var rawState map[string]interface{}
	if err := json.Unmarshal(rawBytes, &rawState); err != nil {
		t.Fatalf("unmarshal state: %v", err)
	}
	resources := mustSlice(t, rawState["resources"])
	res0 := mustMap(t, resources[0])
	inst := mustMap(t, mustSlice(t, res0["instances"])[0])
	attrs := mustMap(t, inst["attributes"])
	attrs["egress_rule"] = []interface{}{
		map[string]interface{}{
			"protocol":         "tcp",
			"port_range":       "80",
			"source_cidr":      nil,
			"destination_cidr": "169.254.169.254/32",
		},
		map[string]interface{}{
			"protocol":         "any",
			"port_range":       "all",
			"source_cidr":      nil,
			"destination_cidr": "0.0.0.0/0",
		},
		map[string]interface{}{
			"protocol":         "udp",
			"port_range":       "67-68",
			"source_cidr":      nil,
			"destination_cidr": "0.0.0.0/0",
		},
		map[string]interface{}{
			"protocol":         "tcp",
			"port_range":       "443",
			"source_cidr":      nil,
			"destination_cidr": "10.0.0.0/8",
		},
	}
	patched, err := json.MarshalIndent(rawState, "", "  ")
	if err != nil {
		t.Fatalf("marshal patched state: %v", err)
	}
	if err := os.WriteFile(statePath, patched, 0o600); err != nil {
		t.Fatalf("write patched state: %v", err)
	}

	// Refresh-only must drop both legacy system rules AND preserve user rule order [A, B]
	// despite VPS returning [B, A], yielding a zero-diff plan.
	tf.mustRun("apply", "-refresh-only", "-auto-approve")
	afterRefresh := tf.readState().findAttrs("zillaforge_security_group", "sg")
	if got := ruleSliceLen(t, afterRefresh, "egress_rule"); got != 2 {
		t.Fatalf("expected 2 user egress_rule entries after legacy state refresh, got %d", got)
	}
	refreshedEgress := mustSlice(t, afterRefresh["egress_rule"])
	if e0 := mustMap(t, refreshedEgress[0]); e0["protocol"] != "any" || e0["port_range"] != "all" {
		t.Fatalf("expected first user egress rule preserved as any/all, got %#v", e0)
	}
	if e1 := mustMap(t, refreshedEgress[1]); e1["protocol"] != "tcp" || e1["port_range"] != "443" {
		t.Fatalf("expected second user egress rule preserved as tcp/443, got %#v", e1)
	}
	assertZeroDiffPlan(t, tf)

	// Genuine out-of-band user-rule addition MUST still be detected as drift.
	api.mu.Lock()
	extraRuleID := api.nextUUID('f')
	api.securityGroups[sgID].Rules = append(api.securityGroups[sgID].Rules, sgmodels.SecurityGroupRule{
		ID:         extraRuleID,
		Direction:  sgmodels.DirectionEgress,
		Protocol:   sgmodels.ProtocolTCP,
		PortMin:    9000,
		PortMax:    9000,
		RemoteCIDR: "10.1.0.0/16",
	})
	api.mu.Unlock()

	code, out := tf.run("plan", "-detailed-exitcode")
	if code != 2 {
		t.Fatalf("expected drift exit code 2 after out-of-band user rule addition, got %d:\n%s", code, out)
	}

	// Remove the extra rule AND the user egress rule out-of-band: deletion drift MUST also be detected.
	api.mu.Lock()
	kept := make([]sgmodels.SecurityGroupRule, 0, len(api.securityGroups[sgID].Rules))
	for _, r := range api.securityGroups[sgID].Rules {
		if r.Direction == sgmodels.DirectionEgress && !mockIsVPSSystemRule(r) {
			continue
		}
		kept = append(kept, r)
	}
	api.securityGroups[sgID].Rules = kept
	api.mu.Unlock()

	code, out = tf.run("plan", "-detailed-exitcode")
	if code != 2 {
		t.Fatalf("expected drift exit code 2 after out-of-band user rule deletion, got %d:\n%s", code, out)
	}
}

// ---------------------------------------------------------------------------
// (f) ValidateConfig rejection + apply-time guard on Create and Update
// ---------------------------------------------------------------------------

func TestSecurityGroupSystemRulesLoopback_ValidationAndApplyTimeGuard(t *testing.T) {
	t.Run("ValidateConfig rejects exact and normalized system egress rules", func(t *testing.T) {
		cases := []struct {
			name            string
			protocol        string
			portRange       string
			destinationCIDR string
			wantSubstring   string
		}{
			{
				name:            "cloud-init exact",
				protocol:        "tcp",
				portRange:       "80",
				destinationCIDR: "169.254.169.254/32",
				wantSubstring:   "cloud-init metadata",
			},
			{
				name:            "cloud-init uppercase TCP and 80-80",
				protocol:        "TCP",
				portRange:       "80-80",
				destinationCIDR: "169.254.169.254/32",
				wantSubstring:   "cloud-init metadata",
			},
			{
				name:            "DHCP exact",
				protocol:        "udp",
				portRange:       "67-68",
				destinationCIDR: "0.0.0.0/0",
				wantSubstring:   "DHCP",
			},
			{
				name:            "DHCP uppercase UDP and host bits 192.0.2.7/0",
				protocol:        "UDP",
				portRange:       "67-68",
				destinationCIDR: "192.0.2.7/0",
				wantSubstring:   "DHCP",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				api := newMockVPSAPI(t)
				tf := newTerraformCLI(t, api.server.URL)

				tf.writeMainTF(fmt.Sprintf(`
resource "zillaforge_security_group" "invalid" {
  name = "sg-invalid-sysrule"

  egress_rule {
    protocol         = %q
    port_range       = %q
    destination_cidr = %q
  }
}
`, tc.protocol, tc.portRange, tc.destinationCIDR))

				code, out := tf.run("validate")
				if code == 0 {
					t.Fatalf("expected terraform validate to fail for %s, succeeded:\n%s", tc.name, out)
				}
				if !strings.Contains(out, tc.wantSubstring) || !strings.Contains(out, "egress_rule") {
					t.Fatalf("expected actionable diagnostic containing %q and 'egress_rule', got:\n%s", tc.wantSubstring, out)
				}
			})
		}
	})

	t.Run("ValidateConfig allows overlapping non-system rules including ingress and IPv4-mapped IPv6", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		tf.writeMainTF(`
resource "zillaforge_security_group" "allowed" {
  name = "sg-allowed-overlap"

  ingress_rule {
    protocol    = "tcp"
    port_range  = "80"
    source_cidr = "169.254.169.254/32"
  }

  ingress_rule {
    protocol    = "udp"
    port_range  = "67-68"
    source_cidr = "0.0.0.0/0"
  }

  egress_rule {
    protocol         = "any"
    port_range       = "all"
    destination_cidr = "0.0.0.0/0"
  }

  egress_rule {
    protocol         = "tcp"
    port_range       = "80"
    destination_cidr = "0.0.0.0/0"
  }

  egress_rule {
    protocol         = "udp"
    port_range       = "67"
    destination_cidr = "0.0.0.0/0"
  }

  egress_rule {
    protocol         = "tcp"
    port_range       = "80"
    destination_cidr = "::ffff:169.254.169.254/128"
  }
}
`)
		tf.mustRun("validate")
	})

	t.Run("apply-time guard rejects unknown-until-apply system rule on Create without POST /security_groups", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		tf.writeMainTF(`
resource "zillaforge_floating_ip" "trigger" {
  name = "sg-create-guard-fip"
}

resource "zillaforge_security_group" "late_create" {
  name = "sg-late-create"

  egress_rule {
    protocol         = "TCP"
    port_range       = "80-80"
    destination_cidr = zillaforge_floating_ip.trigger.id != "" ? "169.254.169.254/32" : "10.0.0.0/8"
  }
}
`)
		// ValidateConfig must safely defer unknown destination_cidr without error.
		tf.mustRun("validate")

		code, out := tf.run("apply", "-auto-approve")
		if code == 0 {
			t.Fatalf("expected apply-time guard to fail Create, succeeded:\n%s", out)
		}
		if !strings.Contains(out, "cloud-init metadata") {
			t.Fatalf("expected cloud-init metadata diagnostic on apply, got:\n%s", out)
		}
		if got := api.countRequests(http.MethodPost, "/security_groups"); got != 0 {
			t.Fatalf("expected 0 POST /security_groups calls when Create preflight rejects, got %d", got)
		}
		if tf.readState().findAttrs("zillaforge_security_group", "late_create") != nil {
			t.Fatal("expected failed security group not to exist in state")
		}
	})

	t.Run("apply-time guard rejects unknown-until-apply system rule on Update before any PUT DELETE or POST", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		// Step 1: create target SG with existing description and user rules.
		tf.writeMainTF(`
resource "zillaforge_security_group" "target" {
  name        = "sg-late-update"
  description = "original description"

  ingress_rule {
    protocol    = "tcp"
    port_range  = "22"
    source_cidr = "10.0.0.0/8"
  }

  egress_rule {
    protocol         = "any"
    port_range       = "all"
    destination_cidr = "0.0.0.0/0"
  }
}
`)
		tf.mustRun("apply", "-auto-approve")
		sgID, _ := tf.readState().findAttrs("zillaforge_security_group", "target")["id"].(string)

		// Step 2: attempt simultaneous description change + late-resolved DHCP system egress rule.
		api.resetRequests()
		tf.writeMainTF(`
resource "zillaforge_floating_ip" "trigger" {
  name = "sg-update-guard-fip"
}

resource "zillaforge_security_group" "target" {
  name        = "sg-late-update"
  description = "mutated description that must not be sent"

  ingress_rule {
    protocol    = "tcp"
    port_range  = "22"
    source_cidr = "10.0.0.0/8"
  }

  egress_rule {
    protocol         = "UDP"
    port_range       = "67-68"
    destination_cidr = zillaforge_floating_ip.trigger.id != "" ? "192.0.2.7/0" : "10.0.0.0/8"
  }
}
`)
		// ValidateConfig must safely defer unknown destination_cidr.
		tf.mustRun("validate")

		code, out := tf.run("apply", "-auto-approve")
		if code == 0 {
			t.Fatalf("expected apply-time guard to fail Update, succeeded:\n%s", out)
		}
		if !strings.Contains(out, "DHCP") {
			t.Fatalf("expected DHCP diagnostic on apply, got:\n%s", out)
		}

		// Assert zero PUT / DELETE / POST calls on target SG.
		if got := api.countRequests(http.MethodPut, "/security_groups/"+sgID); got != 0 {
			t.Fatalf("expected 0 PUT /security_groups/%s calls on preflight rejection, got %d", sgID, got)
		}
		if got := api.countRequestsContaining(http.MethodDelete, "/security_groups/"+sgID+"/rules/"); got != 0 {
			t.Fatalf("expected 0 rule DELETE calls on target SG %s, got %d", sgID, got)
		}
		if got := api.countRequests(http.MethodPost, "/security_groups/"+sgID+"/rules"); got != 0 {
			t.Fatalf("expected 0 rule POST calls on target SG %s, got %d", sgID, got)
		}

		// Assert remote VPS SG and prior Terraform state remain completely intact.
		api.mu.Lock()
		remoteSG := api.securityGroups[sgID]
		remoteDesc := remoteSG.Description
		remoteRuleCount := len(remoteSG.Rules)
		api.mu.Unlock()
		if remoteDesc != "original description" {
			t.Fatalf("expected remote description intact, got %q", remoteDesc)
		}
		if remoteRuleCount != 4 {
			t.Fatalf("expected 4 remote rules intact (2 system + 2 user), got %d", remoteRuleCount)
		}

		attrs := tf.readState().findAttrs("zillaforge_security_group", "target")
		if desc, _ := attrs["description"].(string); desc != "original description" {
			t.Fatalf("expected prior state description intact, got %q", desc)
		}
		if got := ruleSliceLen(t, attrs, "ingress_rule"); got != 1 {
			t.Fatalf("expected prior state ingress_rule intact (1), got %d", got)
		}
		if got := ruleSliceLen(t, attrs, "egress_rule"); got != 1 {
			t.Fatalf("expected prior state egress_rule intact (1), got %d", got)
		}
	})
}

// ---------------------------------------------------------------------------
// Data source vs resource comparison (id and name/detail-list paths)
// ---------------------------------------------------------------------------

func TestSecurityGroupSystemRulesLoopback_DataSourceVsResource(t *testing.T) {
	api := newMockVPSAPI(t)
	tf := newTerraformCLI(t, api.server.URL)

	tf.writeMainTF(`
resource "zillaforge_security_group" "sg" {
  name        = "sg-datasource-compare"
  description = "compare resource vs data source rules"

  ingress_rule {
    protocol    = "tcp"
    port_range  = "80-443"
    source_cidr = "0.0.0.0/0"
  }

  ingress_rule {
    protocol    = "tcp"
    port_range  = "22"
    source_cidr = "10.0.0.0/8"
  }

  egress_rule {
    protocol         = "any"
    port_range       = "all"
    destination_cidr = "0.0.0.0/0"
  }
}

data "zillaforge_security_groups" "by_id" {
  id = zillaforge_security_group.sg.id
}

data "zillaforge_security_groups" "by_name" {
  name       = zillaforge_security_group.sg.name
  depends_on = [zillaforge_security_group.sg]
}
`)
	tf.mustRun("apply", "-auto-approve")

	st := tf.readState()

	// Managed resource state must contain ONLY user-configured rules.
	resAttrs := st.findAttrs("zillaforge_security_group", "sg")
	if resAttrs == nil {
		t.Fatal("expected managed security group in state")
	}
	if got := ruleSliceLen(t, resAttrs, "ingress_rule"); got != 2 {
		t.Fatalf("expected 2 user ingress rules in resource state, got %d", got)
	}
	if got := ruleSliceLen(t, resAttrs, "egress_rule"); got != 1 {
		t.Fatalf("expected 1 user egress rule in resource state (system rules filtered), got %d", got)
	}

	// Verify both GET /security_groups/{id} and GET /security_groups?detail=true paths were exercised.
	if got := api.countRequests(http.MethodGet, "/security_groups"); got < 1 {
		t.Fatalf("expected GET /security_groups list call for name query, got %d", got)
	}

	// Both data source queries (by_id and by_name) must return all rules (user + 2 system rules)
	// in deterministic sorted order despite unsorted mock responses.
	wantIngress := []struct {
		protocol string
		ports    string
		cidr     string
	}{
		{"tcp", "22", "10.0.0.0/8"},
		{"tcp", "80-443", "0.0.0.0/0"},
	}
	wantEgress := []struct {
		protocol string
		ports    string
		cidr     string
	}{
		{"any", "all", "0.0.0.0/0"},
		{"udp", "67-68", "0.0.0.0/0"},
		{"tcp", "80", "169.254.169.254/32"},
	}

	for _, dsName := range []string{"by_id", "by_name"} {
		dsAttrs := st.findDataAttrs("zillaforge_security_groups", dsName)
		if dsAttrs == nil {
			t.Fatalf("expected data.zillaforge_security_groups.%s in state", dsName)
		}
		groups, ok := dsAttrs["security_groups"].([]interface{})
		if !ok || len(groups) != 1 {
			t.Fatalf("data.%s: expected 1 security group, got %#v", dsName, dsAttrs["security_groups"])
		}
		sgMap := mustMap(t, groups[0])

		ingressSlice := mustSlice(t, sgMap["ingress_rule"])
		if len(ingressSlice) != len(wantIngress) {
			t.Fatalf("data.%s: expected %d ingress rules, got %d", dsName, len(wantIngress), len(ingressSlice))
		}
		for i, want := range wantIngress {
			r := mustMap(t, ingressSlice[i])
			if r["protocol"] != want.protocol || r["port_range"] != want.ports || r["source_cidr"] != want.cidr || r["destination_cidr"] != nil {
				t.Fatalf("data.%s ingress[%d] = %#v, want %+v", dsName, i, r, want)
			}
		}

		egressSlice := mustSlice(t, sgMap["egress_rule"])
		if len(egressSlice) != len(wantEgress) {
			t.Fatalf("data.%s: expected %d egress rules (user + DHCP + cloud-init), got %d: %#v", dsName, len(wantEgress), len(egressSlice), egressSlice)
		}
		for i, want := range wantEgress {
			r := mustMap(t, egressSlice[i])
			if r["protocol"] != want.protocol || r["port_range"] != want.ports || r["destination_cidr"] != want.cidr || r["source_cidr"] != nil {
				t.Fatalf("data.%s egress[%d] = %#v, want %+v", dsName, i, r, want)
			}
		}
	}

	assertZeroDiffPlan(t, tf)
}
