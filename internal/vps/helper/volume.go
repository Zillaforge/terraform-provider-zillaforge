// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package helper

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	volumesmodels "github.com/Zillaforge/cloud-sdk/models/vps/volumes"
	"github.com/Zillaforge/terraform-provider-zillaforge/internal/vps/model"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"
)

// DefaultVolumeTimeout is the default timeout for volume and volume attachment wait operations.
const DefaultVolumeTimeout = 10 * time.Minute

// VolumePollInterval controls how frequently volume waiters poll the API.
// Tests may override this value to avoid multi-second delays.
var VolumePollInterval = 2 * time.Second

// VolumeWaitClock optionally overrides time progression for volume polling in tests.
// When nil, real wall-clock time is used.
type VolumeWaitClock interface {
	Now() time.Time
	Sleep(ctx context.Context, d time.Duration) error
}

// VolumeClock overrides the clock used by PollVolume when non-nil (for tests).
var VolumeClock VolumeWaitClock

// VolumeGetter retrieves a volume by ID for polling.
type VolumeGetter func(ctx context.Context, volumeID string) (*volumesmodels.Volume, error)

// VolumePollCondition evaluates a single poll response.
// The provided ctx is the active polling context (carrying cancellation and timeout).
// When notFound is true, vol is nil (confirmed HTTP 404).
// Returning done=true completes polling successfully; returning a non-nil error fails immediately.
type VolumePollCondition func(ctx context.Context, vol *volumesmodels.Volume, notFound bool) (done bool, err error)

// VolumeAttachmentState classifies whether a (server_id, volume_id) pair is attached, detached, or undetermined.
type VolumeAttachmentState int

const (
	// VolumeAttachmentDetached means the pair is confirmed absent.
	VolumeAttachmentDetached VolumeAttachmentState = iota
	// VolumeAttachmentAttached means the recorded server is listed in the volume's attachments.
	VolumeAttachmentAttached
	// VolumeAttachmentUndetermined means the pair's state cannot be concluded yet.
	VolumeAttachmentUndetermined
)

// String returns a human-readable label for a VolumeAttachmentState.
func (s VolumeAttachmentState) String() string {
	switch s {
	case VolumeAttachmentDetached:
		return "detached"
	case VolumeAttachmentAttached:
		return "attached"
	case VolumeAttachmentUndetermined:
		return "undetermined"
	default:
		return fmt.Sprintf("unknown(%d)", int(s))
	}
}

// VolumeWaitTimeoutError reports that a volume polling operation exceeded its configured timeout.
type VolumeWaitTimeoutError struct {
	Operation  string
	VolumeID   string
	Timeout    time.Duration
	LastStatus string
	LastErr    error
}

// Error implements error.
func (e *VolumeWaitTimeoutError) Error() string {
	status := e.LastStatus
	if status == "" {
		status = "unknown"
	}
	if e.LastErr != nil {
		return fmt.Sprintf("timeout waiting for volume %s %s after %s (last status: %s, last error: %s)", e.VolumeID, e.Operation, e.Timeout, status, e.LastErr.Error())
	}
	return fmt.Sprintf("timeout waiting for volume %s %s after %s (last status: %s)", e.VolumeID, e.Operation, e.Timeout, status)
}

// Unwrap returns the last transient error encountered before timeout, if any.
func (e *VolumeWaitTimeoutError) Unwrap() error {
	return e.LastErr
}

var volumeUUIDRegex = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func formatVolumeCreatedAt(createdAt *time.Time) types.String {
	if createdAt == nil || createdAt.IsZero() {
		return types.StringNull()
	}
	return types.StringValue(createdAt.UTC().Format(time.RFC3339))
}

// MapVolumeToResourceModel maps a cloud-SDK Volume onto a VolumeResourceModel,
// preserving non-API fields such as Timeouts on data.
func MapVolumeToResourceModel(vol *volumesmodels.Volume, data *model.VolumeResourceModel) {
	data.ID = types.StringValue(vol.ID)
	data.Name = types.StringValue(vol.Name)
	data.Description = types.StringPointerValue(stringPointerOrNull(vol.Description))
	data.Type = types.StringValue(vol.Type)
	data.Size = types.Int64Value(int64(vol.Size))
	data.Status = types.StringValue(string(vol.Status))
	data.CreatedAt = formatVolumeCreatedAt(vol.CreatedAt)
}

