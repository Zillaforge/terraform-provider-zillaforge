// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package resource_test

import (
	"net/http"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	volumesmodels "github.com/Zillaforge/cloud-sdk/models/vps/volumes"
	vpscommon "github.com/Zillaforge/cloud-sdk/models/vps/common"
	"github.com/Zillaforge/terraform-provider-zillaforge/internal/provider"
	"github.com/Zillaforge/terraform-provider-zillaforge/internal/vps/helper"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

func TestVolumeLoopback_CreateReadImport(t *testing.T) {
	t.Run("create volume and verify zero-diff plan", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		tf.writeMainTF(`
resource "zillaforge_volume" "vol" {
  name        = "data-vol"
  description = "app data"
  type        = "SSD"
  size        = 20
}
`)
		tf.mustRun("apply", "-auto-approve")

		attrs := tf.readState().findAttrs("zillaforge_volume", "vol")
		if attrs == nil {
			t.Fatal("expected volume in state")
		}
		if attrs["id"] == "" {
			t.Fatal("expected non-empty volume id")
		}
		if attrs["name"] != "data-vol" || attrs["description"] != "app data" || attrs["type"] != "SSD" {
			t.Fatalf("unexpected volume attrs: %#v", attrs)
		}
		if size, ok := attrs["size"].(float64); !ok || int(size) != 20 {
			t.Fatalf("size = %#v, want 20", attrs["size"])
		}
		if attrs["status"] != "available" {
			t.Fatalf("status = %#v, want available", attrs["status"])
		}
		if attrs["created_at"] != "2026-01-01T00:00:00Z" {
			t.Fatalf("created_at = %#v, want 2026-01-01T00:00:00Z", attrs["created_at"])
		}

		assertZeroDiffPlan(t, tf)
	})

	t.Run("literal invalid values are rejected with no mutation sent", func(t *testing.T) {
		cases := []struct {
			name string
			hcl  string
		}{
			{
				name: "size_0",
				hcl: `resource "zillaforge_volume" "v" {
  name = "v"
  type = "SSD"
  size = 0
}`,
			},
			{
				name: "size_2147483648",
				hcl: `resource "zillaforge_volume" "v" {
  name = "v"
  type = "SSD"
  size = 2147483648
}`,
			},
			{
				name: "size_4294967297",
				hcl: `resource "zillaforge_volume" "v" {
  name = "v"
  type = "SSD"
  size = 4294967297
}`,
			},
			{
				name: "empty_name",
				hcl: `resource "zillaforge_volume" "v" {
  name = ""
  type = "SSD"
  size = 10
}`,
			},
			{
				name: "empty_type",
				hcl: `resource "zillaforge_volume" "v" {
  name = "v"
  type = ""
  size = 10
}`,
			},
			{
				name: "empty_description",
				hcl: `resource "zillaforge_volume" "v" {
  name        = "v"
  description = ""
  type        = "SSD"
  size        = 10
}`,
			},
			{
				name: "invalid_timeout",
				hcl: `resource "zillaforge_volume" "v" {
  name = "v"
  type = "SSD"
  size = 10
  timeouts {
    create = "0s"
  }
}`,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				api := newMockVPSAPI(t)
				tf := newTerraformCLI(t, api.server.URL)
				tf.writeMainTF(tc.hcl)

				code, out := tf.run("apply", "-auto-approve")
				if code == 0 {
					t.Fatalf("expected apply error for %s, succeeded:\n%s", tc.name, out)
				}
				if got := api.countRequests(http.MethodPost, "/volumes"); got != 0 {
					t.Fatalf("expected 0 POST /volumes requests for %s, got %d", tc.name, got)
				}
			})
		}
	})

	t.Run("unknown invalid values resolved during apply are rejected with no mutation sent", func(t *testing.T) {
		cases := []struct {
			name string
			hcl  string
		}{
			{
				name: "unknown_size_0",
				hcl: `
resource "zillaforge_floating_ip" "seed" { name = "seed" }
resource "zillaforge_volume" "v" {
  name = "v"
  type = "SSD"
  size = length(zillaforge_floating_ip.seed.id) - length(zillaforge_floating_ip.seed.id)
}`,
			},
			{
				name: "unknown_size_2147483648",
				hcl: `
resource "zillaforge_floating_ip" "seed" { name = "seed" }
resource "zillaforge_volume" "v" {
  name = "v"
  type = "SSD"
  size = 2147483648 + length(zillaforge_floating_ip.seed.id) - length(zillaforge_floating_ip.seed.id)
}`,
			},
			{
				name: "unknown_size_4294967297",
				hcl: `
resource "zillaforge_floating_ip" "seed" { name = "seed" }
resource "zillaforge_volume" "v" {
  name = "v"
  type = "SSD"
  size = 4294967297 + length(zillaforge_floating_ip.seed.id) - length(zillaforge_floating_ip.seed.id)
}`,
			},
			{
				name: "unknown_empty_name",
				hcl: `
resource "zillaforge_floating_ip" "seed" { name = "seed" }
resource "zillaforge_volume" "v" {
  name = replace(zillaforge_floating_ip.seed.id, zillaforge_floating_ip.seed.id, "")
  type = "SSD"
  size = 10
}`,
			},
			{
				name: "unknown_empty_type",
				hcl: `
resource "zillaforge_floating_ip" "seed" { name = "seed" }
resource "zillaforge_volume" "v" {
  name = "v"
  type = replace(zillaforge_floating_ip.seed.id, zillaforge_floating_ip.seed.id, "")
  size = 10
}`,
			},
			{
				name: "unknown_empty_description",
				hcl: `
resource "zillaforge_floating_ip" "seed" { name = "seed" }
resource "zillaforge_volume" "v" {
  name        = "v"
  description = replace(zillaforge_floating_ip.seed.id, zillaforge_floating_ip.seed.id, "")
  type        = "SSD"
  size        = 10
}`,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				api := newMockVPSAPI(t)
				tf := newTerraformCLI(t, api.server.URL)
				tf.writeMainTF(tc.hcl)

				code, out := tf.run("apply", "-auto-approve")
				if code == 0 {
					t.Fatalf("expected apply error for %s, succeeded:\n%s", tc.name, out)
				}
				if got := api.countRequests(http.MethodPost, "/volumes"); got != 0 {
					t.Fatalf("expected 0 POST /volumes requests for %s, got %d", tc.name, got)
				}
			})
		}
	})

	t.Run("wait failure after create leaves tainted volume that destroy removes", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		api.mu.Lock()
		api.volumeCreateDelayPolls = 1
		api.mu.Unlock()

		var getSeen atomic.Bool
		api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/volumes/") && !getSeen.Swap(true) {
				api.mu.Lock()
				for _, v := range api.volumes {
					v.Status = "ERROR"
					v.StatusReason = "backend allocation failed"
				}
				api.mu.Unlock()
			}
			return false
		})

		tf.writeMainTF(`
resource "zillaforge_volume" "vol" {
  name = "tainted-vol"
  type = "SSD"
  size = 10
}
`)
		code, out := tf.run("apply", "-auto-approve")
		if code == 0 {
			t.Fatalf("expected create wait error, succeeded:\n%s", out)
		}
		if !strings.Contains(out, "backend allocation failed") {
			t.Fatalf("expected status reason in output:\n%s", out)
		}

		insts := tf.readState().findInstances("zillaforge_volume", "vol")
		if len(insts) != 1 || insts[0].Status != "tainted" {
			t.Fatalf("expected 1 tainted volume instance in state, got %+v", insts)
		}
		volID, _ := insts[0].Attributes["id"].(string)
		if volID == "" || !strings.Contains(out, volID) {
			t.Fatalf("expected volume ID %q in state and error output:\n%s", volID, out)
		}

		api.setOverride(nil)
		tf.mustRun("destroy", "-auto-approve")
		if got := tf.readState().resourceCount(); got != 0 {
			t.Fatalf("expected empty state after destroy, got %d resources", got)
		}
		api.mu.Lock()
		_, stillThere := api.volumes[volID]
		api.mu.Unlock()
		if stillThere {
			t.Fatalf("expected tainted volume %s deleted from mock API", volID)
		}
	})

	t.Run("refresh handles 404, DELETED, DELETING, ERROR, and non-404 errors", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		tf.writeMainTF(`
resource "zillaforge_volume" "vol" {
  name = "refresh-vol"
  type = "SSD"
  size = 10
}
`)
		tf.mustRun("apply", "-auto-approve")
		volID, _ := tf.readState().findAttrs("zillaforge_volume", "vol")["id"].(string)

		// DELETING stays in state.
		api.mu.Lock()
		api.volumes[volID].Status = "DELETING"
		api.mu.Unlock()
		tf.mustRun("apply", "-refresh-only", "-auto-approve")
		attrs := tf.readState().findAttrs("zillaforge_volume", "vol")
		if attrs == nil || attrs["status"] != "DELETING" {
			t.Fatalf("expected DELETING volume to remain in state, got %#v", attrs)
		}

		// ERROR stays in state.
		api.mu.Lock()
		api.volumes[volID].Status = "ERROR"
		api.mu.Unlock()
		tf.mustRun("apply", "-refresh-only", "-auto-approve")
		attrs = tf.readState().findAttrs("zillaforge_volume", "vol")
		if attrs == nil || attrs["status"] != "ERROR" {
			t.Fatalf("expected ERROR volume to remain in state, got %#v", attrs)
		}

		// Non-404 error (401) returns error and preserves state.
		api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/volumes/"+volID) {
				writeVPSError(w, http.StatusUnauthorized, 0, "unauthorized")
				return true
			}
			return false
		})
		code, _ := tf.run("apply", "-refresh-only", "-auto-approve")
		if code == 0 {
			t.Fatal("expected refresh error on 401")
		}
		if tf.readState().findAttrs("zillaforge_volume", "vol") == nil {
			t.Fatal("expected state preserved after 401")
		}

		// Mismatched ID returns error and preserves state.
		api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/volumes/"+volID) {
				writeJSON(w, http.StatusOK, &volumesmodels.Volume{ID: "wrong-id", Name: "wrong", Type: "SSD", Size: 10, Status: "available"})
				return true
			}
			return false
		})
		code, _ = tf.run("apply", "-refresh-only", "-auto-approve")
		if code == 0 {
			t.Fatal("expected refresh error on mismatched volume ID")
		}
		if tf.readState().findAttrs("zillaforge_volume", "vol") == nil {
			t.Fatal("expected state preserved after mismatched ID")
		}
		api.setOverride(nil)

		// DELETED removes from state without error.
		api.mu.Lock()
		api.volumes[volID].Status = "DELETED"
		api.mu.Unlock()
		tf.mustRun("apply", "-refresh-only", "-auto-approve")
		if got := tf.readState().resourceCount(); got != 0 {
			t.Fatalf("expected DELETED volume removed from state, got %d resources", got)
		}

		// Recreate then test HTTP 404 removal.
		tf.mustRun("apply", "-auto-approve")
		volID2, _ := tf.readState().findAttrs("zillaforge_volume", "vol")["id"].(string)
		api.mu.Lock()
		delete(api.volumes, volID2)
		api.mu.Unlock()
		tf.mustRun("apply", "-refresh-only", "-auto-approve")
		if got := tf.readState().resourceCount(); got != 0 {
			t.Fatalf("expected 404 volume removed from state, got %d resources", got)
		}
	})

	t.Run("valid and missing import", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		now := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
		api.mu.Lock()
		volID := api.nextUUID('7')
		api.volumes[volID] = &volumesmodels.Volume{
			ID:          volID,
			Name:        "imported-vol",
			Description: "preexisting",
			Type:        "SSD",
			Size:        30,
			Status:      volumesmodels.VolumeStatusAvailable,
			CreatedAt:   &now,
		}
		api.mu.Unlock()

		tf.writeMainTF(`
resource "zillaforge_volume" "vol" {
  name        = "imported-vol"
  description = "preexisting"
  type        = "SSD"
  size        = 30
}
`)

		// Missing import fails and records nothing.
		code, _ := tf.run("import", "zillaforge_volume.vol", "70000000-0000-4000-8000-999999999999")
		if code == 0 {
			t.Fatal("expected import of missing volume to fail")
		}
		if got := tf.readState().resourceCount(); got != 0 {
			t.Fatalf("expected empty state after failed import, got %d", got)
		}

		// Valid import populates attributes and plans zero diff.
		tf.mustRun("import", "zillaforge_volume.vol", volID)
		attrs := tf.readState().findAttrs("zillaforge_volume", "vol")
		if attrs == nil || attrs["id"] != volID || attrs["created_at"] != "2026-02-03T04:05:06Z" {
			t.Fatalf("unexpected imported attrs: %#v", attrs)
		}
		assertZeroDiffPlan(t, tf)
	})
}

