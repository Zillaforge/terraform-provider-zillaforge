// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package resource_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	servermodels "github.com/Zillaforge/cloud-sdk/models/vps/servers"
)

// twoNetworkServerHCL lists the network with the higher ID first. extra is added to the first attachment.
func twoNetworkServerHCL(extra string) string {
	return fmt.Sprintf(`
resource "zillaforge_server" "srv" {
  name      = "two-networks"
  flavor_id = %q
  image_id  = %q
  network_attachment {
    network_id         = %q
    security_group_ids = [%q]
    %s
  }
  network_attachment {
    network_id         = %q
    security_group_ids = [%q]
  }
}
`, testFlavorID, testImageID, testNetworkID2, testSGID, extra, testNetworkID, testSGID)
}

func assertAttachmentOrder(t *testing.T, tf *terraformCLI, want ...string) {
	t.Helper()
	atts := mustSlice(t, tf.readState().findAttrs("zillaforge_server", "srv")["network_attachment"])
	if len(atts) != len(want) {
		t.Fatalf("network_attachment count = %d, want %d", len(atts), len(want))
	}
	for i, raw := range atts {
		if mustMap(t, raw)["network_id"] != want[i] {
			t.Fatalf("network_attachment[%d] = %#v, want network_id %q", i, raw, want[i])
		}
	}
}

func TestServerNetworkAttachmentLoopback_HigherNetworkIDFirstKeepsBlockOrder(t *testing.T) {
	api := newMockVPSAPI(t)
	tf := newTerraformCLI(t, api.server.URL)

	tf.writeMainTF(twoNetworkServerHCL(""))
	tf.mustRun("apply", "-auto-approve")

	var createReq servermodels.ServerCreateRequest
	if err := json.Unmarshal([]byte(api.lastRequestBody(http.MethodPost, "/servers")), &createReq); err != nil {
		t.Fatalf("unmarshal create request: %v", err)
	}
	if len(createReq.NICs) != 2 || createReq.NICs[0].NetworkID != testNetworkID2 || createReq.NICs[1].NetworkID != testNetworkID {
		t.Fatalf("create request NICs = %+v, want networks [%s %s]", createReq.NICs, testNetworkID2, testNetworkID)
	}
	assertAttachmentOrder(t, tf, testNetworkID2, testNetworkID)

	assertZeroDiffPlan(t, tf)

	tf.mustRun("apply", "-refresh-only", "-auto-approve")
	assertAttachmentOrder(t, tf, testNetworkID2, testNetworkID)
}

func TestServerNetworkAttachmentLoopback_StoredPrimaryIsIgnored(t *testing.T) {
	api := newMockVPSAPI(t)
	tf := newTerraformCLI(t, api.server.URL)

	tf.writeMainTF(twoNetworkServerHCL(""))
	tf.mustRun("apply", "-auto-approve")

	// Rewrite the state file so both attachments look like they came from an earlier provider version.
	statePath := filepath.Join(tf.workDir, "terraform.tfstate")
	data, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatalf("read state: %v", err)
	}
	var state map[string]interface{}
	if err := json.Unmarshal(data, &state); err != nil {
		t.Fatalf("unmarshal state: %v", err)
	}
	injected := 0
	for _, res := range mustSlice(t, state["resources"]) {
		for _, inst := range mustSlice(t, mustMap(t, res)["instances"]) {
			attrs := mustMap(t, mustMap(t, inst)["attributes"])
			for i, att := range mustSlice(t, attrs["network_attachment"]) {
				mustMap(t, att)["primary"] = i == 0
				injected++
			}
		}
	}
	if injected != 2 {
		t.Fatalf("added primary to %d attachments, want 2", injected)
	}
	if data, err = json.Marshal(state); err != nil {
		t.Fatalf("marshal state: %v", err)
	}
	if err := os.WriteFile(statePath, data, 0o600); err != nil {
		t.Fatalf("write state: %v", err)
	}

	assertZeroDiffPlan(t, tf)
}

func TestServerNetworkAttachmentLoopback_ConfiguredPrimaryIsRejected(t *testing.T) {
	api := newMockVPSAPI(t)
	tf := newTerraformCLI(t, api.server.URL)
	tf.writeMainTF(twoNetworkServerHCL("primary = true"))

	unsupported := regexp.MustCompile(`(?s)Unsupported argument.*An argument named "primary" is not expected here`)
	for _, args := range [][]string{{"validate", "-no-color"}, {"plan", "-no-color"}} {
		code, out := tf.run(args...)
		if code == 0 || !unsupported.MatchString(out) {
			t.Fatalf("terraform %v exited %d, want unsupported argument error for primary:\n%s", args, code, out)
		}
	}
	if reqs := api.snapshotRequests(); len(reqs) != 0 {
		t.Fatalf("expected no API requests, got %+v", reqs)
	}
}