// MapVolumeToDataModel maps a cloud-SDK Volume to a zillaforge_volumes data source entry.
// Attachments without a server ID are omitted, and remaining attachments are sorted by server ID.
func MapVolumeToDataModel(vol *volumesmodels.Volume) model.VolumeDataModel {
	attachments := make([]model.VolumeAttachmentDataModel, 0, len(vol.Attachments))
	for _, att := range vol.Attachments {
		if att.ID == "" {
			continue
		}
		attachments = append(attachments, model.VolumeAttachmentDataModel{
			ServerID:   types.StringValue(att.ID),
			ServerName: types.StringValue(att.Name),
		})
	}
	sort.Slice(attachments, func(i, j int) bool {
		return attachments[i].ServerID.ValueString() < attachments[j].ServerID.ValueString()
	})

	return model.VolumeDataModel{
		ID:          types.StringValue(vol.ID),
		Name:        types.StringValue(vol.Name),
		Description: types.StringPointerValue(stringPointerOrNull(vol.Description)),
		Type:        types.StringValue(vol.Type),
		Size:        types.Int64Value(int64(vol.Size)),
		Status:      types.StringValue(string(vol.Status)),
		CreatedAt:   formatVolumeCreatedAt(vol.CreatedAt),
		Attachments: attachments,
	}
}

// BuildVolumeCreateRequest constructs a CreateVolumeRequest from a VolumeResourceModel.
func BuildVolumeCreateRequest(plan *model.VolumeResourceModel) *volumesmodels.CreateVolumeRequest {
	req := &volumesmodels.CreateVolumeRequest{
		Name: plan.Name.ValueString(),
		Type: plan.Type.ValueString(),
		Size: int(plan.Size.ValueInt64()),
	}
	if !plan.Description.IsNull() && !plan.Description.IsUnknown() {
		req.Description = plan.Description.ValueString()
	}
	return req
}

// FormatVolumeAttachmentID returns the canonical composite ID "server_id/volume_id".
func FormatVolumeAttachmentID(serverID, volumeID string) string {
	return serverID + "/" + volumeID
}

// ParseVolumeAttachmentID parses and validates a "server_id/volume_id" attachment identifier.
func ParseVolumeAttachmentID(id string) (string, string, error) {
	parts := strings.Split(id, "/")
	if len(parts) != 2 || !volumeUUIDRegex.MatchString(parts[0]) || !volumeUUIDRegex.MatchString(parts[1]) {
		return "", "", fmt.Errorf("invalid volume attachment ID %q: expected <server_id>/<volume_id> with valid lowercase UUIDs", id)
	}
	return parts[0], parts[1], nil
}

// IsVolumeErrorStatus reports whether status is "error" or starts with "error_", ignoring case.
func IsVolumeErrorStatus(status volumesmodels.VolumeStatus) bool {
	s := strings.ToLower(string(status))
	return s == "error" || strings.HasPrefix(s, "error_")
}

// IsVolumeStatus reports whether status equals target ignoring ASCII case.
func IsVolumeStatus(status volumesmodels.VolumeStatus, target string) bool {
	return strings.EqualFold(string(status), target)
}

// IsValidVolumeResponse reports whether vol is non-nil and carries the expected non-empty ID.
func IsValidVolumeResponse(vol *volumesmodels.Volume, expectedID string) bool {
	if vol == nil || vol.ID == "" {
		return false
	}
	if expectedID != "" && vol.ID != expectedID {
		return false
	}
	return true
}

// ClassifyVolumeAttachment classifies the recorded (serverID, volume) pair using the ordered rules:
// 1. HTTP 404 -> detached
// 2. Recorded server is listed -> attached
// 3. Any attachment has an empty server ID -> undetermined
// 4. One or more other servers are listed -> detached
// 5. Nothing listed; status is an error, DELETING, or DELETED -> detached
// 6. Nothing listed; status is available -> detached if observed, else undetermined
// 7. Anything else -> undetermined.
func ClassifyVolumeAttachment(vol *volumesmodels.Volume, notFound bool, serverID string, observed bool) VolumeAttachmentState {
	if notFound {
		return VolumeAttachmentDetached
	}
	if vol == nil {
		return VolumeAttachmentUndetermined
	}

	hasEmptyServerID := false
	for _, att := range vol.Attachments {
		if serverID != "" && att.ID == serverID {
			return VolumeAttachmentAttached
		}
		if att.ID == "" {
			hasEmptyServerID = true
		}
	}
	if hasEmptyServerID {
		return VolumeAttachmentUndetermined
	}
	if len(vol.Attachments) > 0 {
		return VolumeAttachmentDetached
	}

	if IsVolumeErrorStatus(vol.Status) || IsVolumeStatus(vol.Status, "deleting") || IsVolumeStatus(vol.Status, "deleted") {
		return VolumeAttachmentDetached
	}
	if IsVolumeStatus(vol.Status, "available") {
		if observed {
			return VolumeAttachmentDetached
		}
		return VolumeAttachmentUndetermined
	}
	return VolumeAttachmentUndetermined
}

