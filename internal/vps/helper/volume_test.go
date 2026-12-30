// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package helper

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	cloudsdk "github.com/Zillaforge/cloud-sdk"
	vpscommon "github.com/Zillaforge/cloud-sdk/models/vps/common"
	volumesmodels "github.com/Zillaforge/cloud-sdk/models/vps/volumes"
	"github.com/Zillaforge/terraform-provider-zillaforge/internal/vps/model"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestMapVolumeToResourceModel(t *testing.T) {
	createdAt := time.Date(2026, 3, 15, 10, 30, 45, 0, time.FixedZone("CST", 8*3600))

	t.Run("maps all fields including RFC3339 created_at", func(t *testing.T) {
		vol := &volumesmodels.Volume{
			ID:          "vol-123",
			Name:        "data-vol",
			Description: "primary data volume",
			Type:        "SSD",
			Size:        100,
			Status:      volumesmodels.VolumeStatusAvailable,
			CreatedAt:   &createdAt,
		}

		var state model.VolumeResourceModel
		MapVolumeToResourceModel(vol, &state)

		if state.ID.ValueString() != "vol-123" {
			t.Fatalf("ID = %q, want %q", state.ID.ValueString(), "vol-123")
		}
		if state.Name.ValueString() != "data-vol" {
			t.Fatalf("Name = %q, want %q", state.Name.ValueString(), "data-vol")
		}
		if state.Description.IsNull() || state.Description.ValueString() != "primary data volume" {
			t.Fatalf("Description = %v, want %q", state.Description, "primary data volume")
		}
		if state.Type.ValueString() != "SSD" {
			t.Fatalf("Type = %q, want %q", state.Type.ValueString(), "SSD")
		}
		if state.Size.ValueInt64() != 100 {
			t.Fatalf("Size = %d, want 100", state.Size.ValueInt64())
		}
		if state.Status.ValueString() != "available" {
			t.Fatalf("Status = %q, want %q", state.Status.ValueString(), "available")
		}
		wantTime := createdAt.UTC().Format(time.RFC3339)
		if state.CreatedAt.ValueString() != wantTime {
			t.Fatalf("CreatedAt = %q, want %q", state.CreatedAt.ValueString(), wantTime)
		}
	})

	t.Run("maps empty description and nil created_at to null", func(t *testing.T) {
		vol := &volumesmodels.Volume{
			ID:          "vol-456",
			Name:        "empty-desc",
			Description: "",
			Type:        "HDD",
			Size:        20,
			Status:      volumesmodels.VolumeStatusInUse,
			CreatedAt:   nil,
		}

		var state model.VolumeResourceModel
		MapVolumeToResourceModel(vol, &state)

		if !state.Description.IsNull() {
			t.Fatalf("Description = %v, want null", state.Description)
		}
		if !state.CreatedAt.IsNull() {
			t.Fatalf("CreatedAt = %v, want null", state.CreatedAt)
		}
	})

	t.Run("maps zero created_at to null", func(t *testing.T) {
		zero := time.Time{}
		vol := &volumesmodels.Volume{
			ID:        "vol-zero",
			Name:      "zero-time",
			Type:      "SSD",
			Size:      10,
			Status:    volumesmodels.VolumeStatusAvailable,
			CreatedAt: &zero,
		}

		var state model.VolumeResourceModel
		MapVolumeToResourceModel(vol, &state)

		if !state.CreatedAt.IsNull() {
			t.Fatalf("CreatedAt = %v, want null", state.CreatedAt)
		}
	})
}