func TestVolumeLoopback_CreatePollingUnitTest(t *testing.T) {
	origInterval := helper.VolumePollInterval
	helper.VolumePollInterval = 10 * time.Millisecond
	t.Cleanup(func() {
		helper.VolumePollInterval = origInterval
	})

	api := newMockVPSAPI(t)
	api.mu.Lock()
	api.volumeCreateDelayPolls = 2
	api.mu.Unlock()

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: providerBlockHCL(api.server.URL) + `
resource "zillaforge_volume" "vol" {
  name = "delayed-create"
  type = "SSD"
  size = 10
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("zillaforge_volume.vol", "name", "delayed-create"),
					resource.TestCheckResourceAttr("zillaforge_volume.vol", "status", "available"),
					resource.TestCheckResourceAttr("zillaforge_volume.vol", "size", "10"),
					resource.TestMatchResourceAttr("zillaforge_volume.vol", "id", regexp.MustCompile(`^[0-9a-f-]+$`)),
				),
			},
		},
	})
}

func TestVolumeLoopback_Update(t *testing.T) {
	t.Run("metadata-only update sends only PUT and no action", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		tf.writeMainTF(`
resource "zillaforge_volume" "vol" {
  name        = "v1"
  description = "desc1"
  type        = "SSD"
  size        = 10
}
`)
		tf.mustRun("apply", "-auto-approve")
		volID, _ := tf.readState().findAttrs("zillaforge_volume", "vol")["id"].(string)
		api.resetRequests()

		tf.writeMainTF(`
resource "zillaforge_volume" "vol" {
  name        = "v2"
  description = "desc2"
  type        = "SSD"
  size        = 10
}
`)
		tf.mustRun("apply", "-auto-approve")

		attrs := tf.readState().findAttrs("zillaforge_volume", "vol")
		if attrs["id"] != volID || attrs["name"] != "v2" || attrs["description"] != "desc2" {
			t.Fatalf("unexpected attrs after metadata update: %#v", attrs)
		}
		if got := api.countRequests(http.MethodPut, "/volumes/"+volID); got != 1 {
			t.Fatalf("PUT count = %d, want 1", got)
		}
		if got := api.countRequests(http.MethodPost, "/volumes/"+volID+"/action"); got != 0 {
			t.Fatalf("action POST count = %d, want 0", got)
		}
		assertZeroDiffPlan(t, tf)
	})

	t.Run("timeout-only change sends no mutation and updates state timeouts", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		tf.writeMainTF(`
resource "zillaforge_volume" "vol" {
  name = "v-timeout"
  type = "SSD"
  size = 10
}
`)
		tf.mustRun("apply", "-auto-approve")
		volID, _ := tf.readState().findAttrs("zillaforge_volume", "vol")["id"].(string)
		api.resetRequests()

		tf.writeMainTF(`
resource "zillaforge_volume" "vol" {
  name = "v-timeout"
  type = "SSD"
  size = 10
  timeouts {
    update = "15m"
    delete = "20m"
  }
}
`)
		tf.mustRun("apply", "-auto-approve")

		if got := api.countRequests(http.MethodPut, "/volumes/"+volID); got != 0 {
			t.Fatalf("PUT count = %d, want 0", got)
		}
		if got := api.countRequests(http.MethodPost, "/volumes/"+volID+"/action"); got != 0 {
			t.Fatalf("action POST count = %d, want 0", got)
		}
		assertZeroDiffPlan(t, tf)
	})

	t.Run("size above target fails showing both sizes and records observed size", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		tf.writeMainTF(`
resource "zillaforge_volume" "vol" {
  name = "v-overshoot"
  type = "SSD"
  size = 10
}
`)
		tf.mustRun("apply", "-auto-approve")
		volID, _ := tf.readState().findAttrs("zillaforge_volume", "vol")["id"].(string)

		// Override extend action so volume settles at 35 GB when 20 GB was requested.
		api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/volumes/"+volID+"/action") {
				api.mu.Lock()
				api.volumes[volID].Size = 35
				api.volumes[volID].Status = volumesmodels.VolumeStatusAvailable
				api.mu.Unlock()
				w.WriteHeader(http.StatusAccepted)
				return true
			}
			return false
		})

		tf.writeMainTF(`
resource "zillaforge_volume" "vol" {
  name = "v-overshoot"
  type = "SSD"
  size = 20
}
`)
		code, out := tf.run("apply", "-auto-approve")
		if code == 0 {
			t.Fatalf("expected apply error when volume settles above target, succeeded:\n%s", out)
		}
		if !strings.Contains(out, "35") || !strings.Contains(out, "20") {
			t.Fatalf("expected error output to show both 35 and 20:\n%s", out)
		}
		attrs := tf.readState().findAttrs("zillaforge_volume", "vol")
		if size, ok := attrs["size"].(float64); !ok || int(size) != 35 {
			t.Fatalf("state size = %#v, want observed size 35", attrs["size"])
		}
	})

	t.Run("rejected in-use extension preserves state and keeps attachment", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		tf.writeMainTF(`
resource "zillaforge_volume" "vol" {
  name = "v-inuse"
  type = "SSD"
  size = 10
}
`)
		tf.mustRun("apply", "-auto-approve")
		volID, _ := tf.readState().findAttrs("zillaforge_volume", "vol")["id"].(string)

		api.mu.Lock()
		api.volumes[volID].Status = volumesmodels.VolumeStatusInUse
		api.volumes[volID].Attachments = []vpscommon.IDName{{ID: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", Name: "srv-1"}}
		api.volumeRejectInUseExtend = true
		api.mu.Unlock()

		tf.writeMainTF(`
resource "zillaforge_volume" "vol" {
  name = "v-inuse"
  type = "SSD"
  size = 20
}
`)
		code, out := tf.run("apply", "-auto-approve")
		if code == 0 {
			t.Fatalf("expected error on rejected in-use extend, succeeded:\n%s", out)
		}
		attrs := tf.readState().findAttrs("zillaforge_volume", "vol")
		if size, ok := attrs["size"].(float64); !ok || int(size) != 10 {
			t.Fatalf("state size = %#v, want 10", attrs["size"])
		}
		api.mu.Lock()
		attCount := len(api.volumes[volID].Attachments)
		api.mu.Unlock()
		if attCount != 1 {
			t.Fatalf("expected volume to keep attachment, got %d attachments", attCount)
		}
	})

	t.Run("partial failure persists updated metadata when extension fails", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		tf.writeMainTF(`
resource "zillaforge_volume" "vol" {
  name = "v-partial-old"
  type = "SSD"
  size = 10
}
`)
		tf.mustRun("apply", "-auto-approve")
		volID, _ := tf.readState().findAttrs("zillaforge_volume", "vol")["id"].(string)

		api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/volumes/"+volID+"/action") {
				writeVPSError(w, http.StatusConflict, 15000009, "extend quota exceeded")
				return true
			}
			return false
		})

		tf.writeMainTF(`
resource "zillaforge_volume" "vol" {
  name = "v-partial-new"
  type = "SSD"
  size = 20
}
`)
		code, _ := tf.run("apply", "-auto-approve")
		if code == 0 {
			t.Fatal("expected extend failure")
		}
		attrs := tf.readState().findAttrs("zillaforge_volume", "vol")
		if attrs["name"] != "v-partial-new" {
			t.Fatalf("expected updated name 'v-partial-new' persisted in state, got %#v", attrs["name"])
		}
		if size, ok := attrs["size"].(float64); !ok || int(size) != 10 {
			t.Fatalf("expected old size 10 persisted in state, got %#v", attrs["size"])
		}

		// Clear failure and re-apply: only extend should run, no PUT needed.
		api.setOverride(nil)
		api.resetRequests()
		tf.mustRun("apply", "-auto-approve")
		if got := api.countRequests(http.MethodPut, "/volumes/"+volID); got != 0 {
			t.Fatalf("expected 0 PUT on retry after partial failure, got %d", got)
		}
		if got := api.countRequests(http.MethodPost, "/volumes/"+volID+"/action"); got != 1 {
			t.Fatalf("expected 1 extend action on retry, got %d", got)
		}
	})

	t.Run("plan rejects shrink, type change, and cleared description", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		tf.writeMainTF(`
resource "zillaforge_volume" "vol" {
  name        = "v-plan-reject"
  description = "keep me"
  type        = "SSD"
  size        = 20
}
`)
		tf.mustRun("apply", "-auto-approve")
		volID, _ := tf.readState().findAttrs("zillaforge_volume", "vol")["id"].(string)
		api.resetRequests()

		// Shrink rejected at plan time.
		tf.writeMainTF(`
resource "zillaforge_volume" "vol" {
  name        = "v-plan-reject"
  description = "keep me"
  type        = "SSD"
  size        = 10
}
`)
		code, out := tf.run("plan")
		if code == 0 || !strings.Contains(out, "20") || !strings.Contains(out, "10") {
			t.Fatalf("expected plan shrink error with both sizes (code=%d):\n%s", code, out)
		}

		// Type change rejected at plan time naming terraform taint and data loss.
		tf.writeMainTF(`
resource "zillaforge_volume" "vol" {
  name        = "v-plan-reject"
  description = "keep me"
  type        = "HDD"
  size        = 20
}
`)
		code, out = tf.run("plan")
		if code == 0 || !strings.Contains(out, "terraform taint") || !strings.Contains(strings.ToLower(out), "data loss") {
			t.Fatalf("expected plan type change error with taint and data loss (code=%d):\n%s", code, out)
		}

		// Cleared description rejected at plan time.
		tf.writeMainTF(`
resource "zillaforge_volume" "vol" {
  name = "v-plan-reject"
  type = "SSD"
  size = 20
}
`)
		code, out = tf.run("plan")
		if code == 0 || !strings.Contains(strings.ToLower(out), "description") {
			t.Fatalf("expected plan description clear error (code=%d):\n%s", code, out)
		}

		if got := api.countRequests(http.MethodPut, "/volumes/"+volID); got != 0 {
			t.Fatalf("expected 0 PUT requests during plan rejections, got %d", got)
		}
	})

	t.Run("unknown unsupported changes combined with rename send no mutation", func(t *testing.T) {
		cases := []struct {
			name        string
			initialDesc string
			updateHCL   string
		}{
			{
				name:        "unknown_empty_description_where_none_was_set",
				initialDesc: "",
				updateHCL: `
resource "zillaforge_floating_ip" "seed" { name = "seed" }
resource "zillaforge_volume" "vol" {
  name        = "renamed"
  description = replace(zillaforge_floating_ip.seed.id, zillaforge_floating_ip.seed.id, "")
  type        = "SSD"
  size        = 20
}`,
			},
			{
				name:        "unknown_null_description_clearing_existing",
				initialDesc: `description = "initial"`,
				updateHCL: `
resource "zillaforge_floating_ip" "seed" { name = "seed" }
resource "zillaforge_volume" "vol" {
  name        = "renamed"
  description = length(zillaforge_floating_ip.seed.id) > 0 ? null : "initial"
  type        = "SSD"
  size        = 20
}`,
			},
			{
				name:        "unknown_type_change",
				initialDesc: "",
				updateHCL: `
resource "zillaforge_floating_ip" "seed" { name = "seed" }
resource "zillaforge_volume" "vol" {
  name = "renamed"
  type = length(zillaforge_floating_ip.seed.id) > 0 ? "HDD" : "SSD"
  size = 20
}`,
			},
			{
				name:        "unknown_size_shrink",
				initialDesc: "",
				updateHCL: `
resource "zillaforge_floating_ip" "seed" { name = "seed" }
resource "zillaforge_volume" "vol" {
  name = "renamed"
  type = "SSD"
  size = length(zillaforge_floating_ip.seed.id) > 0 ? 10 : 20
}`,
			},
			{
				name:        "unknown_size_out_of_range",
				initialDesc: "",
				updateHCL: `
resource "zillaforge_floating_ip" "seed" { name = "seed" }
resource "zillaforge_volume" "vol" {
  name = "renamed"
  type = "SSD"
  size = 2147483648 + length(zillaforge_floating_ip.seed.id) - length(zillaforge_floating_ip.seed.id)
}`,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				api := newMockVPSAPI(t)
				tf := newTerraformCLI(t, api.server.URL)

				tf.writeMainTF(`
resource "zillaforge_volume" "vol" {
  name = "orig"
  ` + tc.initialDesc + `
  type = "SSD"
  size = 20
}
`)
				tf.mustRun("apply", "-auto-approve")
				volID, _ := tf.readState().findAttrs("zillaforge_volume", "vol")["id"].(string)
				api.resetRequests()

				tf.writeMainTF(tc.updateHCL)
				code, out := tf.run("apply", "-auto-approve")
				if code == 0 {
					t.Fatalf("expected apply error for %s, succeeded:\n%s", tc.name, out)
				}
				if got := api.countRequests(http.MethodPut, "/volumes/"+volID); got != 0 {
					t.Fatalf("expected 0 PUT requests for %s, got %d", tc.name, got)
				}
				if got := api.countRequests(http.MethodPost, "/volumes/"+volID+"/action"); got != 0 {
					t.Fatalf("expected 0 action POST requests for %s, got %d", tc.name, got)
				}
				attrs := tf.readState().findAttrs("zillaforge_volume", "vol")
				if attrs["name"] != "orig" {
					t.Fatalf("expected state name preserved as 'orig', got %#v", attrs["name"])
				}
			})
		}
	})
}

func TestVolumeLoopback_UpdateExtendPollingUnitTest(t *testing.T) {
	origInterval := helper.VolumePollInterval
	helper.VolumePollInterval = 10 * time.Millisecond
	t.Cleanup(func() {
		helper.VolumePollInterval = origInterval
	})

	api := newMockVPSAPI(t)
	api.mu.Lock()
	api.volumeExtendStatusDelayPolls = 1
	api.volumeExtendSizeDelayPolls = 3
	api.mu.Unlock()

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: providerBlockHCL(api.server.URL) + `
resource "zillaforge_volume" "vol" {
  name = "delayed-extend"
  type = "SSD"
  size = 10
}
`,
				Check: resource.TestCheckResourceAttr("zillaforge_volume.vol", "size", "10"),
			},
			{
				Config: providerBlockHCL(api.server.URL) + `
resource "zillaforge_volume" "vol" {
  name = "delayed-extend"
  type = "SSD"
  size = 25
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("zillaforge_volume.vol", "size", "25"),
					resource.TestCheckResourceAttr("zillaforge_volume.vol", "status", "available"),
				),
			},
		},
	})
}

