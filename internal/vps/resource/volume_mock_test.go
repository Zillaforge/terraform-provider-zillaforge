// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package resource_test

import (
	"net/http"
	"testing"

	cloudsdk "github.com/Zillaforge/cloud-sdk"
	servermodels "github.com/Zillaforge/cloud-sdk/models/vps/servers"
	volumesmodels "github.com/Zillaforge/cloud-sdk/models/vps/volumes"
	"github.com/Zillaforge/terraform-provider-zillaforge/internal/vps/helper"
)

func TestMockVPSAPI_VolumesAndAttachments(t *testing.T) {
	api := newMockVPSAPI(t)

	client, err := cloudsdk.NewWithIdentityURL(api.server.URL, api.server.URL, testJWT)
	if err != nil {
		t.Fatalf("NewWithIdentityURL: %v", err)
	}
	proj, err := client.Project(t.Context(), testProjectID)
	if err != nil {
		t.Fatalf("Project: %v", err)
	}
	vps := proj.VPS()

	// Create with status delay.
	api.mu.Lock()
	api.volumeCreateDelayPolls = 1
	api.mu.Unlock()

	vol, err := vps.Volumes().Create(t.Context(), &volumesmodels.CreateVolumeRequest{
		Name:        "mock-vol",
		Description: "initial",
		Type:        "SSD",
		Size:        10,
	})
	if err != nil {
		t.Fatalf("Create volume: %v", err)
	}
	if vol.Status != volumesmodels.VolumeStatusCreating {
		t.Fatalf("initial status = %q, want creating", vol.Status)
	}

	got1, err := vps.Volumes().Get(t.Context(), vol.ID)
	if err != nil {
		t.Fatalf("Get 1: %v", err)
	}
	if got1.Status != volumesmodels.VolumeStatusCreating {
		t.Fatalf("poll 1 status = %q, want creating", got1.Status)
	}

	got2, err := vps.Volumes().Get(t.Context(), vol.ID)
	if err != nil {
		t.Fatalf("Get 2: %v", err)
	}
	if got2.Status != volumesmodels.VolumeStatusAvailable {
		t.Fatalf("poll 2 status = %q, want available", got2.Status)
	}

	// Update metadata.
	upd, err := vps.Volumes().Update(t.Context(), vol.ID, &volumesmodels.UpdateVolumeRequest{
		Name:        "mock-vol-renamed",
		Description: "updated",
	})
	if err != nil {
		t.Fatalf("Update volume: %v", err)
	}
	if upd.Name != "mock-vol-renamed" || upd.Description != "updated" {
		t.Fatalf("unexpected updated volume: %+v", upd)
	}

	// Extend with delayed status and further delayed size.
	api.mu.Lock()
	api.volumeExtendStatusDelayPolls = 1
	api.volumeExtendSizeDelayPolls = 2
	api.mu.Unlock()

	if err := vps.Volumes().Action(t.Context(), vol.ID, &volumesmodels.VolumeActionRequest{
		Action:  volumesmodels.VolumeActionExtend,
		NewSize: 20,
	}); err != nil {
		t.Fatalf("Extend volume: %v", err)
	}

	ext1, err := vps.Volumes().Get(t.Context(), vol.ID)
	if err != nil {
		t.Fatalf("extend Get 1: %v", err)
	}
	if ext1.Status != volumesmodels.VolumeStatusExtending || ext1.Size != 10 {
		t.Fatalf("extend poll 1 = (%q, %d), want (extending, 10)", ext1.Status, ext1.Size)
	}

	ext2, err := vps.Volumes().Get(t.Context(), vol.ID)
	if err != nil {
		t.Fatalf("extend Get 2: %v", err)
	}
	if ext2.Status != volumesmodels.VolumeStatusAvailable || ext2.Size != 10 {
		t.Fatalf("extend poll 2 = (%q, %d), want (available, 10)", ext2.Status, ext2.Size)
	}

	ext3, err := vps.Volumes().Get(t.Context(), vol.ID)
	if err != nil {
		t.Fatalf("extend Get 3: %v", err)
	}
	if ext3.Status != volumesmodels.VolumeStatusAvailable || ext3.Size != 20 {
		t.Fatalf("extend poll 3 = (%q, %d), want (available, 20)", ext3.Status, ext3.Size)
	}

	// Create server and attach with visibility delay.
	srv, err := vps.Servers().Create(t.Context(), &servermodels.ServerCreateRequest{
		Name:     "mock-srv",
		FlavorID: testFlavorID,
		ImageID:  testImageID,
		NICs:     []servermodels.ServerNICCreateRequest{{NetworkID: testNetworkID, SGIDs: []string{testSGID}}},
	})
	if err != nil {
		t.Fatalf("Create server: %v", err)
	}

	api.mu.Lock()
	api.volumeAttachVisibilityDelayPolls = 1
	api.volumeAttachStatusDelayPolls = 2
	api.mu.Unlock()

	if err := srv.Volumes().Attach(t.Context(), vol.ID); err != nil {
		t.Fatalf("Attach: %v", err)
	}

	att1, err := vps.Volumes().Get(t.Context(), vol.ID)
	if err != nil {
		t.Fatalf("attach Get 1: %v", err)
	}
	if len(att1.Attachments) != 0 {
		t.Fatalf("attach poll 1 attachments = %+v, want empty", att1.Attachments)
	}

	att2, err := vps.Volumes().Get(t.Context(), vol.ID)
	if err != nil {
		t.Fatalf("attach Get 2: %v", err)
	}
	if len(att2.Attachments) != 1 || att2.Attachments[0].ID != srv.Server.ID || att2.Status == volumesmodels.VolumeStatusInUse {
		t.Fatalf("attach poll 2 = (%q, %+v), want visible attachment before in-use", att2.Status, att2.Attachments)
	}

	att3, err := vps.Volumes().Get(t.Context(), vol.ID)
	if err != nil {
		t.Fatalf("attach Get 3: %v", err)
	}
	if att3.Status != volumesmodels.VolumeStatusInUse || len(att3.Attachments) != 1 {
		t.Fatalf("attach poll 3 = (%q, %+v), want in-use with 1 attachment", att3.Status, att3.Attachments)
	}

	// List volumes with detail=true.
	listed, err := vps.Volumes().List(t.Context(), &volumesmodels.ListVolumesOptions{Detail: true})
	if err != nil || len(listed) != 1 || len(listed[0].Attachments) != 1 {
		t.Fatalf("List volumes: err=%v listed=%+v", err, listed)
	}

	// Detach with delay.
	api.mu.Lock()
	api.volumeDetachDelayPolls = 1
	api.mu.Unlock()

	if err := srv.Volumes().Detach(t.Context(), vol.ID); err != nil {
		t.Fatalf("Detach: %v", err)
	}
	det1, err := vps.Volumes().Get(t.Context(), vol.ID)
	if err != nil {
		t.Fatalf("detach Get 1: %v", err)
	}
	if det1.Status != volumesmodels.VolumeStatusDetaching {
		t.Fatalf("detach poll 1 status = %q, want detaching", det1.Status)
	}
	det2, err := vps.Volumes().Get(t.Context(), vol.ID)
	if err != nil {
		t.Fatalf("detach Get 2: %v", err)
	}
	if det2.Status != volumesmodels.VolumeStatusAvailable || len(det2.Attachments) != 0 {
		t.Fatalf("detach poll 2 = (%q, %+v), want available and empty", det2.Status, det2.Attachments)
	}

	// Snapshot delete rejection (HTTP 409).
	api.mu.Lock()
	api.volumeHasSnapshots[vol.ID] = true
	api.mu.Unlock()

	err = vps.Volumes().Delete(t.Context(), vol.ID)
	if err == nil || !helper.IsConflict(err) {
		t.Fatalf("Delete with snapshots: err=%v, want 409 conflict", err)
	}

	// Clear snapshots and delete with delay -> DELETING then 404.
	api.mu.Lock()
	delete(api.volumeHasSnapshots, vol.ID)
	api.volumeDeleteDelayPolls = 1
	api.mu.Unlock()

	if err := vps.Volumes().Delete(t.Context(), vol.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	del1, err := vps.Volumes().Get(t.Context(), vol.ID)
	if err != nil || del1.Status != "DELETING" {
		t.Fatalf("delete poll 1 = (%+v, %v), want DELETING", del1, err)
	}
	_, err = vps.Volumes().Get(t.Context(), vol.ID)
	if !helper.IsNotFound(err) {
		t.Fatalf("delete poll 2 err = %v, want 404", err)
	}
	if got := api.countRequests(http.MethodDelete, "/project/"+testProjectID+"/volumes/"+vol.ID); got != 2 {
		t.Fatalf("volume DELETE count = %d, want 2", got)
	}

	// Visibility lagging behind status: visibilityDelay=2, statusDelay=0 must still publish attachment on poll 3.
	api.mu.Lock()
	api.volumeCreateDelayPolls = 0
	api.volumeAttachVisibilityDelayPolls = 2
	api.volumeAttachStatusDelayPolls = 0
	api.mu.Unlock()

	vol2, err := vps.Volumes().Create(t.Context(), &volumesmodels.CreateVolumeRequest{
		Name: "mock-vol-lag",
		Type: "SSD",
		Size: 10,
	})
	if err != nil {
		t.Fatalf("Create vol2: %v", err)
	}

	if err := srv.Volumes().Attach(t.Context(), vol2.ID); err != nil {
		t.Fatalf("Attach vol2: %v", err)
	}
	for i := 1; i <= 2; i++ {
		got, err := vps.Volumes().Get(t.Context(), vol2.ID)
		if err != nil {
			t.Fatalf("vol2 Get %d: %v", i, err)
		}
		if got.Status != volumesmodels.VolumeStatusInUse || len(got.Attachments) != 0 {
			t.Fatalf("vol2 poll %d = (%q, %+v), want in-use with 0 attachments", i, got.Status, got.Attachments)
		}
	}
	got3, err := vps.Volumes().Get(t.Context(), vol2.ID)
	if err != nil {
		t.Fatalf("vol2 Get 3: %v", err)
	}
	if got3.Status != volumesmodels.VolumeStatusInUse || len(got3.Attachments) != 1 || got3.Attachments[0].ID != srv.Server.ID {
		t.Fatalf("vol2 poll 3 = (%q, %+v), want in-use with attachment to %s", got3.Status, got3.Attachments, srv.Server.ID)
	}
}
