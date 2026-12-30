// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package resource_test

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	vpscommon "github.com/Zillaforge/cloud-sdk/models/vps/common"
	volumesmodels "github.com/Zillaforge/cloud-sdk/models/vps/volumes"
	"github.com/Zillaforge/terraform-provider-zillaforge/internal/provider"
	"github.com/Zillaforge/terraform-provider-zillaforge/internal/vps/helper"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

func (inst tfStateInstance) hasAttachUnobserved(t *testing.T) bool {
	t.Helper()
	priv := inst.decodePrivate(t)
	raw, ok := priv["attach_unobserved"]
	return ok && string(raw) == "true"
}

func basicServerHCL(resName, name string) string {
	return fmt.Sprintf(`
resource "zillaforge_server" %q {
  name      = %q
  flavor_id = %q
  image_id  = %q
  network_attachment {
    network_id         = %q
    primary            = true
    security_group_ids = [%q]
  }
}
`, resName, name, testFlavorID, testImageID, testNetworkID, testSGID)
}

func TestVolumeAttachmentLoopback_CreateReadImport(t *testing.T) {
	t.Run("attach single volume and multiple volumes independently", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		tf.writeMainTF(basicServerHCL("srv", "att-srv") + `
resource "zillaforge_volume" "v1" {
  name = "v1"
  type = "SSD"
  size = 10
}
resource "zillaforge_volume" "v2" {
  name = "v2"
  type = "SSD"
  size = 20
}
resource "zillaforge_volume_attachment" "a1" {
  server_id = zillaforge_server.srv.id
  volume_id = zillaforge_volume.v1.id
}
resource "zillaforge_volume_attachment" "a2" {
  server_id = zillaforge_server.srv.id
  volume_id = zillaforge_volume.v2.id
}
`)
		tf.mustRun("apply", "-auto-approve")

		st := tf.readState()
		srvID, _ := st.findAttrs("zillaforge_server", "srv")["id"].(string)
		v1ID, _ := st.findAttrs("zillaforge_volume", "v1")["id"].(string)
		v2ID, _ := st.findAttrs("zillaforge_volume", "v2")["id"].(string)

		a1 := st.findAttrs("zillaforge_volume_attachment", "a1")
		a2 := st.findAttrs("zillaforge_volume_attachment", "a2")
		if a1 == nil || a1["id"] != srvID+"/"+v1ID {
			t.Fatalf("unexpected a1 attrs: %#v", a1)
		}
		if a2 == nil || a2["id"] != srvID+"/"+v2ID {
			t.Fatalf("unexpected a2 attrs: %#v", a2)
		}
		if insts := st.findInstances("zillaforge_volume_attachment", "a1"); len(insts) != 1 || insts[0].hasAttachUnobserved(t) {
			t.Fatalf("expected attach_unobserved cleared after successful attach, got %+v", insts)
		}

		assertZeroDiffPlan(t, tf)
	})

	t.Run("rejected attach records no state and does not disturb existing attachment", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		tf.writeMainTF(basicServerHCL("srv1", "srv1") + basicServerHCL("srv2", "srv2") + `
resource "zillaforge_volume" "vol" {
  name = "vol"
  type = "SSD"
  size = 10
}
`)
		tf.mustRun("apply", "-auto-approve")
		st := tf.readState()
		srv1ID, _ := st.findAttrs("zillaforge_server", "srv1")["id"].(string)
		volID, _ := st.findAttrs("zillaforge_volume", "vol")["id"].(string)

		// Pre-attach volume to srv1 externally.
		api.mu.Lock()
		api.volumes[volID].Status = volumesmodels.VolumeStatusInUse
		api.volumes[volID].Attachments = []vpscommon.IDName{{ID: srv1ID, Name: "srv1"}}
		api.mu.Unlock()

		// Attempt to attach the same volume to srv2 -> rejected with 409, no state recorded.
		tf.writeMainTF(basicServerHCL("srv1", "srv1") + basicServerHCL("srv2", "srv2") + `
resource "zillaforge_volume" "vol" {
  name = "vol"
  type = "SSD"
  size = 10
}
resource "zillaforge_volume_attachment" "att" {
  server_id = zillaforge_server.srv2.id
  volume_id = zillaforge_volume.vol.id
}
`)
		code, _ := tf.run("apply", "-auto-approve")
		if code == 0 {
			t.Fatal("expected rejected attach to fail")
		}
		if tf.readState().findAttrs("zillaforge_volume_attachment", "att") != nil {
			t.Fatal("expected no attachment recorded in state after rejected attach")
		}
		api.mu.Lock()
		atts := api.volumes[volID].Attachments
		api.mu.Unlock()
		if len(atts) != 1 || atts[0].ID != srv1ID {
			t.Fatalf("expected existing attachment on srv1 undisturbed, got %+v", atts)
		}
	})

	t.Run("wait failure leaves tainted attachment with unobserved marker; refresh keeps absent available and clears marker once seen", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		tf.writeMainTF(basicServerHCL("srv", "srv") + `
resource "zillaforge_volume" "vol" {
  name = "vol"
  type = "SSD"
  size = 10
}
`)
		tf.mustRun("apply", "-auto-approve")
		st := tf.readState()
		srvID, _ := st.findAttrs("zillaforge_server", "srv")["id"].(string)
		volID, _ := st.findAttrs("zillaforge_volume", "vol")["id"].(string)

		// Accept attach POST, but keep volume available with no attachments so wait times out.
		api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/servers/"+srvID+"/volumes/"+volID) {
				w.WriteHeader(http.StatusAccepted)
				return true
			}
			return false
		})

		tf.writeMainTF(basicServerHCL("srv", "srv") + `
resource "zillaforge_volume" "vol" {
  name = "vol"
  type = "SSD"
  size = 10
}
resource "zillaforge_volume_attachment" "att" {
  server_id = zillaforge_server.srv.id
  volume_id = zillaforge_volume.vol.id
  timeouts {
    create = "150ms"
  }
}
`)
		code, out := tf.run("apply", "-auto-approve")
		if code == 0 {
			t.Fatal("expected attach wait timeout")
		}
		if !strings.Contains(out, srvID) || !strings.Contains(out, volID) || !strings.Contains(out, "available") {
			t.Fatalf("expected timeout error to name both IDs and last status:\n%s", out)
		}

		insts := tf.readState().findInstances("zillaforge_volume_attachment", "att")
		if len(insts) != 1 || insts[0].Status != "tainted" {
			t.Fatalf("expected 1 tainted attachment instance, got %+v", insts)
		}
		if !insts[0].hasAttachUnobserved(t) {
			t.Fatal("expected attach_unobserved marker in private state")
		}

		// Refresh while volume is still available and empty -> must KEEP attachment and marker!
		api.setOverride(nil)
		tf.mustRun("apply", "-refresh-only", "-auto-approve")
		insts = tf.readState().findInstances("zillaforge_volume_attachment", "att")
		if len(insts) != 1 || !insts[0].hasAttachUnobserved(t) {
			t.Fatalf("expected never-observed attachment and marker kept on refresh, got %+v", insts)
		}

		// Once volume lists the pair (even in transitional "attaching" status), refresh clears marker!
		api.mu.Lock()
		api.volumes[volID].Status = "attaching"
		api.volumes[volID].Attachments = []vpscommon.IDName{{ID: srvID, Name: "srv"}}
		api.mu.Unlock()
		tf.mustRun("apply", "-refresh-only", "-auto-approve")
		insts = tf.readState().findInstances("zillaforge_volume_attachment", "att")
		if len(insts) != 1 || insts[0].hasAttachUnobserved(t) {
			t.Fatalf("expected attachment kept and attach_unobserved marker cleared once seen, got %+v", insts)
		}

		// Now that it was observed, disappearing to available removes it on refresh!
		api.mu.Lock()
		api.volumes[volID].Status = volumesmodels.VolumeStatusAvailable
		api.volumes[volID].Attachments = nil
		api.mu.Unlock()
		tf.mustRun("apply", "-refresh-only", "-auto-approve")
		if tf.readState().findAttrs("zillaforge_volume_attachment", "att") != nil {
			t.Fatal("expected observed attachment that became available/empty to be removed on refresh")
		}
	})

	t.Run("refresh handles detached/moved/deleted drift, undetermined pairs, transitional status, and lookup errors", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		cfg := basicServerHCL("srv", "srv") + `
resource "zillaforge_volume" "vol" {
  name = "vol"
  type = "SSD"
  size = 10
}
resource "zillaforge_volume_attachment" "att" {
  server_id = zillaforge_server.srv.id
  volume_id = zillaforge_volume.vol.id
}
`
		tf.writeMainTF(cfg)
		tf.mustRun("apply", "-auto-approve")
		st := tf.readState()
		srvID, _ := st.findAttrs("zillaforge_server", "srv")["id"].(string)
		volID, _ := st.findAttrs("zillaforge_volume", "vol")["id"].(string)

		// Undetermined: empty server ID in attachments -> stays in state.
		api.mu.Lock()
		api.volumes[volID].Status = volumesmodels.VolumeStatusAvailable
		api.volumes[volID].Attachments = []vpscommon.IDName{{ID: "", Name: ""}}
		api.mu.Unlock()
		tf.mustRun("apply", "-refresh-only", "-auto-approve")
		if tf.readState().findAttrs("zillaforge_volume_attachment", "att") == nil {
			t.Fatal("expected undetermined (empty server ID) attachment to stay in state")
		}

		// Transitional: detaching with nothing listed -> undetermined -> stays in state.
		api.mu.Lock()
		api.volumes[volID].Status = volumesmodels.VolumeStatusDetaching
		api.volumes[volID].Attachments = nil
		api.mu.Unlock()
		tf.mustRun("apply", "-refresh-only", "-auto-approve")
		if tf.readState().findAttrs("zillaforge_volume_attachment", "att") == nil {
			t.Fatal("expected transitional detaching attachment to stay in state")
		}

		// Lookup error (401) -> fails and preserves state.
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
		if tf.readState().findAttrs("zillaforge_volume_attachment", "att") == nil {
			t.Fatal("expected attachment preserved on 401")
		}
		api.setOverride(nil)

		// Moved to another server -> detached -> removed from state!
		api.mu.Lock()
		api.volumes[volID].Status = volumesmodels.VolumeStatusInUse
		api.volumes[volID].Attachments = []vpscommon.IDName{{ID: "99999999-9999-4999-8999-999999999999", Name: "other"}}
		api.mu.Unlock()
		tf.mustRun("apply", "-refresh-only", "-auto-approve")
		if tf.readState().findAttrs("zillaforge_volume_attachment", "att") != nil {
			t.Fatal("expected moved attachment removed from state")
		}

		// Re-attach, then delete volume externally (404) -> attachment removed from state!
		api.mu.Lock()
		api.volumes[volID].Status = volumesmodels.VolumeStatusAvailable
		api.volumes[volID].Attachments = nil
		api.mu.Unlock()
		tf.mustRun("apply", "-auto-approve")
		if tf.readState().findAttrs("zillaforge_volume_attachment", "att") == nil {
			t.Fatal("expected re-attached attachment in state")
		}
		_ = srvID
		api.mu.Lock()
		delete(api.volumes, volID)
		api.mu.Unlock()
		tf.mustRun("apply", "-refresh-only", "-auto-approve")
		if tf.readState().findAttrs("zillaforge_volume_attachment", "att") != nil {
			t.Fatal("expected attachment removed when volume returns 404")
		}
	})

	t.Run("valid, malformed, unattached, and system-disk (404 volume) import", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		tf.writeMainTF(basicServerHCL("srv", "srv") + `
resource "zillaforge_volume" "vol" {
  name = "vol"
  type = "SSD"
  size = 10
}
`)
		tf.mustRun("apply", "-auto-approve")
		st := tf.readState()
		srvID, _ := st.findAttrs("zillaforge_server", "srv")["id"].(string)
		volID, _ := st.findAttrs("zillaforge_volume", "vol")["id"].(string)

		tf.writeMainTF(basicServerHCL("srv", "srv") + `
resource "zillaforge_volume" "vol" {
  name = "vol"
  type = "SSD"
  size = 10
}
resource "zillaforge_volume_attachment" "att" {
  server_id = zillaforge_server.srv.id
  volume_id = zillaforge_volume.vol.id
}
`)

		// Malformed import ID fails and records nothing.
		code, _ := tf.run("import", "zillaforge_volume_attachment.att", "not-a-valid-pair")
		if code == 0 {
			t.Fatal("expected malformed import to fail")
		}
		if tf.readState().findAttrs("zillaforge_volume_attachment", "att") != nil {
			t.Fatal("expected nothing recorded for malformed import")
		}

		// Unattached volume fails import and records nothing.
		code, _ = tf.run("import", "zillaforge_volume_attachment.att", srvID+"/"+volID)
		if code == 0 {
			t.Fatal("expected unattached import to fail")
		}
		if tf.readState().findAttrs("zillaforge_volume_attachment", "att") != nil {
			t.Fatal("expected nothing recorded for unattached import")
		}

		// System disk (404 volume) fails import and records nothing.
		code, _ = tf.run("import", "zillaforge_volume_attachment.att", srvID+"/70000000-0000-4000-8000-999999999999")
		if code == 0 {
			t.Fatal("expected system-disk 404 import to fail")
		}
		if tf.readState().findAttrs("zillaforge_volume_attachment", "att") != nil {
			t.Fatal("expected nothing recorded for system-disk import")
		}

		// Attach externally, then valid import succeeds and plans zero diff.
		api.mu.Lock()
		api.volumes[volID].Status = volumesmodels.VolumeStatusInUse
		api.volumes[volID].Attachments = []vpscommon.IDName{{ID: srvID, Name: "srv"}}
		api.mu.Unlock()

		tf.mustRun("import", "zillaforge_volume_attachment.att", srvID+"/"+volID)
		attrs := tf.readState().findAttrs("zillaforge_volume_attachment", "att")
		if attrs == nil || attrs["id"] != srvID+"/"+volID || attrs["server_id"] != srvID || attrs["volume_id"] != volID {
			t.Fatalf("unexpected imported attachment attrs: %#v", attrs)
		}
		assertZeroDiffPlan(t, tf)
	})
}

