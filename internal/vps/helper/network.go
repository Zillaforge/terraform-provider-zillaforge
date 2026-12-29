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
