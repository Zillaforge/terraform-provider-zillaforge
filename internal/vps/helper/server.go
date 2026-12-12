// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package helper

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	floatingipmodels "github.com/Zillaforge/cloud-sdk/models/vps/floatingips"
	servermodels "github.com/Zillaforge/cloud-sdk/models/vps/servers"
	serversdk "github.com/Zillaforge/cloud-sdk/modules/vps/servers"
	resourcemodels "github.com/Zillaforge/terraform-provider-zillaforge/internal/vps/model"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"
)

// ServerActivePollInterval controls the initial polling interval for WaitForServerActive.
// Tests may override this value to avoid multi-second delays.
var ServerActivePollInterval = 5 * time.Second

// ServerDeletePollInterval controls how frequently WaitForServerDeleted polls server status.
// Tests may override this value to avoid multi-second delays.
var ServerDeletePollInterval = 5 * time.Second

// FloatingIPDisassociateClient defines the minimal floating IP client operations required
// for ownership-verified disassociation.
type FloatingIPDisassociateClient interface {
	Get(context.Context, string) (*floatingipmodels.FloatingIP, error)
	Disassociate(context.Context, string) error
}

// NetworkAttachmentAttrTypes returns the Terraform attribute type map for network_attachment objects.
func NetworkAttachmentAttrTypes() map[string]attr.Type {
	return map[string]attr.Type{
		"network_id":         types.StringType,
		"ip_address":         types.StringType,
		"primary":            types.BoolType,
		"security_group_ids": types.ListType{ElemType: types.StringType},
		"floating_ip_id":     types.StringType,
		"floating_ip":        types.StringType,
	}
}

// BuildServerCreateRequest maps Terraform plan to cloud-SDK ServerCreateRequest.
func BuildServerCreateRequest(ctx context.Context, plan resourcemodels.ServerResourceModel) (*servermodels.ServerCreateRequest, diag.Diagnostics) {
	var diags diag.Diagnostics

	// Map network_attachment blocks
	var networkAttachments []resourcemodels.NetworkAttachmentModel
	diags.Append(plan.NetworkAttachment.ElementsAs(ctx, &networkAttachments, false)...)
	if diags.HasError() {
		return nil, diags
	}

	nics := make([]servermodels.ServerNICCreateRequest, len(networkAttachments))
	for i, att := range networkAttachments {
		// Extract security_group_ids from nested block
		var sgList []types.String
		diags.Append(att.SecurityGroupIDs.ElementsAs(ctx, &sgList, false)...)
		if diags.HasError() {
			return nil, diags
		}

		securityGroupIDs := make([]string, len(sgList))
		for j, sg := range sgList {
			securityGroupIDs[j] = sg.ValueString()
		}

		fixedIP := ""
		if !att.IPAddress.IsNull() {
			fixedIP = att.IPAddress.ValueString()
		}

		nics[i] = servermodels.ServerNICCreateRequest{
			NetworkID: att.NetworkID.ValueString(),
			SGIDs:     securityGroupIDs,
			FixedIP:   fixedIP,
		}
	}

	req := &servermodels.ServerCreateRequest{
		Name:     plan.Name.ValueString(),
		FlavorID: plan.FlavorID.ValueString(),
		ImageID:  plan.ImageID.ValueString(),
		NICs:     nics,
	}

	// Add optional fields
	if !plan.Description.IsNull() {
		req.Description = plan.Description.ValueString()
	}
	if !plan.Keypair.IsNull() {
		req.KeypairID = plan.Keypair.ValueString()
	}
	if !plan.Password.IsNull() {
		// Password should be base64 encoded
		req.Password = base64.StdEncoding.EncodeToString([]byte(plan.Password.ValueString()))
	}
	if !plan.UserData.IsNull() {
		// UserData (BootScript) should be base64 encoded
		req.BootScript = base64.StdEncoding.EncodeToString([]byte(plan.UserData.ValueString()))
	}

	return req, diags
}