func formatVolumeStatusError(prefix string, status volumesmodels.VolumeStatus, reason string) error {
	if reason != "" {
		return fmt.Errorf("%s: status %q (%s)", prefix, status, reason)
	}
	return fmt.Errorf("%s: status %q", prefix, status)
}

// VolumeCreateCondition completes when the volume reaches status "available" and fails immediately on error status or 404.
func VolumeCreateCondition(volumeID string) VolumePollCondition {
	return func(_ context.Context, vol *volumesmodels.Volume, notFound bool) (bool, error) {
		if notFound {
			return false, fmt.Errorf("volume %s was not found (HTTP 404) while waiting for create", volumeID)
		}
		if IsVolumeErrorStatus(vol.Status) {
			return false, formatVolumeStatusError(fmt.Sprintf("volume %s entered error state during create", volumeID), vol.Status, vol.StatusReason)
		}
		if IsVolumeStatus(vol.Status, "available") {
			return true, nil
		}
		return false, nil
	}
}

// VolumeExtendCondition completes when size equals targetSize and status is "available" or "in-use",
// and fails immediately on error status, 404, or a settled size greater than targetSize.
func VolumeExtendCondition(volumeID string, targetSize int) VolumePollCondition {
	return func(_ context.Context, vol *volumesmodels.Volume, notFound bool) (bool, error) {
		if notFound {
			return false, fmt.Errorf("volume %s was not found (HTTP 404) while waiting for extend", volumeID)
		}
		if IsVolumeErrorStatus(vol.Status) {
			return false, formatVolumeStatusError(fmt.Sprintf("volume %s entered error state during extend", volumeID), vol.Status, vol.StatusReason)
		}
		if IsVolumeStatus(vol.Status, "available") || IsVolumeStatus(vol.Status, "in-use") {
			if vol.Size == targetSize {
				return true, nil
			}
			if vol.Size > targetSize {
				return false, fmt.Errorf("volume %s settled at %d GB, which is larger than requested size %d GB", volumeID, vol.Size, targetSize)
			}
		}
		return false, nil
	}
}

// VolumeDeleteCondition completes only on confirmed HTTP 404.
func VolumeDeleteCondition() VolumePollCondition {
	return func(_ context.Context, _ *volumesmodels.Volume, notFound bool) (bool, error) {
		return notFound, nil
	}
}

// VolumeAttachCondition completes when serverID is listed in attachments and status is "in-use",
// invoking onObserved the first time serverID is listed regardless of status, and failing immediately on error status or 404.
func VolumeAttachCondition(serverID, volumeID string, onObserved func()) VolumePollCondition {
	seen := false
	return func(_ context.Context, vol *volumesmodels.Volume, notFound bool) (bool, error) {
		if notFound {
			return false, fmt.Errorf("volume %s was not found (HTTP 404) while waiting for attach to server %s", volumeID, serverID)
		}
		attached := false
		for _, att := range vol.Attachments {
			if att.ID == serverID {
				attached = true
				break
			}
		}
		if attached && !seen {
			seen = true
			if onObserved != nil {
				onObserved()
			}
		}
		if IsVolumeErrorStatus(vol.Status) {
			return false, formatVolumeStatusError(fmt.Sprintf("volume %s entered error state while attaching to server %s", volumeID, serverID), vol.Status, vol.StatusReason)
		}
		if attached && IsVolumeStatus(vol.Status, "in-use") {
			return true, nil
		}
		return false, nil
	}
}

// VolumeDetachCondition completes when ClassifyVolumeAttachment reports detached,
// and fails immediately when the volume is in an error status while the recorded server is still attached.
func VolumeDetachCondition(serverID, volumeID string, observed bool) VolumePollCondition {
	return func(_ context.Context, vol *volumesmodels.Volume, notFound bool) (bool, error) {
		state := ClassifyVolumeAttachment(vol, notFound, serverID, observed)
		switch state {
		case VolumeAttachmentDetached:
			return true, nil
		case VolumeAttachmentAttached:
			if IsVolumeErrorStatus(vol.Status) {
				return false, formatVolumeStatusError(fmt.Sprintf("volume %s entered error state while detaching from server %s", volumeID, serverID), vol.Status, vol.StatusReason)
			}
			return false, nil
		default:
			return false, nil
		}
	}
}

