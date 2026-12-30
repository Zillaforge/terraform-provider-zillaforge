// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package modifiers

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ planmodifier.String = &rejectVolumeTypeChangePlanModifier{}
	_ planmodifier.Int64  = &rejectVolumeSizeDecreasePlanModifier{}
	_ planmodifier.String = &rejectVolumeDescriptionClearPlanModifier{}
)

// CheckVolumeTypeChange validates that an existing volume's type is not being changed in-place.
// Reusable from both PlanModifyString and Update.
func CheckVolumeTypeChange(attrPath path.Path, stateVal, planVal types.String) diag.Diagnostics {
	var diags diag.Diagnostics
	if stateVal.IsNull() || stateVal.IsUnknown() || planVal.IsUnknown() {
		return diags
	}
	if !planVal.Equal(stateVal) {
		diags.AddAttributeError(
			attrPath,
			"Unsupported Change: volume type",
			fmt.Sprintf(
				"Changing volume 'type' from %q to %q is not supported in-place and is rejected to prevent accidental data loss. "+
					"Replacing a volume permanently destroys all data stored on it. "+
					"If you intend to replace the volume, ensure it is detached (a referencing zillaforge_volume_attachment will be detached automatically) "+
					"and has no snapshots, run 'terraform taint <resource_address>', and then run 'terraform apply'.",
				stateVal.ValueString(),
				planVal.ValueString(),
			),
		)
	}
	return diags
}

// CheckVolumeSizeDecrease validates that an existing volume's size is not being decreased.
// Reusable from both PlanModifyInt64 and Update.
func CheckVolumeSizeDecrease(attrPath path.Path, stateVal, planVal types.Int64) diag.Diagnostics {
	var diags diag.Diagnostics
	if stateVal.IsNull() || stateVal.IsUnknown() || planVal.IsUnknown() || planVal.IsNull() {
		return diags
	}
	if planVal.ValueInt64() < stateVal.ValueInt64() {
		diags.AddAttributeError(
			attrPath,
			"Unsupported Change: shrinking volume size",
			fmt.Sprintf(
				"Shrinking volume 'size' from %d GB to %d GB is not supported and will not replace the volume. "+
					"Raise the configured 'size' to at least %d GB to match or exceed the current volume size.",
				stateVal.ValueInt64(),
				planVal.ValueInt64(),
				stateVal.ValueInt64(),
			),
		)
	}
	return diags
}

// CheckVolumeDescriptionClear validates that a previously set volume description is not being cleared.
// Reusable from both PlanModifyString and Update.
func CheckVolumeDescriptionClear(attrPath path.Path, stateVal, planVal types.String) diag.Diagnostics {
	var diags diag.Diagnostics
	if stateVal.IsNull() || stateVal.IsUnknown() || planVal.IsUnknown() {
		return diags
	}
	if stateVal.ValueString() != "" && planVal.IsNull() {
		diags.AddAttributeError(
			attrPath,
			"Unsupported Change: clearing description",
			"Removing a previously set volume 'description' is not supported because the ZillaForge SDK omits empty descriptions on update. "+
				"Keep the existing description or set a non-empty replacement value.",
		)
	}
	return diags
}

type rejectVolumeTypeChangePlanModifier struct{}

// RejectVolumeTypeChangePlanModifier returns a plan modifier that rejects changing a volume's type.
func RejectVolumeTypeChangePlanModifier() planmodifier.String {
	return &rejectVolumeTypeChangePlanModifier{}
}

func (m *rejectVolumeTypeChangePlanModifier) Description(_ context.Context) string {
	return "Rejects changing the volume type on an existing volume to prevent accidental data loss."
}

func (m *rejectVolumeTypeChangePlanModifier) MarkdownDescription(_ context.Context) string {
	return "Rejects changing the volume `type` on an existing volume to prevent accidental data loss."
}

func (m *rejectVolumeTypeChangePlanModifier) PlanModifyString(_ context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	resp.Diagnostics.Append(CheckVolumeTypeChange(req.Path, req.StateValue, req.PlanValue)...)
}

type rejectVolumeSizeDecreasePlanModifier struct{}

// RejectVolumeSizeDecreasePlanModifier returns a plan modifier that rejects decreasing a volume's size.
func RejectVolumeSizeDecreasePlanModifier() planmodifier.Int64 {
	return &rejectVolumeSizeDecreasePlanModifier{}
}

func (m *rejectVolumeSizeDecreasePlanModifier) Description(_ context.Context) string {
	return "Rejects shrinking volume size on an existing volume."
}

func (m *rejectVolumeSizeDecreasePlanModifier) MarkdownDescription(_ context.Context) string {
	return "Rejects shrinking volume `size` on an existing volume."
}

func (m *rejectVolumeSizeDecreasePlanModifier) PlanModifyInt64(_ context.Context, req planmodifier.Int64Request, resp *planmodifier.Int64Response) {
	resp.Diagnostics.Append(CheckVolumeSizeDecrease(req.Path, req.StateValue, req.PlanValue)...)
}

type rejectVolumeDescriptionClearPlanModifier struct{}

// RejectVolumeDescriptionClearPlanModifier returns a plan modifier that rejects clearing a previously set description.
func RejectVolumeDescriptionClearPlanModifier() planmodifier.String {
	return &rejectVolumeDescriptionClearPlanModifier{}
}

func (m *rejectVolumeDescriptionClearPlanModifier) Description(_ context.Context) string {
	return "Rejects clearing a previously set volume description."
}

func (m *rejectVolumeDescriptionClearPlanModifier) MarkdownDescription(_ context.Context) string {
	return "Rejects clearing a previously set volume `description`."
}

func (m *rejectVolumeDescriptionClearPlanModifier) PlanModifyString(_ context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	resp.Diagnostics.Append(CheckVolumeDescriptionClear(req.Path, req.StateValue, req.PlanValue)...)
}