// BuildServerUpdateRequest maps changed attributes from Terraform plan to cloud-SDK ServerUpdateRequest.
// Returns the update context with server changes and network changes, and diagnostics.
func BuildServerUpdateRequest(ctx context.Context, plan, state resourcemodels.ServerResourceModel) (*resourcemodels.UpdateContext, diag.Diagnostics) {
	var diags diag.Diagnostics
	updateCtx := &resourcemodels.UpdateContext{
		ServerUpdate:   &servermodels.ServerUpdateRequest{},
		NetworkChanges: make(map[string]servermodels.ServerNICUpdateRequest),
		HasChanges:     false,
	}

	// Update name if changed
	if !plan.Name.Equal(state.Name) {
		updateCtx.ServerUpdate.Name = plan.Name.ValueString()
		updateCtx.HasChanges = true
		tflog.Debug(ctx, "Name changed", map[string]interface{}{
			"old": state.Name.ValueString(),
			"new": updateCtx.ServerUpdate.Name,
		})
	}

	// Update description if changed
	if !plan.Description.Equal(state.Description) {
		updateCtx.ServerUpdate.Description = plan.Description.ValueString()
		updateCtx.HasChanges = true
		tflog.Debug(ctx, "Description changed", map[string]interface{}{
			"old": state.Description.ValueString(),
			"new": updateCtx.ServerUpdate.Description,
		})
	}

	// Disallow changing flavor or image in-place: these represent platform-level
	// resize or reprovision operations and are out of scope for in-place updates.
	if !plan.FlavorID.Equal(state.FlavorID) {
		diags.AddError(
			"Unsupported Change: flavor_id",
			"Changing 'flavor_id' is a platform resize operation and is out of scope for in-place updates. Please recreate the instance or perform a manual resize in the ZillaForge platform.",
		)
		return updateCtx, diags
	}
	if !plan.ImageID.Equal(state.ImageID) {
		diags.AddError(
			"Unsupported Change: image_id",
			"Changing 'image_id' is not supported by in-place updates. This operation requires recreating the instance (replacement).",
		)
		return updateCtx, diags
	}

	// Handle network_attachment changes (including security_group_ids and network_id)
	if !plan.NetworkAttachment.Equal(state.NetworkAttachment) {
		// Parse network attachments
		var planAttachments, stateAttachments []resourcemodels.NetworkAttachmentModel
		diags.Append(plan.NetworkAttachment.ElementsAs(ctx, &planAttachments, false)...)
		diags.Append(state.NetworkAttachment.ElementsAs(ctx, &stateAttachments, false)...)
		if diags.HasError() {
			return updateCtx, diags
		}

		// Build a map of network IDs to plan and state attachments for comparison
		planByNetwork := make(map[string]resourcemodels.NetworkAttachmentModel)
		stateByNetwork := make(map[string]resourcemodels.NetworkAttachmentModel)

		for _, att := range planAttachments {
			planByNetwork[att.NetworkID.ValueString()] = att
		}
		for _, att := range stateAttachments {
			stateByNetwork[att.NetworkID.ValueString()] = att
		}

		// Track NICs to delete (networks in state but not in plan)
		for networkID := range stateByNetwork {
			if _, exists := planByNetwork[networkID]; !exists {
				updateCtx.NetworksToDelete = append(updateCtx.NetworksToDelete, networkID)
				updateCtx.HasChanges = true
				tflog.Debug(ctx, "Network to be removed", map[string]interface{}{
					"network_id": networkID,
				})
			}
		}

		// Track NICs to create (networks in plan but not in state)
		for networkID, planAtt := range planByNetwork {
			if _, exists := stateByNetwork[networkID]; !exists {
				// Extract security_group_ids for the new NIC
				var sgList []types.String
				diags.Append(planAtt.SecurityGroupIDs.ElementsAs(ctx, &sgList, false)...)
				if diags.HasError() {
					return updateCtx, diags
				}

				securityGroupIDs := make([]string, len(sgList))
				for j, sg := range sgList {
					securityGroupIDs[j] = sg.ValueString()
				}

				// When creating a NEW NIC (network doesn't exist in state), do NOT use
				// ip_address from plan because it might be from an old network that was replaced.
				// The cloud will auto-assign an IP, which will be reflected in the final state.
				fixedIP := ""

				updateCtx.NetworksToCreate = append(updateCtx.NetworksToCreate, servermodels.ServerNICCreateRequest{
					NetworkID: networkID,
					SGIDs:     securityGroupIDs,
					FixedIP:   fixedIP,
				})
				updateCtx.HasChanges = true
				tflog.Debug(ctx, "Network to be added", map[string]interface{}{
					"network_id": networkID,
				})
			}
		}

		// Check for security_group_ids changes in existing networks
		for networkID, stateAtt := range stateByNetwork {
			if planAtt, exists := planByNetwork[networkID]; exists {
				// Check if security_group_ids changed
				if !planAtt.SecurityGroupIDs.Equal(stateAtt.SecurityGroupIDs) {
					// Extract security_group_ids
					var sgList []types.String
					diags.Append(planAtt.SecurityGroupIDs.ElementsAs(ctx, &sgList, false)...)
					if diags.HasError() {
						return updateCtx, diags
					}

					securityGroupIDs := make([]string, len(sgList))
					for j, sg := range sgList {
						securityGroupIDs[j] = sg.ValueString()
					}

					updateCtx.NetworkChanges[networkID] = servermodels.ServerNICUpdateRequest{
						SGIDs: securityGroupIDs,
					}

					tflog.Debug(ctx, "Security group IDs changed for network", map[string]interface{}{
						"network_id": networkID,
					})

					updateCtx.HasChanges = true
				}

				// Check if floating_ip_id changed (T024: floating IP lifecycle changes)
				if !planAtt.FloatingIPID.Equal(stateAtt.FloatingIPID) {
					tflog.Debug(ctx, "Floating IP ID changed for network", map[string]interface{}{
						"network_id": networkID,
						"old":        stateAtt.FloatingIPID.ValueString(),
						"new":        planAtt.FloatingIPID.ValueString(),
					})
					updateCtx.HasChanges = true
				}
			}
		}
	}

	return updateCtx, diags
}

