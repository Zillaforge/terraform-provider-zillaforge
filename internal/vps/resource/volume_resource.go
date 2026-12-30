// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package resource

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	cloudsdk "github.com/Zillaforge/cloud-sdk"
	volumesmodels "github.com/Zillaforge/cloud-sdk/models/vps/volumes"
	"github.com/Zillaforge/terraform-provider-zillaforge/internal/modifiers"
	"github.com/Zillaforge/terraform-provider-zillaforge/internal/validators"
	"github.com/Zillaforge/terraform-provider-zillaforge/internal/vps/helper"
	"github.com/Zillaforge/terraform-provider-zillaforge/internal/vps/model"
	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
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

var (
	_ resource.Resource                = &VolumeResource{}
	_ resource.ResourceWithImportState = &VolumeResource{}
)

// NewVolumeResource creates a new instance of the volume resource.
func NewVolumeResource() resource.Resource {
	return &VolumeResource{}
}

// VolumeResource defines the zillaforge_volume resource implementation.
type VolumeResource struct {
	client *cloudsdk.ProjectClient
}

func volumeTimeoutsAttrTypes() map[string]attr.Type {
	return map[string]attr.Type{
		"create": types.StringType,
		"update": types.StringType,
		"delete": types.StringType,
	}
}

func (r *VolumeResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_volume"
}

