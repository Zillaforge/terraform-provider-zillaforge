// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package resource

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"time"

	"sort"

	cloudsdk "github.com/Zillaforge/cloud-sdk"
	floatingipmodels "github.com/Zillaforge/cloud-sdk/models/vps/floatingips"
	servermodels "github.com/Zillaforge/cloud-sdk/models/vps/servers"
	serversdk "github.com/Zillaforge/cloud-sdk/modules/vps/servers"
	"github.com/Zillaforge/terraform-provider-zillaforge/internal/vps/helper"
	resourcemodels "github.com/Zillaforge/terraform-provider-zillaforge/internal/vps/model"

	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/hashicorp/terraform-plugin-log/tflog"

	"github.com/Zillaforge/terraform-provider-zillaforge/internal/modifiers"
	"github.com/Zillaforge/terraform-provider-zillaforge/internal/validators"
)

// ServerResource defines the server resource implementation.
type ServerResource struct {
	client *cloudsdk.ProjectClient
}

// Ensure provider defined types fully satisfy framework interfaces.
var (
	_ resource.Resource                   = &ServerResource{}
	_ resource.ResourceWithImportState    = &ServerResource{}
	_ resource.ResourceWithValidateConfig = &ServerResource{}
	_ resource.ResourceWithModifyPlan     = &ServerResource{}
)

const (
	defaultSecurityGroupIDsPrivateKey = "default_security_group_ids"
	pendingInlineFIPIDsPrivateKey     = "pending_inline_fip_ids"
	legacyPendingInlineFIPWildcardKey = "*"
)

// postWaitServerProbeTimeout bounds the best-effort post-wait Servers().Get probe
// executed on the live parent RPC context when WaitForServerActive fails.
// Tests may override this value.
var postWaitServerProbeTimeout = 15 * time.Second

// fipDisassociatePropagateDelay is the brief pause after floating IP disassociation
// during Update before refreshing server state.
var fipDisassociatePropagateDelay = 3 * time.Second

type defaultSGState struct {
	IDs     []string `json:"ids,omitempty"`
	Pending bool     `json:"pending,omitempty"`
}

type privateStateGetter interface {
	GetKey(ctx context.Context, key string) ([]byte, diag.Diagnostics)
}

type privateStateSetter interface {
	SetKey(ctx context.Context, key string, value []byte) diag.Diagnostics
}

type stateSetter interface {
	Set(ctx context.Context, val any) diag.Diagnostics
}

func isValidServerResponse(res *serversdk.ServerResource, expectedID string) bool {
	if res == nil || res.Server == nil || res.Server.ID == "" {
		return false
	}
	if expectedID != "" && res.Server.ID != expectedID {
		return false
	}
	return true
}

func loadDefaultSecurityGroupIDs(ctx context.Context, getter privateStateGetter) (map[string]defaultSGState, diag.Diagnostics) {
	result := make(map[string]defaultSGState)
	if getter == nil {
		return result, nil
	}
	raw, diags := getter.GetKey(ctx, defaultSecurityGroupIDsPrivateKey)
	if diags.HasError() || len(raw) == 0 {
		return result, diags
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		tflog.Warn(ctx, "Failed to decode private default security group state; ignoring", map[string]interface{}{
			"error": err.Error(),
		})
		return make(map[string]defaultSGState), diags
	}
	return result, diags
}

func saveDefaultSecurityGroupIDs(ctx context.Context, setter privateStateSetter, defaults map[string]defaultSGState) diag.Diagnostics {
	if setter == nil {
		return nil
	}
	if len(defaults) == 0 {
		return setter.SetKey(ctx, defaultSecurityGroupIDsPrivateKey, nil)
	}
	raw, err := json.Marshal(defaults)
	if err != nil {
		var diags diag.Diagnostics
		diags.AddError("State Error", fmt.Sprintf("Unable to serialize default security group state: %s", err))
		return diags
	}
	return setter.SetKey(ctx, defaultSecurityGroupIDsPrivateKey, raw)
}

func dedupeSortedStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, item := range in {
		if item == "" {
			continue
		}
		if _, ok := seen[item]; ok {
			continue
		}
		seen[item] = struct{}{}
		out = append(out, item)
	}
	if len(out) == 0 {
		return nil
	}
	sort.Strings(out)
	return out
}

func normalizePendingInlineFIPs(in map[string][]string) map[string][]string {
	out := make(map[string][]string, len(in))
	for networkID, fipIDs := range in {
		if networkID == "" {
			continue
		}
		deduped := dedupeSortedStrings(fipIDs)
		if len(deduped) > 0 {
			out[networkID] = deduped
		}
	}
	return out
}

func loadPendingInlineFIPIDs(ctx context.Context, getter privateStateGetter) (map[string][]string, diag.Diagnostics) {
	result := make(map[string][]string)
	if getter == nil {
		return result, nil
	}
	raw, diags := getter.GetKey(ctx, pendingInlineFIPIDsPrivateKey)
	if diags.HasError() || len(raw) == 0 {
		return result, diags
	}

	var byNetwork map[string][]string
	if err := json.Unmarshal(raw, &byNetwork); err == nil {
		return normalizePendingInlineFIPs(byNetwork), diags
	}

	var flat []string
	if err := json.Unmarshal(raw, &flat); err == nil {
		deduped := dedupeSortedStrings(flat)
		if len(deduped) > 0 {
			result[legacyPendingInlineFIPWildcardKey] = deduped
		}
		return result, diags
	}

	tflog.Warn(ctx, "Failed to decode private pending inline floating IP state; ignoring", map[string]interface{}{
		"raw_len": len(raw),
	})
	return result, diags
}

func savePendingInlineFIPIDs(ctx context.Context, setter privateStateSetter, pending map[string][]string) diag.Diagnostics {
	if setter == nil {
		return nil
	}
	normalized := normalizePendingInlineFIPs(pending)
	if len(normalized) == 0 {
		return setter.SetKey(ctx, pendingInlineFIPIDsPrivateKey, nil)
	}
	raw, err := json.Marshal(normalized)
	if err != nil {
		var diags diag.Diagnostics
		diags.AddError("State Error", fmt.Sprintf("Unable to serialize pending inline floating IP state: %s", err))
		return diags
	}
	return setter.SetKey(ctx, pendingInlineFIPIDsPrivateKey, raw)
}

func extractPlannedInlineFIPs(attachments []resourcemodels.NetworkAttachmentModel) map[string][]string {
	raw := make(map[string][]string)
	for _, att := range attachments {
		if att.NetworkID.IsNull() || att.NetworkID.IsUnknown() {
			continue
		}
		if att.FloatingIPID.IsNull() || att.FloatingIPID.IsUnknown() {
			continue
		}
		networkID := att.NetworkID.ValueString()
		fipID := att.FloatingIPID.ValueString()
		if networkID == "" || fipID == "" {
			continue
		}
		raw[networkID] = append(raw[networkID], fipID)
	}
	return normalizePendingInlineFIPs(raw)
}

func extractStateInlineFIPs(ctx context.Context, list types.List) (map[string][]string, diag.Diagnostics) {
	if list.IsNull() || list.IsUnknown() {
		return make(map[string][]string), nil
	}
	var attachments []resourcemodels.NetworkAttachmentModel
	diags := list.ElementsAs(ctx, &attachments, false)
	if diags.HasError() {
		return make(map[string][]string), diags
	}
	return extractPlannedInlineFIPs(attachments), diags
}

func mergePendingInlineFIPs(base, additions map[string][]string) (map[string][]string, bool) {
	merged := normalizePendingInlineFIPs(base)
	changed := false
	for networkID, fipIDs := range additions {
		if networkID == "" {
			continue
		}
		existing := merged[networkID]
		combined := dedupeSortedStrings(append(append([]string(nil), existing...), fipIDs...))
		if len(combined) == 0 {
			continue
		}
		if !equalStringSlices(existing, combined) {
			merged[networkID] = combined
			changed = true
		}
	}
	return merged, changed
}

func flattenPendingInlineFIPIDs(pending map[string][]string) []string {
	var all []string
	for _, fipIDs := range pending {
		all = append(all, fipIDs...)
	}
	return dedupeSortedStrings(all)
}

func removePendingInlineFIPIDs(pending map[string][]string, removeIDs []string) map[string][]string {
	if len(removeIDs) == 0 {
		return normalizePendingInlineFIPs(pending)
	}
	removeSet := make(map[string]struct{}, len(removeIDs))
	for _, id := range removeIDs {
		if id != "" {
			removeSet[id] = struct{}{}
		}
	}
	out := make(map[string][]string, len(pending))
	for networkID, fipIDs := range pending {
		var kept []string
		for _, id := range fipIDs {
			if _, drop := removeSet[id]; !drop {
				kept = append(kept, id)
			}
		}
		deduped := dedupeSortedStrings(kept)
		if len(deduped) > 0 {
			out[networkID] = deduped
		}
	}
	return out
}

func removePendingInlineFIPFromNetwork(pending map[string][]string, networkID, fipID string) map[string][]string {
	out := normalizePendingInlineFIPs(pending)
	existing, ok := out[networkID]
	if !ok || fipID == "" {
		return out
	}
	var kept []string
	for _, id := range existing {
		if id != fipID {
			kept = append(kept, id)
		}
	}
	deduped := dedupeSortedStrings(kept)
	if len(deduped) > 0 {
		out[networkID] = deduped
	} else {
		delete(out, networkID)
	}
	return out
}

func isValidFloatingIPResponse(fip *floatingipmodels.FloatingIP, expectedID string) bool {
	if fip == nil || fip.ID == "" {
		return false
	}
	if expectedID != "" && fip.ID != expectedID {
		return false
	}
	return true
}

// isFIPConfirmedOnNIC evaluates server ownership and intended-NIC confirmation in strict
// precedence order:
//  1. Conflicting or different-NIC observed evidence (highest precedence -> conflicted=true).
//  2. Authoritative intended-NIC confirmation via targetNIC.FloatingIP or non-empty fip.PortID (confirmed=true).
//  3. Ambiguous or unowned (confirmed=false, conflicted=false).
func isFIPConfirmedOnNIC(
	fip *floatingipmodels.FloatingIP,
	expectedFIPID string,
	serverID string,
	targetNetworkID string,
	targetNIC *servermodels.ServerNIC,
	allNICs []*servermodels.ServerNIC,
) (confirmed bool, conflicted bool, otherNICNetworkID string) {
	if !isValidFloatingIPResponse(fip, expectedFIPID) {
		return false, false, ""
	}
	if fip.DeviceType != "server" || fip.DeviceID != serverID {
		return false, false, ""
	}

	// Precedence 1: conflicting or different-NIC observed evidence.
	portConflict := fip.PortID != "" && (targetNIC == nil || fip.PortID != targetNIC.ID)
	for _, otherNIC := range allNICs {
		if otherNIC.NetworkID != targetNetworkID && otherNIC.FloatingIP != nil && otherNIC.FloatingIP.ID == expectedFIPID {
			otherNICNetworkID = otherNIC.NetworkID
			break
		}
	}
	if portConflict || otherNICNetworkID != "" {
		return false, true, otherNICNetworkID
	}

	// Precedence 2: authoritatively confirmed on intended NIC.
	nicConfirmed := targetNIC != nil && targetNIC.FloatingIP != nil && targetNIC.FloatingIP.ID == expectedFIPID
	portConfirmed := fip.PortID != "" && targetNIC != nil && fip.PortID == targetNIC.ID
	if nicConfirmed || portConfirmed {
		return true, false, ""
	}

	// Precedence 3: ambiguous under delayed visibility.
	return false, false, ""
}

// verifyEmptyPortSourceNIC returns a fresh NIC-list verifier used when FloatingIPs().Get
// immediately preceding Disassociate omits PortID. It confirms the floating IP is
// unambiguously attached ONLY to expectedPort, rejecting conflicting or ambiguous NIC states.
func verifyEmptyPortSourceNIC(serverRes *serversdk.ServerResource) func(ctx context.Context, floatingIPID, expectedPort string) (bool, error) {
	return func(ctx context.Context, floatingIPID, expectedPort string) (bool, error) {
		freshNICs, err := serverRes.NICs().List(ctx)
		if err != nil {
			return false, err
		}
		matchedExpected := false
		for _, nic := range freshNICs {
			if nic.FloatingIP == nil || nic.FloatingIP.ID != floatingIPID {
				continue
			}
			if nic.ID == expectedPort {
				matchedExpected = true
			} else {
				// Conflicting or moved observation on a different NIC.
				return false, nil
			}
		}
		return matchedExpected, nil
	}
}

func hasHiddenPendingFIPDivergence(pendingFIPs map[string][]string, planAttachments []resourcemodels.NetworkAttachmentModel) bool {
	if len(pendingFIPs) == 0 {
		return false
	}
	planFIPsByNetwork := make(map[string]string, len(planAttachments))
	planUnknownFIPNetwork := make(map[string]bool)
	anyPlanFIPUnknown := false
	for _, att := range planAttachments {
		nid := att.NetworkID.ValueString()
		if att.FloatingIPID.IsUnknown() {
			planUnknownFIPNetwork[nid] = true
			anyPlanFIPUnknown = true
			continue
		}
		if !att.FloatingIPID.IsNull() && att.FloatingIPID.ValueString() != "" {
			planFIPsByNetwork[nid] = att.FloatingIPID.ValueString()
		}
	}

	plannedFIPSet := make(map[string]struct{}, len(planFIPsByNetwork))
	for _, fipID := range planFIPsByNetwork {
		plannedFIPSet[fipID] = struct{}{}
	}

	for networkID, fipIDs := range pendingFIPs {
		if networkID == legacyPendingInlineFIPWildcardKey {
			if anyPlanFIPUnknown {
				continue
			}
			for _, candFIP := range fipIDs {
				if _, ok := plannedFIPSet[candFIP]; !ok {
					return true
				}
			}
			continue
		}
		if planUnknownFIPNetwork[networkID] {
			continue
		}
		planFIP := planFIPsByNetwork[networkID]
		for _, candFIP := range fipIDs {
			if candFIP != planFIP {
				return true
			}
		}
	}
	return false
}