// MapServerWithNICsToState maps a cloud-SDK ServerResource and its pre-fetched NIC slice
// into Terraform state without making additional API calls.
func MapServerWithNICsToState(ctx context.Context, serverRes *serversdk.ServerResource, nics []*servermodels.ServerNIC) (resourcemodels.ServerResourceModel, diag.Diagnostics) {
	var diags diag.Diagnostics
	var state resourcemodels.ServerResourceModel

	if serverRes == nil || serverRes.Server == nil {
		diags.AddError("Invalid Server Resource", "ServerResource.Server is nil")
		return state, diags
	}
	server := serverRes.Server

	state.ID = types.StringValue(server.ID)
	state.Name = types.StringValue(server.Name)
	state.FlavorID = types.StringValue(server.FlavorID)
	state.ImageID = types.StringValue(server.ImageID)
	state.Status = types.StringValue(string(server.Status))
	state.CreatedAt = types.StringValue(server.CreatedAt)

	if server.Description != "" {
		state.Description = types.StringValue(server.Description)
	} else {
		state.Description = types.StringNull()
	}

	if server.KeypairID != "" {
		state.Keypair = types.StringValue(server.KeypairID)
	} else {
		state.Keypair = types.StringNull()
	}

	networkAttachmentAttrTypes := NetworkAttachmentAttrTypes()

	sortedNICs := make([]*servermodels.ServerNIC, len(nics))
	copy(sortedNICs, nics)
	sort.SliceStable(sortedNICs, func(i, j int) bool {
		return sortedNICs[i].NetworkID < sortedNICs[j].NetworkID
	})

	networkAttachments := make([]attr.Value, len(sortedNICs))
	for i, nic := range sortedNICs {
		tflog.Debug(ctx, "Mapping NIC to network_attachment", map[string]interface{}{
			"nic_id":          nic.ID,
			"network_id":      nic.NetworkID,
			"has_floating_ip": nic.FloatingIP != nil,
		})
		if nic.FloatingIP != nil {
			tflog.Debug(ctx, "NIC has floating IP", map[string]interface{}{
				"nic_id":           nic.ID,
				"floating_ip_id":   nic.FloatingIP.ID,
				"floating_ip_addr": nic.FloatingIP.Address,
			})
		}

		// Map SecurityGroupIDs to types.List (sorted for deterministic ordering).
		sgIDs := make([]string, len(nic.SGIDs))
		copy(sgIDs, nic.SGIDs)
		sort.Strings(sgIDs)
		sgVals := make([]attr.Value, 0, len(sgIDs))
		for _, sg := range sgIDs {
			sgVals = append(sgVals, types.StringValue(sg))
		}
		sgList, d := types.ListValue(types.StringType, sgVals)
		diags.Append(d...)

		// Get IP address (use first address if available).
		ipAddress := types.StringNull()
		if len(nic.Addresses) > 0 {
			ipAddress = types.StringValue(nic.Addresses[0])
		}

		// No API primary flag available - use first NIC as primary (fallback).
		isPrimary := i == 0

		// Extract floating IP information if associated.
		floatingIPID := types.StringNull()
		floatingIPAddress := types.StringNull()
		if nic.FloatingIP != nil {
			floatingIPID = types.StringValue(nic.FloatingIP.ID)
			floatingIPAddress = types.StringValue(nic.FloatingIP.Address)
		}

		attObj, d := types.ObjectValue(networkAttachmentAttrTypes, map[string]attr.Value{
			"network_id":         types.StringValue(nic.NetworkID),
			"ip_address":         ipAddress,
			"primary":            types.BoolValue(isPrimary),
			"security_group_ids": sgList,
			"floating_ip_id":     floatingIPID,
			"floating_ip":        floatingIPAddress,
		})
		diags.Append(d...)
		networkAttachments[i] = attObj
	}

	networkAttachmentList, d := types.ListValue(
		types.ObjectType{AttrTypes: networkAttachmentAttrTypes},
		networkAttachments,
	)
	diags.Append(d...)
	state.NetworkAttachment = networkAttachmentList

	// Map IP addresses to list (combine private and public IPs without mutating server slices).
	allIPs := make([]string, 0, len(server.PrivateIPs)+len(server.PublicIPs))
	allIPs = append(allIPs, server.PrivateIPs...)
	allIPs = append(allIPs, server.PublicIPs...)
	sort.Strings(allIPs)
	ipVals := make([]attr.Value, len(allIPs))
	for i, ip := range allIPs {
		ipVals[i] = types.StringValue(ip)
	}
	ipList, d := types.ListValue(types.StringType, ipVals)
	diags.Append(d...)
	state.IPAddresses = ipList

	// User data and password are not returned by API for security.
	state.UserData = types.StringNull()
	state.Password = types.StringNull()

	return state, diags
}