func TestVolumeLoopback_Delete(t *testing.T) {
	t.Run("already-missing volume succeeds idempotently", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		tf.writeMainTF(`
resource "zillaforge_volume" "vol" {
  name = "v-gone"
  type = "SSD"
  size = 10
}
`)
		tf.mustRun("apply", "-auto-approve")
		volID, _ := tf.readState().findAttrs("zillaforge_volume", "vol")["id"].(string)

		// Delete out of band, then destroy with -refresh=false so Delete itself hits 404.
		api.mu.Lock()
		delete(api.volumes, volID)
		api.mu.Unlock()

		tf.mustRun("destroy", "-refresh=false", "-auto-approve")
		if got := tf.readState().resourceCount(); got != 0 {
			t.Fatalf("expected empty state after 404 destroy, got %d resources", got)
		}
	})

	t.Run("attached volume fails with no DELETE or detach request", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		tf.writeMainTF(`
resource "zillaforge_volume" "vol" {
  name = "v-attached"
  type = "SSD"
  size = 10
}
`)
		tf.mustRun("apply", "-auto-approve")
		volID, _ := tf.readState().findAttrs("zillaforge_volume", "vol")["id"].(string)

		// Even if status is stale "available", reporting an attachment must refuse delete!
		api.mu.Lock()
		api.volumes[volID].Status = volumesmodels.VolumeStatusAvailable
		api.volumes[volID].Attachments = []vpscommon.IDName{
			{ID: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", Name: "web-01"},
			{ID: "", Name: ""},
		}
		api.mu.Unlock()
		api.resetRequests()

		code, out := tf.run("destroy", "-auto-approve")
		if code == 0 {
			t.Fatalf("expected destroy of attached volume to fail, succeeded:\n%s", out)
		}
		if !strings.Contains(out, "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa") || !strings.Contains(out, "web-01") {
			t.Fatalf("expected error output to name attached server:\n%s", out)
		}
		if got := api.countRequests(http.MethodDelete, "/project/"+testProjectID+"/volumes/"+volID); got != 0 {
			t.Fatalf("expected 0 DELETE /volumes/%s requests, got %d", volID, got)
		}
		if got := api.countRequestsContaining(http.MethodDelete, "/servers/"); got != 0 {
			t.Fatalf("expected 0 detach requests, got %d", got)
		}
		if got := api.countRequests(http.MethodPost, "/volumes/"+volID+"/action"); got != 0 {
			t.Fatalf("expected 0 volume action requests, got %d", got)
		}
		if tf.readState().findAttrs("zillaforge_volume", "vol") == nil {
			t.Fatal("expected attached volume preserved in state")
		}
	})

	t.Run("snapshot 409 preserves state with no snapshot request", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		tf.writeMainTF(`
resource "zillaforge_volume" "vol" {
  name = "v-snaps"
  type = "SSD"
  size = 10
}
`)
		tf.mustRun("apply", "-auto-approve")
		volID, _ := tf.readState().findAttrs("zillaforge_volume", "vol")["id"].(string)

		api.mu.Lock()
		api.volumeHasSnapshots[volID] = true
		api.mu.Unlock()
		api.resetRequests()

		code, out := tf.run("destroy", "-auto-approve")
		if code == 0 {
			t.Fatalf("expected destroy with snapshots to fail, succeeded:\n%s", out)
		}
		if !strings.Contains(strings.ToLower(out), "snapshot") {
			t.Fatalf("expected snapshot error in output:\n%s", out)
		}
		if got := api.countRequestsContaining(http.MethodDelete, "snapshot"); got != 0 {
			t.Fatalf("expected 0 snapshot delete requests, got %d", got)
		}
		if tf.readState().findAttrs("zillaforge_volume", "vol") == nil {
			t.Fatal("expected volume preserved in state after snapshot 409")
		}
	})
}