// PollVolume polls getter immediately and then every VolumePollInterval until condition returns done=true,
// fails immediately on non-transient errors, mismatched volume IDs, condition errors, or context cancellation,
// and retries transient errors until timeout expires.
func PollVolume(ctx context.Context, getter VolumeGetter, volumeID, operation string, timeout time.Duration, condition VolumePollCondition) (*volumesmodels.Volume, error) {
	if getter == nil {
		return nil, fmt.Errorf("waiting for volume %s %s: volume getter is required", volumeID, operation)
	}
	if volumeID == "" {
		return nil, fmt.Errorf("waiting for volume %s: volume ID is required", operation)
	}
	if condition == nil {
		return nil, fmt.Errorf("waiting for volume %s %s: condition is required", volumeID, operation)
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("waiting for volume %s %s: %w", volumeID, operation, err)
	}

	interval := VolumePollInterval
	if interval <= 0 {
		interval = 2 * time.Second
	}

	clock := VolumeClock
	var waitCtx context.Context
	var cancel context.CancelFunc
	var deadline time.Time
	if clock != nil {
		waitCtx = ctx
		deadline = clock.Now().Add(timeout)
	} else {
		waitCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	var lastStatus string
	var lastErr error
	var lastVol *volumesmodels.Volume

	makeTimeoutErr := func() error {
		return &VolumeWaitTimeoutError{
			Operation:  operation,
			VolumeID:   volumeID,
			Timeout:    timeout,
			LastStatus: lastStatus,
			LastErr:    lastErr,
		}
	}

	formatWithLastStatus := func(err error) error {
		if lastStatus != "" && !strings.Contains(err.Error(), lastStatus) {
			return fmt.Errorf("%w (last status: %s)", err, lastStatus)
		}
		return err
	}

	pollOnce := func() (*volumesmodels.Volume, bool, error) {
		vol, err := getter(waitCtx, volumeID)
		if err != nil {
			if IsNotFound(err) {
				lastErr = nil
				done, condErr := condition(waitCtx, nil, true)
				if condErr != nil {
					if ctx.Err() != nil {
						return nil, false, formatWithLastStatus(fmt.Errorf("waiting for volume %s %s: %w", volumeID, operation, ctx.Err()))
					}
					if clock == nil && waitCtx.Err() != nil && errors.Is(condErr, context.DeadlineExceeded) {
						return nil, false, makeTimeoutErr()
					}
					return nil, false, formatWithLastStatus(condErr)
				}
				return nil, done, nil
			}

			if ctx.Err() != nil {
				return lastVol, false, formatWithLastStatus(fmt.Errorf("waiting for volume %s %s: %w", volumeID, operation, ctx.Err()))
			}

			if !IsTransientError(err) {
				if clock == nil && waitCtx.Err() != nil && errors.Is(err, context.DeadlineExceeded) {
					return lastVol, false, makeTimeoutErr()
				}
				return lastVol, false, formatWithLastStatus(err)
			}

			lastErr = err
			tflog.Warn(ctx, "Transient error while polling volume; retrying", map[string]interface{}{
				"volume_id": volumeID,
				"operation": operation,
				"error":     err.Error(),
			})
			if clock == nil && waitCtx.Err() != nil {
				return lastVol, false, makeTimeoutErr()
			}
			return lastVol, false, nil
		}

		if !IsValidVolumeResponse(vol, volumeID) {
			gotID := ""
			if vol != nil {
				gotID = vol.ID
			}
			return lastVol, false, formatWithLastStatus(fmt.Errorf("waiting for volume %s %s: returned empty or mismatched volume response (got id %q)", volumeID, operation, gotID))
		}

		lastErr = nil
		lastVol = vol
		lastStatus = string(vol.Status)

		done, condErr := condition(waitCtx, vol, false)
		if condErr != nil {
			if ctx.Err() != nil {
				return vol, false, formatWithLastStatus(fmt.Errorf("waiting for volume %s %s: %w", volumeID, operation, ctx.Err()))
			}
			if clock == nil && waitCtx.Err() != nil && errors.Is(condErr, context.DeadlineExceeded) {
				return vol, false, makeTimeoutErr()
			}
			return vol, false, condErr
		}
		return vol, done, nil
	}

	for {
		vol, done, err := pollOnce()
		if err != nil {
			return vol, err
		}
		if done {
			return vol, nil
		}

		if clock != nil {
			if err := ctx.Err(); err != nil {
				return lastVol, formatWithLastStatus(fmt.Errorf("waiting for volume %s %s: %w", volumeID, operation, err))
			}
			remaining := deadline.Sub(clock.Now())
			if remaining <= 0 {
				return lastVol, makeTimeoutErr()
			}
			sleepDur := interval
			if remaining < sleepDur {
				sleepDur = remaining
			}
			if err := clock.Sleep(ctx, sleepDur); err != nil {
				return lastVol, formatWithLastStatus(fmt.Errorf("waiting for volume %s %s: %w", volumeID, operation, err))
			}
			continue
		}

		if ctx.Err() != nil {
			return lastVol, formatWithLastStatus(fmt.Errorf("waiting for volume %s %s: %w", volumeID, operation, ctx.Err()))
		}

		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return lastVol, formatWithLastStatus(fmt.Errorf("waiting for volume %s %s: %w", volumeID, operation, ctx.Err()))
		case <-waitCtx.Done():
			timer.Stop()
			if ctx.Err() != nil {
				return lastVol, formatWithLastStatus(fmt.Errorf("waiting for volume %s %s: %w", volumeID, operation, ctx.Err()))
			}
			return lastVol, makeTimeoutErr()
		case <-timer.C:
		}
	}
}