func (r *VolumeResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages a VPS block storage volume in ZillaForge.\n\n" +
			"### Unsupported Changes and Replacement\n\n" +
			"To protect stored data, shrinking `size`, changing `type`, and clearing a previously set `description` are rejected at plan time rather than implicitly replacing the volume. " +
			"Replacing a volume permanently destroys all data stored on it. To explicitly replace a volume with a new `type`, ensure it has no snapshots (a referencing `zillaforge_volume_attachment` will be detached automatically), run `terraform taint zillaforge_volume.<name>`, and then run `terraform apply`.\n\n" +
			"### Platform Behavior Notes\n\n" +
			"- **In-use extension**: Extending a volume while attached (`in-use`) depends on storage backend support; if the backend rejects it, Terraform returns the platform error while preserving the attachment and last observed size (any metadata update accepted earlier in the same apply remains applied and recorded in state).\n" +
			"- **Snapshot-schedule removal**: Requesting volume deletion removes associated snapshot schedules on the platform before storage deletion, which can happen even if a later backend deletion step fails.\n" +
			"- **Scope of HTTP `404`**: During refresh or delete, HTTP `404` means only that VPS does not return the volume within the current project, namespace, and credential scope (ownership checks also return `404`).\n" +
			"- **VRM snapshot retention**: If VRM snapshots exist for the volume, deletion removes the VPS record immediately while backend garbage collection retains the underlying physical volume until those snapshots are cleared.",

		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "Unique identifier for the volume (UUID format). Assigned by the platform upon creation.",
				Computed:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "Human-readable name for the volume. Must be non-empty. Can be updated in-place.",
				Required:            true,
				Validators: []validator.String{
					stringvalidator.LengthAtLeast(1),
				},
			},
			"description": schema.StringAttribute{
				MarkdownDescription: "Optional non-empty description for the volume. Can be updated in-place to another non-empty value; clearing a previously set description is rejected.",
				Optional:            true,
				Validators: []validator.String{
					stringvalidator.LengthAtLeast(1),
				},
				PlanModifiers: []planmodifier.String{
					modifiers.RejectVolumeDescriptionClearPlanModifier(),
				},
			},
			"type": schema.StringAttribute{
				MarkdownDescription: "Storage volume type (for example, `SSD` or `HDD`). Changing `type` on an existing volume is rejected at plan time to prevent accidental data loss.",
				Required:            true,
				Validators: []validator.String{
					stringvalidator.LengthAtLeast(1),
				},
				PlanModifiers: []planmodifier.String{
					modifiers.RejectVolumeTypeChangePlanModifier(),
				},
			},
			"size": schema.Int64Attribute{
				MarkdownDescription: "Volume size in whole gigabytes (`1` to `2147483647`). Increasing `size` extends the volume in-place; decreasing `size` is rejected at plan time.",
				Required:            true,
				Validators: []validator.Int64{
					int64validator.Between(1, math.MaxInt32),
				},
				PlanModifiers: []planmodifier.Int64{
					modifiers.RejectVolumeSizeDecreasePlanModifier(),
				},
			},
			"status": schema.StringAttribute{
				MarkdownDescription: "Current operational status reported by the platform (for example, `available`, `in-use`, `DELETING`, or `ERROR`).",
				Computed:            true,
			},
			"created_at": schema.StringAttribute{
				MarkdownDescription: "Timestamp when the volume was created, in RFC3339 format.",
				Computed:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
		},

		Blocks: map[string]schema.Block{
			"timeouts": schema.SingleNestedBlock{
				MarkdownDescription: "Configurable timeouts for create, update, and delete operations. Each defaults to `10m`.",
				Attributes: map[string]schema.Attribute{
					"create": schema.StringAttribute{
						MarkdownDescription: "Timeout for waiting until a created volume becomes `available`. Positive Go duration string (default `10m`).",
						Optional:            true,
						Validators: []validator.String{
							validators.PositiveDurationValidator(),
						},
					},
					"update": schema.StringAttribute{
						MarkdownDescription: "Timeout for waiting until a volume extension finishes. Positive Go duration string (default `10m`).",
						Optional:            true,
						Validators: []validator.String{
							validators.PositiveDurationValidator(),
						},
					},
					"delete": schema.StringAttribute{
						MarkdownDescription: "Timeout for waiting until a deleted volume returns HTTP `404`. Positive Go duration string (default `10m`).",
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

func (r *VolumeResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func validateVolumeLocalValues(plan model.VolumeResourceModel) diag.Diagnostics {
	var diags diag.Diagnostics

	if plan.Name.IsNull() || plan.Name.IsUnknown() || plan.Name.ValueString() == "" {
		diags.AddAttributeError(
			path.Root("name"),
			"Invalid Volume Name",
			"Volume 'name' must be a non-empty string.",
		)
	}

	if plan.Type.IsNull() || plan.Type.IsUnknown() || plan.Type.ValueString() == "" {
		diags.AddAttributeError(
			path.Root("type"),
			"Invalid Volume Type",
			"Volume 'type' must be a non-empty string.",
		)
	}

	if !plan.Description.IsNull() && !plan.Description.IsUnknown() && plan.Description.ValueString() == "" {
		diags.AddAttributeError(
			path.Root("description"),
			"Invalid Volume Description",
			"Volume 'description' must be non-empty when set. Omit 'description' (null) to leave it unset on creation.",
		)
	}

	if plan.Size.IsNull() || plan.Size.IsUnknown() || plan.Size.ValueInt64() < 1 || plan.Size.ValueInt64() > math.MaxInt32 {
		diags.AddAttributeError(
			path.Root("size"),
			"Invalid Volume Size",
			fmt.Sprintf("Volume 'size' must be a whole number of GB between 1 and %d.", math.MaxInt32),
		)
	}

	return diags
}

func parsePositiveTimeout(attrPath path.Path, val types.String) (time.Duration, diag.Diagnostics) {
	var diags diag.Diagnostics
	if val.IsNull() || val.IsUnknown() {
		return helper.DefaultVolumeTimeout, diags
	}
	raw := val.ValueString()
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		diags.AddAttributeError(
			attrPath,
			"Invalid Duration",
			fmt.Sprintf("The value %q is not a valid positive duration. Expected a Go duration greater than zero (e.g., \"30s\", \"10m\", \"1h\").", raw),
		)
		return 0, diags
	}
	return d, diags
}

func resolveVolumeTimeouts(ctx context.Context, timeoutsObj types.Object) (time.Duration, time.Duration, time.Duration, diag.Diagnostics) {
	createTimeout := helper.DefaultVolumeTimeout
	updateTimeout := helper.DefaultVolumeTimeout
	deleteTimeout := helper.DefaultVolumeTimeout
	var diags diag.Diagnostics

	if timeoutsObj.IsNull() || timeoutsObj.IsUnknown() {
		return createTimeout, updateTimeout, deleteTimeout, diags
	}

	var tm model.TimeoutsModel
	diags.Append(timeoutsObj.As(ctx, &tm, basetypes.ObjectAsOptions{})...)
	if diags.HasError() {
		return createTimeout, updateTimeout, deleteTimeout, diags
	}

	var d diag.Diagnostics
	createTimeout, d = parsePositiveTimeout(path.Root("timeouts").AtName("create"), tm.Create)
	diags.Append(d...)
	updateTimeout, d = parsePositiveTimeout(path.Root("timeouts").AtName("update"), tm.Update)
	diags.Append(d...)
	deleteTimeout, d = parsePositiveTimeout(path.Root("timeouts").AtName("delete"), tm.Delete)
	diags.Append(d...)

	return createTimeout, updateTimeout, deleteTimeout, diags
}

func (r *VolumeResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan model.VolumeResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(validateVolumeLocalValues(plan)...)
	createTimeout, _, _, timeoutDiags := resolveVolumeTimeouts(ctx, plan.Timeouts)
	resp.Diagnostics.Append(timeoutDiags...)
	if resp.Diagnostics.HasError() {
		return
	}

	tflog.Debug(ctx, "Creating volume", map[string]interface{}{
		"name": plan.Name.ValueString(),
		"type": plan.Type.ValueString(),
		"size": plan.Size.ValueInt64(),
	})

	volumesClient := r.client.VPS().Volumes()
	created, err := volumesClient.Create(ctx, helper.BuildVolumeCreateRequest(&plan))
	if err != nil {
		resp.Diagnostics.AddError(
			"Create Error",
			fmt.Sprintf("Unable to create volume %q: %s", plan.Name.ValueString(), err),
		)
		return
	}

	if !helper.IsValidVolumeResponse(created, "") {
		resp.Diagnostics.AddError(
			"Create Error",
			"Platform returned an invalid volume response without an ID.",
		)
		return
	}

	// Persist state immediately once the platform returns a volume ID so a subsequent wait failure leaves it tainted.
	var state model.VolumeResourceModel
	helper.MapVolumeToResourceModel(created, &state)
	state.Timeouts = plan.Timeouts
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	finalVol, err := helper.WaitForVolumeCreate(ctx, volumesClient.Get, created.ID, createTimeout)
	if err != nil {
		if finalVol != nil {
			helper.MapVolumeToResourceModel(finalVol, &state)
			state.Timeouts = plan.Timeouts
			resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
		}
		resp.Diagnostics.AddError(
			"Create Wait Error",
			fmt.Sprintf("Volume %s was created but did not become available: %s", created.ID, err),
		)
		return
	}

	helper.MapVolumeToResourceModel(finalVol, &state)
	state.Timeouts = plan.Timeouts
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *VolumeResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state model.VolumeResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	volumeID := state.ID.ValueString()
	tflog.Debug(ctx, "Reading volume", map[string]interface{}{
		"id": volumeID,
	})

	vol, err := r.client.VPS().Volumes().Get(ctx, volumeID)
	if err != nil {
		if helper.IsNotFound(err) {
			tflog.Warn(ctx, "Volume not found; removing from state", map[string]interface{}{
				"id": volumeID,
			})
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError(
			"Read Error",
			fmt.Sprintf("Unable to read volume %s: %s", volumeID, err),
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
			fmt.Sprintf("Volume %s returned empty or mismatched volume response (got id %q).", volumeID, gotID),
		)
		return
	}

	if helper.IsVolumeStatus(vol.Status, "deleted") {
		tflog.Warn(ctx, "Volume has DELETED status; removing from state", map[string]interface{}{
			"id": volumeID,
		})
		resp.State.RemoveResource(ctx)
		return
	}

	timeouts := state.Timeouts
	helper.MapVolumeToResourceModel(vol, &state)
	state.Timeouts = timeouts
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *VolumeResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan model.VolumeResourceModel
	var state model.VolumeResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Re-run all local and plan-modifier checks before sending any mutation request,
	// catching values that were unknown during planning and resolved only at apply time.
	resp.Diagnostics.Append(validateVolumeLocalValues(plan)...)
	_, updateTimeout, _, timeoutDiags := resolveVolumeTimeouts(ctx, plan.Timeouts)
	resp.Diagnostics.Append(timeoutDiags...)
	resp.Diagnostics.Append(modifiers.CheckVolumeTypeChange(path.Root("type"), state.Type, plan.Type)...)
	resp.Diagnostics.Append(modifiers.CheckVolumeSizeDecrease(path.Root("size"), state.Size, plan.Size)...)
	resp.Diagnostics.Append(modifiers.CheckVolumeDescriptionClear(path.Root("description"), state.Description, plan.Description)...)
	if resp.Diagnostics.HasError() {
		return
	}

	volumeID := state.ID.ValueString()
	volumesClient := r.client.VPS().Volumes()

	nameChanged := !plan.Name.Equal(state.Name)
	descChanged := !plan.Description.Equal(state.Description)
	sizeIncreased := plan.Size.ValueInt64() > state.Size.ValueInt64()

	// Timeout-only change: perform no mutation, but read the volume to populate computed fields.
	if !nameChanged && !descChanged && !sizeIncreased {
		vol, err := volumesClient.Get(ctx, volumeID)
		if err != nil {
			resp.Diagnostics.AddError(
				"Update Error",
				fmt.Sprintf("Unable to read volume %s during timeout-only update: %s", volumeID, err),
			)
			return
		}
		if !helper.IsValidVolumeResponse(vol, volumeID) {
			gotID := ""
			if vol != nil {
				gotID = vol.ID
			}
			resp.Diagnostics.AddError(
				"Update Error",
				fmt.Sprintf("Volume %s returned empty or mismatched volume response (got id %q).", volumeID, gotID),
			)
			return
		}
		var newState model.VolumeResourceModel
		helper.MapVolumeToResourceModel(vol, &newState)
		newState.Timeouts = plan.Timeouts
		resp.Diagnostics.Append(resp.State.Set(ctx, &newState)...)
		return
	}

	var currentState model.VolumeResourceModel
	if nameChanged || descChanged {
		updateReq := &volumesmodels.UpdateVolumeRequest{}
		if nameChanged {
			updateReq.Name = plan.Name.ValueString()
		}
		if descChanged {
			updateReq.Description = plan.Description.ValueString()
		}

		tflog.Debug(ctx, "Updating volume metadata", map[string]interface{}{
			"id": volumeID,
		})

		updatedVol, err := volumesClient.Update(ctx, volumeID, updateReq)
		if err != nil {
			resp.Diagnostics.AddError(
				"Update Error",
				fmt.Sprintf("Unable to update volume %s metadata: %s", volumeID, err),
			)
			return
		}
		if !helper.IsValidVolumeResponse(updatedVol, volumeID) {
			gotID := ""
			if updatedVol != nil {
				gotID = updatedVol.ID
			}
			resp.Diagnostics.AddError(
				"Update Error",
				fmt.Sprintf("Volume %s update returned empty or mismatched volume response (got id %q).", volumeID, gotID),
			)
			return
		}

		// Persist metadata update immediately so a subsequent extension failure retains it.
		helper.MapVolumeToResourceModel(updatedVol, &currentState)
		currentState.Timeouts = plan.Timeouts
		resp.Diagnostics.Append(resp.State.Set(ctx, &currentState)...)
		if resp.Diagnostics.HasError() {
			return
		}
	}

	if sizeIncreased {
		targetSize := int(plan.Size.ValueInt64())
		tflog.Debug(ctx, "Extending volume", map[string]interface{}{
			"id":       volumeID,
			"new_size": targetSize,
		})

		err := volumesClient.Action(ctx, volumeID, &volumesmodels.VolumeActionRequest{
			Action:  volumesmodels.VolumeActionExtend,
			NewSize: targetSize,
		})
		if err != nil {
			resp.Diagnostics.AddError(
				"Volume Extend Error",
				fmt.Sprintf("Unable to extend volume %s to %d GB: %s", volumeID, targetSize, err),
			)
			return
		}

		finalVol, err := helper.WaitForVolumeExtend(ctx, volumesClient.Get, volumeID, targetSize, updateTimeout)
		if err != nil {
			if finalVol != nil {
				var observedState model.VolumeResourceModel
				helper.MapVolumeToResourceModel(finalVol, &observedState)
				observedState.Timeouts = plan.Timeouts
				resp.Diagnostics.Append(resp.State.Set(ctx, &observedState)...)
			}
			resp.Diagnostics.AddError(
				"Volume Extend Wait Error",
				fmt.Sprintf("Unable to finish extending volume %s to %d GB: %s", volumeID, targetSize, err),
			)
			return
		}

		var finalState model.VolumeResourceModel
		helper.MapVolumeToResourceModel(finalVol, &finalState)
		finalState.Timeouts = plan.Timeouts
		resp.Diagnostics.Append(resp.State.Set(ctx, &finalState)...)
	}
}

func (r *VolumeResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state model.VolumeResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	_, _, deleteTimeout, timeoutDiags := resolveVolumeTimeouts(ctx, state.Timeouts)
	resp.Diagnostics.Append(timeoutDiags...)
	if resp.Diagnostics.HasError() {
		return
	}

	volumeID := state.ID.ValueString()
	volumesClient := r.client.VPS().Volumes()

	tflog.Debug(ctx, "Inspecting volume before deletion", map[string]interface{}{
		"id": volumeID,
	})

	// Check attachments before requesting deletion so snapshot schedules or VRM-snapshot-backed
	// records are not disturbed while the volume is still attached.
	vol, err := volumesClient.Get(ctx, volumeID)
	if err != nil {
		if helper.IsNotFound(err) {
			tflog.Warn(ctx, "Volume already deleted before delete request", map[string]interface{}{
				"id": volumeID,
			})
			return
		}
		resp.Diagnostics.AddError(
			"Delete Error",
			fmt.Sprintf("Unable to inspect volume %s before deletion: %s", volumeID, err),
		)
		return
	}
	if !helper.IsValidVolumeResponse(vol, volumeID) {
		gotID := ""
		if vol != nil {
			gotID = vol.ID
		}
		resp.Diagnostics.AddError(
			"Delete Error",
			fmt.Sprintf("Volume %s returned empty or mismatched volume response before deletion (got id %q).", volumeID, gotID),
		)
		return
	}

	if len(vol.Attachments) > 0 {
		servers := make([]string, 0, len(vol.Attachments))
		for _, att := range vol.Attachments {
			switch {
			case att.ID != "" && att.Name != "":
				servers = append(servers, fmt.Sprintf("%s (%s)", att.ID, att.Name))
			case att.ID != "":
				servers = append(servers, att.ID)
			default:
				servers = append(servers, "<unidentified server>")
			}
		}
		resp.Diagnostics.AddError(
			"Volume Still Attached",
			fmt.Sprintf(
				"Cannot delete volume %s because it is still attached to server(s): %s. "+
					"Detach the volume (for example, by removing its zillaforge_volume_attachment) before deleting it.",
				volumeID,
				strings.Join(servers, ", "),
			),
		)
		return
	}

	tflog.Debug(ctx, "Deleting volume", map[string]interface{}{
		"id": volumeID,
	})

	if err := volumesClient.Delete(ctx, volumeID); err != nil {
		if helper.IsNotFound(err) {
			tflog.Warn(ctx, "Volume already deleted", map[string]interface{}{
				"id": volumeID,
			})
			return
		}
		resp.Diagnostics.AddError(
			"Delete Error",
			fmt.Sprintf("Unable to delete volume %s: %s", volumeID, err),
		)
		return
	}

	if err := helper.WaitForVolumeDelete(ctx, volumesClient.Get, volumeID, deleteTimeout); err != nil {
		resp.Diagnostics.AddError(
			"Delete Wait Error",
			fmt.Sprintf("Volume %s deletion did not complete: %s", volumeID, err),
		)
	}
}

func (r *VolumeResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	volumeID := req.ID
	if volumeID == "" {
		resp.Diagnostics.AddError("Import Error", "Volume import ID must be non-empty.")
		return
	}

	tflog.Debug(ctx, "Importing volume", map[string]interface{}{
		"id": volumeID,
	})

	vol, err := r.client.VPS().Volumes().Get(ctx, volumeID)
	if err != nil {
		resp.Diagnostics.AddError(
			"Import Error",
			fmt.Sprintf("Unable to import volume %s: %s", volumeID, err),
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
			fmt.Sprintf("Volume %s returned empty or mismatched volume response (got id %q).", volumeID, gotID),
		)
		return
	}

	if helper.IsVolumeStatus(vol.Status, "deleted") {
		resp.Diagnostics.AddError(
			"Import Error",
			fmt.Sprintf("Volume %s has status %q and cannot be imported.", volumeID, vol.Status),
		)
		return
	}

	var state model.VolumeResourceModel
	helper.MapVolumeToResourceModel(vol, &state)
	state.Timeouts = types.ObjectNull(volumeTimeoutsAttrTypes())
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}