func persistPartialCreatedServerState(
	ctx context.Context,
	serverToPersist *serversdk.ServerResource,
	plan resourcemodels.ServerResourceModel,
	planNetworkAttachments []resourcemodels.NetworkAttachmentModel,
	stateOut stateSetter,
	privOut privateStateSetter,
) diag.Diagnostics {
	var persistDiags diag.Diagnostics
	if !isValidServerResponse(serverToPersist, "") {
		persistDiags.AddError(
			"State Persistence Error",
			"Cannot persist partial server state because the server response is nil or missing an ID.",
		)
		return persistDiags
	}

	state, mapDiags := helper.MapServerWithNICsToState(ctx, serverToPersist, nil)
	persistDiags.Append(mapDiags...)
	mappingFailed := mapDiags.HasError()

	plannedList, planListDiags := helper.BuildPlannedNetworkAttachments(ctx, planNetworkAttachments)
	persistDiags.Append(planListDiags...)
	if planListDiags.HasError() {
		mappingFailed = true
	} else {
		state.NetworkAttachment = plannedList
	}

	defaultSGs := make(map[string]defaultSGState)
	for _, p := range planNetworkAttachments {
		if isExplicitlyEmptyList(ctx, p.SecurityGroupIDs) {
			defaultSGs[p.NetworkID.ValueString()] = defaultSGState{Pending: true}
		}
	}
	persistDiags.Append(saveDefaultSecurityGroupIDs(ctx, privOut, defaultSGs)...)
	persistDiags.Append(savePendingInlineFIPIDs(ctx, privOut, extractPlannedInlineFIPs(planNetworkAttachments))...)

	if !mappingFailed && stateOut != nil {
		state.UserData = plan.UserData
		state.Password = plan.Password
		state.Keypair = plan.Keypair
		state.WaitForActive = plan.WaitForActive
		state.WaitForDeleted = plan.WaitForDeleted
		state.Timeouts = plan.Timeouts
		persistDiags.Append(stateOut.Set(ctx, &state)...)
	}

	return persistDiags
}

func hasExplicitPrimaryAttachment(attachments []resourcemodels.NetworkAttachmentModel) bool {
	for _, att := range attachments {
		if !att.Primary.IsNull() && !att.Primary.IsUnknown() && att.Primary.ValueBool() {
			return true
		}
	}
	return false
}

func resolveAttachmentPrimary(att resourcemodels.NetworkAttachmentModel, idx int, hasExplicitPrimary bool) types.Bool {
	if !att.Primary.IsNull() && !att.Primary.IsUnknown() {
		return att.Primary
	}
	if !hasExplicitPrimary && idx == 0 {
		return types.BoolValue(true)
	}
	return types.BoolValue(false)
}

func isExplicitlyEmptyList(ctx context.Context, list types.List) bool {
	if list.IsNull() || list.IsUnknown() {
		return false
	}
	var elems []types.String
	return len(list.ElementsAs(ctx, &elems, false)) == 0 && len(elems) == 0
}

func sortedCopy(in []string) []string {
	out := make([]string, len(in))
	copy(out, in)
	sort.Strings(out)
	return out
}

func equalStringSlices(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func isAuthoritativeDefaultSGs(nic *servermodels.ServerNIC, apiSGIDs []string) bool {
	if nic == nil || len(apiSGIDs) == 0 || len(nic.SecurityGroups) != len(apiSGIDs) {
		return false
	}
	named := make(map[string]string, len(nic.SecurityGroups))
	for _, sg := range nic.SecurityGroups {
		if sg == nil || sg.ID == "" {
			return false
		}
		named[sg.ID] = sg.Name
	}
	for _, id := range apiSGIDs {
		name, ok := named[id]
		if !ok || !strings.EqualFold(name, "default") {
			return false
		}
	}
	return true
}

func extractAuthoritativeDefaultSGIDs(nic *servermodels.ServerNIC) ([]string, bool) {
	if nic == nil {
		return nil, false
	}
	if len(nic.SGIDs) == 0 {
		return nil, true
	}
	if len(nic.SecurityGroups) == 0 {
		// Missing SecurityGroups metadata: treat unnamed SGIDs as ambiguous rather than platform defaults.
		return nil, false
	}
	var defaults []string
	for _, sg := range nic.SecurityGroups {
		if sg != nil && sg.ID != "" && strings.EqualFold(sg.Name, "default") {
			defaults = append(defaults, sg.ID)
		}
	}
	if len(defaults) == 0 {
		return nil, false
	}
	sort.Strings(defaults)
	return defaults, true
}

// NewServerResource creates a new instance of the server resource.
func NewServerResource() resource.Resource {
	return &ServerResource{}
}

func (r *ServerResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_server"
}

func (r *ServerResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages a ZillaForge VPS virtual machine instance. Supports create, read, update (in-place for name, description, network attachments), delete, and import operations.",

		Blocks: map[string]schema.Block{
			"network_attachment": schema.ListNestedBlock{
				MarkdownDescription: "Network interfaces to attach to the server. Each block defines a network connection. At least one network attachment is required, and at most one can be marked as `primary=true`.",
				Validators: []validator.List{
					validators.NetworkAttachmentPrimaryConstraint(),
					listvalidator.SizeAtLeast(1),
				},
				NestedObject: schema.NestedBlockObject{
					Attributes: map[string]schema.Attribute{
						"network_id": schema.StringAttribute{
							MarkdownDescription: "The ID of the network to attach. Use the `zillaforge_networks` data source to list available networks.",
							Required:            true,
							Validators: []validator.String{
								validators.NetworkIDValidator(),
							},
						},
						"ip_address": schema.StringAttribute{
							MarkdownDescription: "Optional fixed IPv4 address to assign to this network interface. If not specified, an IP address will be automatically assigned via DHCP. Must be a valid IPv4 address within the network's CIDR range.",
							Optional:            true,
							Computed:            true,
							PlanModifiers: []planmodifier.String{
								// Don't use UseStateForUnknown() here - when network_id changes,
								// ip_address must be recomputed for the new network
								modifiers.IPAddressUnknownOnNetworkChange(),
							},
						},
						"primary": schema.BoolAttribute{
							MarkdownDescription: "Whether this is the primary network interface for the server. At most one network attachment can have `primary=true`. The primary interface is used for default routing.",
							Optional:            true,
							Computed:            true,
							PlanModifiers: []planmodifier.Bool{
								boolplanmodifier.UseStateForUnknown(),
							},
						},
						"security_group_ids": schema.ListAttribute{
							MarkdownDescription: "List of security group IDs to apply to this network interface. Use the `zillaforge_security_groups` data source to list available security groups.",
							Optional:            true,
							ElementType:         types.StringType,
						},
						"floating_ip_id": schema.StringAttribute{
							MarkdownDescription: "UUID of the floating IP to associate with this network interface. When specified, the floating IP will be associated with this network attachment. Remove this attribute or set to null to disassociate the floating IP. Note: The floating IP must exist and not be associated with another server.",
							Optional:            true,
							Validators: []validator.String{
								validators.UUIDValidator(),
							},
						},
						"floating_ip": schema.StringAttribute{
							MarkdownDescription: "The public IP address of the floating IP associated with this network interface. This is a read-only attribute that displays the IP address corresponding to floating_ip_id. Empty when no floating IP is associated.",
							Computed:            true,
							PlanModifiers: []planmodifier.String{
								modifiers.FloatingIPPreserveState(),
							},
						},
					},
				},
			},
			"timeouts": schema.SingleNestedBlock{
				MarkdownDescription: "Configurable timeouts for create, update, and delete operations.",
				Attributes: map[string]schema.Attribute{
					"create": schema.StringAttribute{
						MarkdownDescription: "Maximum time to wait for server creation to complete. Default is `10m` (10 minutes). Use Go duration syntax (e.g., `15m`, `1h`).",
						Optional:            true,
						Computed:            true,
						Default:             stringdefault.StaticString("10m"),
						PlanModifiers: []planmodifier.String{
							modifiers.IgnoreChangeAttributePlanModifierString("timeouts.create"),
						},
					},
					"update": schema.StringAttribute{
						MarkdownDescription: "Maximum time to wait for server update to complete. Default is `10m` (10 minutes). Use Go duration syntax (e.g., `15m`, `1h`).",
						Optional:            true,
						Computed:            true,
						Default:             stringdefault.StaticString("10m"),
						PlanModifiers: []planmodifier.String{
							modifiers.IgnoreChangeAttributePlanModifierString("timeouts.update"),
						},
					},
					"delete": schema.StringAttribute{
						MarkdownDescription: "Maximum time to wait for server deletion to complete. Default is `10m` (10 minutes). Use Go duration syntax (e.g., `15m`, `1h`).",
						Optional:            true,
						Computed:            true,
						Default:             stringdefault.StaticString("10m"),
						PlanModifiers: []planmodifier.String{
							modifiers.IgnoreChangeAttributePlanModifierString("timeouts.delete"),
						},
					},
				},
			},
		},

		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "The unique identifier for the server instance. Generated by the platform.",
				Computed:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "The name of the server instance. Must be unique within the project and between 1-255 characters.",
				Required:            true,
			},
			"flavor_id": schema.StringAttribute{
				MarkdownDescription: "The ID of the flavor (instance type) to use for this server. Defines the virtual CPU count, memory, and root disk size. **Changing this attribute is not supported and will be rejected at plan time.** Use the `zillaforge_flavors` data source to list available flavors.",
				Required:            true,
				PlanModifiers: []planmodifier.String{
					modifiers.ImmutableAttributePlanModifier("flavor_id"),
				},
				Validators: []validator.String{
					validators.FlavorIDValidator(),
				},
			},
			"image_id": schema.StringAttribute{
				MarkdownDescription: "The ID of the image to use for the server's operating system. **Changing this attribute is not supported and will be rejected at plan time.** Use the `zillaforge_images` data source to list available images.",
				Required:            true,
				PlanModifiers: []planmodifier.String{
					modifiers.ImmutableAttributePlanModifier("image_id"),
				},
				Validators: []validator.String{
					validators.ImageIDValidator(),
				},
			},
			"description": schema.StringAttribute{
				MarkdownDescription: "A human-readable description of the server. Maximum 1000 characters.",
				Optional:            true,
			},
			"keypair": schema.StringAttribute{
				MarkdownDescription: "The ID of the SSH keypair to inject into the server for authentication (sent unchanged as `keypair_id`). **Changing this attribute is not supported and will be rejected at plan time.** Use the `zillaforge_keypairs` data source to list available keypairs or create a new one with the `zillaforge_keypair` resource.",
				Optional:            true,
				PlanModifiers: []planmodifier.String{
					modifiers.ImmutableAttributePlanModifier("keypair"),
				},
			},
			"password": schema.StringAttribute{
				MarkdownDescription: "Raw password for the server. The provider automatically Base64-encodes this value once before sending it to the API; do not pre-encode it. **Changing this attribute is not supported and will be rejected at plan time.** This attribute is sensitive and will not appear in logs or plan output.",
				Optional:            true,
				Sensitive:           true,
				PlanModifiers: []planmodifier.String{
					modifiers.ImmutableAttributePlanModifier("password"),
				},
			},
			"user_data": schema.StringAttribute{
				MarkdownDescription: "Raw cloud-init user data for configuring the server on first boot. The provider automatically Base64-encodes this value once into `boot_script` before sending it to the API; do not wrap it in `base64encode()`. Maximum size 64KB. **Changing this attribute is not supported and will be rejected at plan time.** The user data is not returned by the API for security reasons, so it will not appear in state after import.",
				Optional:            true,
				Sensitive:           true,
				PlanModifiers: []planmodifier.String{
					modifiers.ImmutableAttributePlanModifier("user_data"),
				},
			},
			"wait_for_active": schema.BoolAttribute{
				MarkdownDescription: "Whether to wait for the server to reach `active` status after creation. **This value is used only during create/apply and is not stored in state; changing it does not trigger resource updates.** When set to `true` (default), Terraform will poll the server status until it reaches `active` state or the timeout is exceeded. When set to `false`, Terraform will return immediately after the API responds, without waiting for the server to become active. Default is `true`.",
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(true),
				PlanModifiers: []planmodifier.Bool{
					modifiers.IgnoreChangeAttributePlanModifierBool("wait_for_active"),
				},
			}, "wait_for_deleted": schema.BoolAttribute{
				MarkdownDescription: "Whether to wait for the server to be fully deleted. **This value is used only during delete/apply and is not stored in state; changing it does not trigger resource updates.** When set to `true` (default), Terraform will poll the server status until it is fully deleted or the timeout is exceeded. When set to `false`, Terraform will return immediately after the delete API call, without waiting for the server deletion to complete. Default is `true`.",
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(true),
				PlanModifiers: []planmodifier.Bool{
					modifiers.IgnoreChangeAttributePlanModifierBool("wait_for_deleted"),
				},
			}, "status": schema.StringAttribute{
				MarkdownDescription: "The current status of the server. Possible values: `building` (instance is being created), `active` (instance is running and ready), `error` (instance entered an error state), `deleted` (instance has been deleted).",
				Computed:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"ip_addresses": schema.ListAttribute{
				MarkdownDescription: "List of IP addresses assigned to the server. The order corresponds to the order of `network_attachment` blocks. Includes both DHCP-assigned and fixed IP addresses.",
				Computed:            true,
				ElementType:         types.StringType,
				PlanModifiers: []planmodifier.List{
					// Mark as unknown when network_attachment changes to avoid inconsistent state errors
					modifiers.IPAddressesUnknownOnNetworkChange(),
				},
			},
			"created_at": schema.StringAttribute{
				MarkdownDescription: "The timestamp when the server was created, in RFC3339 format (e.g., `2023-10-15T14:30:00Z`).",
				Computed:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
		},
	}
}

func (r *ServerResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}

	client, ok := req.ProviderData.(*cloudsdk.ProjectClient)
	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected Resource Configure Type",
			"Expected *cloudsdk.ProjectClient, got something else",
		)
		return
	}

	r.client = client
}

func (r *ServerResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config resourcemodels.ServerResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Inline floating IP association requires the server to reach ACTIVE status first so NICs are ready.
	if !config.WaitForActive.IsNull() && !config.WaitForActive.IsUnknown() && !config.WaitForActive.ValueBool() {
		if !config.NetworkAttachment.IsNull() && !config.NetworkAttachment.IsUnknown() {
			var attachments []resourcemodels.NetworkAttachmentModel
			resp.Diagnostics.Append(config.NetworkAttachment.ElementsAs(ctx, &attachments, false)...)
			if resp.Diagnostics.HasError() {
				return
			}
			for i, att := range attachments {
				// Defer validation while floating_ip_id is unknown (e.g. a conditional expression
				// that may resolve to null); the pre-create guard in Create enforces the resolved value.
				if !att.FloatingIPID.IsNull() && !att.FloatingIPID.IsUnknown() && att.FloatingIPID.ValueString() != "" {
					resp.Diagnostics.AddAttributeError(
						path.Root("network_attachment").AtListIndex(i).AtName("floating_ip_id"),
						"Invalid Configuration Combination",
						"Cannot set floating_ip_id on network_attachment when wait_for_active is false. Inline floating IP association requires waiting for the server to become ACTIVE so its NICs are ready. Set wait_for_active = true or omit floating_ip_id.",
					)
				}
			}
		}
	}
}

func (r *ServerResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	// Only applies to in-place updates (neither Create nor Destroy).
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}

	var plan resourcemodels.ServerResourceModel
	var state resourcemodels.ServerResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Never convert a no-op plan into an update: only mark ip_addresses unknown when
	// an in-place Update is already scheduled by a supported mutable attribute change
	// AND hidden pending_inline_fip_ids reconciliation will change server public IPs.
	hasMutableChange := !plan.Name.Equal(state.Name) ||
		!plan.Description.Equal(state.Description) ||
		!plan.NetworkAttachment.Equal(state.NetworkAttachment)
	if !hasMutableChange {
		return
	}

	pendingFIPs, privDiags := loadPendingInlineFIPIDs(ctx, req.Private)
	resp.Diagnostics.Append(privDiags...)
	if resp.Diagnostics.HasError() || len(pendingFIPs) == 0 {
		return
	}

	var planAttachments []resourcemodels.NetworkAttachmentModel
	resp.Diagnostics.Append(plan.NetworkAttachment.ElementsAs(ctx, &planAttachments, false)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if hasHiddenPendingFIPDivergence(pendingFIPs, planAttachments) {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("ip_addresses"), types.ListUnknown(types.StringType))...)
	}
}

