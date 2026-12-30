// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package data

import (
	"context"
	"fmt"

	cloudsdk "github.com/Zillaforge/cloud-sdk"
	volumesmodels "github.com/Zillaforge/cloud-sdk/models/vps/volumes"
	"github.com/Zillaforge/terraform-provider-zillaforge/internal/vps/helper"
	"github.com/Zillaforge/terraform-provider-zillaforge/internal/vps/model"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-log/tflog"
)

var _ datasource.DataSource = &VolumesDataSource{}

// NewVolumesDataSource creates a new instance of the volumes data source.
func NewVolumesDataSource() datasource.DataSource {
	return &VolumesDataSource{}
}

// VolumesDataSource defines the zillaforge_volumes data source implementation.
type VolumesDataSource struct {
	client *cloudsdk.ProjectClient
}

func (d *VolumesDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_volumes"
}

func (d *VolumesDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Queries existing block storage volumes from ZillaForge VPS. " +
			"Returns volumes visible to the configured credentials sorted by `id` ascending. " +
			"Visibility depends on the authenticated credentials: non-admin users see only their own volumes in the project, while project administrators may see additional project volumes. " +
			"Multiple filters combine with AND semantics.",

		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "Optional exact, case-sensitive filter by volume ID (UUID).",
				Optional:            true,
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "Optional exact, case-sensitive filter by volume name.",
				Optional:            true,
			},
			"status": schema.StringAttribute{
				MarkdownDescription: "Optional case-insensitive filter by volume status (for example, `available`, `in-use`, or `error`). The returned `status` preserves the case reported by the platform.",
				Optional:            true,
			},
			"type": schema.StringAttribute{
				MarkdownDescription: "Optional exact, case-sensitive filter by volume type (for example, `SSD` or `HDD`).",
				Optional:            true,
			},
			"volumes": schema.ListNestedAttribute{
				MarkdownDescription: "Matching volumes visible to the configured credentials, sorted by `id` ascending. Empty list if no volumes match.",
				Computed:            true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"id": schema.StringAttribute{
							MarkdownDescription: "Unique identifier of the volume (UUID).",
							Computed:            true,
						},
						"name": schema.StringAttribute{
							MarkdownDescription: "Human-readable name of the volume.",
							Computed:            true,
						},
						"description": schema.StringAttribute{
							MarkdownDescription: "Description of the volume, or `null` if unset.",
							Computed:            true,
						},
						"type": schema.StringAttribute{
							MarkdownDescription: "Storage volume type (for example, `SSD` or `HDD`).",
							Computed:            true,
						},
						"size": schema.Int64Attribute{
							MarkdownDescription: "Volume size in gigabytes.",
							Computed:            true,
						},
						"status": schema.StringAttribute{
							MarkdownDescription: "Current operational status reported by the platform.",
							Computed:            true,
						},
						"created_at": schema.StringAttribute{
							MarkdownDescription: "Creation timestamp in RFC3339 format.",
							Computed:            true,
						},
						"attachments": schema.ListNestedAttribute{
							MarkdownDescription: "Identifiable servers to which the volume is currently attached, sorted by `server_id` ascending. Attachments without a server ID are omitted.",
							Computed:            true,
							NestedObject: schema.NestedAttributeObject{
								Attributes: map[string]schema.Attribute{
									"server_id": schema.StringAttribute{
										MarkdownDescription: "UUID of the attached VPS server.",
										Computed:            true,
									},
									"server_name": schema.StringAttribute{
										MarkdownDescription: "Name of the attached VPS server.",
										Computed:            true,
									},
								},
							},
						},
					},
				},
			},
		},
	}
}

func (d *VolumesDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}

	projectClient, ok := req.ProviderData.(*cloudsdk.ProjectClient)
	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected Data Source Configure Type",
			fmt.Sprintf("Expected *cloudsdk.ProjectClient, got: %T.", req.ProviderData),
		)
		return
	}
	d.client = projectClient
}

func (d *VolumesDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config model.VolumesDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	tflog.Debug(ctx, "Listing volumes from VPS API with detail=true")

	allVolumes, err := d.client.VPS().Volumes().List(ctx, &volumesmodels.ListVolumesOptions{
		Detail: true,
	})
	if err != nil {
		resp.Diagnostics.AddError(
			"Failed to List Volumes",
			fmt.Sprintf("Unable to list volumes: %s", err.Error()),
		)
		return
	}

	filtered := helper.FilterVolumes(allVolumes, &config)
	results := make([]model.VolumeDataModel, 0, len(filtered))
	for _, vol := range filtered {
		results = append(results, helper.MapVolumeToDataModel(vol))
	}

	config.Volumes = results
	resp.Diagnostics.Append(resp.State.Set(ctx, &config)...)

	tflog.Info(ctx, "Successfully queried volumes", map[string]interface{}{
		"result_count": len(results),
	})
}