func TestMapVolumeToDataModel(t *testing.T) {
	createdAt := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)

	t.Run("maps attachments sorted by server ID and omits empty server IDs", func(t *testing.T) {
		vol := &volumesmodels.Volume{
			ID:          "vol-1",
			Name:        "attached-vol",
			Description: "",
			Type:        "SSD",
			Size:        50,
			Status:      volumesmodels.VolumeStatusInUse,
			CreatedAt:   &createdAt,
			Attachments: []vpscommon.IDName{
				{ID: "srv-b", Name: "server-b"},
				{ID: "", Name: "ghost-server"},
				{ID: "srv-a", Name: "server-a"},
			},
		}

		got := MapVolumeToDataModel(vol)

		if !got.Description.IsNull() {
			t.Fatalf("Description = %v, want null", got.Description)
		}
		if got.CreatedAt.ValueString() != "2026-05-01T12:00:00Z" {
			t.Fatalf("CreatedAt = %q, want 2026-05-01T12:00:00Z", got.CreatedAt.ValueString())
		}
		if len(got.Attachments) != 2 {
			t.Fatalf("len(Attachments) = %d, want 2", len(got.Attachments))
		}
		if got.Attachments[0].ServerID.ValueString() != "srv-a" || got.Attachments[0].ServerName.ValueString() != "server-a" {
			t.Fatalf("Attachments[0] = %+v, want srv-a/server-a", got.Attachments[0])
		}
		if got.Attachments[1].ServerID.ValueString() != "srv-b" || got.Attachments[1].ServerName.ValueString() != "server-b" {
			t.Fatalf("Attachments[1] = %+v, want srv-b/server-b", got.Attachments[1])
		}
	})

	t.Run("returns empty non-nil attachments slice when unattached", func(t *testing.T) {
		vol := &volumesmodels.Volume{
			ID:     "vol-2",
			Name:   "free-vol",
			Type:   "SSD",
			Size:   10,
			Status: volumesmodels.VolumeStatusAvailable,
		}

		got := MapVolumeToDataModel(vol)
		if got.Attachments == nil {
			t.Fatal("Attachments is nil, want empty non-nil slice")
		}
		if len(got.Attachments) != 0 {
			t.Fatalf("len(Attachments) = %d, want 0", len(got.Attachments))
		}
	})
}

func TestBuildVolumeCreateRequest(t *testing.T) {
	plan := &model.VolumeResourceModel{
		Name:        types.StringValue("my-vol"),
		Description: types.StringValue("my desc"),
		Type:        types.StringValue("SSD"),
		Size:        types.Int64Value(40),
	}

	req := BuildVolumeCreateRequest(plan)
	if req.Name != "my-vol" || req.Description != "my desc" || req.Type != "SSD" || req.Size != 40 {
		t.Fatalf("unexpected create request: %+v", req)
	}

	planNullDesc := &model.VolumeResourceModel{
		Name:        types.StringValue("my-vol-2"),
		Description: types.StringNull(),
		Type:        types.StringValue("HDD"),
		Size:        types.Int64Value(10),
	}
	req2 := BuildVolumeCreateRequest(planNullDesc)
	if req2.Description != "" {
		t.Fatalf("Description = %q, want empty", req2.Description)
	}
}

func TestFormatAndParseVolumeAttachmentID(t *testing.T) {
	srvID := "11111111-1111-4111-8111-111111111111"
	volID := "22222222-2222-4222-8222-222222222222"

	id := FormatVolumeAttachmentID(srvID, volID)
	if id != srvID+"/"+volID {
		t.Fatalf("FormatVolumeAttachmentID = %q, want %q", id, srvID+"/"+volID)
	}

	gotSrv, gotVol, err := ParseVolumeAttachmentID(id)
	if err != nil {
		t.Fatalf("ParseVolumeAttachmentID returned unexpected error: %v", err)
	}
	if gotSrv != srvID || gotVol != volID {
		t.Fatalf("ParseVolumeAttachmentID = (%q, %q), want (%q, %q)", gotSrv, gotVol, srvID, volID)
	}

	for _, bad := range []string{"", "only-one", srvID + "/", "/" + volID, srvID + "/" + volID + "/extra", "not-a-uuid/" + volID, srvID + "/not-a-uuid"} {
		if _, _, err := ParseVolumeAttachmentID(bad); err == nil {
			t.Fatalf("ParseVolumeAttachmentID(%q) succeeded, want error", bad)
		}
	}
}