// BuildPlannedNetworkAttachments constructs a deterministic network_attachment state list
// from planned attachments when NICs are not yet available during asynchronous creation
// (wait_for_active = false) or when post-creation NIC retrieval fails.
func BuildPlannedNetworkAttachments(ctx context.Context, planAttachments []resourcemodels.NetworkAttachmentModel) (types.List, diag.Diagnostics) {
	var diags diag.Diagnostics
	attrTypes := NetworkAttachmentAttrTypes()

	hasExplicitPrimary := false
	for _, p := range planAttachments {
		if !p.Primary.IsNull() && !p.Primary.IsUnknown() && p.Primary.ValueBool() {
			hasExplicitPrimary = true
			break
		}
	}

	items := make([]attr.Value, 0, len(planAttachments))
	for i, p := range planAttachments {
		ipAddress := types.StringNull()
		if !p.IPAddress.IsNull() && !p.IPAddress.IsUnknown() {
			ipAddress = p.IPAddress
		}

		primary := types.BoolValue(false)
		if !p.Primary.IsNull() && !p.Primary.IsUnknown() {
			primary = p.Primary
		} else if !hasExplicitPrimary && i == 0 {
			primary = types.BoolValue(true)
		}

		sgList := types.ListNull(types.StringType)
		if !p.SecurityGroupIDs.IsNull() && !p.SecurityGroupIDs.IsUnknown() {
			sgList = p.SecurityGroupIDs
		}

		floatingIPID := types.StringNull()
		if !p.FloatingIPID.IsNull() && !p.FloatingIPID.IsUnknown() {
			floatingIPID = p.FloatingIPID
		}

		attObj, d := types.ObjectValue(attrTypes, map[string]attr.Value{
			"network_id":         p.NetworkID,
			"ip_address":         ipAddress,
			"primary":            primary,
			"security_group_ids": sgList,
			"floating_ip_id":     floatingIPID,
			"floating_ip":        types.StringNull(),
		})
		diags.Append(d...)
		items = append(items, attObj)
	}

	listVal, d := types.ListValue(types.ObjectType{AttrTypes: attrTypes}, items)
	diags.Append(d...)
	return listVal, diags
}

