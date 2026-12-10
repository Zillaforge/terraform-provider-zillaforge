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
	servermodels "github.com/Zillaforge/cloud-sdk/models/vps/servers"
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
)

const defaultSecurityGroupIDsPrivateKey = "default_security_group_ids"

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

	tflog.Info(ctx, "Server created", map[string]interface{}{
		"id":     serverRes.Server.ID,
		"status": serverRes.Server.Status,
	})

	if waitForActive {
		// Get timeout from config (default 10m)
		timeout := 10 * time.Minute
		var timeoutsModel resourcemodels.TimeoutsModel
		if !plan.Timeouts.IsNull() {
			resp.Diagnostics.Append(plan.Timeouts.As(ctx, &timeoutsModel, basetypes.ObjectAsOptions{})...)
			if !resp.Diagnostics.HasError() && !timeoutsModel.Create.IsNull() {
				if d, err := time.ParseDuration(timeoutsModel.Create.ValueString()); err == nil {
					timeout = d
				}
			}
		}

		tflog.Debug(ctx, "Waiting for server to become active", map[string]interface{}{
			"timeout": timeout.String(),
		})

		serverRes, err = helper.WaitForServerActive(ctx, vpsClient.Servers(), serverRes.Server.ID, timeout)
		if err != nil {
			resp.Diagnostics.AddError(
				"Create Error",
				fmt.Sprintf("Server created but failed to reach active state: %s", err),
			)
			return
		}

		// Associate floating IPs after server is ACTIVE (NICs ready)
		resp.Diagnostics.Append(helper.AssociateFloatingIPsForServer(ctx, serverRes, planNetworkAttachments)...)
		if resp.Diagnostics.HasError() {
			return
		}

		// Refresh server state after floating IP association to get updated NIC information
		serverRes, err = vpsClient.Servers().Get(ctx, serverRes.Server.ID)
		if err != nil {
			resp.Diagnostics.AddError(
				"Failed to refresh server after floating IP association",
				fmt.Sprintf("Could not retrieve updated server state: %s", err.Error()),
			)
			return
		}
	}

	// Fetch NICs once to map server state cleanly.
	isBuildCreate := strings.EqualFold(string(serverRes.Server.Status), string(servermodels.ServerStatusBuild))
	nics, nicErr := serverRes.NICs().List(ctx)
	if nicErr != nil {
		// Persist created server ID and planned attachments before surfacing the error
		// so the already-created server is never orphaned in VPS.
		state, mapDiags := helper.MapServerWithNICsToState(ctx, serverRes, nil)
		resp.Diagnostics.Append(mapDiags...)
		plannedList, planListDiags := helper.BuildPlannedNetworkAttachments(ctx, planNetworkAttachments)
		resp.Diagnostics.Append(planListDiags...)
		if !resp.Diagnostics.HasError() {
			defaultSGs := make(map[string]defaultSGState)
			for _, p := range planNetworkAttachments {
				if isExplicitlyEmptyList(ctx, p.SecurityGroupIDs) {
					defaultSGs[p.NetworkID.ValueString()] = defaultSGState{Pending: true}
				}
			}
			resp.Diagnostics.Append(saveDefaultSecurityGroupIDs(ctx, resp.Private, defaultSGs)...)
			state.NetworkAttachment = plannedList
			state.UserData = plan.UserData
			state.Password = plan.Password
			state.Keypair = plan.Keypair
			state.WaitForActive = plan.WaitForActive
			state.WaitForDeleted = plan.WaitForDeleted
			state.Timeouts = plan.Timeouts
			resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
		}
		resp.Diagnostics.AddError(
			"Create Error",
			fmt.Sprintf("Server %s was created, but retrieving its network interfaces failed: %s", serverRes.Server.ID, nicErr),
		)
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

		hasExplicitPrimary := false
		for _, p := range planNetworkAttachments {
			if !p.Primary.IsNull() && !p.Primary.IsUnknown() && p.Primary.ValueBool() {
				hasExplicitPrimary = true
				break
			}
		}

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
				primary := types.BoolValue(false)
				if !p.Primary.IsNull() && !p.Primary.IsUnknown() {
					primary = p.Primary
				} else if !hasExplicitPrimary && idx == 0 {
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
				"primary":            types.BoolValue(p.Primary.ValueBool()),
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

	tflog.Debug(ctx, "Reading server", map[string]interface{}{
		"id": state.ID.ValueString(),
	})

	// Call API
	vpsClient := r.client.VPS()
	serverRes, err := vpsClient.Servers().Get(ctx, state.ID.ValueString())
	if err != nil {
		if helper.IsNotFound(err) {
			tflog.Warn(ctx, "Server not found; removing from state", map[string]interface{}{
				"id": state.ID.ValueString(),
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

	if serverRes == nil || serverRes.Server == nil {
		resp.Diagnostics.AddError(
			"Read Error",
			fmt.Sprintf("Server %s returned empty server response", state.ID.ValueString()),
		)
		return
	}

	// Handle terminal DELETED and transitional DELETING statuses explicitly.
	if strings.EqualFold(string(serverRes.Server.Status), string(servermodels.ServerStatusDeleted)) {
		tflog.Warn(ctx, "Server is in DELETED status; removing from state", map[string]interface{}{
			"id": state.ID.ValueString(),
		})
		resp.State.RemoveResource(ctx)
		return
	}
	if strings.EqualFold(string(serverRes.Server.Status), string(servermodels.ServerStatusDeleting)) {
		tflog.Info(ctx, "Server is in DELETING status; retaining state", map[string]interface{}{
			"id": state.ID.ValueString(),
		})
		state.Status = types.StringValue(string(serverRes.Server.Status))
		resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
		return
	}

	// Fetch NICs explicitly: 404 removes the server from state; non-404 fails without clearing state.
	nics, err := serverRes.NICs().List(ctx)
	if err != nil {
		if helper.IsNotFound(err) {
			tflog.Warn(ctx, "Server not found while listing NICs; removing from state", map[string]interface{}{
				"id": state.ID.ValueString(),
			})
			resp.State.RemoveResource(ctx)
			return
		}

		resp.Diagnostics.AddError(
			"Read Error",
			fmt.Sprintf("Unable to list NICs for server %s: %s", state.ID.ValueString(), err),
		)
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

	// Disassociate all floating IPs owned by this server before deletion (T025).
	var networkAttachments []resourcemodels.NetworkAttachmentModel
	resp.Diagnostics.Append(state.NetworkAttachment.ElementsAs(ctx, &networkAttachments, false)...)
	if !resp.Diagnostics.HasError() {
		floatingIPIDs := make([]string, 0)
		for _, attachment := range networkAttachments {
			if !attachment.FloatingIPID.IsNull() && !attachment.FloatingIPID.IsUnknown() {
				floatingIPIDs = append(floatingIPIDs, attachment.FloatingIPID.ValueString())
			}
		}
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

	tflog.Debug(ctx, "Updating server", map[string]interface{}{
		"id": state.ID.ValueString(),
	})

	// Build update request with only changed fields
	updateCtx, diags := helper.BuildServerUpdateRequest(ctx, plan, state)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Only call Update APIs if there are changes to apply
	if updateCtx.HasChanges {
		vpsClient := r.client.VPS()

		// Update server attributes if needed
		if updateCtx.ServerUpdate.Name != "" || updateCtx.ServerUpdate.Description != "" {
			_, err := vpsClient.Servers().Update(ctx, state.ID.ValueString(), updateCtx.ServerUpdate)
			if err != nil {
				resp.Diagnostics.AddError(
					"Update Error",
					fmt.Sprintf("Unable to update server: %s", err),
				)
				return
			}

			tflog.Info(ctx, "Server update API called", map[string]interface{}{
				"id":                  state.ID.ValueString(),
				"name_changed":        updateCtx.ServerUpdate.Name != "",
				"description_changed": updateCtx.ServerUpdate.Description != "",
			})
		}

		// Handle network attachment changes (delete, create, update)
		if len(updateCtx.NetworksToDelete) > 0 || len(updateCtx.NetworksToCreate) > 0 || len(updateCtx.NetworkChanges) > 0 {
			serverRes, err := vpsClient.Servers().Get(ctx, state.ID.ValueString())
			if err != nil {
				resp.Diagnostics.AddError(
					"Update Error",
					fmt.Sprintf("Unable to get server for NIC updates: %s", err),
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
			nicByNetwork := make(map[string]string)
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

			// Step 2: Delete removed NICs (safe now that new NICs are created)
			for _, networkID := range updateCtx.NetworksToDelete {
				nicID, exists := nicByNetwork[networkID]
				if !exists {
					tflog.Warn(ctx, "NIC not found for deletion (may already be removed)", map[string]interface{}{
						"network_id": networkID,
					})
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
					"id":         state.ID.ValueString(),
					"network_id": networkID,
					"nic_id":     nicID,
				})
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

		serverRes, err := helper.WaitForServerActive(ctx, vpsClient.Servers(), state.ID.ValueString(), timeout)
		if err != nil {
			resp.Diagnostics.AddError(
				"Update Error",
				fmt.Sprintf("Server updated but failed to return to active state: %s", err),
			)
			return
		}

		// Handle floating IP changes (T024: associate/disassociate based on plan vs state)
		var planNetworkAttachments []resourcemodels.NetworkAttachmentModel
		var stateNetworkAttachments []resourcemodels.NetworkAttachmentModel
		resp.Diagnostics.Append(plan.NetworkAttachment.ElementsAs(ctx, &planNetworkAttachments, false)...)
		resp.Diagnostics.Append(state.NetworkAttachment.ElementsAs(ctx, &stateNetworkAttachments, false)...)

		if !resp.Diagnostics.HasError() {
			// Build maps for easy comparison
			planFIPsByNetwork := make(map[string]string)
			stateFIPsByNetwork := make(map[string]string)

			for _, att := range planNetworkAttachments {
				if !att.FloatingIPID.IsNull() && !att.FloatingIPID.IsUnknown() {
					planFIPsByNetwork[att.NetworkID.ValueString()] = att.FloatingIPID.ValueString()
				}
			}

			for _, att := range stateNetworkAttachments {
				if !att.FloatingIPID.IsNull() && !att.FloatingIPID.IsUnknown() {
					stateFIPsByNetwork[att.NetworkID.ValueString()] = att.FloatingIPID.ValueString()
				}
			}

			// Find floating IPs to disassociate (in state but not in plan, or changed)
			floatingIPsToDisassociate := make([]string, 0)
			for networkID, stateFIPID := range stateFIPsByNetwork {
				planFIPID, existsInPlan := planFIPsByNetwork[networkID]
				if !existsInPlan {
					// Floating IP removed from this network
					floatingIPsToDisassociate = append(floatingIPsToDisassociate, stateFIPID)
				} else if planFIPID != stateFIPID {
					// Floating IP changed for this network - disassociate old one
					floatingIPsToDisassociate = append(floatingIPsToDisassociate, stateFIPID)
				}
			}

			// Disassociate removed/changed floating IPs
			if len(floatingIPsToDisassociate) > 0 {
				tflog.Debug(ctx, "Disassociating floating IPs during update", map[string]interface{}{
					"count": len(floatingIPsToDisassociate),
				})
				resp.Diagnostics.Append(helper.DisassociateFloatingIPsForServer(ctx, vpsClient.FloatingIPs(), state.ID.ValueString(), floatingIPsToDisassociate)...)
				if resp.Diagnostics.HasError() {
					return
				}

				// Wait briefly for disassociation to propagate through the cloud API
				time.Sleep(3 * time.Second)

				// Refresh server state after disassociation to get updated NIC information
				serverRes, err = vpsClient.Servers().Get(ctx, serverRes.Server.ID)
				if err != nil {
					resp.Diagnostics.AddError(
						"Failed to refresh server after floating IP disassociation",
						fmt.Sprintf("Could not retrieve updated server state: %s", err.Error()),
					)
					return
				}
			}

			// Find floating IPs to associate (in plan but not in state, or changed)
			floatingIPsToAssociate := make([]resourcemodels.NetworkAttachmentModel, 0)
			for _, planAtt := range planNetworkAttachments {
				if planAtt.FloatingIPID.IsNull() || planAtt.FloatingIPID.IsUnknown() {
					continue
				}

				networkID := planAtt.NetworkID.ValueString()
				planFIPID := planAtt.FloatingIPID.ValueString()
				stateFIPID, existsInState := stateFIPsByNetwork[networkID]

				if !existsInState || stateFIPID != planFIPID {
					// New floating IP or changed floating IP for this network
					floatingIPsToAssociate = append(floatingIPsToAssociate, planAtt)
				}
			}

			// Associate new/changed floating IPs
			if len(floatingIPsToAssociate) > 0 {
				tflog.Debug(ctx, "Associating floating IPs during update", map[string]interface{}{
					"count": len(floatingIPsToAssociate),
				})
				resp.Diagnostics.Append(helper.AssociateFloatingIPsForServer(ctx, serverRes, floatingIPsToAssociate)...)
				if resp.Diagnostics.HasError() {
					return
				}

				// Refresh server state after floating IP association to get updated NIC information
				serverRes, err = vpsClient.Servers().Get(ctx, serverRes.Server.ID)
				if err != nil {
					resp.Diagnostics.AddError(
						"Failed to refresh server after floating IP association",
						fmt.Sprintf("Could not retrieve updated server state: %s", err.Error()),
					)
					return
				}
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

			ordered := make([]attr.Value, 0, len(planNetworkAttachments))
			for _, p := range planNetworkAttachments {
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
				if nic.FloatingIP != nil {
					floatingIPID = types.StringValue(nic.FloatingIP.ID)
					floatingIPAddress = types.StringValue(nic.FloatingIP.Address)
				}

				attObj, d := types.ObjectValue(networkAttachmentAttrTypes, map[string]attr.Value{
					"network_id":         types.StringValue(nid),
					"ip_address":         ipAddress,
					"primary":            types.BoolValue(p.Primary.ValueBool()),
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
		// No supported changes detected - but still need to update runtime-only config from plan
		tflog.Debug(ctx, "No updatable fields changed")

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