func TestVolumeAttachmentLoopback_AttachPollingUnitTest(t *testing.T) {
	origInterval := helper.VolumePollInterval
	helper.VolumePollInterval = 10 * time.Millisecond
	t.Cleanup(func() {
		helper.VolumePollInterval = origInterval
	})

	api := newMockVPSAPI(t)
	api.mu.Lock()
	api.volumeAttachVisibilityDelayPolls = 1
	api.volumeAttachStatusDelayPolls = 2
	api.mu.Unlock()

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: providerBlockHCL(api.server.URL) + basicServerHCL("srv", "poll-srv") + `
resource "zillaforge_volume" "vol" {
  name = "poll-vol"
  type = "SSD"
  size = 10
}
resource "zillaforge_volume_attachment" "att" {
  server_id = zillaforge_server.srv.id
  volume_id = zillaforge_volume.vol.id
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("zillaforge_volume_attachment.att", "id"),
					resource.TestCheckResourceAttrPair("zillaforge_volume_attachment.att", "server_id", "zillaforge_server.srv", "id"),
					resource.TestCheckResourceAttrPair("zillaforge_volume_attachment.att", "volume_id", "zillaforge_volume.vol", "id"),
				),
			},
		},
	})
}

type fakeVolumeClock struct {
	mu      sync.Mutex
	now     time.Time
	elapsed time.Duration
}

func newFakeVolumeClock() *fakeVolumeClock {
	return &fakeVolumeClock{now: time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)}
}

func (c *fakeVolumeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeVolumeClock) Sleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.elapsed += d
	c.mu.Unlock()
	return nil
}

func (c *fakeVolumeClock) Elapsed() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.elapsed
}

func (c *fakeVolumeClock) ResetElapsed() {
	c.mu.Lock()
	c.elapsed = 0
	c.mu.Unlock()
}

func TestVolumeAttachmentLoopback_UpdateAndDelete(t *testing.T) {
	t.Run("timeout-only update sends no detach or attach request", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		tf.writeMainTF(basicServerHCL("srv", "srv") + `
resource "zillaforge_volume" "vol" {
  name = "vol"
  type = "SSD"
  size = 10
}
resource "zillaforge_volume_attachment" "att" {
  server_id = zillaforge_server.srv.id
  volume_id = zillaforge_volume.vol.id
}
`)
		tf.mustRun("apply", "-auto-approve")
		api.resetRequests()

		tf.writeMainTF(basicServerHCL("srv", "srv") + `
resource "zillaforge_volume" "vol" {
  name = "vol"
  type = "SSD"
  size = 10
}
resource "zillaforge_volume_attachment" "att" {
  server_id = zillaforge_server.srv.id
  volume_id = zillaforge_volume.vol.id
  timeouts {
    create = "15m"
    delete = "20m"
  }
}
`)
		tf.mustRun("apply", "-auto-approve")

		if got := api.countRequestsContaining(http.MethodPost, "/volumes/"); got != 0 {
			t.Fatalf("expected 0 attach POSTs, got %d", got)
		}
		if got := api.countRequestsContaining(http.MethodDelete, "/volumes/"); got != 0 {
			t.Fatalf("expected 0 detach DELETEs, got %d", got)
		}
		assertZeroDiffPlan(t, tf)
	})

	t.Run("detach only attachment leaves volume and server intact", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		tf.writeMainTF(basicServerHCL("srv", "srv") + `
resource "zillaforge_volume" "vol" {
  name = "vol"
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
		volID, _ := st.findAttrs("zillaforge_volume", "vol")["id"].(string)

		tf.writeMainTF(basicServerHCL("srv", "srv") + `
resource "zillaforge_volume" "vol" {
  name = "vol"
  type = "SSD"
  size = 10
}
`)
		tf.mustRun("apply", "-auto-approve")

		api.mu.Lock()
		_, srvExists := api.servers[srvID]
		vol, volExists := api.volumes[volID]
		volStatus := ""
		volAtts := 0
		if volExists {
			volStatus = string(vol.Status)
			volAtts = len(vol.Attachments)
		}
		api.mu.Unlock()
		if !srvExists || !volExists || volStatus != "available" || volAtts != 0 {
			t.Fatalf("expected server and available volume to remain; srv=%v vol=%v status=%q atts=%d", srvExists, volExists, volStatus, volAtts)
		}
	})

	t.Run("moving between servers detaches old before attaching new without replacing server or volume", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		tf.writeMainTF(basicServerHCL("srv1", "srv1") + basicServerHCL("srv2", "srv2") + `
resource "zillaforge_volume" "vol" {
  name = "move-vol"
  type = "SSD"
  size = 10
}
resource "zillaforge_volume_attachment" "att" {
  server_id = zillaforge_server.srv1.id
  volume_id = zillaforge_volume.vol.id
}
`)
		tf.mustRun("apply", "-auto-approve")
		st := tf.readState()
		srv1ID, _ := st.findAttrs("zillaforge_server", "srv1")["id"].(string)
		srv2ID, _ := st.findAttrs("zillaforge_server", "srv2")["id"].(string)
		volID, _ := st.findAttrs("zillaforge_volume", "vol")["id"].(string)
		api.resetRequests()

		tf.writeMainTF(basicServerHCL("srv1", "srv1") + basicServerHCL("srv2", "srv2") + `
resource "zillaforge_volume" "vol" {
  name = "move-vol"
  type = "SSD"
  size = 10
}
resource "zillaforge_volume_attachment" "att" {
  server_id = zillaforge_server.srv2.id
  volume_id = zillaforge_volume.vol.id
}
`)
		tf.mustRun("apply", "-auto-approve")

		// Verify detach from srv1 occurred before attach to srv2.
		reqs := api.snapshotRequests()
		detachIdx, attachIdx := -1, -1
		for i, r := range reqs {
			if r.Method == http.MethodDelete && strings.HasSuffix(r.Path, "/servers/"+srv1ID+"/volumes/"+volID) && detachIdx == -1 {
				detachIdx = i
			}
			if r.Method == http.MethodPost && strings.HasSuffix(r.Path, "/servers/"+srv2ID+"/volumes/"+volID) && attachIdx == -1 {
				attachIdx = i
			}
		}
		if detachIdx == -1 || attachIdx == -1 || detachIdx >= attachIdx {
			t.Fatalf("expected detach(%d) before attach(%d)", detachIdx, attachIdx)
		}
		if got := api.countRequests(http.MethodDelete, "/project/"+testProjectID+"/volumes/"+volID); got != 0 {
			t.Fatalf("expected volume not replaced, got %d DELETEs", got)
		}
		st2 := tf.readState()
		if st2.findAttrs("zillaforge_volume", "vol")["id"] != volID {
			t.Fatal("expected volume ID unchanged")
		}
		if st2.findAttrs("zillaforge_volume_attachment", "att")["id"] != srv2ID+"/"+volID {
			t.Fatalf("expected new attachment ID %s/%s, got %#v", srv2ID, volID, st2.findAttrs("zillaforge_volume_attachment", "att"))
		}
	})

	t.Run("combined destroy detaches before deleting volume or server", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		tf.writeMainTF(basicServerHCL("srv", "srv") + `
resource "zillaforge_volume" "vol" {
  name = "combo-vol"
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
		volID, _ := st.findAttrs("zillaforge_volume", "vol")["id"].(string)
		api.resetRequests()

		tf.mustRun("destroy", "-auto-approve")

		reqs := api.snapshotRequests()
		detachIdx, volDelIdx, srvDelIdx := -1, -1, -1
		for i, r := range reqs {
			if r.Method == http.MethodDelete && strings.HasSuffix(r.Path, "/servers/"+srvID+"/volumes/"+volID) && detachIdx == -1 {
				detachIdx = i
			}
			if r.Method == http.MethodDelete && strings.HasSuffix(r.Path, "/project/"+testProjectID+"/volumes/"+volID) && volDelIdx == -1 {
				volDelIdx = i
			}
			if r.Method == http.MethodDelete && strings.HasSuffix(r.Path, "/servers/"+srvID) && srvDelIdx == -1 {
				srvDelIdx = i
			}
		}
		if detachIdx == -1 || volDelIdx == -1 || srvDelIdx == -1 || detachIdx >= volDelIdx || detachIdx >= srvDelIdx {
			t.Fatalf("expected detach(%d) before volDel(%d) and srvDel(%d)", detachIdx, volDelIdx, srvDelIdx)
		}
	})

	t.Run("missing server or volume succeeds idempotently on destroy", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		tf.writeMainTF(basicServerHCL("srv", "srv") + `
resource "zillaforge_volume" "vol" {
  name = "gone-vol"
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
		volID, _ := st.findAttrs("zillaforge_volume", "vol")["id"].(string)

		// Delete volume externally and destroy with -refresh=false.
		api.mu.Lock()
		delete(api.volumes, volID)
		api.mu.Unlock()

		tf.mustRun("destroy", "-refresh=false", "-auto-approve")
		if got := tf.readState().resourceCount(); got != 0 {
			t.Fatalf("expected empty state after destroy, got %d", got)
		}
	})

	t.Run("moved volume remains attached to other server while original server is unavailable", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		tf.writeMainTF(basicServerHCL("srv", "srv") + `
resource "zillaforge_volume" "vol" {
  name = "moved-vol"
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
		volID, _ := st.findAttrs("zillaforge_volume", "vol")["id"].(string)
		otherSrvID := "99999999-9999-4999-8999-999999999999"

		// Original server is gone/unavailable, and volume is now attached to otherSrvID.
		api.mu.Lock()
		delete(api.servers, srvID)
		api.volumes[volID].Status = volumesmodels.VolumeStatusInUse
		api.volumes[volID].Attachments = []vpscommon.IDName{{ID: otherSrvID, Name: "other-srv"}}
		api.mu.Unlock()
		api.resetRequests()

		// Destroy only the attachment with -refresh=false so Delete itself runs!
		tf.mustRun("destroy", "-target=zillaforge_volume_attachment.att", "-refresh=false", "-auto-approve")

		if got := api.countRequestsContaining(http.MethodDelete, "/servers/"); got != 0 {
			t.Fatalf("expected 0 detach requests for moved volume, got %d", got)
		}
		api.mu.Lock()
		atts := api.volumes[volID].Attachments
		api.mu.Unlock()
		if len(atts) != 1 || atts[0].ID != otherSrvID {
			t.Fatalf("expected volume to remain attached to %s, got %+v", otherSrvID, atts)
		}
	})

	t.Run("rejected detach (409) preserves state", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		tf.writeMainTF(basicServerHCL("srv", "srv") + `
resource "zillaforge_volume" "vol" {
  name = "rej-det-vol"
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
		volID, _ := st.findAttrs("zillaforge_volume", "vol")["id"].(string)

		api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method == http.MethodDelete && strings.HasSuffix(r.URL.Path, "/servers/"+srvID+"/volumes/"+volID) {
				writeVPSError(w, http.StatusConflict, 15000009, "server is locked")
				return true
			}
			return false
		})

		code, _ := tf.run("destroy", "-target=zillaforge_volume_attachment.att", "-refresh=false", "-auto-approve")
		if code == 0 {
			t.Fatal("expected destroy to fail on 409 detach rejection")
		}
		if tf.readState().findAttrs("zillaforge_volume_attachment", "att") == nil {
			t.Fatal("expected attachment preserved in state after 409 detach rejection")
		}
	})

	t.Run("never-observed attachment: available until timeout preserves state with admin verification and retry advice", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		tf.writeMainTF(basicServerHCL("srv", "srv") + `
resource "zillaforge_volume" "vol" {
  name = "unobs-timeout-vol"
  type = "SSD"
  size = 10
}
`)
		tf.mustRun("apply", "-auto-approve")
		st := tf.readState()
		srvID, _ := st.findAttrs("zillaforge_server", "srv")["id"].(string)
		volID, _ := st.findAttrs("zillaforge_volume", "vol")["id"].(string)

		api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/servers/"+srvID+"/volumes/"+volID) {
				w.WriteHeader(http.StatusAccepted)
				return true
			}
			return false
		})

		tf.writeMainTF(basicServerHCL("srv", "srv") + `
resource "zillaforge_volume" "vol" {
  name = "unobs-timeout-vol"
  type = "SSD"
  size = 10
}
resource "zillaforge_volume_attachment" "att" {
  server_id = zillaforge_server.srv.id
  volume_id = zillaforge_volume.vol.id
  timeouts {
    create = "150ms"
    delete = "150ms"
  }
}
`)
		code, _ := tf.run("apply", "-auto-approve")
		if code == 0 {
			t.Fatal("expected attach create timeout")
		}
		api.setOverride(nil)
		api.resetRequests()

		// Destroy while still never-observed and available -> times out, sends NO detach, keeps state, includes both admin verification conditions + retry advice + empty list not proof!
		code, out := tf.run("destroy", "-target=zillaforge_volume_attachment.att", "-auto-approve")
		if code == 0 {
			t.Fatal("expected destroy timeout for undetermined never-observed attachment")
		}
		lower := strings.ToLower(out)
		for _, want := range []string{srvID, volID, "available", "retry", "terminated", "does not exist", "empty", "terraform state rm"} {
			if !strings.Contains(lower, strings.ToLower(want)) {
				t.Fatalf("expected diagnostic to contain %q:\n%s", want, out)
			}
		}
		if got := api.countRequestsContaining(http.MethodDelete, "/servers/"); got != 0 {
			t.Fatalf("expected 0 detach requests for undetermined pair, got %d", got)
		}
		if tf.readState().findAttrs("zillaforge_volume_attachment", "att") == nil {
			t.Fatal("expected attachment preserved in state after undetermined timeout")
		}

		// Now test completion when attached elsewhere (no detach request).
		api.mu.Lock()
		api.volumes[volID].Status = volumesmodels.VolumeStatusInUse
		api.volumes[volID].Attachments = []vpscommon.IDName{{ID: "99999999-9999-4999-8999-999999999999", Name: "other"}}
		api.mu.Unlock()
		api.resetRequests()

		tf.mustRun("destroy", "-target=zillaforge_volume_attachment.att", "-refresh=false", "-auto-approve")
		if got := api.countRequestsContaining(http.MethodDelete, "/servers/"); got != 0 {
			t.Fatalf("expected 0 detach requests when attached elsewhere, got %d", got)
		}
		if tf.readState().findAttrs("zillaforge_volume_attachment", "att") != nil {
			t.Fatal("expected attachment removed when attached elsewhere")
		}
	})

	t.Run("never-observed attachment completes on error status with no attachments, and observed pair disappearing completes without manual action", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		tf.writeMainTF(basicServerHCL("srv", "srv") + `
resource "zillaforge_volume" "vol" {
  name = "unobs-err-vol"
  type = "SSD"
  size = 10
}
`)
		tf.mustRun("apply", "-auto-approve")
		st := tf.readState()
		srvID, _ := st.findAttrs("zillaforge_server", "srv")["id"].(string)
		volID, _ := st.findAttrs("zillaforge_volume", "vol")["id"].(string)

		api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/servers/"+srvID+"/volumes/"+volID) {
				w.WriteHeader(http.StatusAccepted)
				return true
			}
			return false
		})
		tf.writeMainTF(basicServerHCL("srv", "srv") + `
resource "zillaforge_volume" "vol" {
  name = "unobs-err-vol"
  type = "SSD"
  size = 10
}
resource "zillaforge_volume_attachment" "att" {
  server_id = zillaforge_server.srv.id
  volume_id = zillaforge_volume.vol.id
  timeouts {
    create = "150ms"
  }
}
`)
		code, _ := tf.run("apply", "-auto-approve")
		if code == 0 {
			t.Fatal("expected attach create timeout")
		}
		api.setOverride(nil)

		// Volume transitions to ERROR with no attachments -> destroy succeeds with no detach!
		api.mu.Lock()
		api.volumes[volID].Status = "ERROR"
		api.volumes[volID].Attachments = nil
		api.mu.Unlock()
		api.resetRequests()

		tf.mustRun("destroy", "-target=zillaforge_volume_attachment.att", "-refresh=false", "-auto-approve")
		if got := api.countRequestsContaining(http.MethodDelete, "/servers/"); got != 0 {
			t.Fatalf("expected 0 detach requests for ERROR+empty, got %d", got)
		}

		// Now attach normally (observed!), then remove attachment externally -> destroy completes without manual action!
		api.mu.Lock()
		api.volumes[volID].Status = volumesmodels.VolumeStatusAvailable
		api.mu.Unlock()
		tf.mustRun("apply", "-auto-approve")

		api.mu.Lock()
		api.volumes[volID].Status = volumesmodels.VolumeStatusAvailable
		api.volumes[volID].Attachments = nil
		api.mu.Unlock()
		api.resetRequests()

		tf.mustRun("destroy", "-target=zillaforge_volume_attachment.att", "-refresh=false", "-auto-approve")
		if got := api.countRequestsContaining(http.MethodDelete, "/servers/"); got != 0 {
			t.Fatalf("expected 0 detach requests for observed pair that disappeared, got %d", got)
		}
		if tf.readState().findAttrs("zillaforge_volume_attachment", "att") != nil {
			t.Fatal("expected attachment removed cleanly without manual action")
		}
	})
}