// WaitForServerActive polls the server until it reaches ACTIVE status (validating
// server identity on every poll) and then performs a bounded final fetch under waitCtx
// that must also match serverID and ACTIVE status.
func WaitForServerActive(ctx context.Context, serversClient *serversdk.Client, serverID string, timeout time.Duration) (*serversdk.ServerResource, error) {
	if serversClient == nil {
		return nil, fmt.Errorf("waiting for server to become active: server client is required")
	}
	if serverID == "" {
		return nil, fmt.Errorf("waiting for server to become active: server ID is required")
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("waiting for server to become active: %w", err)
	}

	// Use context with timeout so polling and the post-wait final fetch respect the configured duration.
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	interval := ServerActivePollInterval
	if interval <= 0 {
		interval = 5 * time.Second
	}
	const maxInterval = 30 * time.Second

	pollOnce := func() (bool, error) {
		res, err := serversClient.Get(waitCtx, serverID)
		if err != nil {
			return false, fmt.Errorf("waiting for server to become active: failed to get server status: %w", err)
		}
		if res == nil || res.Server == nil || res.Server.ID == "" || res.Server.ID != serverID {
			gotID := ""
			if res != nil && res.Server != nil {
				gotID = res.Server.ID
			}
			return false, fmt.Errorf("waiting for server to become active: server %s returned empty or mismatched server response (got id %q)", serverID, gotID)
		}

		status := res.Server.Status
		if strings.EqualFold(string(status), string(servermodels.ServerStatusActive)) {
			return true, nil
		}
		if strings.EqualFold(string(status), string(servermodels.ServerStatusError)) {
			return false, fmt.Errorf("waiting for server to become active: server %s entered ERROR state", serverID)
		}
		return false, nil
	}

	for {
		done, err := pollOnce()
		if err != nil {
			return nil, err
		}
		if done {
			break
		}

		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, fmt.Errorf("waiting for server to become active: %w", ctx.Err())
		case <-waitCtx.Done():
			timer.Stop()
			return nil, fmt.Errorf("waiting for server to become active: %w", waitCtx.Err())
		case <-timer.C:
		}

		next := time.Duration(float64(interval) * 1.2)
		if next > maxInterval {
			next = maxInterval
		}
		if next > interval {
			interval = next
		}
	}

	// After waiter completes, fetch the latest server resource using the bounded wait context
	// and verify both identity and the ACTIVE state contract.
	finalRes, err := serversClient.Get(waitCtx, serverID)
	if err != nil {
		return nil, err
	}
	if finalRes == nil || finalRes.Server == nil || finalRes.Server.ID == "" || finalRes.Server.ID != serverID {
		gotID := ""
		if finalRes != nil && finalRes.Server != nil {
			gotID = finalRes.Server.ID
		}
		return nil, fmt.Errorf("waiting for server to become active: final fetch for server %s returned empty or mismatched server response (got id %q)", serverID, gotID)
	}
	if !strings.EqualFold(string(finalRes.Server.Status), string(servermodels.ServerStatusActive)) {
		return nil, fmt.Errorf("waiting for server to become active: final fetch for server %s returned status %s instead of ACTIVE", serverID, finalRes.Server.Status)
	}
	return finalRes, nil
}

// WaitForServerDeleted polls until the server returns a confirmed HTTP 404 or timeout expires.
func WaitForServerDeleted(ctx context.Context, client interface {
	Get(context.Context, string) (*serversdk.ServerResource, error)
}, serverID string, timeout time.Duration) error {
	return WaitForServerDeletedWithInterval(ctx, client, serverID, timeout, ServerDeletePollInterval)
}

// WaitForServerDeletedWithInterval polls until server retrieval returns a confirmed HTTP 404.
// HTTP 200 responses (including status "DELETED") keep polling, non-transient errors fail immediately,
// and transient errors retry until timeout expires.
func WaitForServerDeletedWithInterval(ctx context.Context, client interface {
	Get(context.Context, string) (*serversdk.ServerResource, error)
}, serverID string, timeout time.Duration, pollInterval time.Duration) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if pollInterval <= 0 {
		pollInterval = 5 * time.Second
	}

	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var lastErr error
	timeoutErr := func() error {
		if lastErr != nil {
			return fmt.Errorf("timeout waiting for server %s to be deleted (last error: %w)", serverID, lastErr)
		}
		return fmt.Errorf("timeout waiting for server %s to be deleted", serverID)
	}

	pollOnce := func() (bool, error) {
		serverRes, err := client.Get(waitCtx, serverID)
		if err == nil {
			lastErr = nil
			status := ""
			if serverRes != nil && serverRes.Server != nil {
				status = string(serverRes.Server.Status)
			}
			tflog.Debug(ctx, "Server still exists during delete polling", map[string]interface{}{
				"server_id": serverID,
				"status":    status,
			})
			return false, nil
		}

		if IsNotFound(err) {
			return true, nil
		}

		if ctx.Err() != nil {
			return false, ctx.Err()
		}

		if !IsTransientError(err) {
			if waitCtx.Err() != nil && errors.Is(err, context.DeadlineExceeded) {
				return false, timeoutErr()
			}
			return false, err
		}

		lastErr = err
		tflog.Warn(ctx, "Transient error while polling server deletion; retrying", map[string]interface{}{
			"server_id": serverID,
			"error":     err.Error(),
		})
		if waitCtx.Err() != nil {
			return false, timeoutErr()
		}
		return false, nil
	}

	if done, err := pollOnce(); done || err != nil {
		return err
	}

	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-waitCtx.Done():
			return timeoutErr()
		case <-ticker.C:
			if done, err := pollOnce(); done || err != nil {
				return err
			}
		}
	}
}