func TestIsVolumeErrorStatus(t *testing.T) {
	cases := []struct {
		status volumesmodels.VolumeStatus
		want   bool
	}{
		{"error", true},
		{"ERROR", true},
		{"Error", true},
		{"error_extending", true},
		{"ERROR_DELETING", true},
		{"Error_Attaching", true},
		{"error_", true},
		{"errors", false},
		{"available", false},
		{"in-use", false},
		{"DELETING", false},
		{"DELETED", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := IsVolumeErrorStatus(tc.status); got != tc.want {
			t.Errorf("IsVolumeErrorStatus(%q) = %v, want %v", tc.status, got, tc.want)
		}
	}
}

func TestClassifyVolumeAttachment(t *testing.T) {
	const (
		recSrv   = "11111111-1111-4111-8111-111111111111"
		otherSrv = "22222222-2222-4222-8222-222222222222"
	)

	cases := []struct {
		name         string
		vol          *volumesmodels.Volume
		notFound     bool
		wantObserved VolumeAttachmentState
		wantUnobs    VolumeAttachmentState
	}{
		{
			name:         "rule 1: HTTP 404 is detached",
			vol:          nil,
			notFound:     true,
			wantObserved: VolumeAttachmentDetached,
			wantUnobs:    VolumeAttachmentDetached,
		},
		{
			name: "rule 2: recorded server alone is attached",
			vol: &volumesmodels.Volume{
				ID:          "vol-1",
				Status:      volumesmodels.VolumeStatusInUse,
				Attachments: []vpscommon.IDName{{ID: recSrv, Name: "srv-1"}},
			},
			wantObserved: VolumeAttachmentAttached,
			wantUnobs:    VolumeAttachmentAttached,
		},
		{
			name: "rule 2: recorded server plus another server is attached",
			vol: &volumesmodels.Volume{
				ID:     "vol-1",
				Status: volumesmodels.VolumeStatusInUse,
				Attachments: []vpscommon.IDName{
					{ID: otherSrv, Name: "srv-2"},
					{ID: recSrv, Name: "srv-1"},
				},
			},
			wantObserved: VolumeAttachmentAttached,
			wantUnobs:    VolumeAttachmentAttached,
		},
		{
			name: "rule 2: recorded server plus empty server ID is attached",
			vol: &volumesmodels.Volume{
				ID:     "vol-1",
				Status: volumesmodels.VolumeStatusAvailable,
				Attachments: []vpscommon.IDName{
					{ID: "", Name: ""},
					{ID: recSrv, Name: "srv-1"},
				},
			},
			wantObserved: VolumeAttachmentAttached,
			wantUnobs:    VolumeAttachmentAttached,
		},
		{
			name: "rule 3: available plus entry without server ID is undetermined",
			vol: &volumesmodels.Volume{
				ID:          "vol-1",
				Status:      volumesmodels.VolumeStatusAvailable,
				Attachments: []vpscommon.IDName{{ID: "", Name: ""}},
			},
			wantObserved: VolumeAttachmentUndetermined,
			wantUnobs:    VolumeAttachmentUndetermined,
		},
		{
			name: "rule 3: entry without server ID plus another server is undetermined",
			vol: &volumesmodels.Volume{
				ID:     "vol-1",
				Status: volumesmodels.VolumeStatusInUse,
				Attachments: []vpscommon.IDName{
					{ID: otherSrv, Name: "srv-2"},
					{ID: "", Name: ""},
				},
			},
			wantObserved: VolumeAttachmentUndetermined,
			wantUnobs:    VolumeAttachmentUndetermined,
		},
		{
			name: "rule 4: only another server listed when in-use is detached",
			vol: &volumesmodels.Volume{
				ID:          "vol-1",
				Status:      volumesmodels.VolumeStatusInUse,
				Attachments: []vpscommon.IDName{{ID: otherSrv, Name: "srv-2"}},
			},
			wantObserved: VolumeAttachmentDetached,
			wantUnobs:    VolumeAttachmentDetached,
		},
		{
			name: "rule 4: detaching with only another server is detached",
			vol: &volumesmodels.Volume{
				ID:          "vol-1",
				Status:      volumesmodels.VolumeStatusDetaching,
				Attachments: []vpscommon.IDName{{ID: otherSrv, Name: "srv-2"}},
			},
			wantObserved: VolumeAttachmentDetached,
			wantUnobs:    VolumeAttachmentDetached,
		},
		{
			name: "rule 5: nothing listed and ERROR status is detached",
			vol: &volumesmodels.Volume{
				ID:     "vol-1",
				Status: "ERROR",
			},
			wantObserved: VolumeAttachmentDetached,
			wantUnobs:    VolumeAttachmentDetached,
		},
		{
			name: "rule 5: nothing listed and error_attaching status is detached",
			vol: &volumesmodels.Volume{
				ID:     "vol-1",
				Status: "error_attaching",
			},
			wantObserved: VolumeAttachmentDetached,
			wantUnobs:    VolumeAttachmentDetached,
		},
		{
			name: "rule 5: nothing listed and DELETING status is detached",
			vol: &volumesmodels.Volume{
				ID:     "vol-1",
				Status: "DELETING",
			},
			wantObserved: VolumeAttachmentDetached,
			wantUnobs:    VolumeAttachmentDetached,
		},
		{
			name: "rule 5: nothing listed and DELETED status is detached",
			vol: &volumesmodels.Volume{
				ID:     "vol-1",
				Status: "DELETED",
			},
			wantObserved: VolumeAttachmentDetached,
			wantUnobs:    VolumeAttachmentDetached,
		},
		{
			name: "rule 6: nothing listed and available depends on observed marker",
			vol: &volumesmodels.Volume{
				ID:     "vol-1",
				Status: volumesmodels.VolumeStatusAvailable,
			},
			wantObserved: VolumeAttachmentDetached,
			wantUnobs:    VolumeAttachmentUndetermined,
		},
		{
			name: "rule 7: nothing listed and detaching is undetermined",
			vol: &volumesmodels.Volume{
				ID:     "vol-1",
				Status: volumesmodels.VolumeStatusDetaching,
			},
			wantObserved: VolumeAttachmentUndetermined,
			wantUnobs:    VolumeAttachmentUndetermined,
		},
		{
			name: "rule 7: nothing listed and stale in-use is undetermined",
			vol: &volumesmodels.Volume{
				ID:     "vol-1",
				Status: volumesmodels.VolumeStatusInUse,
			},
			wantObserved: VolumeAttachmentUndetermined,
			wantUnobs:    VolumeAttachmentUndetermined,
		},
		{
			name: "rule 7: nothing listed and attaching is undetermined",
			vol: &volumesmodels.Volume{
				ID:     "vol-1",
				Status: "attaching",
			},
			wantObserved: VolumeAttachmentUndetermined,
			wantUnobs:    VolumeAttachmentUndetermined,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ClassifyVolumeAttachment(tc.vol, tc.notFound, recSrv, true); got != tc.wantObserved {
				t.Errorf("observed=true: got %v, want %v", got, tc.wantObserved)
			}
			if got := ClassifyVolumeAttachment(tc.vol, tc.notFound, recSrv, false); got != tc.wantUnobs {
				t.Errorf("observed=false: got %v, want %v", got, tc.wantUnobs)
			}
		})
	}
}

