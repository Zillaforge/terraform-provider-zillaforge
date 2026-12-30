// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package resource

import (
	"context"
	"fmt"
	"net/netip"
	"strings"

	cloudsdk "github.com/Zillaforge/cloud-sdk"
	networksmodels "github.com/Zillaforge/cloud-sdk/models/vps/networks"
	"github.com/Zillaforge/terraform-provider-zillaforge/internal/validators"
	"github.com/Zillaforge/terraform-provider-zillaforge/internal/vps/helper"
	"github.com/Zillaforge/terraform-provider-zillaforge/internal/vps/model"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"
)

const networkCreateLeftoverAdvice = "A network or router may have been created before this error occurred; check the project for a leftover network or router and import or delete it before retrying."

// Ensure provider defined types fully satisfy framework interfaces.
var (
	_ resource.Resource                   = &NetworkResource{}
	_ resource.ResourceWithValidateConfig = &NetworkResource{}
	_ resource.ResourceWithImportState    = &NetworkResource{}
)

// NewNetworkResource creates a new instance of the network resource.
func NewNetworkResource() resource.Resource {
	return &NetworkResource{}
}

// NetworkResource defines the network resource implementation.
type NetworkResource struct {
	client *cloudsdk.ProjectClient
}

func (r *NetworkResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_network"
}

func (r *NetworkResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages virtual networks in ZillaForge VPS. Supports creating project networks with an IPv4 CIDR and optional gateway and description, updating `name` and `description` in place, replacing immutable `cidr` or `gateway` values, deleting unused networks, and importing non-default networks by ID.",

		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "Unique identifier for the network (UUID format). Assigned by the API upon creation.",
				Computed:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "Human-readable name for the network. Must be non-empty. Can be updated in-place.",
				Required:            true,
				Validators: []validator.String{
					stringvalidator.LengthAtLeast(1),
				},
			},
			"cidr": schema.StringAttribute{
				MarkdownDescription: "IPv4 network CIDR block in canonical network-address form without host bits set (for example, `10.10.0.0/24`). **Immutable** — changing this value forces network replacement.",
				Required:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
				Validators: []validator.String{
					validators.IPv4NetworkCIDR(),
				},
			},
			"description": schema.StringAttribute{
				MarkdownDescription: "Optional description for the network. Must be non-empty when set (`\"\"` is rejected and an existing description cannot be cleared through Terraform; omitting it keeps the existing remote value). Can be updated in-place.",
				Optional:            true,
				Computed:            true,
				Validators: []validator.String{
					stringvalidator.LengthAtLeast(1),
				},
			},
			"gateway": schema.StringAttribute{
				MarkdownDescription: "Optional IPv4 gateway address within `cidr`. When omitted, the platform assigns a gateway automatically and removing it from configuration keeps the existing remote value. **Immutable** — changing a configured value forces network replacement.",
				Optional:            true,
				Computed:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
					stringplanmodifier.RequiresReplaceIfConfigured(),
				},
				Validators: []validator.String{
					validators.IPv4Address(),
				},
			},
			"router_id": schema.StringAttribute{
				MarkdownDescription: "Read-only ID of the router attached to this network (typically created automatically by the platform), or `null` when no router is attached. External changes to `router_id` do not trigger an update or replacement.",
				Computed:            true,
			},
			"status": schema.StringAttribute{
				MarkdownDescription: "Current operational status of the network reported by the platform (for example, `ACTIVE`, `DELETING`, or `ERROR`). Networks in `ERROR` status remain in state without automatic replacement.",
				Computed:            true,
			},
		},
	}
}

func (r *NetworkResource) Configure(_ context.Context, req resource.ConfigureRequest, _ *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}

	projectClient, ok := req.ProviderData.(*cloudsdk.ProjectClient)
	if ok {
		r.client = projectClient
	}
}

func validateGatewayInCIDR(cidrVal, gatewayVal types.String, diags *diag.Diagnostics) {
	if cidrVal.IsNull() || cidrVal.IsUnknown() || gatewayVal.IsNull() || gatewayVal.IsUnknown() {
		return
	}

	prefix, err := netip.ParsePrefix(cidrVal.ValueString())
	if err != nil || !prefix.Addr().Is4() || prefix != prefix.Masked() {
		return
	}

	addr, err := netip.ParseAddr(gatewayVal.ValueString())
	if err != nil || !addr.Is4() {
		return
	}

	if !prefix.Contains(addr) {
		diags.AddAttributeError(
			path.Root("gateway"),
			"Gateway Outside CIDR",
			fmt.Sprintf("Gateway address %q is outside CIDR %q.", addr.String(), prefix.String()),
		)
	}
}

func (r *NetworkResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config model.NetworkResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	validateGatewayInCIDR(config.CIDR, config.Gateway, &resp.Diagnostics)
}

