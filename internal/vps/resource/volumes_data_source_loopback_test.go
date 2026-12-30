// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package resource_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	vpscommon "github.com/Zillaforge/cloud-sdk/models/vps/common"
	volumesmodels "github.com/Zillaforge/cloud-sdk/models/vps/volumes"
)

func TestVolumesDataSourceLoopback(t *testing.T) {
	t.Run("reads and filters volumes with attachments and omits unidentified entries", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		now := time.Date(2026, 4, 10, 8, 0, 0, 0, time.UTC)
		api.mu.Lock()
		v1ID := "70000000-0000-4000-8000-000000000002"
		v2ID := "70000000-0000-4000-8000-000000000001"
		api.volumes[v1ID] = &volumesmodels.Volume{
			ID:          v1ID,
			Name:        "vol-two",
			Description: "",
			Type:        "HDD",
			Size:        40,
			Status:      "ERROR",
			CreatedAt:   &now,
			Attachments: []vpscommon.IDName{
				{ID: "", Name: "unidentified"},
				{ID: "a0000000-0000-4000-8000-000000000002", Name: "srv-b"},
				{ID: "a0000000-0000-4000-8000-000000000001", Name: "srv-a"},
			},
		}
		api.volumes[v2ID] = &volumesmodels.Volume{
			ID:          v2ID,
			Name:        "vol-one",
			Description: "primary",
			Type:        "SSD",
			Size:        10,
			Status:      volumesmodels.VolumeStatusAvailable,
			CreatedAt:   &now,
		}
		api.mu.Unlock()

		tf.writeMainTF(`
data "zillaforge_volumes" "all" {}

data "zillaforge_volumes" "by_status" {
  status = "error"
}

data "zillaforge_volumes" "missing" {
  id = "70000000-0000-4000-8000-999999999999"
}
`)
		tf.mustRun("apply", "-auto-approve")

		st := tf.readState()
		allAttrs := st.findDataAttrs("zillaforge_volumes", "all")
		allVols := mustSlice(t, allAttrs["volumes"])
		if len(allVols) != 2 {
			t.Fatalf("expected 2 volumes in all, got %d", len(allVols))
		}
		// Sorted ascending by ID: v2ID (...001) before v1ID (...002).
		first := mustMap(t, allVols[0])
		second := mustMap(t, allVols[1])
		if first["id"] != v2ID || second["id"] != v1ID {
			t.Fatalf("expected ascending ID order (%s, %s), got (%v, %v)", v2ID, v1ID, first["id"], second["id"])
		}
		if first["description"] != "primary" || len(mustSlice(t, first["attachments"])) != 0 {
			t.Fatalf("unexpected first volume: %#v", first)
		}
		if second["description"] != nil {
			t.Fatalf("expected null description for second volume, got %#v", second["description"])
		}
		atts := mustSlice(t, second["attachments"])
		if len(atts) != 2 {
			t.Fatalf("expected 2 identifiable attachments (empty omitted), got %d: %#v", len(atts), atts)
		}
		if mustMap(t, atts[0])["server_id"] != "a0000000-0000-4000-8000-000000000001" ||
			mustMap(t, atts[0])["server_name"] != "srv-a" {
			t.Fatalf("unexpected first attachment: %#v", atts[0])
		}

		// Case-insensitive status filter preserves reported status "ERROR".
		errAttrs := st.findDataAttrs("zillaforge_volumes", "by_status")
		errVols := mustSlice(t, errAttrs["volumes"])
		if len(errVols) != 1 || mustMap(t, errVols[0])["status"] != "ERROR" {
			t.Fatalf("unexpected by_status volumes: %#v", errVols)
		}

		// Missing ID returns empty list without error.
		missAttrs := st.findDataAttrs("zillaforge_volumes", "missing")
		if len(mustSlice(t, missAttrs["volumes"])) != 0 {
			t.Fatalf("expected empty list for missing ID, got %#v", missAttrs["volumes"])
		}
	})

	t.Run("platform error returns diagnostic containing platform message", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/volumes") {
				writeVPSError(w, http.StatusForbidden, 15000003, "volume list forbidden by policy")
				return true
			}
			return false
		})

		tf.writeMainTF(`
data "zillaforge_volumes" "all" {}
`)
		code, out := tf.run("apply", "-auto-approve")
		if code == 0 {
			t.Fatalf("expected data source error on 403, succeeded:\n%s", out)
		}
		if !strings.Contains(out, "volume list forbidden by policy") {
			t.Fatalf("expected platform error message in output:\n%s", out)
		}
	})
}