func TestVolumeLoopback_DeleteWait404UnitTest(t *testing.T) {
	origInterval := helper.VolumePollInterval
	helper.VolumePollInterval = 10 * time.Millisecond
	t.Cleanup(func() {
		helper.VolumePollInterval = origInterval
	})

	api := newMockVPSAPI(t)
	api.mu.Lock()
	api.volumeDeleteDelayPolls = 3
	api.mu.Unlock()

	var volID string
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: providerBlockHCL(api.server.URL) + `
resource "zillaforge_volume" "vol" {
  name = "delayed-delete"
  type = "SSD"
  size = 10
}
`,
				Check: resource.TestCheckResourceAttrWith("zillaforge_volume.vol", "id", func(v string) error {
					volID = v
					return nil
				}),
			},
		},
	})

	if volID == "" {
		t.Fatal("expected volume ID to be captured")
	}
	api.mu.Lock()
	_, stillExists := api.volumes[volID]
	api.mu.Unlock()
	if stillExists {
		t.Fatalf("expected volume %s to be deleted after waiting for 404", volID)
	}
}

func TestVolumeLoopback_ExplicitReplacementTaintWithAttachment(t *testing.T) {
	api := newMockVPSAPI(t)
	tf := newTerraformCLI(t, api.server.URL)

	tf.writeMainTF(basicServerHCL("srv", "taint-srv") + `
resource "zillaforge_volume" "vol" {
  name = "taint-vol"
  type = "SSD"
  size = 10
}
resource "zillaforge_volume_attachment" "att" {
  server_id = zillaforge_server.srv.id
  volume_id = zillaforge_volume.vol.id
}
`)
	tf.mustRun("apply", "-auto-approve")

	st := tf.readState()
	srvID, _ := st.findAttrs("zillaforge_server", "srv")["id"].(string)
	oldVolID, _ := st.findAttrs("zillaforge_volume", "vol")["id"].(string)

	// Change type to HDD.
	tf.writeMainTF(basicServerHCL("srv", "taint-srv") + `
resource "zillaforge_volume" "vol" {
  name = "taint-vol"
  type = "HDD"
  size = 10
}
resource "zillaforge_volume_attachment" "att" {
  server_id = zillaforge_server.srv.id
  volume_id = zillaforge_volume.vol.id
}
`)

	// Without tainting, even -replace is rejected at plan time.
	code, out := tf.run("plan", "-replace=zillaforge_volume.vol")
	if code == 0 || !strings.Contains(out, "terraform taint") {
		t.Fatalf("expected plan -replace to be rejected with taint guidance (code=%d):\n%s", code, out)
	}

	// Explicitly taint the volume, then apply with the new type.
	tf.mustRun("taint", "zillaforge_volume.vol")
	api.resetRequests()

	tf.mustRun("apply", "-auto-approve")

	st2 := tf.readState()
	newVolID, _ := st2.findAttrs("zillaforge_volume", "vol")["id"].(string)
	if newVolID == "" || newVolID == oldVolID {
		t.Fatalf("expected new volume ID different from %q, got %q", oldVolID, newVolID)
	}
	if st2.findAttrs("zillaforge_volume", "vol")["type"] != "HDD" {
		t.Fatalf("expected new volume type HDD, got %#v", st2.findAttrs("zillaforge_volume", "vol")["type"])
	}
	if st2.findAttrs("zillaforge_server", "srv")["id"] != srvID {
		t.Fatal("expected server not replaced")
	}
	if st2.findAttrs("zillaforge_volume_attachment", "att")["id"] != srvID+"/"+newVolID {
		t.Fatalf("expected attachment updated to %s/%s, got %#v", srvID, newVolID, st2.findAttrs("zillaforge_volume_attachment", "att"))
	}

	// Verify strict detach -> delete old volume -> create new volume -> attach new volume ordering.
	reqs := api.snapshotRequests()
	detachIdx, volDelIdx, volCreateIdx, attachIdx := -1, -1, -1, -1
	for i, r := range reqs {
		if r.Method == http.MethodDelete && strings.HasSuffix(r.Path, "/servers/"+srvID+"/volumes/"+oldVolID) && detachIdx == -1 {
			detachIdx = i
		}
		if r.Method == http.MethodDelete && strings.HasSuffix(r.Path, "/project/"+testProjectID+"/volumes/"+oldVolID) && volDelIdx == -1 {
			volDelIdx = i
		}
		if r.Method == http.MethodPost && strings.HasSuffix(r.Path, "/project/"+testProjectID+"/volumes") && volCreateIdx == -1 {
			volCreateIdx = i
		}
		if r.Method == http.MethodPost && strings.HasSuffix(r.Path, "/servers/"+srvID+"/volumes/"+newVolID) && attachIdx == -1 {
			attachIdx = i
		}
	}
	if detachIdx == -1 || volDelIdx == -1 || volCreateIdx == -1 || attachIdx == -1 ||
		!(detachIdx < volDelIdx && volDelIdx < volCreateIdx && volCreateIdx < attachIdx) {
		t.Fatalf("unexpected operation order: detach=%d volDel=%d volCreate=%d attach=%d", detachIdx, volDelIdx, volCreateIdx, attachIdx)
	}

	assertZeroDiffPlan(t, tf)
}