func (r *ServerResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan resourcemodels.ServerResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	waitForActive := true
	if !plan.WaitForActive.IsNull() && !plan.WaitForActive.IsUnknown() {
		waitForActive = plan.WaitForActive.ValueBool()
	}

	var planNetworkAttachments []resourcemodels.NetworkAttachmentModel
	resp.Diagnostics.Append(plan.NetworkAttachment.ElementsAs(ctx, &planNetworkAttachments, false)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if !waitForActive {
		for i, att := range planNetworkAttachments {
			if !att.FloatingIPID.IsNull() && !att.FloatingIPID.IsUnknown() && att.FloatingIPID.ValueString() != "" {
				resp.Diagnostics.AddAttributeError(
					path.Root("network_attachment").AtListIndex(i).AtName("floating_ip_id"),
					"Invalid Configuration Combination",
					"Cannot set floating_ip_id on network_attachment when wait_for_active is false. Inline floating IP association requires waiting for the server to become ACTIVE so its NICs are ready. Set wait_for_active = true or omit floating_ip_id.",
				)
				return
			}
		}
	}

	tflog.Debug(ctx, "Creating server", map[string]interface{}{
		"name": plan.Name.ValueString(),
	})

	// Build create request
	createReq, diags := helper.BuildServerCreateRequest(ctx, plan)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Log presence of key creation fields (do not log secret contents)
	tflog.Debug(ctx, "Create request fields", map[string]interface{}{
		"has_password": createReq.Password != "",
		"has_keypair":  createReq.KeypairID != "",
	})

	// Call API
	vpsClient := r.client.VPS()
	serverRes, err := vpsClient.Servers().Create(ctx, createReq)
	if err != nil {
		resp.Diagnostics.AddError(
			"Create Error",
			fmt.Sprintf("Unable to create server: %s", err),
		)
		return
	}
	if !isValidServerResponse(serverRes, "") {
		resp.Diagnostics.AddError(
			"Create Error",
			"Unable to create server: API returned an empty or invalid server response without a server ID.",
		)
		return
	}

	createdServerRes := serverRes
	createdServerID := createdServerRes.Server.ID

	tflog.Info(ctx, "Server created", map[string]interface{}{
		"id":     createdServerID,
		"status": createdServerRes.Server.Status,
	})

	if waitForActive {
		// Get timeout from config (default 10m)
		timeout := 10 * time.Minute
		var timeoutsModel resourcemodels.TimeoutsModel
		if !plan.Timeouts.IsNull() && !plan.Timeouts.IsUnknown() {
			resp.Diagnostics.Append(plan.Timeouts.As(ctx, &timeoutsModel, basetypes.ObjectAsOptions{})...)
			if !resp.Diagnostics.HasError() && !timeoutsModel.Create.IsNull() && !timeoutsModel.Create.IsUnknown() {
				if d, parseErr := time.ParseDuration(timeoutsModel.Create.ValueString()); parseErr == nil {
					timeout = d
				}
			}
		}

		tflog.Debug(ctx, "Waiting for server to become active", map[string]interface{}{
			"id":      createdServerID,
			"timeout": timeout.String(),
		})

		waitedRes, waitErr := helper.WaitForServerActive(ctx, vpsClient.Servers(), createdServerID, timeout)
		if waitErr != nil || !isValidServerResponse(waitedRes, createdServerID) || !strings.EqualFold(string(waitedRes.Server.Status), string(servermodels.ServerStatusActive)) {
			waitErrMsg := ""
			if waitErr != nil {
				waitErrMsg = waitErr.Error()
			} else if !isValidServerResponse(waitedRes, createdServerID) {
				waitErrMsg = fmt.Sprintf("API returned an empty or mismatched server response while waiting for server %s", createdServerID)
			} else {
				waitErrMsg = fmt.Sprintf("server %s returned status %s instead of ACTIVE", createdServerID, waitedRes.Server.Status)
			}

			// Bounded best-effort post-wait probe derived from the live parent RPC context.
			probeCtx, probeCancel := context.WithTimeout(ctx, postWaitServerProbeTimeout)
			latestRes, getErr := vpsClient.Servers().Get(probeCtx, createdServerID)
			probeCancel()

			var persistDiags diag.Diagnostics
			if getErr != nil && helper.IsNotFound(getErr) {
				tflog.Warn(ctx, "Server not found during post-wait probe; omitting partial state persistence", map[string]interface{}{
					"id": createdServerID,
				})
			} else {
				serverToPersist := createdServerRes
				if getErr == nil && isValidServerResponse(latestRes, createdServerID) {
					serverToPersist = latestRes
				} else if getErr != nil {
					tflog.Warn(ctx, "Post-wait probe failed; falling back to initial create response for state persistence", map[string]interface{}{
						"id":    createdServerID,
						"error": getErr.Error(),
					})
				} else {
					tflog.Warn(ctx, "Post-wait probe returned empty or mismatched server payload; falling back to initial create response", map[string]interface{}{
						"id": createdServerID,
					})
				}
				persistDiags = persistPartialCreatedServerState(
					ctx,
					serverToPersist,
					plan,
					planNetworkAttachments,
					&resp.State,
					resp.Private,
				)
			}

			resp.Diagnostics.AddError(
				"Create Error",
				fmt.Sprintf("Server %s was created but failed to reach active state: %s", createdServerID, waitErrMsg),
			)
			resp.Diagnostics.Append(persistDiags...)
			return
		}
		serverRes = waitedRes

		// Associate floating IPs after server is ACTIVE (NICs ready)
		assocDiags := helper.AssociateFloatingIPsForServer(ctx, serverRes, planNetworkAttachments)
		if assocDiags.HasError() {
			persistDiags := persistPartialCreatedServerState(
				ctx,
				serverRes,
				plan,
				planNetworkAttachments,
				&resp.State,
				resp.Private,
			)
			resp.Diagnostics.Append(assocDiags...)
			resp.Diagnostics.Append(persistDiags...)
			return
		}

		// Refresh server state after floating IP association to get updated NIC information
		refreshedRes, refreshErr := vpsClient.Servers().Get(ctx, createdServerID)
		if refreshErr != nil || !isValidServerResponse(refreshedRes, createdServerID) {
			refreshErrMsg := ""
			if refreshErr != nil {
				refreshErrMsg = refreshErr.Error()
			} else {
				refreshErrMsg = fmt.Sprintf("API returned an empty or mismatched server response for server %s", createdServerID)
			}
			persistDiags := persistPartialCreatedServerState(
				ctx,
				serverRes,
				plan,
				planNetworkAttachments,
				&resp.State,
				resp.Private,
			)
			resp.Diagnostics.AddError(
				"Failed to refresh server after floating IP association",
				fmt.Sprintf("Server %s was created, but could not retrieve updated server state: %s", createdServerID, refreshErrMsg),
			)
			resp.Diagnostics.Append(persistDiags...)
			return
		}
		serverRes = refreshedRes
	}

	// Fetch NICs once to map server state cleanly.
	isBuildCreate := strings.EqualFold(string(serverRes.Server.Status), string(servermodels.ServerStatusBuild))
	nics, nicErr := serverRes.NICs().List(ctx)
	if nicErr != nil {
		// Persist created server ID, planned attachments, and private cleanup state before
		// surfacing the error so the already-created server is never orphaned in VPS.
		persistDiags := persistPartialCreatedServerState(
			ctx,
			serverRes,
			plan,
			planNetworkAttachments,
			&resp.State,
			resp.Private,
		)
		resp.Diagnostics.AddError(
			"Create Error",
			fmt.Sprintf("Server %s was created, but retrieving its network interfaces failed: %s", createdServerID, nicErr),
		)
		resp.Diagnostics.Append(persistDiags...)
		return
	}

	// Map response to state using already-fetched NICs.
	state, mapDiags := helper.MapServerWithNICsToState(ctx, serverRes, nics)
	resp.Diagnostics.Append(mapDiags...)
	if resp.Diagnostics.HasError() {
		return
	}

	defaultSGs := make(map[string]defaultSGState)

	if len(nics) == 0 {
		// Async creation (wait_for_active = false) while server is still BUILD and NICs
		// are not yet materialized: retain planned network_attachment entries so state
		// matches the plan without inconsistency.
		plannedList, planListDiags := helper.BuildPlannedNetworkAttachments(ctx, planNetworkAttachments)
		resp.Diagnostics.Append(planListDiags...)
		if resp.Diagnostics.HasError() {
			return
		}
		state.NetworkAttachment = plannedList
		for _, p := range planNetworkAttachments {
			if isExplicitlyEmptyList(ctx, p.SecurityGroupIDs) {
				defaultSGs[p.NetworkID.ValueString()] = defaultSGState{Pending: isBuildCreate}
			}
		}
	} else {
		// Reorder network_attachment to match user-provided plan order (preserve which block was marked primary).
		// We prefer plan's order/primary selection since the API does not expose a stable primary flag.
		nicMap := make(map[string]*servermodels.ServerNIC, len(nics))
		for _, nic := range nics {
			nicMap[nic.NetworkID] = nic
		}

		networkAttachmentAttrTypes := helper.NetworkAttachmentAttrTypes()

		hasExplicitPrimary := hasExplicitPrimaryAttachment(planNetworkAttachments)

		ordered := make([]attr.Value, 0, len(planNetworkAttachments))
		for idx, p := range planNetworkAttachments {
			nid := p.NetworkID.ValueString()
			nic := nicMap[nid]

			if nic == nil {
				// NIC has not materialized yet (e.g. partial provisioning during BUILD):
				// preserve planned values so apply remains consistent with the plan.
				if isExplicitlyEmptyList(ctx, p.SecurityGroupIDs) {
					defaultSGs[nid] = defaultSGState{Pending: isBuildCreate}
				}
				ipAddress := types.StringNull()
				if !p.IPAddress.IsNull() && !p.IPAddress.IsUnknown() {
					ipAddress = p.IPAddress
				}
				primary := resolveAttachmentPrimary(p, idx, hasExplicitPrimary)
				sgList := types.ListNull(types.StringType)
				if !p.SecurityGroupIDs.IsNull() && !p.SecurityGroupIDs.IsUnknown() {
					sgList = p.SecurityGroupIDs
				}
				floatingIPID := types.StringNull()
				if !p.FloatingIPID.IsNull() && !p.FloatingIPID.IsUnknown() {
					floatingIPID = p.FloatingIPID
				}

				attObj, d := types.ObjectValue(networkAttachmentAttrTypes, map[string]attr.Value{
					"network_id":         types.StringValue(nid),
					"ip_address":         ipAddress,
					"primary":            primary,
					"security_group_ids": sgList,
					"floating_ip_id":     floatingIPID,
					"floating_ip":        types.StringNull(),
				})
				resp.Diagnostics.Append(d...)
				ordered = append(ordered, attObj)
				continue
			}

			// security_group_ids is Optional (not Computed): preserve the planned value
			// (whether omitted/null, empty [], or explicit IDs) so apply never conflicts
			// with a default security group attached by the VPS API.
			sgList := p.SecurityGroupIDs
			if p.SecurityGroupIDs.IsUnknown() {
				sgIDs := sortedCopy(nic.SGIDs)
				sgVals := make([]attr.Value, 0, len(sgIDs))
				for _, sg := range sgIDs {
					sgVals = append(sgVals, types.StringValue(sg))
				}
				var listDiags diag.Diagnostics
				sgList, listDiags = types.ListValue(types.StringType, sgVals)
				resp.Diagnostics.Append(listDiags...)
			} else if isExplicitlyEmptyList(ctx, p.SecurityGroupIDs) {
				if len(nic.SGIDs) > 0 {
					// Record platform-assigned default security groups for explicitly empty []
					// so Read can distinguish defaults from externally attached security groups.
					if defIDs, ok := extractAuthoritativeDefaultSGIDs(nic); ok {
						defaultSGs[nid] = defaultSGState{IDs: defIDs}
					}
				} else if isBuildCreate {
					// NIC exists during BUILD, but default security groups have not materialized yet.
					defaultSGs[nid] = defaultSGState{Pending: true}
				} else {
					defaultSGs[nid] = defaultSGState{}
				}
			}

			ipAddress := types.StringNull()
			if len(nic.Addresses) > 0 {
				ipAddress = types.StringValue(nic.Addresses[0])
			} else if !p.IPAddress.IsNull() && !p.IPAddress.IsUnknown() {
				ipAddress = p.IPAddress
			}

			floatingIPID := p.FloatingIPID
			floatingIPAddress := types.StringNull()
			if nic.FloatingIP != nil {
				floatingIPAddress = types.StringValue(nic.FloatingIP.Address)
			}

			attObj, d := types.ObjectValue(networkAttachmentAttrTypes, map[string]attr.Value{
				"network_id":         types.StringValue(nid),
				"ip_address":         ipAddress,
				"primary":            resolveAttachmentPrimary(p, idx, hasExplicitPrimary),
				"security_group_ids": sgList,
				"floating_ip_id":     floatingIPID,
				"floating_ip":        floatingIPAddress,
			})
			resp.Diagnostics.Append(d...)
			ordered = append(ordered, attObj)
			delete(nicMap, nid)
		}

		// Append any NICs not present in the plan (sorted by NetworkID).
		remaining := make([]*servermodels.ServerNIC, 0, len(nicMap))
		for _, nic := range nicMap {
			remaining = append(remaining, nic)
		}
		if len(remaining) > 1 {
			sort.SliceStable(remaining, func(i, j int) bool {
				return remaining[i].NetworkID < remaining[j].NetworkID
			})
		}
		for _, nic := range remaining {
			sgIDs := make([]string, len(nic.SGIDs))
			copy(sgIDs, nic.SGIDs)
			sort.Strings(sgIDs)
			sgVals := make([]attr.Value, 0, len(sgIDs))
			for _, sg := range sgIDs {
				sgVals = append(sgVals, types.StringValue(sg))
			}
			sgList, d := types.ListValue(types.StringType, sgVals)
			resp.Diagnostics.Append(d...)

			ipAddress := types.StringNull()
			if len(nic.Addresses) > 0 {
				ipAddress = types.StringValue(nic.Addresses[0])
			}

			floatingIPID := types.StringNull()
			floatingIPAddress := types.StringNull()
			if nic.FloatingIP != nil {
				floatingIPID = types.StringValue(nic.FloatingIP.ID)
				floatingIPAddress = types.StringValue(nic.FloatingIP.Address)
			}

			attObj, d := types.ObjectValue(networkAttachmentAttrTypes, map[string]attr.Value{
				"network_id":         types.StringValue(nic.NetworkID),
				"ip_address":         ipAddress,
				"primary":            types.BoolValue(false),
				"security_group_ids": sgList,
				"floating_ip_id":     floatingIPID,
				"floating_ip":        floatingIPAddress,
			})
			resp.Diagnostics.Append(d...)
			ordered = append(ordered, attObj)
		}

		networkAttachmentList, d := types.ListValue(
			types.ObjectType{AttrTypes: networkAttachmentAttrTypes},
			ordered,
		)
		resp.Diagnostics.Append(d...)
		if !d.HasError() {
			state.NetworkAttachment = networkAttachmentList
		}
	}

	resp.Diagnostics.Append(saveDefaultSecurityGroupIDs(ctx, resp.Private, defaultSGs)...)
	resp.Diagnostics.Append(savePendingInlineFIPIDs(ctx, resp.Private, extractPlannedInlineFIPs(planNetworkAttachments))...)

	// Preserve user-provided values that aren't returned by API.
	state.UserData = plan.UserData // API doesn't return user_data for security
	state.Password = plan.Password // API doesn't return password for security
	state.Keypair = plan.Keypair

	// Store runtime-only config in state during Create (they will be ignored during updates).
	state.WaitForActive = plan.WaitForActive
	state.WaitForDeleted = plan.WaitForDeleted
	state.Timeouts = plan.Timeouts

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *ServerResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state resourcemodels.ServerResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	expectedServerID := state.ID.ValueString()

	tflog.Debug(ctx, "Reading server", map[string]interface{}{
		"id": expectedServerID,
	})

	// Call API
	vpsClient := r.client.VPS()
	serverRes, err := vpsClient.Servers().Get(ctx, expectedServerID)
	if err != nil {
		if helper.IsNotFound(err) {
			tflog.Warn(ctx, "Server not found; removing from state", map[string]interface{}{
				"id": expectedServerID,
			})
			resp.State.RemoveResource(ctx)
			return
		}

		resp.Diagnostics.AddError(
			"Read Error",
			fmt.Sprintf("Unable to read server: %s", err),
		)
		return
	}

	if !isValidServerResponse(serverRes, expectedServerID) {
		resp.Diagnostics.AddError(
			"Read Error",
			fmt.Sprintf("Server %s returned empty or mismatched server response", expectedServerID),
		)
		return
	}

	// Handle terminal DELETED and transitional DELETING statuses explicitly.
	if strings.EqualFold(string(serverRes.Server.Status), string(servermodels.ServerStatusDeleted)) {
		tflog.Warn(ctx, "Server is in DELETED status; removing from state", map[string]interface{}{
			"id": expectedServerID,
		})
		resp.State.RemoveResource(ctx)
		return
	}

	// Helper to additively seed pending_inline_fip_ids from prior state.NetworkAttachment
	// before refresh overwrites public state (for upgraded pre-existing resources lacking
	// the private key). Never clears any existing candidates.
	seedPendingInlineFIPs := func() {
		pendingFIPs, privDiags := loadPendingInlineFIPIDs(ctx, req.Private)
		resp.Diagnostics.Append(privDiags...)
		if privDiags.HasError() {
			return
		}
		priorStateFIPs, stateFIPDiags := extractStateInlineFIPs(ctx, state.NetworkAttachment)
		resp.Diagnostics.Append(stateFIPDiags...)
		if stateFIPDiags.HasError() {
			return
		}
		mergedFIPs, changed := mergePendingInlineFIPs(pendingFIPs, priorStateFIPs)
		if changed {
			resp.Diagnostics.Append(savePendingInlineFIPIDs(ctx, resp.Private, mergedFIPs)...)
		}
	}

	if strings.EqualFold(string(serverRes.Server.Status), string(servermodels.ServerStatusDeleting)) {
		tflog.Info(ctx, "Server is in DELETING status; retaining state", map[string]interface{}{
			"id": expectedServerID,
		})
		seedPendingInlineFIPs()
		if resp.Diagnostics.HasError() {
			return
		}
		state.Status = types.StringValue(string(serverRes.Server.Status))
		resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
		return
	}

	// Fetch NICs explicitly: on 404, re-check Servers().Get before deciding whether to remove state.
	nics, err := serverRes.NICs().List(ctx)
	if err != nil {
		if helper.IsNotFound(err) {
			tflog.Warn(ctx, "NIC listing returned 404; re-checking server existence", map[string]interface{}{
				"id": expectedServerID,
			})
			recheckRes, recheckErr := vpsClient.Servers().Get(ctx, expectedServerID)
			if recheckErr != nil {
				if helper.IsNotFound(recheckErr) {
					tflog.Warn(ctx, "Follow-up server Get confirmed 404; removing from state", map[string]interface{}{
						"id": expectedServerID,
					})
					resp.State.RemoveResource(ctx)
					return
				}

				resp.Diagnostics.AddError(
					"Read Error",
					fmt.Sprintf("Unable to verify existence of server %s after NIC listing returned 404: %s", expectedServerID, recheckErr),
				)
				return
			}

			if !isValidServerResponse(recheckRes, expectedServerID) {
				resp.Diagnostics.AddError(
					"Read Error",
					fmt.Sprintf("Server %s returned empty or mismatched server response after NIC listing returned 404", expectedServerID),
				)
				return
			}

			if strings.EqualFold(string(recheckRes.Server.Status), string(servermodels.ServerStatusDeleted)) {
				tflog.Warn(ctx, "Follow-up server Get confirmed DELETED status; removing from state", map[string]interface{}{
					"id": expectedServerID,
				})
				resp.State.RemoveResource(ctx)
				return
			}

			tflog.Warn(ctx, "Server still exists despite NIC listing 404; retaining server and prior network attachments", map[string]interface{}{
				"id":     expectedServerID,
				"status": recheckRes.Server.Status,
			})
			newState, mapDiags := helper.MapServerWithNICsToState(ctx, recheckRes, nil)
			resp.Diagnostics.Append(mapDiags...)
			if resp.Diagnostics.HasError() {
				return
			}
			seedPendingInlineFIPs()
			if resp.Diagnostics.HasError() {
				return
			}
			newState.NetworkAttachment = state.NetworkAttachment
			newState.UserData = state.UserData
			newState.Password = state.Password
			newState.Keypair = state.Keypair
			newState.WaitForActive = state.WaitForActive
			newState.WaitForDeleted = state.WaitForDeleted
			newState.Timeouts = state.Timeouts
			resp.Diagnostics.Append(resp.State.Set(ctx, &newState)...)
			return
		}

		resp.Diagnostics.AddError(
			"Read Error",
			fmt.Sprintf("Unable to list NICs for server %s: %s", expectedServerID, err),
		)
		return
	}

	// Additively seed pending inline FIP candidates from prior state before refresh overwrites public state.
	seedPendingInlineFIPs()
	if resp.Diagnostics.HasError() {
		return
	}

	// Map response to state using pre-fetched NICs.
	newState, diags := helper.MapServerWithNICsToState(ctx, serverRes, nics)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	isBuild := strings.EqualFold(string(serverRes.Server.Status), string(servermodels.ServerStatusBuild))
	if len(nics) == 0 && isBuild {
		// Retain prior network_attachment while server is still BUILD and NICs are not yet ready.
		newState.NetworkAttachment = state.NetworkAttachment
	} else {
		// Reorder network_attachment to prefer existing state order (stable across reads).
		var prevNetworkAttachments []resourcemodels.NetworkAttachmentModel
		if d := state.NetworkAttachment.ElementsAs(ctx, &prevNetworkAttachments, false); len(d) == 0 && len(prevNetworkAttachments) > 0 {
			var apiNetworkAttachments []resourcemodels.NetworkAttachmentModel
			if d2 := newState.NetworkAttachment.ElementsAs(ctx, &apiNetworkAttachments, false); len(d2) == 0 {
				nicMap := make(map[string]resourcemodels.NetworkAttachmentModel, len(apiNetworkAttachments))
				for _, a := range apiNetworkAttachments {
					nicMap[a.NetworkID.ValueString()] = a
				}
				rawNICMap := make(map[string]*servermodels.ServerNIC, len(nics))
				for _, rawNIC := range nics {
					rawNICMap[rawNIC.NetworkID] = rawNIC
				}

				networkAttachmentAttrTypes := helper.NetworkAttachmentAttrTypes()
				defaultSGs, privDiags := loadDefaultSecurityGroupIDs(ctx, req.Private)
				resp.Diagnostics.Append(privDiags...)
				defaultsUpdated := false

				ordered := make([]attr.Value, 0, len(prevNetworkAttachments))
				for _, p := range prevNetworkAttachments {
					nid := p.NetworkID.ValueString()
					if nic, ok := nicMap[nid]; ok {
						var apiSGs []types.String
						resp.Diagnostics.Append(nic.SecurityGroupIDs.ElementsAs(ctx, &apiSGs, false)...)
						apiSGStrings := make([]string, len(apiSGs))
						for i, sg := range apiSGs {
							apiSGStrings[i] = sg.ValueString()
						}
						sort.Strings(apiSGStrings)

						var prevSGs []types.String
						prevSGDiags := p.SecurityGroupIDs.ElementsAs(ctx, &prevSGs, false)

						var sgList types.List
						if isBuild && len(apiSGs) == 0 {
							// Retain prior security_group_ids while NIC security groups have not materialized during BUILD.
							sgList = p.SecurityGroupIDs
						} else if p.SecurityGroupIDs.IsNull() {
							// security_group_ids was omitted (unmanaged): preserve null so platform defaults do not cause diffs.
							sgList = p.SecurityGroupIDs
						} else if !p.SecurityGroupIDs.IsUnknown() && len(prevSGDiags) == 0 && len(prevSGs) == 0 {
							// security_group_ids was explicitly []: while pending from async creation,
							// only accept SGs authoritatively identified by VPS as "default" (or empty on ACTIVE);
							// otherwise surface any ambiguous or external SGs as drift.
							entry, hasEntry := defaultSGs[nid]
							if hasEntry && entry.Pending {
								if len(apiSGStrings) == 0 {
									defaultSGs[nid] = defaultSGState{IDs: nil, Pending: false}
									defaultsUpdated = true
									sgList = p.SecurityGroupIDs
								} else if isAuthoritativeDefaultSGs(rawNICMap[nid], apiSGStrings) {
									defaultSGs[nid] = defaultSGState{IDs: apiSGStrings, Pending: false}
									defaultsUpdated = true
									sgList = p.SecurityGroupIDs
								} else {
									// Cannot confirm observed SGs are exclusively platform defaults: clear pending
									// and surface observed SGs so Terraform reports the potential drift.
									defaultSGs[nid] = defaultSGState{IDs: nil, Pending: false}
									defaultsUpdated = true
									sgVals := make([]attr.Value, 0, len(apiSGStrings))
									for _, sg := range apiSGStrings {
										sgVals = append(sgVals, types.StringValue(sg))
									}
									var listDiags diag.Diagnostics
									sgList, listDiags = types.ListValue(types.StringType, sgVals)
									resp.Diagnostics.Append(listDiags...)
								}
							} else if equalStringSlices(apiSGStrings, entry.IDs) {
								sgList = p.SecurityGroupIDs
							} else {
								sgVals := make([]attr.Value, 0, len(apiSGStrings))
								for _, sg := range apiSGStrings {
									sgVals = append(sgVals, types.StringValue(sg))
								}
								var listDiags diag.Diagnostics
								sgList, listDiags = types.ListValue(types.StringType, sgVals)
								resp.Diagnostics.Append(listDiags...)
							}
						} else {
							sgVals := make([]attr.Value, 0)
							if len(prevSGDiags) == 0 && len(prevSGs) > 0 {
								apiSet := make(map[string]struct{}, len(apiSGs))
								for _, s := range apiSGs {
									apiSet[s.ValueString()] = struct{}{}
								}
								for _, s := range prevSGs {
									if _, ok := apiSet[s.ValueString()]; ok {
										sgVals = append(sgVals, types.StringValue(s.ValueString()))
										delete(apiSet, s.ValueString())
									}
								}
								if len(apiSet) > 0 {
									remaining := make([]string, 0, len(apiSet))
									for s := range apiSet {
										remaining = append(remaining, s)
									}
									sort.Strings(remaining)
									for _, s := range remaining {
										sgVals = append(sgVals, types.StringValue(s))
									}
								}
							} else {
								for _, sg := range apiSGStrings {
									sgVals = append(sgVals, types.StringValue(sg))
								}
							}
							var listDiags diag.Diagnostics
							sgList, listDiags = types.ListValue(types.StringType, sgVals)
							resp.Diagnostics.Append(listDiags...)
						}

						ipAddress := types.StringNull()
						if !nic.IPAddress.IsNull() {
							ipAddress = nic.IPAddress
						} else if isBuild && !p.IPAddress.IsNull() && !p.IPAddress.IsUnknown() {
							// Retain prior IP address while NIC address has not materialized during BUILD.
							ipAddress = p.IPAddress
						}

						primary := types.BoolValue(nic.Primary.ValueBool())
						if isBuild && !p.Primary.IsNull() && !p.Primary.IsUnknown() {
							primary = p.Primary
						}

						attObj, d := types.ObjectValue(networkAttachmentAttrTypes, map[string]attr.Value{
							"network_id":         types.StringValue(nid),
							"ip_address":         ipAddress,
							"primary":            primary,
							"security_group_ids": sgList,
							"floating_ip_id":     nic.FloatingIPID,
							"floating_ip":        nic.FloatingIP,
						})
						resp.Diagnostics.Append(d...)
						ordered = append(ordered, attObj)
						delete(nicMap, nid)
					} else if isBuild {
						// Preserve prior attachment for NICs that have not materialized yet during BUILD.
						attObj, d := types.ObjectValue(networkAttachmentAttrTypes, map[string]attr.Value{
							"network_id":         p.NetworkID,
							"ip_address":         p.IPAddress,
							"primary":            p.Primary,
							"security_group_ids": p.SecurityGroupIDs,
							"floating_ip_id":     p.FloatingIPID,
							"floating_ip":        p.FloatingIP,
						})
						resp.Diagnostics.Append(d...)
						ordered = append(ordered, attObj)
					}
				}

				if len(nicMap) > 0 {
					remaining := make([]resourcemodels.NetworkAttachmentModel, 0, len(nicMap))
					for _, nic := range nicMap {
						remaining = append(remaining, nic)
					}
					if len(remaining) > 1 {
						sort.SliceStable(remaining, func(i, j int) bool {
							return remaining[i].NetworkID.ValueString() < remaining[j].NetworkID.ValueString()
						})
					}
					for _, nic := range remaining {
						var sgListVals []types.String
						resp.Diagnostics.Append(nic.SecurityGroupIDs.ElementsAs(ctx, &sgListVals, false)...)
						sgStrings := make([]string, len(sgListVals))
						for i, sg := range sgListVals {
							sgStrings[i] = sg.ValueString()
						}
						sort.Strings(sgStrings)
						sgVals := make([]attr.Value, 0, len(sgStrings))
						for _, sg := range sgStrings {
							sgVals = append(sgVals, types.StringValue(sg))
						}
						sgList, d := types.ListValue(types.StringType, sgVals)
						resp.Diagnostics.Append(d...)

						ipAddress := types.StringNull()
						if !nic.IPAddress.IsNull() {
							ipAddress = nic.IPAddress
						}

						attObj, d := types.ObjectValue(networkAttachmentAttrTypes, map[string]attr.Value{
							"network_id":         types.StringValue(nic.NetworkID.ValueString()),
							"ip_address":         ipAddress,
							"primary":            types.BoolValue(nic.Primary.ValueBool()),
							"security_group_ids": sgList,
							"floating_ip_id":     nic.FloatingIPID,
							"floating_ip":        nic.FloatingIP,
						})
						resp.Diagnostics.Append(d...)
						ordered = append(ordered, attObj)
					}
				}

				if len(ordered) > 0 {
					networkAttachmentList, d := types.ListValue(
						types.ObjectType{AttrTypes: networkAttachmentAttrTypes},
						ordered,
					)
					resp.Diagnostics.Append(d...)
					if !d.HasError() {
						newState.NetworkAttachment = networkAttachmentList
					}
				}
				if defaultsUpdated {
					resp.Diagnostics.Append(saveDefaultSecurityGroupIDs(ctx, resp.Private, defaultSGs)...)
				}
			}
		}
	}

	// Preserve user-provided values that aren't returned by API.
	newState.UserData = state.UserData
	newState.Password = state.Password
	newState.Keypair = state.Keypair

	// Preserve runtime-only config from existing state.
	newState.WaitForActive = state.WaitForActive
	newState.WaitForDeleted = state.WaitForDeleted
	newState.Timeouts = state.Timeouts

	resp.Diagnostics.Append(resp.State.Set(ctx, &newState)...)
}

func (r *ServerResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state resourcemodels.ServerResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	tflog.Debug(ctx, "Deleting server", map[string]interface{}{
		"id": state.ID.ValueString(),
	})

	// Get VPS client for operations
	vpsClient := r.client.VPS()

	// Disassociate all floating IPs owned by this server before deletion (union of public state
	// and private pending_inline_fip_ids cleanup candidates).
	stateFIPs, stateFIPDiags := extractStateInlineFIPs(ctx, state.NetworkAttachment)
	resp.Diagnostics.Append(stateFIPDiags...)
	pendingFIPs, privFIPDiags := loadPendingInlineFIPIDs(ctx, req.Private)
	resp.Diagnostics.Append(privFIPDiags...)
	if !resp.Diagnostics.HasError() {
		mergedFIPs, _ := mergePendingInlineFIPs(pendingFIPs, stateFIPs)
		floatingIPIDs := flattenPendingInlineFIPIDs(mergedFIPs)
		if len(floatingIPIDs) > 0 {
			resp.Diagnostics.Append(helper.DisassociateFloatingIPsForServer(ctx, vpsClient.FloatingIPs(), state.ID.ValueString(), floatingIPIDs)...)
			if resp.Diagnostics.HasError() {
				return
			}
		}
	}

	// Call API
	err := vpsClient.Servers().Delete(ctx, state.ID.ValueString())
	if err != nil {
		if helper.IsNotFound(err) {
			tflog.Warn(ctx, "Server already deleted; skipping delete wait", map[string]interface{}{
				"id": state.ID.ValueString(),
			})
			return
		}

		resp.Diagnostics.AddError(
			"Delete Error",
			fmt.Sprintf("Unable to delete server: %s", err),
		)
		return
	}

	// Check if we should wait for deletion to complete
	waitForDeleted := true // default value
	if !state.WaitForDeleted.IsNull() {
		waitForDeleted = state.WaitForDeleted.ValueBool()
	}

	tflog.Debug(ctx, "Delete wait configuration", map[string]interface{}{
		"wait_for_deleted":         waitForDeleted,
		"wait_for_deleted_is_null": state.WaitForDeleted.IsNull(),
	})

	if !waitForDeleted {
		tflog.Info(ctx, "Server delete initiated (wait_for_deleted=false)", map[string]interface{}{
			"id": state.ID.ValueString(),
		})
		return
	}

	// Get timeout from config (default 10m)
	timeout := 10 * time.Minute
	var timeoutsModel resourcemodels.TimeoutsModel
	if !state.Timeouts.IsNull() {
		resp.Diagnostics.Append(state.Timeouts.As(ctx, &timeoutsModel, basetypes.ObjectAsOptions{})...)
		if !resp.Diagnostics.HasError() && !timeoutsModel.Delete.IsNull() {
			if d, err := time.ParseDuration(timeoutsModel.Delete.ValueString()); err == nil {
				timeout = d
			}
		}
	}

	tflog.Debug(ctx, "Waiting for server to be deleted", map[string]interface{}{
		"timeout": timeout.String(),
	})

	err = helper.WaitForServerDeleted(ctx, vpsClient.Servers(), state.ID.ValueString(), timeout)
	if err != nil {
		resp.Diagnostics.AddError(
			"Delete Error",
			fmt.Sprintf("Server delete initiated but failed to confirm deletion: %s", err),
		)
		return
	}

	tflog.Info(ctx, "Server deleted successfully", map[string]interface{}{
		"id": state.ID.ValueString(),
	})
}

func (r *ServerResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan resourcemodels.ServerResourceModel
	var state resourcemodels.ServerResourceModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	serverID := state.ID.ValueString()

	tflog.Debug(ctx, "Updating server", map[string]interface{}{
		"id": serverID,
	})

	// Build update request with only changed fields
	updateCtx, diags := helper.BuildServerUpdateRequest(ctx, plan, state)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Load private pending inline FIP candidates and additively union-merge prior state FIPs
	// so pre-upgrade resources entering Update directly are covered.
	pendingFIPs, privFIPDiags := loadPendingInlineFIPIDs(ctx, req.Private)
	resp.Diagnostics.Append(privFIPDiags...)
	priorStateFIPs, stateFIPDiags := extractStateInlineFIPs(ctx, state.NetworkAttachment)
	resp.Diagnostics.Append(stateFIPDiags...)
	if resp.Diagnostics.HasError() {
		return
	}
	pendingFIPs, pendingSeededFromPrior := mergePendingInlineFIPs(pendingFIPs, priorStateFIPs)

	var planNetworkAttachments []resourcemodels.NetworkAttachmentModel
	var stateNetworkAttachments []resourcemodels.NetworkAttachmentModel
	resp.Diagnostics.Append(plan.NetworkAttachment.ElementsAs(ctx, &planNetworkAttachments, false)...)
	resp.Diagnostics.Append(state.NetworkAttachment.ElementsAs(ctx, &stateNetworkAttachments, false)...)
	if resp.Diagnostics.HasError() {
		return
	}

	planFIPsByNetwork := make(map[string]string)
	planUnknownFIPNetwork := make(map[string]bool)
	anyPlanFIPUnknown := false
	for _, att := range planNetworkAttachments {
		nid := att.NetworkID.ValueString()
		if att.FloatingIPID.IsUnknown() {
			planUnknownFIPNetwork[nid] = true
			anyPlanFIPUnknown = true
			continue
		}
		if !att.FloatingIPID.IsNull() && att.FloatingIPID.ValueString() != "" {
			planFIPsByNetwork[nid] = att.FloatingIPID.ValueString()
		}
	}

	stateFIPsByNetwork := make(map[string]string)
	knownFIPAddress := make(map[string]string)
	for _, att := range stateNetworkAttachments {
		if !att.FloatingIPID.IsNull() && !att.FloatingIPID.IsUnknown() && att.FloatingIPID.ValueString() != "" {
			fipID := att.FloatingIPID.ValueString()
			stateFIPsByNetwork[att.NetworkID.ValueString()] = fipID
			if !att.FloatingIP.IsNull() && !att.FloatingIP.IsUnknown() && att.FloatingIP.ValueString() != "" {
				knownFIPAddress[fipID] = att.FloatingIP.ValueString()
			}
		}
	}

	deletedNetworks := make(map[string]struct{}, len(updateCtx.NetworksToDelete))
	for _, networkID := range updateCtx.NetworksToDelete {
		deletedNetworks[networkID] = struct{}{}
	}
	plannedNetworkByFIP := make(map[string]string, len(planFIPsByNetwork))
	for nid, fipID := range planFIPsByNetwork {
		if _, deleted := deletedNetworks[nid]; !deleted && fipID != "" {
			plannedNetworkByFIP[fipID] = nid
		}
	}

	// Defensively detect hidden-candidate divergence against non-unknown planned floating_ip_id
	// before branching on updateCtx.HasChanges.
	if !updateCtx.HasChanges && hasHiddenPendingFIPDivergence(pendingFIPs, planNetworkAttachments) {
		updateCtx.HasChanges = true
	}

	// Only call Update APIs if there are changes to apply
	if updateCtx.HasChanges {
		if pendingSeededFromPrior {
			resp.Diagnostics.Append(savePendingInlineFIPIDs(ctx, resp.Private, pendingFIPs)...)
			if resp.Diagnostics.HasError() {
				return
			}
		}

		vpsClient := r.client.VPS()
		disassociatedFIPSet := make(map[string]struct{})
		reassociateNetworks := make(map[string]bool)
		missingDeleteNetworks := make(map[string]bool)
		deferredDisassociatedOnDeleted := make(map[string][]string)

		// Update server attributes if needed
		if updateCtx.ServerUpdate.Name != "" || updateCtx.ServerUpdate.Description != "" {
			_, err := vpsClient.Servers().Update(ctx, serverID, updateCtx.ServerUpdate)
			if err != nil {
				resp.Diagnostics.AddError(
					"Update Error",
					fmt.Sprintf("Unable to update server: %s", err),
				)
				return
			}

			tflog.Info(ctx, "Server update API called", map[string]interface{}{
				"id":                  serverID,
				"name_changed":        updateCtx.ServerUpdate.Name != "",
				"description_changed": updateCtx.ServerUpdate.Description != "",
			})
		}

		// Handle network attachment changes (delete, create, update)
		if len(updateCtx.NetworksToDelete) > 0 || len(updateCtx.NetworksToCreate) > 0 || len(updateCtx.NetworkChanges) > 0 {
			serverRes, err := vpsClient.Servers().Get(ctx, serverID)
			if err != nil {
				resp.Diagnostics.AddError(
					"Update Error",
					fmt.Sprintf("Unable to get server for NIC updates: %s", err),
				)
				return
			}
			if !isValidServerResponse(serverRes, serverID) {
				resp.Diagnostics.AddError(
					"Update Error",
					fmt.Sprintf("Server %s returned empty or mismatched server response for NIC updates", serverID),
				)
				return
			}

			// Get all NICs to find the NIC ID for each network
			nics, err := serverRes.NICs().List(ctx)
			if err != nil {
				resp.Diagnostics.AddError(
					"Update Error",
					fmt.Sprintf("Unable to list server NICs: %s", err),
				)
				return
			}

			// Build a map of network IDs to NIC IDs
			nicByNetwork := make(map[string]string, len(nics))
			for _, nic := range nics {
				nicByNetwork[nic.NetworkID] = nic.ID
			}

			nicsClient := serverRes.NICs()

			// Step 1: Create new NICs first (before deleting old ones to ensure server always has at least one NIC)
			for _, nicCreate := range updateCtx.NetworksToCreate {
				// Retry Add operation a few times for transient failures (e.g., neutron IP allocation edge cases)
				var addErr error
				for attempt := 1; attempt <= 3; attempt++ {
					_, addErr = nicsClient.Add(ctx, &nicCreate)
					if addErr == nil {
						break
					}
					// If this looks like an IP allocation error from Neutron, retry a couple times
					if strings.Contains(addErr.Error(), "is not a valid IP for the specified subnet") || strings.Contains(addErr.Error(), "(neutron)IP address") {
						if attempt < 3 {
							tflog.Warn(ctx, "Transient IP allocation error when adding NIC — retrying", map[string]interface{}{"attempt": attempt, "err": addErr.Error(), "network_id": nicCreate.NetworkID})
							// small backoff
							time.Sleep(2 * time.Second)
							continue
						}
					}
					// Non-transient or final attempt: break and surface error
					break
				}

				if addErr != nil {
					// If the Add failed due to an IP allocation error, try to pick a candidate IP in the network CIDR and retry
					if strings.Contains(addErr.Error(), "is not a valid IP for the specified subnet") || strings.Contains(addErr.Error(), "(neutron)IP address") {
						// Attempt to get network CIDR
						netRes, err := vpsClient.Networks().Get(ctx, nicCreate.NetworkID)
						if err == nil && netRes != nil && netRes.Network.CIDR != "" {
							cidr := netRes.Network.CIDR
							if ip, ipnet, err := net.ParseCIDR(cidr); err == nil {
								// Only handle IPv4 for now
								if ip4 := ip.To4(); ip4 != nil {
									// Try a few candidate host offsets
									for _, off := range []int{10, 20, 30, 40, 50} {
										cand := make(net.IP, len(ip4))
										copy(cand, ip4)
										// add offset to last octet(s)
										c := uint32(cand[0])<<24 | uint32(cand[1])<<16 | uint32(cand[2])<<8 | uint32(cand[3])
										c += uint32(off)
										cand[0] = byte((c >> 24) & 0xff)
										cand[1] = byte((c >> 16) & 0xff)
										cand[2] = byte((c >> 8) & 0xff)
										cand[3] = byte(c & 0xff)
										if ipnet.Contains(cand) {
											// Try add with FixedIP candidate
											tryReq := servermodels.ServerNICCreateRequest{
												NetworkID: nicCreate.NetworkID,
												SGIDs:     nicCreate.SGIDs,
												FixedIP:   cand.String(),
											}
											_, err := nicsClient.Add(ctx, &tryReq)
											if err == nil {
												addErr = nil
												break
											}
											// If candidate fails, continue to next
										}
									}
								}
							}
						}
					}

					if addErr != nil {
						resp.Diagnostics.AddError(
							"Update Error",
							fmt.Sprintf("Unable to create NIC for network %s: %s", nicCreate.NetworkID, addErr),
						)
						return
					}
				}

				tflog.Info(ctx, "NIC created", map[string]interface{}{
					"id":         state.ID.ValueString(),
					"network_id": nicCreate.NetworkID,
					"sg_count":   len(nicCreate.SGIDs),
				})
			}

			// Step 2: Disassociate any floating IPs that live on (or belong to) removed networks
			// BEFORE deleting those NICs. Resolve the live source NIC for every known FIP across
			// all current NICs so a FIP recorded under a retained candidate network (e.g. A -> FIP)
			// that is actually live on deleted NIC B is still disassociated before B is deleted,
			// while a FIP live on a surviving NIC is never detached during pre-NIC-delete cleanup.
			if len(updateCtx.NetworksToDelete) > 0 {
				sortedDeleteNetworks := sortedCopy(updateCtx.NetworksToDelete)
				deleteSourcesByFIP := make(map[string][]string)
				allKnownFIPSet := make(map[string]struct{})
				for _, networkID := range sortedDeleteNetworks {
					var netCandidates []string
					if stateFIP, ok := stateFIPsByNetwork[networkID]; ok && stateFIP != "" {
						netCandidates = append(netCandidates, stateFIP)
					}
					netCandidates = append(netCandidates, pendingFIPs[networkID]...)
					for _, candFIP := range dedupeSortedStrings(netCandidates) {
						deleteSourcesByFIP[candFIP] = append(deleteSourcesByFIP[candFIP], networkID)
						allKnownFIPSet[candFIP] = struct{}{}
					}
				}
				for _, fipID := range stateFIPsByNetwork {
					if fipID != "" {
						allKnownFIPSet[fipID] = struct{}{}
					}
				}
				for _, fipIDs := range pendingFIPs {
					for _, fipID := range fipIDs {
						if fipID != "" {
							allKnownFIPSet[fipID] = struct{}{}
						}
					}
				}
				observedDeletedNICFIPs := make(map[string][]string)
				for _, nic := range nics {
					if _, isDel := deletedNetworks[nic.NetworkID]; isDel {
						if nic.FloatingIP != nil && nic.FloatingIP.ID != "" {
							allKnownFIPSet[nic.FloatingIP.ID] = struct{}{}
							observedDeletedNICFIPs[nic.NetworkID] = append(observedDeletedNICFIPs[nic.NetworkID], nic.FloatingIP.ID)
						}
					}
				}

				// Persist any FIPs newly discovered on deleted NICs BEFORE fallible lookup or
				// disassociation calls so a cleanup error never loses their cleanup record.
				if len(observedDeletedNICFIPs) > 0 {
					var observedChanged bool
					pendingFIPs, observedChanged = mergePendingInlineFIPs(pendingFIPs, observedDeletedNICFIPs)
					if observedChanged {
						resp.Diagnostics.Append(savePendingInlineFIPIDs(ctx, resp.Private, pendingFIPs)...)
						if resp.Diagnostics.HasError() {
							return
						}
					}
				}

				knownFIPIDs := make([]string, 0, len(allKnownFIPSet))
				for fipID := range allKnownFIPSet {
					knownFIPIDs = append(knownFIPIDs, fipID)
				}
				sort.Strings(knownFIPIDs)

				var deletedNetFIPs []string
				deletedExpectedPorts := make(map[string]string)
				disassociatedOnDeletedNet := make(map[string][]string) // deletedNetID -> []fipID disassociated for that NIC
				liveOwnerSeeds := make(map[string][]string)            // liveNetID -> []fipID to persist before deleting stale NICs or running reconciliation

				for _, candFIP := range knownFIPIDs {
					sourceNets := dedupeSortedStrings(deleteSourcesByFIP[candFIP])
					inDeletedSources := len(sourceNets) > 0
					plannedNetID, wantedElsewhere := plannedNetworkByFIP[candFIP]

					fip, getErr := vpsClient.FloatingIPs().Get(ctx, candFIP)
					if getErr != nil && !helper.IsNotFound(getErr) {
						resp.Diagnostics.AddError(
							"Update Error",
							fmt.Sprintf("Unable to inspect floating IP %s before deleting NICs %v on server %s: %s", candFIP, sortedDeleteNetworks, serverID, getErr),
						)
						return
					}
					if getErr != nil {
						// 404: if wanted elsewhere let association step report it; otherwise if on a deleted
						// source network let DisassociateFloatingIPsForServerPorts skip 404 cleanly.
						if wantedElsewhere {
							reassociateNetworks[plannedNetID] = true
						} else if inDeletedSources {
							deletedNetFIPs = append(deletedNetFIPs, candFIP)
						}
						continue
					}
					if !isValidFloatingIPResponse(fip, candFIP) {
						gotID := ""
						if fip != nil {
							gotID = fip.ID
						}
						resp.Diagnostics.AddError(
							"Update Error",
							fmt.Sprintf("Floating IP %s returned empty or mismatched floating IP response (got id %q) before deleting NICs %v on server %s", candFIP, gotID, sortedDeleteNetworks, serverID),
						)
						return
					}
					if fip.Address != "" {
						knownFIPAddress[candFIP] = fip.Address
					}
					if fip.DeviceType != "server" || fip.DeviceID != serverID {
						if wantedElsewhere {
							reassociateNetworks[plannedNetID] = true
						} else if inDeletedSources {
							deletedNetFIPs = append(deletedNetFIPs, candFIP)
						}
						continue
					}

					// Resolve the single live NIC across ALL current NICs.
					var liveNIC *servermodels.ServerNIC
					for _, nic := range nics {
						if ok, _, _ := isFIPConfirmedOnNIC(fip, candFIP, serverID, nic.NetworkID, nic, nics); ok {
							liveNIC = nic
							break
						}
					}

					if liveNIC != nil {
						if _, liveOnDeleted := deletedNetworks[liveNIC.NetworkID]; liveOnDeleted {
							// Live on a deleted NIC: pre-NIC-delete phase owns disassociation before NIC deletion.
							// Only the confirmed live NIC owns FIP-wide cleanup, and we seed liveNIC.NetworkID
							// in private state before deleting any stale source NIC so partial deletion failure
							// on liveNIC can never lose the sole candidate.
							if wantedElsewhere {
								deletedExpectedPorts[candFIP] = liveNIC.ID
								reassociateNetworks[plannedNetID] = true
							}
							deletedNetFIPs = append(deletedNetFIPs, candFIP)
							disassociatedOnDeletedNet[liveNIC.NetworkID] = append(disassociatedOnDeletedNet[liveNIC.NetworkID], candFIP)
							liveOwnerSeeds[liveNIC.NetworkID] = append(liveOwnerSeeds[liveNIC.NetworkID], candFIP)
							continue
						}

						// Live on a surviving (non-deleted) NIC (either plannedNetID or another surviving NIC):
						// skip pre-NIC-delete disassociation and seed the live surviving NIC in private state
						// immediately (via liveOwnerSeeds) before NIC deletion and remaining-network
						// reconciliation so a missing deleted source NIC A never blocks a B->C move.
						if inDeletedSources {
							destNet := liveNIC.NetworkID
							tflog.Debug(ctx, "Skipping pre-NIC-delete disassociation for floating IP live on surviving NIC", map[string]interface{}{
								"server_id":        serverID,
								"deleted_networks": sourceNets,
								"live_network_id":  destNet,
								"floating_ip_id":   candFIP,
							})
							liveOwnerSeeds[destNet] = append(liveOwnerSeeds[destNet], candFIP)
						}
						continue
					}

					// Not cleanly confirmed on any single NIC (conflicting or ambiguous).
					linkedToDeleted := inDeletedSources
					var linkedDeletedNets []string
					linkedDeletedNets = append(linkedDeletedNets, sourceNets...)
					if fip.PortID != "" {
						for _, nic := range nics {
							if _, isDel := deletedNetworks[nic.NetworkID]; isDel && nic.ID == fip.PortID {
								linkedToDeleted = true
								linkedDeletedNets = append(linkedDeletedNets, nic.NetworkID)
							}
						}
					}
					for _, nic := range nics {
						if _, isDel := deletedNetworks[nic.NetworkID]; isDel && nic.FloatingIP != nil && nic.FloatingIP.ID == candFIP {
							linkedToDeleted = true
							linkedDeletedNets = append(linkedDeletedNets, nic.NetworkID)
						}
					}
					if !linkedToDeleted {
						continue
					}
					if wantedElsewhere {
						resp.Diagnostics.AddError(
							"Update Error",
							fmt.Sprintf(
								"Floating IP %s is attached to server %s with conflicting or ambiguous NIC observations while deleting networks %v and keeping it planned on network %s (port_id %q)",
								candFIP, serverID, sortedDeleteNetworks, plannedNetID, fip.PortID,
							),
						)
						return
					}
					deletedNetFIPs = append(deletedNetFIPs, candFIP)
					if sortedLinked := dedupeSortedStrings(linkedDeletedNets); len(sortedLinked) > 0 {
						// Assign FIP-wide cleanup to the last linked deleted NIC in deletion order and
						// ensure it is seeded in private state before earlier NIC deletions run.
						lastDelNet := sortedLinked[len(sortedLinked)-1]
						disassociatedOnDeletedNet[lastDelNet] = append(disassociatedOnDeletedNet[lastDelNet], candFIP)
						liveOwnerSeeds[lastDelNet] = append(liveOwnerSeeds[lastDelNet], candFIP)
					}
				}
				deletedNetFIPs = dedupeSortedStrings(deletedNetFIPs)

				if len(liveOwnerSeeds) > 0 {
					var seededChanged bool
					pendingFIPs, seededChanged = mergePendingInlineFIPs(pendingFIPs, liveOwnerSeeds)
					if seededChanged {
						resp.Diagnostics.Append(savePendingInlineFIPIDs(ctx, resp.Private, pendingFIPs)...)
						if resp.Diagnostics.HasError() {
							return
						}
					}
				}

				if len(deletedNetFIPs) > 0 {
					tflog.Debug(ctx, "Disassociating floating IPs before deleting removed NICs", map[string]interface{}{
						"id":    serverID,
						"count": len(deletedNetFIPs),
					})
					resp.Diagnostics.Append(helper.DisassociateFloatingIPsForServerPorts(ctx, vpsClient.FloatingIPs(), serverID, deletedNetFIPs, deletedExpectedPorts, verifyEmptyPortSourceNIC(serverRes))...)
					if resp.Diagnostics.HasError() {
						return
					}
					for _, id := range deletedNetFIPs {
						disassociatedFIPSet[id] = struct{}{}
					}
				}

				// Pre-populate missingDeleteNetworks from the initial NIC list BEFORE processing
				// any deletions so candidate-clearing guards are independent of sort order.
				for _, networkID := range sortedDeleteNetworks {
					if _, exists := nicByNetwork[networkID]; !exists {
						missingDeleteNetworks[networkID] = true
					}
				}

				for _, networkID := range sortedDeleteNetworks {
					nicID, exists := nicByNetwork[networkID]
					if !exists {
						// Do not clear private candidates yet: a transiently missing NIC may
						// reappear on the post-update NIC list and must be confirmed absent
						// before its candidates are cleared.
						tflog.Warn(ctx, "NIC not found for deletion (deferring candidate cleanup until post-update recheck)", map[string]interface{}{
							"network_id": networkID,
						})
						if len(disassociatedOnDeletedNet[networkID]) > 0 {
							deferredDisassociatedOnDeleted[networkID] = append([]string(nil), disassociatedOnDeletedNet[networkID]...)
						}
						continue
					}

					err := nicsClient.Delete(ctx, nicID)
					if err != nil {
						resp.Diagnostics.AddError(
							"Update Error",
							fmt.Sprintf("Unable to delete NIC for network %s: %s", networkID, err),
						)
						return
					}
					tflog.Info(ctx, "NIC deleted", map[string]interface{}{
						"id":         serverID,
						"network_id": networkID,
						"nic_id":     nicID,
					})

					// Both disassociation and NIC deletion succeeded for this network: remove FIPs
					// disassociated for this deleted NIC (including any stale retained-network
					// references), clear the deleted network entry, and flush private state.
					// (Any live surviving destination was already persisted via liveOwnerSeeds.)
					if disassocIDs := dedupeSortedStrings(disassociatedOnDeletedNet[networkID]); len(disassocIDs) > 0 {
						for _, fipID := range disassocIDs {
							for netID := range pendingFIPs {
								if missingDeleteNetworks[netID] {
									continue
								}
								pendingFIPs = removePendingInlineFIPFromNetwork(pendingFIPs, netID, fipID)
							}
						}
					}
					var removedForNet []string
					if stateFIP, ok := stateFIPsByNetwork[networkID]; ok && stateFIP != "" {
						if _, wantedElsewhere := plannedNetworkByFIP[stateFIP]; !wantedElsewhere {
							removedForNet = append(removedForNet, stateFIP)
						}
					}
					for _, candFIP := range pendingFIPs[networkID] {
						if _, wantedElsewhere := plannedNetworkByFIP[candFIP]; !wantedElsewhere {
							removedForNet = append(removedForNet, candFIP)
						}
					}
					delete(pendingFIPs, networkID)
					if legacyIDs, hasLegacy := pendingFIPs[legacyPendingInlineFIPWildcardKey]; hasLegacy && len(removedForNet) > 0 {
						filteredLegacy := removePendingInlineFIPIDs(map[string][]string{legacyPendingInlineFIPWildcardKey: legacyIDs}, removedForNet)
						if kept, ok := filteredLegacy[legacyPendingInlineFIPWildcardKey]; ok {
							pendingFIPs[legacyPendingInlineFIPWildcardKey] = kept
						} else {
							delete(pendingFIPs, legacyPendingInlineFIPWildcardKey)
						}
					}
					resp.Diagnostics.Append(savePendingInlineFIPIDs(ctx, resp.Private, pendingFIPs)...)
					if resp.Diagnostics.HasError() {
						return
					}
				}
			}

			// Step 3: Update security groups for existing networks
			for networkID, nicUpdate := range updateCtx.NetworkChanges {
				nicID, exists := nicByNetwork[networkID]
				if !exists {
					resp.Diagnostics.AddError(
						"Update Error",
						fmt.Sprintf("NIC not found for network %s", networkID),
					)
					return
				}

				_, err := nicsClient.Update(ctx, nicID, &nicUpdate)
				if err != nil {
					resp.Diagnostics.AddError(
						"Update Error",
						fmt.Sprintf("Unable to update security groups for network %s: %s", networkID, err),
					)
					return
				}

				tflog.Info(ctx, "NIC security groups updated", map[string]interface{}{
					"id":         state.ID.ValueString(),
					"network_id": networkID,
					"nic_id":     nicID,
					"sg_count":   len(nicUpdate.SGIDs),
				})
			}
		}

		// Get timeout from config (default 10m)
		timeout := 10 * time.Minute
		var timeoutsModel resourcemodels.TimeoutsModel
		if !plan.Timeouts.IsNull() {
			resp.Diagnostics.Append(plan.Timeouts.As(ctx, &timeoutsModel, basetypes.ObjectAsOptions{})...)
			if !resp.Diagnostics.HasError() && !timeoutsModel.Update.IsNull() {
				if d, err := time.ParseDuration(timeoutsModel.Update.ValueString()); err == nil {
					timeout = d
				}
			}
		}

		// Wait for server to return to active status after update
		tflog.Debug(ctx, "Waiting for server to become active after update", map[string]interface{}{
			"timeout": timeout.String(),
		})

		waitedRes, err := helper.WaitForServerActive(ctx, vpsClient.Servers(), serverID, timeout)
		if err != nil || !isValidServerResponse(waitedRes, serverID) || !strings.EqualFold(string(waitedRes.Server.Status), string(servermodels.ServerStatusActive)) {
			errMsg := ""
			if err != nil {
				errMsg = err.Error()
			} else if !isValidServerResponse(waitedRes, serverID) {
				errMsg = fmt.Sprintf("API returned an empty or mismatched server response for server %s", serverID)
			} else {
				errMsg = fmt.Sprintf("server %s returned status %s instead of ACTIVE", serverID, waitedRes.Server.Status)
			}
			resp.Diagnostics.AddError(
				"Update Error",
				fmt.Sprintf("Server updated but failed to return to active state: %s", errMsg),
			)
			return
		}
		serverRes := waitedRes

		// Reconcile ordinary FIP removals and replacements on remaining networks against BOTH
		// public state and hidden pending_inline_fip_ids (even when delayed Read cleared public state).
		remainingNetworksSet := make(map[string]struct{})
		for networkID := range stateFIPsByNetwork {
			if _, deleted := deletedNetworks[networkID]; !deleted {
				remainingNetworksSet[networkID] = struct{}{}
			}
		}
		for networkID := range pendingFIPs {
			if networkID == legacyPendingInlineFIPWildcardKey {
				continue
			}
			if _, deleted := deletedNetworks[networkID]; !deleted {
				remainingNetworksSet[networkID] = struct{}{}
			}
		}

		// Group remaining-network removal/move candidates by FIP ID so each FIP is resolved once
		// even when private state retains multiple stale source candidates for the same FIP.
		candidateSourcesByFIP := make(map[string][]string)
		needsMovedFIPCheck := false
		for networkID := range remainingNetworksSet {
			if planUnknownFIPNetwork[networkID] {
				continue
			}
			planFIPID := planFIPsByNetwork[networkID]

			var candidates []string
			if stateFIP, ok := stateFIPsByNetwork[networkID]; ok && stateFIP != "" {
				candidates = append(candidates, stateFIP)
			}
			candidates = append(candidates, pendingFIPs[networkID]...)
			for _, candFIP := range dedupeSortedStrings(candidates) {
				if candFIP != planFIPID {
					candidateSourcesByFIP[candFIP] = append(candidateSourcesByFIP[candFIP], networkID)
					if plannedNetID, wantedElsewhere := plannedNetworkByFIP[candFIP]; wantedElsewhere && plannedNetID != networkID {
						needsMovedFIPCheck = true
					}
				}
			}
		}

		if legacyCandidates, hasLegacy := pendingFIPs[legacyPendingInlineFIPWildcardKey]; hasLegacy && !anyPlanFIPUnknown {
			for _, candFIP := range legacyCandidates {
				if _, kept := plannedNetworkByFIP[candFIP]; !kept {
					candidateSourcesByFIP[candFIP] = append(candidateSourcesByFIP[candFIP], legacyPendingInlineFIPWildcardKey)
				}
			}
		}

		var reconcileNICs []*servermodels.ServerNIC
		reconcileNICByNetwork := make(map[string]*servermodels.ServerNIC)
		if needsMovedFIPCheck {
			var nicListErr error
			reconcileNICs, nicListErr = serverRes.NICs().List(ctx)
			if nicListErr != nil {
				resp.Diagnostics.AddError(
					"Update Error",
					fmt.Sprintf("Unable to list server NICs before floating IP reconciliation for server %s: %s", serverID, nicListErr),
				)
				return
			}
			for _, nic := range reconcileNICs {
				reconcileNICByNetwork[nic.NetworkID] = nic
			}
		}

		type movedFIPPrune struct {
			sourceNetworkIDs []string
			plannedNetworkID string
			fipID            string
		}
		candidateFIPIDs := make([]string, 0, len(candidateSourcesByFIP))
		for fipID := range candidateSourcesByFIP {
			candidateFIPIDs = append(candidateFIPIDs, fipID)
		}
		sort.Strings(candidateFIPIDs)

		var floatingIPsToDisassociate []string
		reconcileExpectedPorts := make(map[string]string)
		var stalePairsToPrune []movedFIPPrune
		for _, candFIP := range candidateFIPIDs {
			sourceNets := dedupeSortedStrings(candidateSourcesByFIP[candFIP])
			if plannedNetID, wantedElsewhere := plannedNetworkByFIP[candFIP]; wantedElsewhere {
				fip, getErr := vpsClient.FloatingIPs().Get(ctx, candFIP)
				if getErr != nil && !helper.IsNotFound(getErr) {
					resp.Diagnostics.AddError(
						"Update Error",
						fmt.Sprintf("Unable to inspect floating IP %s before reconciliation on server %s: %s", candFIP, serverID, getErr),
					)
					return
				}
				if getErr == nil {
					if !isValidFloatingIPResponse(fip, candFIP) {
						gotID := ""
						if fip != nil {
							gotID = fip.ID
						}
						resp.Diagnostics.AddError(
							"Update Error",
							fmt.Sprintf("Floating IP %s returned empty or mismatched floating IP response (got id %q) before reconciliation on server %s", candFIP, gotID, serverID),
						)
						return
					}
					if fip.Address != "" {
						knownFIPAddress[candFIP] = fip.Address
					}
					if fip.DeviceType == "server" && fip.DeviceID == serverID {
						confirmedOnPlanned, _, _ := isFIPConfirmedOnNIC(fip, candFIP, serverID, plannedNetID, reconcileNICByNetwork[plannedNetID], reconcileNICs)
						if confirmedOnPlanned {
							tflog.Debug(ctx, "Migrating stale cleanup candidates for floating IP already confirmed on planned NIC", map[string]interface{}{
								"server_id":          serverID,
								"stale_networks":     sourceNets,
								"planned_network_id": plannedNetID,
								"floating_ip_id":     candFIP,
							})
							stalePairsToPrune = append(stalePairsToPrune, movedFIPPrune{
								sourceNetworkIDs: sourceNets,
								plannedNetworkID: plannedNetID,
								fipID:            candFIP,
							})
							continue
						}
						confirmedSourceNICID := ""
						for _, nic := range reconcileNICs {
							if nic.NetworkID == plannedNetID {
								continue
							}
							if ok, _, _ := isFIPConfirmedOnNIC(fip, candFIP, serverID, nic.NetworkID, nic, reconcileNICs); ok {
								confirmedSourceNICID = nic.ID
								break
							}
						}
						if confirmedSourceNICID == "" {
							resp.Diagnostics.AddError(
								"Update Error",
								fmt.Sprintf(
									"Floating IP %s is attached to server %s with conflicting or ambiguous NIC observations between source networks %v and planned network %s (port_id %q)",
									candFIP, serverID, sourceNets, plannedNetID, fip.PortID,
								),
							)
							return
						}
						// Cleanly attached to a single live source NIC: verify that port immediately
						// before disassociation and ensure plannedNetID runs association afterward.
						reconcileExpectedPorts[candFIP] = confirmedSourceNICID
						reassociateNetworks[plannedNetID] = true
					} else {
						// Detached or owned by another server: skip disassociation and let association step handle it.
						reassociateNetworks[plannedNetID] = true
						continue
					}
				} else {
					// 404: skip disassociation and let association step report the missing planned FIP.
					reassociateNetworks[plannedNetID] = true
					continue
				}
			}
			floatingIPsToDisassociate = append(floatingIPsToDisassociate, candFIP)
		}

		if len(stalePairsToPrune) > 0 {
			// Atomically add destination candidates and prune stale source candidates in the same
			// private-state write so a later Update failure can never erase the FIP cleanup record.
			for _, p := range stalePairsToPrune {
				pendingFIPs, _ = mergePendingInlineFIPs(pendingFIPs, map[string][]string{p.plannedNetworkID: {p.fipID}})
				for _, srcNet := range p.sourceNetworkIDs {
					pendingFIPs = removePendingInlineFIPFromNetwork(pendingFIPs, srcNet, p.fipID)
				}
			}
			resp.Diagnostics.Append(savePendingInlineFIPIDs(ctx, resp.Private, pendingFIPs)...)
			if resp.Diagnostics.HasError() {
				return
			}
		}

		floatingIPsToDisassociate = dedupeSortedStrings(floatingIPsToDisassociate)

		// Disassociate removed/changed floating IPs
		if len(floatingIPsToDisassociate) > 0 {
			tflog.Debug(ctx, "Disassociating floating IPs during update", map[string]interface{}{
				"id":    serverID,
				"count": len(floatingIPsToDisassociate),
			})
			resp.Diagnostics.Append(helper.DisassociateFloatingIPsForServerPorts(ctx, vpsClient.FloatingIPs(), serverID, floatingIPsToDisassociate, reconcileExpectedPorts, verifyEmptyPortSourceNIC(serverRes))...)
			if resp.Diagnostics.HasError() {
				return
			}
			for _, id := range floatingIPsToDisassociate {
				disassociatedFIPSet[id] = struct{}{}
			}

			// Clear only explicitly disassociated candidates outside missingDeleteNetworks
			// (missing deleted NICs keep their entries until the final NIC list confirms absence)
			// and flush private state immediately.
			for _, fipID := range floatingIPsToDisassociate {
				for netID := range pendingFIPs {
					if missingDeleteNetworks[netID] {
						continue
					}
					pendingFIPs = removePendingInlineFIPFromNetwork(pendingFIPs, netID, fipID)
				}
			}
			resp.Diagnostics.Append(savePendingInlineFIPIDs(ctx, resp.Private, pendingFIPs)...)
			if resp.Diagnostics.HasError() {
				return
			}

			// Wait briefly for disassociation to propagate through the cloud API.
			if fipDisassociatePropagateDelay > 0 {
				select {
				case <-ctx.Done():
					resp.Diagnostics.AddError("Update Error", fmt.Sprintf("Context canceled waiting for floating IP disassociation propagation: %s", ctx.Err()))
					return
				case <-time.After(fipDisassociatePropagateDelay):
				}
			}

			// Refresh server state after disassociation to get updated NIC information.
			refreshedRes, refreshErr := vpsClient.Servers().Get(ctx, serverID)
			if refreshErr != nil || !isValidServerResponse(refreshedRes, serverID) {
				errMsg := ""
				if refreshErr != nil {
					errMsg = refreshErr.Error()
				} else {
					errMsg = fmt.Sprintf("API returned an empty or mismatched server response for server %s", serverID)
				}
				resp.Diagnostics.AddError(
					"Failed to refresh server after floating IP disassociation",
					fmt.Sprintf("Could not retrieve updated server state: %s", errMsg),
				)
				return
			}
			serverRes = refreshedRes
		}

		// Find floating IPs to associate (in plan but not in public state, changed, or explicitly
		// flagged for re-association after detaching from another NIC).
		floatingIPsToAssociate := make([]resourcemodels.NetworkAttachmentModel, 0)
		for _, planAtt := range planNetworkAttachments {
			if planAtt.FloatingIPID.IsNull() || planAtt.FloatingIPID.IsUnknown() || planAtt.FloatingIPID.ValueString() == "" {
				continue
			}

			networkID := planAtt.NetworkID.ValueString()
			planFIPID := planAtt.FloatingIPID.ValueString()
			stateFIPID, existsInState := stateFIPsByNetwork[networkID]

			if !existsInState || stateFIPID != planFIPID || reassociateNetworks[networkID] {
				floatingIPsToAssociate = append(floatingIPsToAssociate, planAtt)
			}
		}

		confirmedOrAssociatedFIPs := make(map[string]string)
		confirmedFIPAddress := make(map[string]string)

		// Verify server ownership and authoritative intended-NIC confirmation in strict precedence
		// order before associating new/changed floating IPs.
		if len(floatingIPsToAssociate) > 0 {
			currentNICs, nicListErr := serverRes.NICs().List(ctx)
			if nicListErr != nil {
				resp.Diagnostics.AddError(
					"Update Error",
					fmt.Sprintf("Unable to list server NICs before floating IP association for server %s: %s", serverID, nicListErr),
				)
				return
			}
			currentNICByNetwork := make(map[string]*servermodels.ServerNIC, len(currentNICs))
			for _, nic := range currentNICs {
				currentNICByNetwork[nic.NetworkID] = nic
			}

			remainingToAssociate := make([]resourcemodels.NetworkAttachmentModel, 0, len(floatingIPsToAssociate))
			for _, planAtt := range floatingIPsToAssociate {
				networkID := planAtt.NetworkID.ValueString()
				planFIPID := planAtt.FloatingIPID.ValueString()
				targetNIC := currentNICByNetwork[networkID]

				fip, getErr := vpsClient.FloatingIPs().Get(ctx, planFIPID)
				if getErr != nil && !helper.IsNotFound(getErr) {
					resp.Diagnostics.AddError(
						"Update Error",
						fmt.Sprintf("Unable to inspect floating IP %s before association on server %s: %s", planFIPID, serverID, getErr),
					)
					return
				}
				if getErr == nil {
					if !isValidFloatingIPResponse(fip, planFIPID) {
						gotID := ""
						if fip != nil {
							gotID = fip.ID
						}
						resp.Diagnostics.AddError(
							"Update Error",
							fmt.Sprintf("Floating IP %s returned empty or mismatched floating IP response (got id %q) before association on server %s", planFIPID, gotID, serverID),
						)
						return
					}
					if fip.Address != "" {
						knownFIPAddress[planFIPID] = fip.Address
					}
					confirmed, conflicted, otherNICNetworkID := isFIPConfirmedOnNIC(fip, planFIPID, serverID, networkID, targetNIC, currentNICs)
					if conflicted {
						targetNICID := ""
						if targetNIC != nil {
							targetNICID = targetNIC.ID
						}
						resp.Diagnostics.AddError(
							"Update Error",
							fmt.Sprintf(
								"Floating IP %s is attached to server %s with conflicting or different-NIC evidence for planned network %s (target NIC %q, floating IP port_id %q, other NIC network %q)",
								planFIPID, serverID, networkID, targetNICID, fip.PortID, otherNICNetworkID,
							),
						)
						return
					}
					if confirmed {
						tflog.Debug(ctx, "Floating IP already authoritatively confirmed on target NIC; skipping redundant associate", map[string]interface{}{
							"server_id":      serverID,
							"network_id":     networkID,
							"floating_ip_id": planFIPID,
							"nic_id":         targetNIC.ID,
						})
						pendingFIPs, _ = mergePendingInlineFIPs(pendingFIPs, map[string][]string{networkID: {planFIPID}})
						confirmedOrAssociatedFIPs[networkID] = planFIPID
						if fip.Address != "" {
							confirmedFIPAddress[networkID] = fip.Address
						} else if targetNIC != nil && targetNIC.FloatingIP != nil && targetNIC.FloatingIP.Address != "" {
							confirmedFIPAddress[networkID] = targetNIC.FloatingIP.Address
						}
						continue
					}
				}

				remainingToAssociate = append(remainingToAssociate, planAtt)
			}

			// Record and flush all confirmed and attempted FIPs into resp.Private BEFORE calling
			// AssociateFloatingIPsForServer so partial association, post-association refresh, or
			// NIC-list failures still retain newly attempted FIPs for subsequent Delete cleanup.
			if len(remainingToAssociate) > 0 {
				pendingFIPs, _ = mergePendingInlineFIPs(pendingFIPs, extractPlannedInlineFIPs(remainingToAssociate))
			}
			resp.Diagnostics.Append(savePendingInlineFIPIDs(ctx, resp.Private, pendingFIPs)...)
			if resp.Diagnostics.HasError() {
				return
			}

			if len(remainingToAssociate) > 0 {
				tflog.Debug(ctx, "Associating floating IPs during update", map[string]interface{}{
					"id":    serverID,
					"count": len(remainingToAssociate),
				})
				resp.Diagnostics.Append(helper.AssociateFloatingIPsForServer(ctx, serverRes, remainingToAssociate)...)
				if resp.Diagnostics.HasError() {
					return
				}

				for _, att := range remainingToAssociate {
					nid := att.NetworkID.ValueString()
					fipID := att.FloatingIPID.ValueString()
					confirmedOrAssociatedFIPs[nid] = fipID
					if addr := knownFIPAddress[fipID]; addr != "" {
						confirmedFIPAddress[nid] = addr
					}
				}

				// Refresh server state after floating IP association to get updated NIC information.
				refreshedRes, refreshErr := vpsClient.Servers().Get(ctx, serverID)
				if refreshErr != nil || !isValidServerResponse(refreshedRes, serverID) {
					errMsg := ""
					if refreshErr != nil {
						errMsg = refreshErr.Error()
					} else {
						errMsg = fmt.Sprintf("API returned an empty or mismatched server response for server %s", serverID)
					}
					resp.Diagnostics.AddError(
						"Failed to refresh server after floating IP association",
						fmt.Sprintf("Could not retrieve updated server state: %s", errMsg),
					)
					return
				}
				serverRes = refreshedRes
			}
		}

		// Fetch updated NICs once and fail with Error Diagnostic if retrieval fails.
		nics, err := serverRes.NICs().List(ctx)
		if err != nil {
			resp.Diagnostics.AddError(
				"Update Error",
				fmt.Sprintf("Server updated but unable to list server NICs: %s", err),
			)
			return
		}

		// Verify no NIC slated for removal is still attached (catches transiently missing
		// NICs omitted from the initial NIC list that reappeared on the final list).
		if len(deletedNetworks) > 0 {
			for _, nic := range nics {
				if _, shouldBeDeleted := deletedNetworks[nic.NetworkID]; shouldBeDeleted {
					resp.Diagnostics.AddError(
						"Update Error",
						fmt.Sprintf("NIC %s for removed network %s is still attached to server %s after update", nic.ID, nic.NetworkID, serverID),
					)
					return
				}
			}
		}

		// Now that every network in missingDeleteNetworks is confirmed absent in the final
		// NIC list as well, finalize its deferred private-state candidate cleanup.
		if len(missingDeleteNetworks) > 0 {
			sortedMissing := make([]string, 0, len(missingDeleteNetworks))
			for networkID := range missingDeleteNetworks {
				sortedMissing = append(sortedMissing, networkID)
			}
			sort.Strings(sortedMissing)
			for _, networkID := range sortedMissing {
				if disassocIDs := dedupeSortedStrings(deferredDisassociatedOnDeleted[networkID]); len(disassocIDs) > 0 {
					for _, fipID := range disassocIDs {
						keepNet := ""
						if plannedNet, ok := plannedNetworkByFIP[fipID]; ok && confirmedOrAssociatedFIPs[plannedNet] == fipID {
							keepNet = plannedNet
						}
						for netID := range pendingFIPs {
							if netID == keepNet {
								continue
							}
							pendingFIPs = removePendingInlineFIPFromNetwork(pendingFIPs, netID, fipID)
						}
					}
				}
				var removedForNet []string
				if stateFIP, ok := stateFIPsByNetwork[networkID]; ok && stateFIP != "" {
					if _, wantedElsewhere := plannedNetworkByFIP[stateFIP]; !wantedElsewhere {
						removedForNet = append(removedForNet, stateFIP)
					}
				}
				for _, candFIP := range pendingFIPs[networkID] {
					if _, wantedElsewhere := plannedNetworkByFIP[candFIP]; !wantedElsewhere {
						removedForNet = append(removedForNet, candFIP)
					}
				}
				delete(pendingFIPs, networkID)
				if legacyIDs, hasLegacy := pendingFIPs[legacyPendingInlineFIPWildcardKey]; hasLegacy && len(removedForNet) > 0 {
					filteredLegacy := removePendingInlineFIPIDs(map[string][]string{legacyPendingInlineFIPWildcardKey: legacyIDs}, removedForNet)
					if kept, ok := filteredLegacy[legacyPendingInlineFIPWildcardKey]; ok {
						pendingFIPs[legacyPendingInlineFIPWildcardKey] = kept
					} else {
						delete(pendingFIPs, legacyPendingInlineFIPWildcardKey)
					}
				}
			}
		}

		// Map updated server state using fetched NICs.
		newState, mapDiags := helper.MapServerWithNICsToState(ctx, serverRes, nics)
		resp.Diagnostics.Append(mapDiags...)
		if resp.Diagnostics.HasError() {
			return
		}

		// Reorder network_attachment to match plan order (to avoid spurious diffs).
		if len(planNetworkAttachments) > 0 {
			nicMap := make(map[string]*servermodels.ServerNIC, len(nics))
			for _, nic := range nics {
				nicMap[nic.NetworkID] = nic
			}

			networkAttachmentAttrTypes := helper.NetworkAttachmentAttrTypes()
			prevDefaults, privDiags := loadDefaultSecurityGroupIDs(ctx, req.Private)
			resp.Diagnostics.Append(privDiags...)
			createdNetworks := make(map[string]struct{}, len(updateCtx.NetworksToCreate))
			for _, nc := range updateCtx.NetworksToCreate {
				createdNetworks[nc.NetworkID] = struct{}{}
			}
			nextDefaults := make(map[string]defaultSGState)
			hasExplicitPrimary := hasExplicitPrimaryAttachment(planNetworkAttachments)

			ordered := make([]attr.Value, 0, len(planNetworkAttachments))
			for idx, p := range planNetworkAttachments {
				nid := p.NetworkID.ValueString()
				nic := nicMap[nid]
				if nic == nil {
					tflog.Warn(ctx, "NIC not found for planned network after update", map[string]interface{}{"network_id": nid})
					continue
				}

				sgList := p.SecurityGroupIDs
				if p.SecurityGroupIDs.IsUnknown() {
					sgIDs := sortedCopy(nic.SGIDs)
					sgVals := make([]attr.Value, 0, len(sgIDs))
					for _, sg := range sgIDs {
						sgVals = append(sgVals, types.StringValue(sg))
					}
					var listDiags diag.Diagnostics
					sgList, listDiags = types.ListValue(types.StringType, sgVals)
					resp.Diagnostics.Append(listDiags...)
				} else if isExplicitlyEmptyList(ctx, p.SecurityGroupIDs) {
					if _, isNewNIC := createdNetworks[nid]; isNewNIC {
						// Record newly assigned platform defaults only for newly created NICs.
						if defIDs, ok := extractAuthoritativeDefaultSGIDs(nic); ok {
							nextDefaults[nid] = defaultSGState{IDs: defIDs}
						}
					} else if prev, ok := prevDefaults[nid]; ok {
						// Preserve the previously recorded baseline for existing NICs so external
						// SGs or unpropagated removals are never blindly trusted as defaults.
						nextDefaults[nid] = prev
					}
				}

				ipAddress := types.StringNull()
				if len(nic.Addresses) > 0 {
					ipAddress = types.StringValue(nic.Addresses[0])
				}

				floatingIPID := types.StringNull()
				floatingIPAddress := types.StringNull()
				planFIPID := ""
				if !p.FloatingIPID.IsNull() && !p.FloatingIPID.IsUnknown() {
					planFIPID = p.FloatingIPID.ValueString()
				}

				if planFIPID == "" {
					if nic.FloatingIP != nil {
						if _, wasDisassociated := disassociatedFIPSet[nic.FloatingIP.ID]; !wasDisassociated {
							floatingIPID = types.StringValue(nic.FloatingIP.ID)
							floatingIPAddress = types.StringValue(nic.FloatingIP.Address)
						}
					}
				} else if nic.FloatingIP != nil && nic.FloatingIP.ID == planFIPID {
					floatingIPID = types.StringValue(nic.FloatingIP.ID)
					floatingIPAddress = types.StringValue(nic.FloatingIP.Address)
				} else if confirmedFIPID, ok := confirmedOrAssociatedFIPs[nid]; ok && confirmedFIPID == planFIPID {
					// Reconcile delayed nil or stale pre-swap non-nil NIC observations with the
					// confirmed/associated operation result.
					floatingIPID = p.FloatingIPID
					if addr := confirmedFIPAddress[nid]; addr != "" {
						floatingIPAddress = types.StringValue(addr)
					} else if addr := knownFIPAddress[planFIPID]; addr != "" {
						floatingIPAddress = types.StringValue(addr)
					}
				} else if stateFIPsByNetwork[nid] == planFIPID {
					// Unchanged planned FIP whose final NIC read returned nil or a stale observation:
					// verify authoritative ownership on the target NIC before returning state.
					fip, getErr := vpsClient.FloatingIPs().Get(ctx, planFIPID)
					if getErr != nil && !helper.IsNotFound(getErr) {
						resp.Diagnostics.AddError(
							"Update Error",
							fmt.Sprintf("Unable to verify unchanged floating IP %s on network %s for server %s after update: %s", planFIPID, nid, serverID, getErr),
						)
						return
					}
					if getErr == nil && !isValidFloatingIPResponse(fip, planFIPID) {
						gotID := ""
						if fip != nil {
							gotID = fip.ID
						}
						resp.Diagnostics.AddError(
							"Update Error",
							fmt.Sprintf("Unchanged floating IP %s returned empty or mismatched floating IP response (got id %q) on server %s after update", planFIPID, gotID, serverID),
						)
						return
					}
					confirmed, conflicted, otherNICNet := isFIPConfirmedOnNIC(fip, planFIPID, serverID, nid, nic, nics)
					if conflicted {
						resp.Diagnostics.AddError(
							"Update Error",
							fmt.Sprintf(
								"Unchanged floating IP %s on server %s has conflicting or different-NIC evidence for network %s (target NIC %q, floating IP port_id %q, other NIC network %q)",
								planFIPID, serverID, nid, nic.ID, fip.PortID, otherNICNet,
							),
						)
						return
					}
					if !confirmed {
						resp.Diagnostics.AddError(
							"Update Error",
							fmt.Sprintf("Unchanged floating IP %s could not be confirmed on network %s (NIC %s) of server %s after update", planFIPID, nid, nic.ID, serverID),
						)
						return
					}
					floatingIPID = p.FloatingIPID
					if fip.Address != "" {
						floatingIPAddress = types.StringValue(fip.Address)
					} else if addr := knownFIPAddress[planFIPID]; addr != "" {
						floatingIPAddress = types.StringValue(addr)
					}
				} else if nic.FloatingIP != nil {
					floatingIPID = types.StringValue(nic.FloatingIP.ID)
					floatingIPAddress = types.StringValue(nic.FloatingIP.Address)
				}

				attObj, d := types.ObjectValue(networkAttachmentAttrTypes, map[string]attr.Value{
					"network_id":         types.StringValue(nid),
					"ip_address":         ipAddress,
					"primary":            resolveAttachmentPrimary(p, idx, hasExplicitPrimary),
					"security_group_ids": sgList,
					"floating_ip_id":     floatingIPID,
					"floating_ip":        floatingIPAddress,
				})
				resp.Diagnostics.Append(d...)
				ordered = append(ordered, attObj)
				delete(nicMap, nid)
			}

			networkAttachmentList, d := types.ListValue(
				types.ObjectType{AttrTypes: networkAttachmentAttrTypes},
				ordered,
			)
			resp.Diagnostics.Append(d...)
			if !d.HasError() {
				newState.NetworkAttachment = networkAttachmentList
			}
			resp.Diagnostics.Append(saveDefaultSecurityGroupIDs(ctx, resp.Private, nextDefaults)...)
		}

		resp.Diagnostics.Append(savePendingInlineFIPIDs(ctx, resp.Private, pendingFIPs)...)

		// Preserve user-provided values that aren't returned by API
		newState.UserData = plan.UserData
		newState.Password = plan.Password
		newState.Keypair = plan.Keypair

		// Preserve runtime-only config from plan (these can be changed without triggering server updates)
		newState.WaitForActive = plan.WaitForActive
		newState.WaitForDeleted = plan.WaitForDeleted
		newState.Timeouts = plan.Timeouts

		resp.Diagnostics.Append(resp.State.Set(ctx, &newState)...)
	} else {
		// No supported changes detected - preserve pending_inline_fip_ids and update runtime-only config.
		tflog.Debug(ctx, "No updatable fields changed")

		if pendingSeededFromPrior {
			resp.Diagnostics.Append(savePendingInlineFIPIDs(ctx, resp.Private, pendingFIPs)...)
		}

		// Even though no API calls are needed, we still need to update runtime-only attributes
		// in state to match the plan (these don't trigger actual server updates)
		state.WaitForActive = plan.WaitForActive
		state.WaitForDeleted = plan.WaitForDeleted
		state.Timeouts = plan.Timeouts

		resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	}
}

func (r *ServerResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	// T053: Import by server ID
	serverID := req.ID

	tflog.Debug(ctx, "Importing server", map[string]interface{}{
		"id": serverID,
	})

	// T054: Fetch server from API to validate it exists
	vpsClient := r.client.VPS()
	serverRes, err := vpsClient.Servers().Get(ctx, serverID)
	if err != nil {
		resp.Diagnostics.AddError(
			"Import Error",
			fmt.Sprintf("Unable to read server %s: %s", serverID, err),
		)
		return
	}
	if !isValidServerResponse(serverRes, serverID) {
		resp.Diagnostics.AddError(
			"Import Error",
			fmt.Sprintf("Server %s returned empty or mismatched server response", serverID),
		)
		return
	}

	// Fetch NICs explicitly and fail import if NIC retrieval fails.
	nics, err := serverRes.NICs().List(ctx)
	if err != nil {
		resp.Diagnostics.AddError(
			"Import Error",
			fmt.Sprintf("Unable to list NICs for server %s: %s", serverID, err),
		)
		return
	}

	// Build state from server response
	state, diags := helper.MapServerWithNICsToState(ctx, serverRes, nics)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Seed pending_inline_fip_ids from observed attached floating IPs so subsequent
	// delayed-visibility refreshes and deletes still know which FIPs to disassociate.
	observedFIPs, fipDiags := extractStateInlineFIPs(ctx, state.NetworkAttachment)
	resp.Diagnostics.Append(fipDiags...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(savePendingInlineFIPIDs(ctx, resp.Private, observedFIPs)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// T055: user_data and password are never available after creation (security), set to null
	// These are already set to null in mapServerToState helper
	state.UserData = types.StringNull()
	state.Password = types.StringNull()

	// Set default values for client-side flags (not stored in API)
	state.WaitForActive = types.BoolValue(true)  // Default behavior
	state.WaitForDeleted = types.BoolValue(true) // Default behavior

	// Set timeouts to null (not stored in API, user can configure in Terraform)
	timeoutsAttrTypes := map[string]attr.Type{
		"create": types.StringType,
		"update": types.StringType,
		"delete": types.StringType,
	}
	timeoutsNull := types.ObjectNull(timeoutsAttrTypes)
	state.Timeouts = timeoutsNull

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	tflog.Info(ctx, "Imported server", map[string]interface{}{
		"id": serverRes.Server.ID,
	})
}