func TestPollVolumeAndConditions(t *testing.T) {
	origInterval := VolumePollInterval
	VolumePollInterval = 5 * time.Millisecond
	t.Cleanup(func() {
		VolumePollInterval = origInterval
	})

	notFoundErr := func() error {
		return fmt.Errorf("wrap: %w", cloudsdk.NewSDKError(http.StatusNotFound, 15000001, "not found", nil, nil))
	}
	transientErr := func() error {
		return fmt.Errorf("wrap: %w", cloudsdk.NewSDKError(http.StatusServiceUnavailable, 0, "service unavailable", nil, nil))
	}
	authErr := func() error {
		return fmt.Errorf("wrap: %w", cloudsdk.NewSDKError(http.StatusUnauthorized, 0, "unauthorized", nil, nil))
	}

	t.Run("create completes on available after creating and transient retry", func(t *testing.T) {
		step := 0
		getter := func(_ context.Context, id string) (*volumesmodels.Volume, error) {
			step++
			switch step {
			case 1:
				return &volumesmodels.Volume{ID: id, Status: volumesmodels.VolumeStatusCreating}, nil
			case 2:
				return nil, transientErr()
			default:
				return &volumesmodels.Volume{ID: id, Status: volumesmodels.VolumeStatusAvailable, Size: 10}, nil
			}
		}

		vol, err := WaitForVolumeCreate(t.Context(), getter, "vol-1", time.Second)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if vol == nil || vol.Status != volumesmodels.VolumeStatusAvailable {
			t.Fatalf("unexpected volume: %+v", vol)
		}
	})

	t.Run("create fails immediately on mixed-case error status with reason", func(t *testing.T) {
		for _, status := range []volumesmodels.VolumeStatus{"error", "ERROR", "Error_Creating"} {
			calls := 0
			getter := func(_ context.Context, id string) (*volumesmodels.Volume, error) {
				calls++
				return &volumesmodels.Volume{ID: id, Status: status, StatusReason: "quota exceeded"}, nil
			}
			_, err := WaitForVolumeCreate(t.Context(), getter, "vol-err", time.Second)
			if err == nil {
				t.Fatalf("status %q: expected error, got nil", status)
			}
			if calls != 1 {
				t.Fatalf("status %q: calls = %d, want 1", status, calls)
			}
			if !strings.Contains(err.Error(), "vol-err") || !strings.Contains(err.Error(), "quota exceeded") {
				t.Fatalf("status %q: error %q missing id or reason", status, err.Error())
			}
		}
	})

	t.Run("create fails immediately on 404", func(t *testing.T) {
		calls := 0
		getter := func(_ context.Context, _ string) (*volumesmodels.Volume, error) {
			calls++
			return nil, notFoundErr()
		}
		_, err := WaitForVolumeCreate(t.Context(), getter, "vol-404", time.Second)
		if err == nil || calls != 1 {
			t.Fatalf("err=%v calls=%d, want immediate error on 1 call", err, calls)
		}
	})

	t.Run("extend waits through stale size and completes on exact size for available and in-use", func(t *testing.T) {
		for _, settled := range []volumesmodels.VolumeStatus{volumesmodels.VolumeStatusAvailable, volumesmodels.VolumeStatusInUse} {
			step := 0
			getter := func(_ context.Context, id string) (*volumesmodels.Volume, error) {
				step++
				switch step {
				case 1:
					return &volumesmodels.Volume{ID: id, Status: volumesmodels.VolumeStatusExtending, Size: 10}, nil
				case 2:
					// Status settled before size synchronized (stale).
					return &volumesmodels.Volume{ID: id, Status: settled, Size: 10}, nil
				default:
					return &volumesmodels.Volume{ID: id, Status: settled, Size: 20}, nil
				}
			}
			vol, err := WaitForVolumeExtend(t.Context(), getter, "vol-ext", 20, time.Second)
			if err != nil {
				t.Fatalf("settled=%q: unexpected error: %v", settled, err)
			}
			if vol == nil || vol.Size != 20 {
				t.Fatalf("settled=%q: vol=%+v, want size 20", settled, vol)
			}
		}
	})

	t.Run("extend fails immediately when settled size exceeds target and returns observed volume", func(t *testing.T) {
		calls := 0
		getter := func(_ context.Context, id string) (*volumesmodels.Volume, error) {
			calls++
			return &volumesmodels.Volume{ID: id, Status: volumesmodels.VolumeStatusAvailable, Size: 30}, nil
		}
		vol, err := WaitForVolumeExtend(t.Context(), getter, "vol-over", 20, time.Second)
		if err == nil {
			t.Fatal("expected error for oversized volume, got nil")
		}
		if calls != 1 {
			t.Fatalf("calls = %d, want 1", calls)
		}
		if vol == nil || vol.Size != 30 {
			t.Fatalf("expected observed volume with size 30, got %+v", vol)
		}
		if !strings.Contains(err.Error(), "30") || !strings.Contains(err.Error(), "20") {
			t.Fatalf("error %q should include both observed (30) and target (20) sizes", err.Error())
		}
	})

	t.Run("extend fails immediately on error_extending and 404", func(t *testing.T) {
		getterErr := func(_ context.Context, id string) (*volumesmodels.Volume, error) {
			return &volumesmodels.Volume{ID: id, Status: "ERROR_EXTENDING", StatusReason: "backend full", Size: 10}, nil
		}
		_, err := WaitForVolumeExtend(t.Context(), getterErr, "vol-ext-err", 20, time.Second)
		if err == nil || !strings.Contains(err.Error(), "backend full") {
			t.Fatalf("got err=%v, want error containing reason", err)
		}

		getter404 := func(_ context.Context, _ string) (*volumesmodels.Volume, error) {
			return nil, notFoundErr()
		}
		_, err = WaitForVolumeExtend(t.Context(), getter404, "vol-ext-404", 20, time.Second)
		if err == nil {
			t.Fatal("expected error on 404 during extend")
		}
	})

	t.Run("delete ignores error and DELETED 200 and completes on 404", func(t *testing.T) {
		step := 0
		getter := func(_ context.Context, id string) (*volumesmodels.Volume, error) {
			step++
			switch step {
			case 1:
				return &volumesmodels.Volume{ID: id, Status: "ERROR"}, nil
			case 2:
				return &volumesmodels.Volume{ID: id, Status: "DELETING"}, nil
			case 3:
				return &volumesmodels.Volume{ID: id, Status: "DELETED"}, nil
			case 4:
				return nil, transientErr()
			default:
				return nil, notFoundErr()
			}
		}
		if err := WaitForVolumeDelete(t.Context(), getter, "vol-del", time.Second); err != nil {
			t.Fatalf("unexpected delete error: %v", err)
		}
		if step != 5 {
			t.Fatalf("step = %d, want 5", step)
		}
	})

	t.Run("attach completes when server is listed and status is in-use", func(t *testing.T) {
		step := 0
		observed := false
		getter := func(_ context.Context, id string) (*volumesmodels.Volume, error) {
			step++
			switch step {
			case 1:
				return &volumesmodels.Volume{ID: id, Status: volumesmodels.VolumeStatusAvailable}, nil
			case 2:
				return &volumesmodels.Volume{
					ID:          id,
					Status:      "attaching",
					Attachments: []vpscommon.IDName{{ID: "srv-1", Name: "s1"}},
				}, nil
			default:
				return &volumesmodels.Volume{
					ID:          id,
					Status:      volumesmodels.VolumeStatusInUse,
					Attachments: []vpscommon.IDName{{ID: "srv-1", Name: "s1"}},
				}, nil
			}
		}
		vol, err := WaitForVolumeAttach(t.Context(), getter, "srv-1", "vol-att", time.Second, func() {
			observed = true
		})
		if err != nil {
			t.Fatalf("unexpected attach error: %v", err)
		}
		if !observed {
			t.Fatal("expected onObserved callback to be invoked")
		}
		if vol == nil || vol.Status != volumesmodels.VolumeStatusInUse {
			t.Fatalf("unexpected vol: %+v", vol)
		}
	})

	t.Run("attach fails immediately on error status or 404", func(t *testing.T) {
		_, err := WaitForVolumeAttach(t.Context(), func(_ context.Context, id string) (*volumesmodels.Volume, error) {
			return &volumesmodels.Volume{ID: id, Status: "ERROR", StatusReason: "attach failed"}, nil
		}, "srv-1", "vol-att", time.Second, nil)
		if err == nil || !strings.Contains(err.Error(), "attach failed") {
			t.Fatalf("expected error status failure, got %v", err)
		}

		_, err = WaitForVolumeAttach(t.Context(), func(_ context.Context, _ string) (*volumesmodels.Volume, error) {
			return nil, notFoundErr()
		}, "srv-1", "vol-att", time.Second, nil)
		if err == nil {
			t.Fatal("expected 404 failure on attach")
		}
	})

	t.Run("detach condition fails on error status only while recorded server is attached", func(t *testing.T) {
		cond := VolumeDetachCondition("srv-1", "vol-1", true)
		done, err := cond(t.Context(), &volumesmodels.Volume{
			ID:           "vol-1",
			Status:       "ERROR_DETACHING",
			StatusReason: "cinder error",
			Attachments:  []vpscommon.IDName{{ID: "srv-1", Name: "s1"}},
		}, false)
		if done || err == nil || !strings.Contains(err.Error(), "cinder error") {
			t.Fatalf("done=%v err=%v, want immediate error with reason", done, err)
		}

		// Error status with no attachments is classified as detached (rule 5).
		done, err = cond(t.Context(), &volumesmodels.Volume{
			ID:     "vol-1",
			Status: "ERROR",
		}, false)
		if !done || err != nil {
			t.Fatalf("done=%v err=%v, want done=true err=nil", done, err)
		}

		// 404 completes detach.
		done, err = cond(t.Context(), nil, true)
		if !done || err != nil {
			t.Fatalf("404: done=%v err=%v, want done=true err=nil", done, err)
		}
	})

	t.Run("mismatched or empty ID fails immediately", func(t *testing.T) {
		for _, returned := range []*volumesmodels.Volume{nil, {}, {ID: "wrong-id", Status: volumesmodels.VolumeStatusAvailable}} {
			calls := 0
			_, err := PollVolume(t.Context(), func(_ context.Context, _ string) (*volumesmodels.Volume, error) {
				calls++
				return returned, nil
			}, "vol-expected", "create", time.Second, VolumeCreateCondition("vol-expected"))
			if err == nil || calls != 1 {
				t.Fatalf("returned=%+v: err=%v calls=%d, want immediate error on 1 call", returned, err, calls)
			}
		}
	})

	t.Run("non-transient failure stops immediately without retry", func(t *testing.T) {
		calls := 0
		_, err := WaitForVolumeCreate(t.Context(), func(_ context.Context, _ string) (*volumesmodels.Volume, error) {
			calls++
			return nil, authErr()
		}, "vol-auth", time.Second)
		if err == nil || calls != 1 {
			t.Fatalf("err=%v calls=%d, want immediate failure on 1 call", err, calls)
		}
	})

	t.Run("cancellation stops immediately", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		calls := 0
		_, err := WaitForVolumeCreate(ctx, func(_ context.Context, id string) (*volumesmodels.Volume, error) {
			calls++
			cancel()
			return &volumesmodels.Volume{ID: id, Status: volumesmodels.VolumeStatusCreating}, nil
		}, "vol-cancel", time.Second)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err=%v, want context.Canceled", err)
		}
		if calls != 1 {
			t.Fatalf("calls = %d, want 1", calls)
		}
	})

	t.Run("timeout includes operation, volume ID, and last observed status", func(t *testing.T) {
		_, err := WaitForVolumeCreate(t.Context(), func(_ context.Context, id string) (*volumesmodels.Volume, error) {
			return &volumesmodels.Volume{ID: id, Status: volumesmodels.VolumeStatusCreating}, nil
		}, "vol-timeout", 30*time.Millisecond)
		if err == nil {
			t.Fatal("expected timeout error, got nil")
		}
		var timeoutErr *VolumeWaitTimeoutError
		if !errors.As(err, &timeoutErr) {
			t.Fatalf("expected *VolumeWaitTimeoutError, got %T (%v)", err, err)
		}
		if timeoutErr.LastStatus != "creating" {
			t.Fatalf("LastStatus = %q, want creating", timeoutErr.LastStatus)
		}
		msg := err.Error()
		if !strings.Contains(msg, "vol-timeout") || !strings.Contains(msg, "create") || !strings.Contains(msg, "creating") {
			t.Fatalf("timeout error %q missing volume ID, operation, or last status", msg)
		}
	})

	t.Run("condition blocking across deadline returns VolumeWaitTimeoutError with last status", func(t *testing.T) {
		_, err := PollVolume(t.Context(), func(_ context.Context, id string) (*volumesmodels.Volume, error) {
			return &volumesmodels.Volume{ID: id, Status: volumesmodels.VolumeStatusInUse}, nil
		}, "vol-cond-timeout", "detach", 30*time.Millisecond, func(pollCtx context.Context, _ *volumesmodels.Volume, _ bool) (bool, error) {
			<-pollCtx.Done()
			return false, fmt.Errorf("wrapped: %w", pollCtx.Err())
		})
		var timeoutErr *VolumeWaitTimeoutError
		if !errors.As(err, &timeoutErr) {
			t.Fatalf("expected *VolumeWaitTimeoutError, got %T (%v)", err, err)
		}
		if timeoutErr.LastStatus != "in-use" || timeoutErr.Operation != "detach" {
			t.Fatalf("unexpected timeoutErr: %+v", timeoutErr)
		}
	})

	t.Run("condition canceled via parent context returns context.Canceled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		_, err := PollVolume(ctx, func(_ context.Context, id string) (*volumesmodels.Volume, error) {
			return &volumesmodels.Volume{ID: id, Status: volumesmodels.VolumeStatusInUse}, nil
		}, "vol-cond-cancel", "detach", time.Second, func(pollCtx context.Context, _ *volumesmodels.Volume, _ bool) (bool, error) {
			cancel()
			<-pollCtx.Done()
			return false, fmt.Errorf("wrapped: %w", pollCtx.Err())
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	})
}