func (r *NetworkResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan model.NetworkResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Re-check cross-attribute constraint defensively in case values resolved at apply time.
	validateGatewayInCIDR(plan.CIDR, plan.Gateway, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	tflog.Debug(ctx, "Creating network", map[string]interface{}{
		"name": plan.Name.ValueString(),
		"cidr": plan.CIDR.ValueString(),
	})

	createReq := helper.BuildNetworkCreateRequest(&plan)

	created, err := r.client.VPS().Networks().Create(ctx, createReq)
	if err != nil {
		resp.Diagnostics.AddError(
			"Create Error",
			fmt.Sprintf("Unable to create network: %s. %s", err, networkCreateLeftoverAdvice),
		)
		return
	}

	var createdNet *networksmodels.Network
	if created != nil {
		createdNet = created.Network
	}

	var state model.NetworkResourceModel
	if err := helper.MapNetworkToResourceModel(createdNet, "", &state); err != nil {
		resp.Diagnostics.AddError(
			"Create Error",
			fmt.Sprintf("Unable to create network: %s. %s", err, networkCreateLeftoverAdvice),
		)
		return
	}

	tflog.Debug(ctx, "Created network", map[string]interface{}{
		"id":        state.ID.ValueString(),
		"cidr":      state.CIDR.ValueString(),
		"gateway":   state.Gateway.ValueString(),
		"router_id": state.RouterID.ValueString(),
		"status":    state.Status.ValueString(),
	})

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *NetworkResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state model.NetworkResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	networkID := state.ID.ValueString()
	tflog.Debug(ctx, "Reading network", map[string]interface{}{
		"id": networkID,
	})

	netRes, err := r.client.VPS().Networks().Get(ctx, networkID)
	if err != nil {
		if helper.IsNotFound(err) {
			tflog.Warn(ctx, "Network not found; removing from state", map[string]interface{}{
				"id": networkID,
			})
			resp.State.RemoveResource(ctx)
			return
		}

		resp.Diagnostics.AddError(
			"Read Error",
			fmt.Sprintf("Unable to read network %s: %s", networkID, err),
		)
		return
	}

	var net *networksmodels.Network
	if netRes != nil {
		net = netRes.Network
	}

	if err := helper.ValidateNetworkResponseID(net, networkID); err != nil {
		resp.Diagnostics.AddError(
			"Read Error",
			fmt.Sprintf("Invalid response reading network %s: %s", networkID, err),
		)
		return
	}

	if strings.EqualFold(net.Status, "DELETED") {
		tflog.Warn(ctx, "Network status is DELETED; removing from state", map[string]interface{}{
			"id": networkID,
		})
		resp.State.RemoveResource(ctx)
		return
	}

	if err := helper.MapNetworkToResourceModel(net, networkID, &state); err != nil {
		resp.Diagnostics.AddError(
			"Read Error",
			fmt.Sprintf("Unable to map network %s: %s", networkID, err),
		)
		return
	}

	tflog.Debug(ctx, "Read network", map[string]interface{}{
		"id":     state.ID.ValueString(),
		"status": state.Status.ValueString(),
	})

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *NetworkResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan model.NetworkResourceModel
	var state model.NetworkResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	networkID := state.ID.ValueString()
	tflog.Debug(ctx, "Updating network", map[string]interface{}{
		"id": networkID,
	})

	updateReq := helper.BuildNetworkUpdateRequest(&plan)

	updated, err := r.client.VPS().Networks().Update(ctx, networkID, updateReq)
	if err != nil {
		resp.Diagnostics.AddError(
			"Update Error",
			fmt.Sprintf("Unable to update network %s: %s", networkID, err),
		)
		return
	}

	var updatedNet *networksmodels.Network
	if updated != nil {
		updatedNet = updated.Network
	}

	var newState model.NetworkResourceModel
	if err := helper.MapNetworkToResourceModel(updatedNet, networkID, &newState); err != nil {
		resp.Diagnostics.AddError(
			"Update Error",
			fmt.Sprintf("Invalid response updating network %s: %s", networkID, err),
		)
		return
	}

	tflog.Debug(ctx, "Updated network", map[string]interface{}{
		"id":   newState.ID.ValueString(),
		"name": newState.Name.ValueString(),
	})

	resp.Diagnostics.Append(resp.State.Set(ctx, &newState)...)
}

func (r *NetworkResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state model.NetworkResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	networkID := state.ID.ValueString()
	tflog.Debug(ctx, "Deleting network", map[string]interface{}{
		"id": networkID,
	})

	err := r.client.VPS().Networks().Delete(ctx, networkID)
	if err != nil {
		if helper.IsNotFound(err) {
			tflog.Warn(ctx, "Network already deleted", map[string]interface{}{
				"id": networkID,
			})
			return
		}

		resp.Diagnostics.AddError(
			"Delete Error",
			fmt.Sprintf("Unable to delete network %s: %s", networkID, err),
		)
		return
	}

	tflog.Debug(ctx, "Deleted network", map[string]interface{}{
		"id": networkID,
	})
}

func (r *NetworkResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if req.ID == "" {
		resp.Diagnostics.AddError("Import Error", "Network ID must not be empty.")
		return
	}

	tflog.Debug(ctx, "Importing network", map[string]interface{}{
		"id": req.ID,
	})

	netRes, err := r.client.VPS().Networks().Get(ctx, req.ID)
	if err != nil {
		resp.Diagnostics.AddError(
			"Import Error",
			fmt.Sprintf("Unable to read network %s for import: %s", req.ID, err),
		)
		return
	}

	var net *networksmodels.Network
	if netRes != nil {
		net = netRes.Network
	}

	if err := helper.ValidateNetworkResponseID(net, req.ID); err != nil {
		resp.Diagnostics.AddError(
			"Import Error",
			fmt.Sprintf("Invalid response importing network %s: %s", req.ID, err),
		)
		return
	}

	if net.IsDefault {
		resp.Diagnostics.AddError(
			"Cannot Import Default Network",
			fmt.Sprintf("Network %s is the project's default network. The platform does not allow projects to modify or delete the default network; use the data.zillaforge_networks data source instead.", req.ID),
		)
		return
	}

	var state model.NetworkResourceModel
	if err := helper.MapNetworkToResourceModel(net, req.ID, &state); err != nil {
		resp.Diagnostics.AddError(
			"Import Error",
			fmt.Sprintf("Unable to map imported network %s: %s", req.ID, err),
		)
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}