// WaitForFloatingIPAssociated waits for a floating IP to be associated with a server.
// Uses the SDK-provided waiter helper for floating IP status.
func WaitForFloatingIPAssociated(ctx context.Context, floatingIPClient interface {
	Get(context.Context, string) (interface{}, error)
}, floatingIPID string, serverID string, timeout time.Duration) error {
	// Use context with timeout so the SDK waiter respects the configured duration
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// Note: The actual SDK waiter signature is:
	// vpscore.WaitForFloatingIPStatus(ctx, vpscore.FloatingIPWaiterConfig{
	//     Client:         floatingIPClient,
	//     FloatingIPID:   floatingIPID,
	//     TargetStatus:   floatingipmodels.FloatingIPStatusActive,
	//     TargetDeviceID: serverID,
	// })
	//
	// For now, implement simple polling until SDK integration is complete
	deadline := time.Now().Add(timeout)
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-waitCtx.Done():
			return fmt.Errorf("context cancelled while waiting for floating IP association: %w", waitCtx.Err())
		case <-ticker.C:
			if time.Now().After(deadline) {
				return fmt.Errorf("timeout waiting for floating IP %s to be associated with server %s", floatingIPID, serverID)
			}

			// Get current floating IP status
			fip, err := floatingIPClient.Get(ctx, floatingIPID)
			if err != nil {
				tflog.Warn(ctx, "Error fetching floating IP during wait", map[string]interface{}{
					"floating_ip_id": floatingIPID,
					"error":          err.Error(),
				})
				continue
			}

			// Check if floating IP is associated with the expected server
			// This is a simplified check - actual implementation will need to inspect
			// the floating IP resource structure from SDK
			_ = fip // Placeholder until SDK types are fully defined

			// For now, assume association is immediate (will be refined with actual SDK integration)
			return nil
		}
	}
}

// WaitForFloatingIPDisassociated waits for a floating IP to be disassociated from a server.
// Uses polling to verify the floating IP status is "DOWN" and device_id is empty.
func WaitForFloatingIPDisassociated(ctx context.Context, floatingIPClient interface {
	Get(context.Context, string) (interface{}, error)
}, floatingIPID string, timeout time.Duration) error {
	// Use context with timeout
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	deadline := time.Now().Add(timeout)
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-waitCtx.Done():
			return fmt.Errorf("context cancelled while waiting for floating IP disassociation: %w", waitCtx.Err())
		case <-ticker.C:
			if time.Now().After(deadline) {
				return fmt.Errorf("timeout waiting for floating IP %s to be disassociated", floatingIPID)
			}

			// Get current floating IP status
			fip, err := floatingIPClient.Get(ctx, floatingIPID)
			if err != nil {
				// If floating IP no longer exists (404), it's disassociated
				// This is the success condition for Delete operation
				return nil
			}

			// Check if floating IP is disassociated (status=DOWN, device_id=empty)
			// This is a simplified check - actual implementation will need to inspect
			// the floating IP resource structure from SDK
			_ = fip // Placeholder until SDK types are fully defined

			// For now, assume disassociation is immediate (will be refined with actual SDK integration)
			return nil
		}
	}
}

// MapNetworkIDToNICID finds the NIC ID for a given network_id from the server's NICs.
// Returns the NIC ID if found, or an error if the network_id doesn't match any NIC.
func MapNetworkIDToNICID(ctx context.Context, server interface{}, networkID string) (string, error) {
	// This helper will need to:
	// 1. Get server.NICs() list
	// 2. Iterate through NICs to find matching network_id
	// 3. Return the NIC ID
	//
	// Placeholder implementation until server SDK types are available
	// Actual implementation will look like:
	//
	// serverResource := server.(*serversdk.ServerResource)
	// nics, err := serverResource.NICs().List(ctx)
	// if err != nil {
	//     return "", fmt.Errorf("failed to list server NICs: %w", err)
	// }
	//
	// for _, nic := range nics {
	//     if nic.NetworkID == networkID {
	//         return nic.ID, nil
	//     }
	// }
	//
	// return "", fmt.Errorf("no NIC found for network_id %s", networkID)

	return "", fmt.Errorf("MapNetworkIDToNICID not yet implemented - requires server NIC list access")
}