func TestFilterVolumes(t *testing.T) {
	t1 := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	vols := []*volumesmodels.Volume{
		{
			ID:          "vol-c",
			Name:        "gamma",
			Description: "",
			Type:        "HDD",
			Size:        30,
			Status:      "ERROR",
			CreatedAt:   &t1,
			Attachments: []vpscommon.IDName{
				{ID: "", Name: "ghost"},
				{ID: "srv-2", Name: "server-2"},
				{ID: "srv-1", Name: "server-1"},
			},
		},
		{
			ID:          "vol-a",
			Name:        "Alpha",
			Description: "first volume",
			Type:        "SSD",
			Size:        10,
			Status:      volumesmodels.VolumeStatusAvailable,
			CreatedAt:   &t1,
		},
		{
			ID:        "vol-b",
			Name:      "beta",
			Type:      "SSD",
			Size:      20,
			Status:    volumesmodels.VolumeStatusInUse,
			CreatedAt: &t1,
		},
	}

	t.Run("no filters returns all sorted by ID ascending", func(t *testing.T) {
		got := FilterVolumes(vols, &model.VolumesDataSourceModel{})
		if len(got) != 3 || got[0].ID != "vol-a" || got[1].ID != "vol-b" || got[2].ID != "vol-c" {
			t.Fatalf("unexpected order/len: %+v", got)
		}
	})

	t.Run("id, name, and type filters are exact and case-sensitive", func(t *testing.T) {
		if got := FilterVolumes(vols, &model.VolumesDataSourceModel{ID: types.StringValue("vol-b")}); len(got) != 1 || got[0].ID != "vol-b" {
			t.Fatalf("ID filter failed: %+v", got)
		}
		if got := FilterVolumes(vols, &model.VolumesDataSourceModel{ID: types.StringValue("VOL-B")}); len(got) != 0 {
			t.Fatalf("ID filter must be case-sensitive: %+v", got)
		}
		if got := FilterVolumes(vols, &model.VolumesDataSourceModel{Name: types.StringValue("Alpha")}); len(got) != 1 || got[0].ID != "vol-a" {
			t.Fatalf("Name filter failed: %+v", got)
		}
		if got := FilterVolumes(vols, &model.VolumesDataSourceModel{Name: types.StringValue("alpha")}); len(got) != 0 {
			t.Fatalf("Name filter must be case-sensitive: %+v", got)
		}
		if got := FilterVolumes(vols, &model.VolumesDataSourceModel{Type: types.StringValue("SSD")}); len(got) != 2 || got[0].ID != "vol-a" || got[1].ID != "vol-b" {
			t.Fatalf("Type filter failed: %+v", got)
		}
		if got := FilterVolumes(vols, &model.VolumesDataSourceModel{Type: types.StringValue("ssd")}); len(got) != 0 {
			t.Fatalf("Type filter must be case-sensitive: %+v", got)
		}
	})

	t.Run("status filter is case-insensitive and preserves reported status", func(t *testing.T) {
		got := FilterVolumes(vols, &model.VolumesDataSourceModel{Status: types.StringValue("error")})
		if len(got) != 1 || got[0].ID != "vol-c" || got[0].Status != "ERROR" {
			t.Fatalf("status filter failed: %+v", got)
		}
		mapped := MapVolumeToDataModel(got[0])
		if !mapped.Description.IsNull() {
			t.Fatalf("expected null description, got %v", mapped.Description)
		}
		if len(mapped.Attachments) != 2 || mapped.Attachments[0].ServerID.ValueString() != "srv-1" || mapped.Attachments[1].ServerID.ValueString() != "srv-2" {
			t.Fatalf("expected unidentified attachment omitted and remaining sorted, got %+v", mapped.Attachments)
		}
	})

	t.Run("multiple filters combine with AND semantics and no match returns empty", func(t *testing.T) {
		got := FilterVolumes(vols, &model.VolumesDataSourceModel{
			Type:   types.StringValue("SSD"),
			Status: types.StringValue("IN-USE"),
		})
		if len(got) != 1 || got[0].ID != "vol-b" {
			t.Fatalf("AND filter failed: %+v", got)
		}
		empty := FilterVolumes(vols, &model.VolumesDataSourceModel{
			Type:   types.StringValue("SSD"),
			Status: types.StringValue("error"),
		})
		if len(empty) != 0 {
			t.Fatalf("expected empty result, got %+v", empty)
		}
	})
}
