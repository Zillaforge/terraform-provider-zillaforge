// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package resource

import (
	"context"
	"errors"
	"fmt"
	"time"

	cloudsdk "github.com/Zillaforge/cloud-sdk"
	volumesmodels "github.com/Zillaforge/cloud-sdk/models/vps/volumes"
	"github.com/Zillaforge/terraform-provider-zillaforge/internal/validators"
	"github.com/Zillaforge/terraform-provider-zillaforge/internal/vps/helper"
	"github.com/Zillaforge/terraform-provider-zillaforge/internal/vps/model"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/hashicorp/terraform-plugin-log/tflog"
)

const attachUnobservedPrivateKey = "attach_unobserved"

var (
	_ resource.Resource                = &VolumeAttachmentResource{}
	_ resource.ResourceWithImportState = &VolumeAttachmentResource{}
)

// NewVolumeAttachmentResource creates a new instance of the volume attachment resource.
func NewVolumeAttachmentResource() resource.Resource {
	return &VolumeAttachmentResource{}
}

// VolumeAttachmentResource defines the zillaforge_volume_attachment resource implementation.
type VolumeAttachmentResource struct {
	client *cloudsdk.ProjectClient
}

func volumeAttachmentTimeoutsAttrTypes() map[string]attr.Type {
	return map[string]attr.Type{
		"create": types.StringType,
		"delete": types.StringType,
	}
}

func isAttachUnobserved(ctx context.Context, getter privateStateGetter) (bool, diag.Diagnostics) {
	if getter == nil {
		return false, nil
	}
	raw, diags := getter.GetKey(ctx, attachUnobservedPrivateKey)
	if diags.HasError() || len(raw) == 0 {
		return false, diags
	}
	return string(raw) == "true", diags
}

func setAttachUnobserved(ctx context.Context, setter privateStateSetter, unobserved bool) diag.Diagnostics {
	if setter == nil {
		return nil
	}
	if unobserved {
		return setter.SetKey(ctx, attachUnobservedPrivateKey, []byte("true"))
	}
	return setter.SetKey(ctx, attachUnobservedPrivateKey, nil)
}

func resolveVolumeAttachmentTimeouts(ctx context.Context, timeoutsObj types.Object) (time.Duration, time.Duration, diag.Diagnostics) {
	createTimeout := helper.DefaultVolumeTimeout
	deleteTimeout := helper.DefaultVolumeTimeout
	var diags diag.Diagnostics

	if timeoutsObj.IsNull() || timeoutsObj.IsUnknown() {
		return createTimeout, deleteTimeout, diags
	}

	var tm model.VolumeAttachmentTimeoutsModel
	diags.Append(timeoutsObj.As(ctx, &tm, basetypes.ObjectAsOptions{})...)
	if diags.HasError() {
		return createTimeout, deleteTimeout, diags
	}

	var d diag.Diagnostics
	createTimeout, d = parsePositiveTimeout(path.Root("timeouts").AtName("create"), tm.Create)
	diags.Append(d...)
	deleteTimeout, d = parsePositiveTimeout(path.Root("timeouts").AtName("delete"), tm.Delete)
	diags.Append(d...)

	return createTimeout, deleteTimeout, diags
}

func (r *VolumeAttachmentResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_volume_attachment"
}

func (r *VolumeAttachmentResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Attaches an existing ZillaForge VPS volume to an existing VPS server.\n\n" +
			"### Important Behavior Notes\n\n" +
			"- **First-boot availability**: Because attachments are created after both the server and volume exist, attached data volumes are not present during initial server boot (first-boot cloud-init).\n" +
			"- **`create_before_destroy` unsupported**: Do not set `lifecycle { create_before_destroy = true }` on this resource. A volume can only be attached when `available`, so attempting to attach the new pair before detaching the old pair fails with HTTP `409`.\n" +
			"- **Undetermined attachment on destroy**: If `terraform destroy` times out while the attachment state is undetermined, keep the resource in state and retry destroy later. Do not run `terraform state rm` unless a platform administrator has verified from the operation result both (1) that the original attach operation has terminated and (2) that the attachment pair does not exist. An empty attachment list alone is not proof that the attachment failed or is absent.",

		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "Composite attachment identifier in the form `<server_id>/<volume_id>`.",
				Computed:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"server_id": schema.StringAttribute{
				MarkdownDescription: "UUID of the VPS server to attach the volume to. Changing this attribute replaces the attachment without replacing the server or volume.",
				Required:            true,
				Validators: []validator.String{
					validators.UUIDValidator(),
				},
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"volume_id": schema.StringAttribute{
				MarkdownDescription: "UUID of the VPS volume to attach. Changing this attribute replaces the attachment without replacing the server or volume.",
				Required:            true,
				Validators: []validator.String{
					validators.UUIDValidator(),
				},
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
		},

		Blocks: map[string]schema.Block{
			"timeouts": schema.SingleNestedBlock{
				MarkdownDescription: "Configurable timeouts for attach (`create`) and detach (`delete`) operations. Each defaults to `10m`.",
				Attributes: map[string]schema.Attribute{
					"create": schema.StringAttribute{
						MarkdownDescription: "Timeout for waiting until the volume is attached and reaches `in-use`. Positive Go duration string (default `10m`).",
						Optional:            true,
						Validators: []validator.String{
							validators.PositiveDurationValidator(),
						},
					},
					"delete": schema.StringAttribute{
						MarkdownDescription: "Timeout for waiting until the volume attachment is confirmed detached. Positive Go duration string (default `10m`).",
						Optional:            true,
						Validators: []validator.String{
							validators.PositiveDurationValidator(),
						},
					},
				},
			},
		},
	}
}