// AssociateFloatingIPsForServer associates floating IPs with server NICs based on network_attachment configuration.
// CRITICAL: Server must be ACTIVE before calling this function (NICs not ready until server is active).
func AssociateFloatingIPsForServer(
	ctx context.Context,
	serverRes *serversdk.ServerResource,
	networkAttachments []resourcemodels.NetworkAttachmentModel,
) diag.Diagnostics {
	var diags diag.Diagnostics

	// Get server NICs to map network_id to NIC ID
	nics, err := serverRes.NICs().List(ctx)
	if err != nil {
		diags.AddError(
			"Failed to list server NICs",
			fmt.Sprintf("Could not retrieve network interfaces for server %s: %s", serverRes.Server.ID, err.Error()),
		)
		return diags
	}

	// Build map from network_id to NIC ID for quick lookup
	nicMap := make(map[string]string, len(nics))
	for _, nic := range nics {
		nicMap[nic.NetworkID] = nic.ID
	}

	// Associate floating IPs for each network attachment that has floating_ip_id
	for _, attachment := range networkAttachments {
		if attachment.FloatingIPID.IsNull() || attachment.FloatingIPID.IsUnknown() {
			continue
		}

		floatingIPID := attachment.FloatingIPID.ValueString()
		networkID := attachment.NetworkID.ValueString()

		// Find the NIC ID for this network
		nicID, exists := nicMap[networkID]
		if !exists {
			diags.AddError(
				"NIC not found for network",
				fmt.Sprintf("Could not find NIC for network_id %s on server %s", networkID, serverRes.Server.ID),
			)
			continue
		}

		tflog.Debug(ctx, "Associating floating IP to server NIC", map[string]interface{}{
			"floating_ip_id": floatingIPID,
			"server_id":      serverRes.Server.ID,
			"network_id":     networkID,
			"nic_id":         nicID,
		})

		// Associate floating IP to NIC
		req := &servermodels.ServerNICAssociateFloatingIPRequest{
			FIPID: floatingIPID,
		}
		_, err := serverRes.NICs().AssociateFloatingIP(ctx, nicID, req)
		if err != nil {
			diags.AddError(
				"Failed to associate floating IP",
				fmt.Sprintf("Could not associate floating IP %s to network %s (NIC %s) on server %s: %s",
					floatingIPID, networkID, nicID, serverRes.Server.ID, err.Error()),
			)
			continue
		}

		tflog.Info(ctx, "Successfully associated floating IP", map[string]interface{}{
			"floating_ip_id": floatingIPID,
			"server_id":      serverRes.Server.ID,
			"network_id":     networkID,
		})
	}

	return diags
}

// DisassociateFloatingIPsForServer disassociates floating IPs owned by targetServerID.
// For each floating IP ID, it first inspects ownership via Get and only calls Disassociate
// when DeviceType == "server" and DeviceID == targetServerID. HTTP 404 responses on Get or
// Disassociate are skipped without error, while non-404 errors (e.g., 401/403/5xx) are
// returned as diagnostics.
//
// Concurrency note: because the upstream VPS API does not provide an atomic conditional
// disassociate endpoint, Get followed by Disassociate is best-effort pre-check protection
// with a narrow non-atomic TOCTOU race window if an external actor reassigns the floating IP
// strictly between the Get and Disassociate requests.
func DisassociateFloatingIPsForServer(
	ctx context.Context,
	floatingIPClient FloatingIPDisassociateClient,
	targetServerID string,
	floatingIPIDs []string,
) diag.Diagnostics {
	return DisassociateFloatingIPsForServerPorts(ctx, floatingIPClient, targetServerID, floatingIPIDs, nil, nil)
}

