// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package model

import (
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// VolumeResourceModel represents the Terraform state for a zillaforge_volume resource.
type VolumeResourceModel struct {
	ID          types.String `tfsdk:"id"`
	Name        types.String `tfsdk:"name"`
	Description types.String `tfsdk:"description"`
	Type        types.String `tfsdk:"type"`
	Size        types.Int64  `tfsdk:"size"`
	Status      types.String `tfsdk:"status"`
	CreatedAt   types.String `tfsdk:"created_at"`
	Timeouts    types.Object `tfsdk:"timeouts"`
}

// VolumeAttachmentTimeoutsModel configures create and delete timeouts for a volume attachment.
type VolumeAttachmentTimeoutsModel struct {
	Create types.String `tfsdk:"create"`
	Delete types.String `tfsdk:"delete"`
}

// VolumeAttachmentResourceModel represents the Terraform state for a zillaforge_volume_attachment resource.
type VolumeAttachmentResourceModel struct {
	ID       types.String `tfsdk:"id"`
	ServerID types.String `tfsdk:"server_id"`
	VolumeID types.String `tfsdk:"volume_id"`
	Timeouts types.Object `tfsdk:"timeouts"`
}

// VolumesDataSourceModel describes the configuration and results for the zillaforge_volumes data source.
type VolumesDataSourceModel struct {
	ID      types.String      `tfsdk:"id"`
	Name    types.String      `tfsdk:"name"`
	Status  types.String      `tfsdk:"status"`
	Type    types.String      `tfsdk:"type"`
	Volumes []VolumeDataModel `tfsdk:"volumes"`
}

// VolumeDataModel represents a single volume entry in zillaforge_volumes data source results.
type VolumeDataModel struct {
	ID          types.String                `tfsdk:"id"`
	Name        types.String                `tfsdk:"name"`
	Description types.String                `tfsdk:"description"`
	Type        types.String                `tfsdk:"type"`
	Size        types.Int64                 `tfsdk:"size"`
	Status      types.String                `tfsdk:"status"`
	CreatedAt   types.String                `tfsdk:"created_at"`
	Attachments []VolumeAttachmentDataModel `tfsdk:"attachments"`
}

// VolumeAttachmentDataModel represents a single server attachment entry for a volume in zillaforge_volumes.
type VolumeAttachmentDataModel struct {
	ServerID   types.String `tfsdk:"server_id"`
	ServerName types.String `tfsdk:"server_name"`
}