func (r *VolumeAttachmentResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}

	projectClient, ok := req.ProviderData.(*cloudsdk.ProjectClient)
	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected Resource Configure Type",
			fmt.Sprintf("Expected *cloudsdk.ProjectClient, got: %T.", req.ProviderData),
		)
		return
	}
	r.client = projectClient
}

func (r *VolumeAttachmentResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan model.VolumeAttachmentResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	createTimeout, _, timeoutDiags := resolveVolumeAttachmentTimeouts(ctx, plan.Timeouts)
	resp.Diagnostics.Append(timeoutDiags...)
	if resp.Diagnostics.HasError() {
		return
	}

	serverID := plan.ServerID.ValueString()
	volumeID := plan.VolumeID.ValueString()
	compositeID := helper.FormatVolumeAttachmentID(serverID, volumeID)
	if _, _, err := helper.ParseVolumeAttachmentID(compositeID); err != nil {
		resp.Diagnostics.AddError("Invalid Attachment Identifiers", err.Error())
		return
	}

	tflog.Debug(ctx, "Attaching volume to server", map[string]interface{}{
		"server_id": serverID,
		"volume_id": volumeID,
	})

	vpsClient := r.client.VPS()
	srvRes, err := vpsClient.Servers().Get(ctx, serverID)
	if err != nil {
		resp.Diagnostics.AddError(
			"Attach Error",
			fmt.Sprintf("Unable to look up server %s before attaching volume %s: %s", serverID, volumeID, err),
		)
		return
	}
	if !isValidServerResponse(srvRes, serverID) {
		resp.Diagnostics.AddError(
			"Attach Error",
			fmt.Sprintf("Server %s returned an empty or mismatched response before attaching volume %s.", serverID, volumeID),
		)
		return
	}

	if err := srvRes.Volumes().Attach(ctx, volumeID); err != nil {
		resp.Diagnostics.AddError(
			"Attach Error",
			fmt.Sprintf("Unable to attach volume %s to server %s: %s", volumeID, serverID, err),
		)
		return
	}

	// Persist state and the attach_unobserved marker immediately once the platform accepts the request
	// so any subsequent wait failure leaves a tainted attachment that destroy can safely clean up.
	state := model.VolumeAttachmentResourceModel{
		ID:       types.StringValue(compositeID),
		ServerID: types.StringValue(serverID),
		VolumeID: types.StringValue(volumeID),
		Timeouts: plan.Timeouts,
	}
	resp.Diagnostics.Append(setAttachUnobserved(ctx, resp.Private, true)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	_, err = helper.WaitForVolumeAttach(ctx, vpsClient.Volumes().Get, serverID, volumeID, createTimeout, func() {
		resp.Diagnostics.Append(setAttachUnobserved(ctx, resp.Private, false)...)
	})
	if err != nil {
		var timeoutErr *helper.VolumeWaitTimeoutError
		if errors.As(err, &timeoutErr) {
			status := timeoutErr.LastStatus
			if status == "" {
				status = "unknown"
			}
			resp.Diagnostics.AddError(
				"Attach Wait Timeout",
				fmt.Sprintf("Timeout waiting for attach of volume %s to server %s after %s (last status: %s).", volumeID, serverID, timeoutErr.Timeout, status),
			)
			return
		}
		resp.Diagnostics.AddError(
			"Attach Wait Error",
			fmt.Sprintf("Attach request for volume %s on server %s was accepted, but waiting failed: %s", volumeID, serverID, err),
		)
		return
	}
}

func (r *VolumeAttachmentResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state model.VolumeAttachmentResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	unobserved, privDiags := isAttachUnobserved(ctx, req.Private)
	resp.Diagnostics.Append(privDiags...)
	if resp.Diagnostics.HasError() {
		return
	}
	observed := !unobserved

	serverID := state.ServerID.ValueString()
	volumeID := state.VolumeID.ValueString()
	tflog.Debug(ctx, "Reading volume attachment", map[string]interface{}{
		"server_id": serverID,
		"volume_id": volumeID,
		"observed":  observed,
	})

	vol, err := r.client.VPS().Volumes().Get(ctx, volumeID)
	if err != nil {
		if helper.IsNotFound(err) {
			tflog.Warn(ctx, "Volume not found during attachment refresh; removing from state", map[string]interface{}{
				"server_id": serverID,
				"volume_id": volumeID,
			})
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError(
			"Read Error",
			fmt.Sprintf("Unable to read volume %s for attachment to server %s: %s", volumeID, serverID, err),
		)
		return
	}

	if !helper.IsValidVolumeResponse(vol, volumeID) {
		gotID := ""
		if vol != nil {
			gotID = vol.ID
		}
		resp.Diagnostics.AddError(
			"Read Error",
			fmt.Sprintf("Volume %s returned empty or mismatched volume response (got id %q) during attachment refresh.", volumeID, gotID),
		)
		return
	}

	switch helper.ClassifyVolumeAttachment(vol, false, serverID, observed) {
	case helper.VolumeAttachmentDetached:
		tflog.Warn(ctx, "Volume attachment is detached; removing from state", map[string]interface{}{
			"server_id": serverID,
			"volume_id": volumeID,
			"status":    string(vol.Status),
		})
		resp.State.RemoveResource(ctx)
		return
	case helper.VolumeAttachmentAttached:
		if unobserved {
			resp.Diagnostics.Append(setAttachUnobserved(ctx, resp.Private, false)...)
		}
		resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	case helper.VolumeAttachmentUndetermined:
		resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	}
}

func (r *VolumeAttachmentResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan model.VolumeAttachmentResourceModel
	var state model.VolumeAttachmentResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	_, _, timeoutDiags := resolveVolumeAttachmentTimeouts(ctx, plan.Timeouts)
	resp.Diagnostics.Append(timeoutDiags...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Only timeouts can change in-place; server_id and volume_id force replacement.
	state.Timeouts = plan.Timeouts
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *VolumeAttachmentResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state model.VolumeAttachmentResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	_, deleteTimeout, timeoutDiags := resolveVolumeAttachmentTimeouts(ctx, state.Timeouts)
	resp.Diagnostics.Append(timeoutDiags...)
	if resp.Diagnostics.HasError() {
		return
	}

	unobserved, privDiags := isAttachUnobserved(ctx, req.Private)
	resp.Diagnostics.Append(privDiags...)
	if resp.Diagnostics.HasError() {
		return
	}
	observed := !unobserved

	serverID := state.ServerID.ValueString()
	volumeID := state.VolumeID.ValueString()
	vpsClient := r.client.VPS()

	tflog.Debug(ctx, "Deleting volume attachment", map[string]interface{}{
		"server_id": serverID,
		"volume_id": volumeID,
		"observed":  observed,
	})

	detachSent := false
	lastClassification := helper.VolumeAttachmentUndetermined

	cond := func(pollCtx context.Context, vol *volumesmodels.Volume, notFound bool) (bool, error) {
		cls := helper.ClassifyVolumeAttachment(vol, notFound, serverID, observed)
		lastClassification = cls

		switch cls {
		case helper.VolumeAttachmentDetached:
			return true, nil
		case helper.VolumeAttachmentUndetermined:
			return false, nil
		case helper.VolumeAttachmentAttached:
			if !observed {
				observed = true
				resp.Diagnostics.Append(setAttachUnobserved(ctx, resp.Private, false)...)
			}
			if helper.IsVolumeErrorStatus(vol.Status) {
				if vol.StatusReason != "" {
					return false, fmt.Errorf("volume %s entered error state %q (%s) while detaching from server %s", volumeID, vol.Status, vol.StatusReason, serverID)
				}
				return false, fmt.Errorf("volume %s entered error state %q while detaching from server %s", volumeID, vol.Status, serverID)
			}
			if !detachSent && !helper.IsVolumeStatus(vol.Status, "detaching") {
				if err := pollCtx.Err(); err != nil {
					return false, err
				}
				srvRes, err := vpsClient.Servers().Get(pollCtx, serverID)
				if err != nil {
					if helper.IsNotFound(err) {
						// HTTP 404 from server lookup is not confirmation by itself; keep polling volume until absent.
						detachSent = true
						return false, nil
					}
					return false, fmt.Errorf("unable to look up server %s before detaching volume %s: %w", serverID, volumeID, err)
				}
				if !isValidServerResponse(srvRes, serverID) {
					return false, fmt.Errorf("server %s returned empty or mismatched response before detaching volume %s", serverID, volumeID)
				}
				if err := pollCtx.Err(); err != nil {
					return false, err
				}

				if err := srvRes.Volumes().Detach(pollCtx, volumeID); err != nil {
					if helper.IsNotFound(err) {
						// HTTP 404 from detach is not confirmation by itself; keep polling volume until absent.
						detachSent = true
						return false, nil
					}
					return false, fmt.Errorf("unable to detach volume %s from server %s: %w", volumeID, serverID, err)
				}
				detachSent = true
			}
			return false, nil
		default:
			return false, nil
		}
	}

	_, err := helper.PollVolume(ctx, vpsClient.Volumes().Get, volumeID, "detach", deleteTimeout, cond)
	if err != nil {
		var timeoutErr *helper.VolumeWaitTimeoutError
		if errors.As(err, &timeoutErr) {
			status := timeoutErr.LastStatus
			if status == "" {
				status = "unknown"
			}
			if lastClassification == helper.VolumeAttachmentUndetermined {
				resp.Diagnostics.AddError(
					"Attachment State Undetermined at Timeout",
					fmt.Sprintf(
						"Timeout waiting to confirm detachment of volume %s from server %s after %s (last status: %s). "+
							"The attachment state remains undetermined, so the attachment has been kept in Terraform state. "+
							"Keep this attachment in state and retry 'terraform destroy' later. "+
							"Only remove it manually with 'terraform state rm' after a platform administrator has verified from the operation result both "+
							"(1) that the original attach operation has terminated and (2) that the attachment pair (%s/%s) does not exist. "+
							"An empty attachment list alone is not proof that the attachment failed or is absent.",
						volumeID, serverID, timeoutErr.Timeout, status, serverID, volumeID,
					),
				)
				return
			}
			resp.Diagnostics.AddError(
				"Detach Wait Timeout",
				fmt.Sprintf("Timeout waiting for detach of volume %s from server %s after %s (last status: %s).", volumeID, serverID, timeoutErr.Timeout, status),
			)
			return
		}
		resp.Diagnostics.AddError(
			"Detach Error",
			fmt.Sprintf("Unable to detach volume %s from server %s: %s", volumeID, serverID, err),
		)
	}
}

func (r *VolumeAttachmentResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	serverID, volumeID, err := helper.ParseVolumeAttachmentID(req.ID)
	if err != nil {
		resp.Diagnostics.AddError("Import Error", err.Error())
		return
	}

	tflog.Debug(ctx, "Importing volume attachment", map[string]interface{}{
		"server_id": serverID,
		"volume_id": volumeID,
	})

	vol, err := r.client.VPS().Volumes().Get(ctx, volumeID)
	if err != nil {
		resp.Diagnostics.AddError(
			"Import Error",
			fmt.Sprintf("Unable to read volume %s for attachment import %s: %s", volumeID, req.ID, err),
		)
		return
	}
	if !helper.IsValidVolumeResponse(vol, volumeID) {
		gotID := ""
		if vol != nil {
			gotID = vol.ID
		}
		resp.Diagnostics.AddError(
			"Import Error",
			fmt.Sprintf("Volume %s returned empty or mismatched volume response (got id %q) during import.", volumeID, gotID),
		)
		return
	}

	if helper.ClassifyVolumeAttachment(vol, false, serverID, true) != helper.VolumeAttachmentAttached {
		resp.Diagnostics.AddError(
			"Import Error",
			fmt.Sprintf("Volume %s is not currently attached to server %s.", volumeID, serverID),
		)
		return
	}

	state := model.VolumeAttachmentResourceModel{
		ID:       types.StringValue(helper.FormatVolumeAttachmentID(serverID, volumeID)),
		ServerID: types.StringValue(serverID),
		VolumeID: types.StringValue(volumeID),
		Timeouts: types.ObjectNull(volumeAttachmentTimeoutsAttrTypes()),
	}
	resp.Diagnostics.Append(setAttachUnobserved(ctx, resp.Private, false)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}