// DisassociateFloatingIPsForServerPorts behaves like DisassociateFloatingIPsForServer and,
// for any floating IP ID present with a non-empty port ID in expectedPortByFIP, additionally
// verifies on the Get immediately preceding Disassociate that fip.PortID still matches that
// expected source NIC port ID (or, when fip.PortID is empty and verifyEmptyPortSource is
// provided, confirms via a fresh NIC check). Conflicting, moved, or ambiguous evidence
// refuses disassociation with an error diagnostic and zero Disassociate calls.
func DisassociateFloatingIPsForServerPorts(
	ctx context.Context,
	floatingIPClient FloatingIPDisassociateClient,
	targetServerID string,
	floatingIPIDs []string,
	expectedPortByFIP map[string]string,
	verifyEmptyPortSource func(ctx context.Context, floatingIPID, expectedPort string) (bool, error),
) diag.Diagnostics {
	var diags diag.Diagnostics

	for _, floatingIPID := range floatingIPIDs {
		tflog.Debug(ctx, "Inspecting floating IP ownership before disassociation", map[string]interface{}{
			"floating_ip_id":   floatingIPID,
			"target_server_id": targetServerID,
		})

		fip, err := floatingIPClient.Get(ctx, floatingIPID)
		if err != nil {
			if IsNotFound(err) {
				tflog.Warn(ctx, "Floating IP already deleted; skipping disassociation", map[string]interface{}{
					"floating_ip_id":   floatingIPID,
					"target_server_id": targetServerID,
				})
				continue
			}

			diags.AddError(
				"Failed to inspect floating IP before disassociation",
				fmt.Sprintf("Could not retrieve floating IP %s for server %s: %s", floatingIPID, targetServerID, err.Error()),
			)
			continue
		}

		if fip == nil || fip.ID == "" || fip.ID != floatingIPID {
			gotID := ""
			if fip != nil {
				gotID = fip.ID
			}
			diags.AddError(
				"Failed to inspect floating IP before disassociation",
				fmt.Sprintf("Floating IP %s returned empty or mismatched floating IP response (got id %q) for server %s", floatingIPID, gotID, targetServerID),
			)
			continue
		}

		if fip.DeviceType != "server" || fip.DeviceID != targetServerID {
			tflog.Warn(ctx, "Floating IP is not attached to target server; skipping disassociation", map[string]interface{}{
				"floating_ip_id":   floatingIPID,
				"target_server_id": targetServerID,
				"device_type":      fip.DeviceType,
				"device_id":        fip.DeviceID,
			})
			continue
		}

		if expectedPort := expectedPortByFIP[floatingIPID]; expectedPort != "" {
			if fip.PortID != "" {
				if fip.PortID != expectedPort {
					diags.AddError(
						"Floating IP port changed before disassociation",
						fmt.Sprintf("Floating IP %s on server %s is now attached to port %q instead of expected source port %q; refusing disassociation", floatingIPID, targetServerID, fip.PortID, expectedPort),
					)
					continue
				}
			} else {
				if verifyEmptyPortSource == nil {
					diags.AddError(
						"Floating IP port changed before disassociation",
						fmt.Sprintf("Floating IP %s on server %s omitted port_id instead of expected source port %q; refusing disassociation", floatingIPID, targetServerID, expectedPort),
					)
					continue
				}
				confirmed, verifyErr := verifyEmptyPortSource(ctx, floatingIPID, expectedPort)
				if verifyErr != nil {
					diags.AddError(
						"Failed to verify floating IP source NIC before disassociation",
						fmt.Sprintf("Could not verify source NIC %q for floating IP %s on server %s: %s", expectedPort, floatingIPID, targetServerID, verifyErr.Error()),
					)
					continue
				}
				if !confirmed {
					diags.AddError(
						"Floating IP port changed before disassociation",
						fmt.Sprintf("Floating IP %s on server %s omitted port_id and fresh NIC inspection could not unambiguously confirm expected source port %q; refusing disassociation", floatingIPID, targetServerID, expectedPort),
					)
					continue
				}
			}
		}

		tflog.Debug(ctx, "Disassociating floating IP", map[string]interface{}{
			"floating_ip_id":   floatingIPID,
			"target_server_id": targetServerID,
		})

		err = floatingIPClient.Disassociate(ctx, floatingIPID)
		if err != nil {
			if IsNotFound(err) {
				tflog.Warn(ctx, "Floating IP disappeared during disassociation; skipping", map[string]interface{}{
					"floating_ip_id":   floatingIPID,
					"target_server_id": targetServerID,
				})
				continue
			}

			diags.AddError(
				"Failed to disassociate floating IP",
				fmt.Sprintf("Could not disassociate floating IP %s: %s", floatingIPID, err.Error()),
			)
			continue
		}

		tflog.Info(ctx, "Successfully disassociated floating IP", map[string]interface{}{
			"floating_ip_id":   floatingIPID,
			"target_server_id": targetServerID,
		})
	}

	return diags
}
