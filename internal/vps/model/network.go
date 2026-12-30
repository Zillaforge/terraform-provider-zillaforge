// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package model

import (
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type NetworkDataSourceModel struct {
	Name     types.String   `tfsdk:"name"`
	Status   types.String   `tfsdk:"status"`
	Networks []NetworkModel `tfsdk:"networks"`
}

type NetworkModel struct {
	ID          types.String `tfsdk:"id"`
	Name        types.String `tfsdk:"name"`
	CIDR        types.String `tfsdk:"cidr"`
	Status      types.String `tfsdk:"status"`
	Description types.String `tfsdk:"description"`
}

// NetworkResourceModel represents the Terraform state for a zillaforge_network resource.
type NetworkResourceModel struct {
	ID          types.String `tfsdk:"id"`
	Name        types.String `tfsdk:"name"`
	Description types.String `tfsdk:"description"`
	CIDR        types.String `tfsdk:"cidr"`
	Gateway     types.String `tfsdk:"gateway"`
	RouterID    types.String `tfsdk:"router_id"`
	Status      types.String `tfsdk:"status"`
}