func TestVolumeAttachmentLoopback_Simulated30sAndLateIdentityUnitTest(t *testing.T) {
	t.Run("never-observed attachment appears after >30 simulated seconds of available then detaches", func(t *testing.T) {
		origInterval := helper.VolumePollInterval
		origClock := helper.VolumeClock
		clock := newFakeVolumeClock()
		helper.VolumePollInterval = 5 * time.Second
		helper.VolumeClock = clock
		t.Cleanup(func() {
			helper.VolumePollInterval = origInterval
			helper.VolumeClock = origClock
		})

		api := newMockVPSAPI(t)
		var phase atomic.Int32 // 0 = create (stay available), 1 = delete (stay available 8 polls = 40s, then appear!)
		var deletePolls atomic.Int32
		var capturedSrvID, capturedVolID string

		api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/servers/") && strings.Contains(r.URL.Path, "/volumes/") {
				parts := strings.Split(r.URL.Path, "/")
				capturedSrvID = parts[len(parts)-3]
				capturedVolID = parts[len(parts)-1]
				w.WriteHeader(http.StatusAccepted)
				return true
			}
			if phase.Load() == 1 && r.Method == http.MethodGet && capturedVolID != "" && strings.HasSuffix(r.URL.Path, "/volumes/"+capturedVolID) {
				n := deletePolls.Add(1)
				// Poll 1 is refresh (available); polls 2..9 are 8 delete polls (35s+ simulated); poll 10 reveals pair!
				if n == 10 {
					api.mu.Lock()
					if v, ok := api.volumes[capturedVolID]; ok {
						v.Status = volumesmodels.VolumeStatusInUse
						v.Attachments = []vpscommon.IDName{{ID: capturedSrvID, Name: "srv"}}
					}
					api.mu.Unlock()
				}
			}
			return false
		})

		base := providerBlockHCL(api.server.URL) + basicServerHCL("srv", "srv") + `
resource "zillaforge_volume" "vol" {
  name = "sim30-vol"
  type = "SSD"
  size = 10
}
`
		withAtt := base + `
resource "zillaforge_volume_attachment" "att" {
  server_id = zillaforge_server.srv.id
  volume_id = zillaforge_volume.vol.id
  timeouts {
    create = "10s"
    delete = "2m"
  }
}
`

		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{
				{
					Config:      withAtt,
					ExpectError: regexp.MustCompile(`Timeout waiting for attach`),
				},
				{
					PreConfig: func() {
						clock.ResetElapsed()
						phase.Store(1)
					},
					Config: base,
				},
			},
		})

		if elapsed := clock.Elapsed(); elapsed <= 30*time.Second {
			t.Fatalf("expected >30 simulated seconds before pair appeared, got %s", elapsed)
		}
		if got := api.countRequests(http.MethodDelete, "/servers/"+capturedSrvID+"/volumes/"+capturedVolID); got != 1 {
			t.Fatalf("expected 1 detach request after late appearance, got %d", got)
		}
	})

	t.Run("entry without server ID that later identifies recorded server is then detached", func(t *testing.T) {
		origInterval := helper.VolumePollInterval
		helper.VolumePollInterval = 10 * time.Millisecond
		t.Cleanup(func() {
			helper.VolumePollInterval = origInterval
		})

		api := newMockVPSAPI(t)
		var capturedSrvID, capturedVolID string
		var deletePhase atomic.Bool
		var deleteGets atomic.Int32

		api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
			if deletePhase.Load() && r.Method == http.MethodGet && capturedVolID != "" && strings.HasSuffix(r.URL.Path, "/volumes/"+capturedVolID) {
				if deleteGets.Add(1) == 3 {
					api.mu.Lock()
					if v, ok := api.volumes[capturedVolID]; ok {
						v.Status = volumesmodels.VolumeStatusInUse
						v.Attachments = []vpscommon.IDName{{ID: capturedSrvID, Name: "srv"}}
					}
					api.mu.Unlock()
				}
			}
			return false
		})

		base := providerBlockHCL(api.server.URL) + basicServerHCL("srv", "srv") + `
resource "zillaforge_volume" "vol" {
  name = "empty-id-vol"
  type = "SSD"
  size = 10
}
`
		withAtt := base + `
resource "zillaforge_volume_attachment" "att" {
  server_id = zillaforge_server.srv.id
  volume_id = zillaforge_volume.vol.id
}
`

		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{
				{
					Config: withAtt,
					Check: resource.ComposeAggregateTestCheckFunc(
						resource.TestCheckResourceAttrWith("zillaforge_server.srv", "id", func(v string) error {
							capturedSrvID = v
							return nil
						}),
						resource.TestCheckResourceAttrWith("zillaforge_volume.vol", "id", func(v string) error {
							capturedVolID = v
							return nil
						}),
					),
				},
				{
					PreConfig: func() {
						api.mu.Lock()
						api.volumes[capturedVolID].Status = volumesmodels.VolumeStatusAvailable
						api.volumes[capturedVolID].Attachments = []vpscommon.IDName{{ID: "", Name: ""}}
						api.mu.Unlock()
						deletePhase.Store(true)
					},
					Config: base,
				},
			},
		})

		if got := api.countRequests(http.MethodDelete, "/servers/"+capturedSrvID+"/volumes/"+capturedVolID); got != 1 {
			t.Fatalf("expected 1 detach request after empty-ID entry resolved to recorded server, got %d", got)
		}
	})

	t.Run("detach 404 while pair still listed keeps waiting and failed follow-up lookup preserves state", func(t *testing.T) {
		origInterval := helper.VolumePollInterval
		helper.VolumePollInterval = 10 * time.Millisecond
		t.Cleanup(func() {
			helper.VolumePollInterval = origInterval
		})

		api := newMockVPSAPI(t)
		var capturedSrvID, capturedVolID string
		var mode atomic.Int32 // 0=normal, 1=detach404 timeout, 2=detach404 then 401 follow-up lookup
		var followUpGets atomic.Int32

		api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
			m := mode.Load()
			if m == 0 {
				return false
			}
			if r.Method == http.MethodDelete && strings.HasSuffix(r.URL.Path, "/servers/"+capturedSrvID+"/volumes/"+capturedVolID) {
				writeVPSNotFound(w, "disk not found on server")
				return true
			}
			if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/volumes/"+capturedVolID) {
				n := followUpGets.Add(1)
				if m == 2 && n >= 3 {
					writeVPSError(w, http.StatusUnauthorized, 0, "follow-up lookup unauthorized")
					return true
				}
			}
			return false
		})

		base := providerBlockHCL(api.server.URL) + basicServerHCL("srv", "srv") + `
resource "zillaforge_volume" "vol" {
  name = "det404-vol"
  type = "SSD"
  size = 10
}
`
		withAtt := base + `
resource "zillaforge_volume_attachment" "att" {
  server_id = zillaforge_server.srv.id
  volume_id = zillaforge_volume.vol.id
  timeouts {
    delete = "80ms"
  }
}
`

		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{
				{
					Config: withAtt,
					Check: resource.ComposeAggregateTestCheckFunc(
						resource.TestCheckResourceAttrWith("zillaforge_server.srv", "id", func(v string) error {
							capturedSrvID = v
							return nil
						}),
						resource.TestCheckResourceAttrWith("zillaforge_volume.vol", "id", func(v string) error {
							capturedVolID = v
							return nil
						}),
					),
				},
				{
					PreConfig: func() {
						followUpGets.Store(0)
						mode.Store(1)
					},
					Config:      base,
					ExpectError: regexp.MustCompile(`Detach Wait Timeout`),
				},
				{
					PreConfig: func() {
						followUpGets.Store(0)
						mode.Store(2)
					},
					Config:      base,
					ExpectError: regexp.MustCompile(`follow-up lookup unauthorized`),
				},
				{
					// Restore normal behavior so state cleanup confirms attachment was preserved and detaches cleanly.
					PreConfig: func() {
						mode.Store(0)
					},
					Config: withAtt,
					Check:  resource.TestCheckResourceAttrSet("zillaforge_volume_attachment.att", "id"),
				},
			},
		})

		if followUpGets.Load() < 3 {
			t.Fatalf("expected follow-up GETs after detach 404, got %d", followUpGets.Load())
		}
	})

	t.Run("timed-out detach followed by second destroy delays volume and server DELETE until detached", func(t *testing.T) {
		origInterval := helper.VolumePollInterval
		helper.VolumePollInterval = 10 * time.Millisecond
		t.Cleanup(func() {
			helper.VolumePollInterval = origInterval
		})

		api := newMockVPSAPI(t)
		var capturedSrvID, capturedVolID string
		var phase atomic.Int32 // 1=first destroy (detaching+empty until timeout), 2=second destroy (detaching then available)
		var phase2Gets atomic.Int32
		var availableAtReqIdx atomic.Int32

		api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
			switch phase.Load() {
			case 1:
				if r.Method == http.MethodDelete && strings.HasSuffix(r.URL.Path, "/servers/"+capturedSrvID+"/volumes/"+capturedVolID) {
					api.mu.Lock()
					api.volumes[capturedVolID].Status = volumesmodels.VolumeStatusDetaching
					api.volumes[capturedVolID].Attachments = nil
					api.mu.Unlock()
					w.WriteHeader(http.StatusAccepted)
					return true
				}
			case 2:
				if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/volumes/"+capturedVolID) {
					// First few GETs (refresh + early delete polls) return detaching+empty;
					// poll 4 transitions to available.
					if phase2Gets.Add(1) == 4 {
						api.mu.Lock()
						api.volumes[capturedVolID].Status = volumesmodels.VolumeStatusAvailable
						availableAtReqIdx.Store(int32(len(api.requests) - 1))
						api.mu.Unlock()
					}
				}
			}
			return false
		})

		cfg := providerBlockHCL(api.server.URL) + basicServerHCL("srv", "srv") + `
resource "zillaforge_volume" "vol" {
  name = "resume-det-vol"
  type = "SSD"
  size = 10
}
resource "zillaforge_volume_attachment" "att" {
  server_id = zillaforge_server.srv.id
  volume_id = zillaforge_volume.vol.id
  timeouts {
    delete = "80ms"
  }
}
`

		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{
				{
					Config: cfg,
					Check: resource.ComposeAggregateTestCheckFunc(
						resource.TestCheckResourceAttrWith("zillaforge_server.srv", "id", func(v string) error {
							capturedSrvID = v
							return nil
						}),
						resource.TestCheckResourceAttrWith("zillaforge_volume.vol", "id", func(v string) error {
							capturedVolID = v
							return nil
						}),
					),
				},
				{
					PreConfig: func() {
						phase.Store(1)
					},
					Config:      cfg,
					Destroy:     true,
					ExpectError: regexp.MustCompile(`(?s)last status: detaching.*retry.*terminated.*does not exist.*empty`),
				},
				{
					PreConfig: func() {
						api.resetRequests()
						phase2Gets.Store(0)
						phase.Store(2)
					},
					Config:  cfg,
					Destroy: true,
				},
			},
		})

		reqs := api.snapshotRequests()
		availIdx := int(availableAtReqIdx.Load())
		volDelIdx, srvDelIdx := -1, -1
		for i, r := range reqs {
			if r.Method == http.MethodDelete && strings.HasSuffix(r.Path, "/project/"+testProjectID+"/volumes/"+capturedVolID) && volDelIdx == -1 {
				volDelIdx = i
			}
			if r.Method == http.MethodDelete && strings.HasSuffix(r.Path, "/servers/"+capturedSrvID) && srvDelIdx == -1 {
				srvDelIdx = i
			}
		}
		if volDelIdx <= availIdx || srvDelIdx <= availIdx {
			t.Fatalf("expected volume DELETE (%d) and server DELETE (%d) after detachment confirmed (%d)", volDelIdx, srvDelIdx, availIdx)
		}
		if got := api.countRequests(http.MethodDelete, "/servers/"+capturedSrvID+"/volumes/"+capturedVolID); got != 0 {
			t.Fatalf("expected 0 extra detach requests during second destroy, got %d", got)
		}
	})

	t.Run("server lookup or detach blocking across delete deadline reports Detach Wait Timeout with last status", func(t *testing.T) {
		origInterval := helper.VolumePollInterval
		helper.VolumePollInterval = 10 * time.Millisecond
		t.Cleanup(func() {
			helper.VolumePollInterval = origInterval
		})

		for _, blockTarget := range []string{"server_get", "detach_call"} {
			t.Run(blockTarget, func(t *testing.T) {
				api := newMockVPSAPI(t)
				var capturedSrvID, capturedVolID string
				var blockEnabled atomic.Bool
				var serverGets atomic.Int32
				t.Cleanup(func() {
					blockEnabled.Store(false)
				})

				api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
					if !blockEnabled.Load() {
						return false
					}
					if blockTarget == "server_get" && r.Method == http.MethodGet && capturedSrvID != "" && strings.HasSuffix(r.URL.Path, "/servers/"+capturedSrvID) {
						// First GET is zillaforge_server.srv refresh; block the second GET issued by attachment Delete.
						if serverGets.Add(1) >= 2 {
							<-r.Context().Done()
							return true
						}
					}
					if blockTarget == "detach_call" && r.Method == http.MethodDelete && capturedSrvID != "" && capturedVolID != "" && strings.HasSuffix(r.URL.Path, "/servers/"+capturedSrvID+"/volumes/"+capturedVolID) {
						<-r.Context().Done()
						return true
					}
					return false
				})

				base := providerBlockHCL(api.server.URL) + basicServerHCL("srv", "srv") + `
resource "zillaforge_volume" "vol" {
  name = "block-det-vol"
  type = "SSD"
  size = 10
}
`
				withAtt := base + `
resource "zillaforge_volume_attachment" "att" {
  server_id = zillaforge_server.srv.id
  volume_id = zillaforge_volume.vol.id
  timeouts {
    delete = "120ms"
  }
}
`
				resource.UnitTest(t, resource.TestCase{
					ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
					Steps: []resource.TestStep{
						{
							Config: withAtt,
							Check: resource.ComposeAggregateTestCheckFunc(
								resource.TestCheckResourceAttrWith("zillaforge_server.srv", "id", func(v string) error {
									capturedSrvID = v
									return nil
								}),
								resource.TestCheckResourceAttrWith("zillaforge_volume.vol", "id", func(v string) error {
									capturedVolID = v
									return nil
								}),
							),
						},
						{
							PreConfig: func() {
								api.resetRequests()
								serverGets.Store(0)
								blockEnabled.Store(true)
							},
							Config:      base,
							ExpectError: regexp.MustCompile(`(?s)Detach Wait Timeout.*last status:\s+in-use`),
						},
						{
							PreConfig: func() {
								blockEnabled.Store(false)
							},
							Config: withAtt,
							Check:  resource.TestCheckResourceAttrSet("zillaforge_volume_attachment.att", "id"),
						},
					},
				})

				if blockTarget == "server_get" {
					// A server GET that timed out must NOT be followed by a detach request.
					if got := api.countRequests(http.MethodDelete, "/servers/"+capturedSrvID+"/volumes/"+capturedVolID); got != 1 {
						// Only the final test-cleanup destroy should have sent 1 detach request.
						t.Fatalf("expected exactly 1 detach request (from final cleanup only), got %d", got)
					}
				}
			})
		}
	})
}