// WaitForVolumeCreate waits until the created volume reaches "available".
func WaitForVolumeCreate(ctx context.Context, getter VolumeGetter, volumeID string, timeout time.Duration) (*volumesmodels.Volume, error) {
	return PollVolume(ctx, getter, volumeID, "create", timeout, VolumeCreateCondition(volumeID))
}

// WaitForVolumeExtend waits until the extended volume reports exact targetSize and a settled status ("available" or "in-use").
func WaitForVolumeExtend(ctx context.Context, getter VolumeGetter, volumeID string, targetSize int, timeout time.Duration) (*volumesmodels.Volume, error) {
	return PollVolume(ctx, getter, volumeID, "extend", timeout, VolumeExtendCondition(volumeID, targetSize))
}

// WaitForVolumeDelete waits until looking up the volume returns HTTP 404.
func WaitForVolumeDelete(ctx context.Context, getter VolumeGetter, volumeID string, timeout time.Duration) error {
	_, err := PollVolume(ctx, getter, volumeID, "delete", timeout, VolumeDeleteCondition())
	return err
}

// WaitForVolumeAttach waits until the volume lists serverID in attachments and reaches status "in-use".
func WaitForVolumeAttach(ctx context.Context, getter VolumeGetter, serverID, volumeID string, timeout time.Duration, onObserved func()) (*volumesmodels.Volume, error) {
	return PollVolume(ctx, getter, volumeID, "attach", timeout, VolumeAttachCondition(serverID, volumeID, onObserved))
}

// FilterVolumes applies client-side AND filtering to a volume list and returns matches sorted by ID ascending.
// ID, Name, and Type match exactly and case-sensitively; Status matches case-insensitively.
func FilterVolumes(vols []*volumesmodels.Volume, filters *model.VolumesDataSourceModel) []*volumesmodels.Volume {
	filtered := make([]*volumesmodels.Volume, 0, len(vols))
	for _, vol := range vols {
		if vol == nil {
			continue
		}
		if matchesVolumeFilters(vol, filters) {
			filtered = append(filtered, vol)
		}
	}
	sort.Slice(filtered, func(i, j int) bool {
		return filtered[i].ID < filtered[j].ID
	})
	return filtered
}

func matchesVolumeFilters(vol *volumesmodels.Volume, filters *model.VolumesDataSourceModel) bool {
	if filters == nil {
		return true
	}
	if !filters.ID.IsNull() && !filters.ID.IsUnknown() && vol.ID != filters.ID.ValueString() {
		return false
	}
	if !filters.Name.IsNull() && !filters.Name.IsUnknown() && vol.Name != filters.Name.ValueString() {
		return false
	}
	if !filters.Type.IsNull() && !filters.Type.IsUnknown() && vol.Type != filters.Type.ValueString() {
		return false
	}
	if !filters.Status.IsNull() && !filters.Status.IsUnknown() && !strings.EqualFold(string(vol.Status), filters.Status.ValueString()) {
		return false
	}
	return true
}
