// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package helper

import (
	"context"
	"fmt"
	"sort"

	cloudsdk "github.com/Zillaforge/cloud-sdk"
	networksmodels "github.com/Zillaforge/cloud-sdk/models/vps/networks"
	networksclient "github.com/Zillaforge/cloud-sdk/modules/vps/networks"
	"github.com/Zillaforge/terraform-provider-zillaforge/internal/vps/model"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func ListNetworksWithSDK(ctx context.Context, projectClient *cloudsdk.ProjectClient, filters model.NetworkDataSourceModel) ([]model.NetworkModel, error) {
	if projectClient == nil {
		return nil, fmt.Errorf("no project client available")
	}
	vpsClient := projectClient.VPS()
	opts := &networksmodels.ListNetworksOptions{}
	if !filters.Name.IsNull() {
		opts.Name = filters.Name.ValueString()
	}
	if !filters.Status.IsNull() {
		opts.Status = filters.Status.ValueString()
	}
	networkList, err := vpsClient.Networks().List(ctx, opts)
	if err != nil {
		return nil, fmt.Errorf("sdk Network List() error: %w", err)
	}
	// Deterministic sort: by id asc.
	SortNetworksDeterministic(networkList)
	results := []model.NetworkModel{}
	for _, nr := range networkList {
		// Apply exact name filter: if provided and mismatched -> skip
		if !filters.Name.IsNull() && nr.Network.Name != filters.Name.ValueString() {
			continue
		}
		if !filters.Status.IsNull() && nr.Network.Status != filters.Status.ValueString() {
			continue
		}
		nm := model.NetworkModel{
			ID:          types.StringValue(nr.Network.ID),
			Name:        types.StringValue(nr.Network.Name),
			CIDR:        types.StringValue(nr.Network.CIDR),
			Status:      types.StringValue(nr.Network.Status),
			Description: types.StringValue(nr.Network.Description),
		}
		results = append(results, nm)
	}
	return results, nil
}

// SortNetworksDeterministic sorts SDK network resources by ID ascending (deterministic),
// matching the ordering exposed by the zillaforge_networks data source.
func SortNetworksDeterministic(results []*networksclient.NetworkResource) {
	sort.SliceStable(results, func(i, j int) bool {
		return networkResourceID(results[i]) < networkResourceID(results[j])
	})
}

func networkResourceID(nr *networksclient.NetworkResource) string {
	if nr == nil || nr.Network == nil {
		return ""
	}
	return nr.Network.ID
}

// ValidateNetworkResponseID checks that a network response carries a non-empty ID
// and, when expectedID is non-empty, that it matches expectedID.
func ValidateNetworkResponseID(net *networksmodels.Network, expectedID string) error {
	if net == nil || net.ID == "" {
		if expectedID != "" {
			return fmt.Errorf("platform returned an empty network response for network ID %q", expectedID)
		}
		return fmt.Errorf("platform returned a network response without an ID")
	}
	if expectedID != "" && net.ID != expectedID {
		return fmt.Errorf("platform returned network ID %q, expected %q", net.ID, expectedID)
	}
	return nil
}

// MapNetworkToResourceModel validates the returned network ID and populates data from net.
// Empty optional/computed fields (description, gateway, router_id) are mapped to null.
// If ID validation fails, data is not modified.
func MapNetworkToResourceModel(net *networksmodels.Network, expectedID string, data *model.NetworkResourceModel) error {
	if err := ValidateNetworkResponseID(net, expectedID); err != nil {
		return err
	}

	routerID := net.RouterID
	if routerID == "" && net.Router != nil {
		routerID = net.Router.ID
	}

	data.ID = types.StringValue(net.ID)
	data.Name = types.StringValue(net.Name)
	data.Description = types.StringPointerValue(stringPointerOrNull(net.Description))
	data.CIDR = types.StringValue(net.CIDR)
	data.Gateway = types.StringPointerValue(stringPointerOrNull(net.Gateway))
	data.RouterID = types.StringPointerValue(stringPointerOrNull(routerID))
	data.Status = types.StringValue(net.Status)
	return nil
}

// BuildNetworkCreateRequest creates a NetworkCreateRequest from the resource model,
// leaving null and unknown values unset and never sending router_id.
func BuildNetworkCreateRequest(data *model.NetworkResourceModel) *networksmodels.NetworkCreateRequest {
	req := &networksmodels.NetworkCreateRequest{}

	if !data.Name.IsNull() && !data.Name.IsUnknown() {
		req.Name = data.Name.ValueString()
	}
	if !data.CIDR.IsNull() && !data.CIDR.IsUnknown() {
		req.CIDR = data.CIDR.ValueString()
	}
	if !data.Description.IsNull() && !data.Description.IsUnknown() {
		req.Description = data.Description.ValueString()
	}
	if !data.Gateway.IsNull() && !data.Gateway.IsUnknown() {
		req.Gateway = data.Gateway.ValueString()
	}

	return req
}

// BuildNetworkUpdateRequest creates a NetworkUpdateRequest from the resource model,
// leaving null and unknown values unset.
func BuildNetworkUpdateRequest(data *model.NetworkResourceModel) *networksmodels.NetworkUpdateRequest {
	req := &networksmodels.NetworkUpdateRequest{}

	if !data.Name.IsNull() && !data.Name.IsUnknown() {
		req.Name = data.Name.ValueString()
	}
	if !data.Description.IsNull() && !data.Description.IsUnknown() {
		req.Description = data.Description.ValueString()
	}

	return req
}
