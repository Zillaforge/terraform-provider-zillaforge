// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package helper

import (
	"context"
	"fmt"
	"net/netip"
	"sort"
	"strconv"
	"strings"

	sgmodels "github.com/Zillaforge/cloud-sdk/models/vps/securitygroups"
	"github.com/Zillaforge/terraform-provider-zillaforge/internal/vps/model"
	resourcemodels "github.com/Zillaforge/terraform-provider-zillaforge/internal/vps/model"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

const (
	// VPS mandatory IPv4 system-managed egress rules (see virtualplatformservice/utility/cloud_init_sg_rule.go).
	systemRuleCloudInitDesc = "cloud-init metadata (tcp/80 -> 169.254.169.254/32)"
	systemRuleDHCPDesc      = "DHCP (udp/67-68 -> 0.0.0.0/0)"
	systemRuleCloudInitCIDR = "169.254.169.254/32"
	systemRuleDHCPCIDR      = "0.0.0.0/0"
)

func securityRuleObjectType() types.ObjectType {
	return types.ObjectType{
		AttrTypes: map[string]attr.Type{
			"protocol":         types.StringType,
			"port_range":       types.StringType,
			"source_cidr":      types.StringType,
			"destination_cidr": types.StringType,
		},
	}
}

func normalizeIPv4CIDR(cidr string) (string, bool) {
	prefix, err := netip.ParsePrefix(cidr)
	if err != nil || !prefix.Addr().Is4() {
		return "", false
	}
	return prefix.Masked().String(), true
}

func matchSystemEgressTuple(protocol string, portMin, portMax int, cidr string) (string, bool) {
	normalizedCIDR, ok := normalizeIPv4CIDR(cidr)
	if !ok {
		return "", false
	}
	switch strings.ToLower(protocol) {
	case "tcp":
		if portMin == 80 && portMax == 80 && normalizedCIDR == systemRuleCloudInitCIDR {
			return systemRuleCloudInitDesc, true
		}
	case "udp":
		if portMin == 67 && portMax == 68 && normalizedCIDR == systemRuleDHCPCIDR {
			return systemRuleDHCPDesc, true
		}
	}
	return "", false
}

// IsSystemSecurityGroupRule reports whether a VPS API rule matches one of the
// two mandatory IPv4 system-managed egress rules automatically inserted and
// protected by VPS (cloud-init metadata and DHCP).
func IsSystemSecurityGroupRule(rule sgmodels.SecurityGroupRule) bool {
	if rule.Direction != sgmodels.DirectionEgress {
		return false
	}
	_, ok := matchSystemEgressTuple(string(rule.Protocol), rule.PortMin, rule.PortMax, rule.RemoteCIDR)
	return ok
}

// MatchSystemEgressRuleConfig reports whether a Terraform egress_rule config
// tuple normalizes to one of the two mandatory IPv4 VPS system-managed rules.
// Native IPv4 host bits are masked; native IPv6 and IPv4-mapped IPv6 CIDRs are excluded.
func MatchSystemEgressRuleConfig(protocol, portRange, destinationCIDR string) (string, bool) {
	portMin, portMax, err := parsePortRange(portRange)
	if err != nil || portMin == nil || portMax == nil {
		return "", false
	}
	return matchSystemEgressTuple(protocol, *portMin, *portMax, destinationCIDR)
}

// AddSystemEgressRuleError appends an attribute error diagnostic targeting an
// egress_rule block that explicitly declares a VPS system-managed rule.
func AddSystemEgressRuleError(diags *diag.Diagnostics, index int, ruleDesc string) {
	diags.AddAttributeError(
		path.Root("egress_rule").AtListIndex(index),
		"VPS System-Managed Egress Rule Cannot Be Declared",
		fmt.Sprintf(
			"The %s egress rule is automatically managed by ZillaForge VPS and cannot be declared in zillaforge_security_group configuration. Remove this egress_rule block from your configuration.",
			ruleDesc,
		),
	)
}

// BuildSecurityGroupRules converts Terraform rule models to SDK rule creation requests.
func BuildSecurityGroupRules(ctx context.Context, model resourcemodels.SecurityGroupResourceModel) ([]sgmodels.SecurityGroupRuleCreateRequest, diag.Diagnostics) {
	var rules []sgmodels.SecurityGroupRuleCreateRequest
	var diags diag.Diagnostics

	// Process ingress rules
	if model.IngressRule.IsUnknown() {
		diags.AddAttributeError(
			path.Root("ingress_rule"),
			"Unknown Ingress Rules",
			"Cannot apply security group while ingress_rule is unknown.",
		)
	} else if !model.IngressRule.IsNull() {
		hasElemErr := false
		for i, elem := range model.IngressRule.Elements() {
			if elem.IsUnknown() || elem.IsNull() {
				diags.AddAttributeError(
					path.Root("ingress_rule").AtListIndex(i),
					"Unknown or Null Ingress Rule",
					"Cannot apply security group while an ingress_rule block is unknown or null.",
				)
				hasElemErr = true
			}
		}
		if !hasElemErr {
			var ingressRules []resourcemodels.SecurityRuleModel
			elemDiags := model.IngressRule.ElementsAs(ctx, &ingressRules, false)
			diags.Append(elemDiags...)
			if !elemDiags.HasError() {
				for i, rule := range ingressRules {
					hasFieldErr := false
					if rule.Protocol.IsUnknown() || rule.Protocol.IsNull() {
						diags.AddAttributeError(
							path.Root("ingress_rule").AtListIndex(i).AtName("protocol"),
							"Unknown or Missing Protocol",
							"Cannot apply security group while ingress_rule protocol is unknown or null.",
						)
						hasFieldErr = true
					}
					if rule.PortRange.IsUnknown() || rule.PortRange.IsNull() {
						diags.AddAttributeError(
							path.Root("ingress_rule").AtListIndex(i).AtName("port_range"),
							"Unknown or Missing Port Range",
							"Cannot apply security group while ingress_rule port_range is unknown or null.",
						)
						hasFieldErr = true
					}
					if rule.SourceCIDR.IsUnknown() || rule.SourceCIDR.IsNull() {
						diags.AddAttributeError(
							path.Root("ingress_rule").AtListIndex(i).AtName("source_cidr"),
							"Unknown or Missing Source CIDR",
							"Cannot apply security group while ingress_rule source_cidr is unknown or null.",
						)
						hasFieldErr = true
					}
					if hasFieldErr {
						continue
					}

					portMin, portMax, err := parsePortRange(rule.PortRange.ValueString())
					if err != nil {
						diags.AddAttributeError(
							path.Root("ingress_rule").AtListIndex(i).AtName("port_range"),
							"Invalid Port Range",
							fmt.Sprintf("Failed to parse port range: %s", err.Error()),
						)
						continue
					}

					protocol := strings.ToLower(rule.Protocol.ValueString())
					sdkRule := sgmodels.SecurityGroupRuleCreateRequest{
						Direction:  sgmodels.DirectionIngress,
						Protocol:   sgmodels.Protocol(protocol),
						RemoteCIDR: rule.SourceCIDR.ValueString(),
					}

					// Only set ports for TCP/UDP (not ICMP/any)
					if protocol == "tcp" || protocol == "udp" {
						sdkRule.PortMin = portMin
						sdkRule.PortMax = portMax
					}

					rules = append(rules, sdkRule)
				}
			}
		}
	}

	// Process egress rules
	if model.EgressRule.IsUnknown() {
		diags.AddAttributeError(
			path.Root("egress_rule"),
			"Unknown Egress Rules",
			"Cannot apply security group while egress_rule is unknown.",
		)
	} else if !model.EgressRule.IsNull() {
		hasElemErr := false
		for i, elem := range model.EgressRule.Elements() {
			if elem.IsUnknown() || elem.IsNull() {
				diags.AddAttributeError(
					path.Root("egress_rule").AtListIndex(i),
					"Unknown or Null Egress Rule",
					"Cannot apply security group while an egress_rule block is unknown or null.",
				)
				hasElemErr = true
			}
		}
		if !hasElemErr {
			var egressRules []resourcemodels.SecurityRuleModel
			elemDiags := model.EgressRule.ElementsAs(ctx, &egressRules, false)
			diags.Append(elemDiags...)
			if !elemDiags.HasError() {
				for i, rule := range egressRules {
					hasFieldErr := false
					if rule.Protocol.IsUnknown() || rule.Protocol.IsNull() {
						diags.AddAttributeError(
							path.Root("egress_rule").AtListIndex(i).AtName("protocol"),
							"Unknown or Missing Protocol",
							"Cannot apply security group while egress_rule protocol is unknown or null.",
						)
						hasFieldErr = true
					}
					if rule.PortRange.IsUnknown() || rule.PortRange.IsNull() {
						diags.AddAttributeError(
							path.Root("egress_rule").AtListIndex(i).AtName("port_range"),
							"Unknown or Missing Port Range",
							"Cannot apply security group while egress_rule port_range is unknown or null.",
						)
						hasFieldErr = true
					}
					if rule.DestinationCIDR.IsUnknown() || rule.DestinationCIDR.IsNull() {
						diags.AddAttributeError(
							path.Root("egress_rule").AtListIndex(i).AtName("destination_cidr"),
							"Unknown or Missing Destination CIDR",
							"Cannot apply security group while egress_rule destination_cidr is unknown or null.",
						)
						hasFieldErr = true
					}
					if hasFieldErr {
						continue
					}

					portMin, portMax, err := parsePortRange(rule.PortRange.ValueString())
					if err != nil {
						diags.AddAttributeError(
							path.Root("egress_rule").AtListIndex(i).AtName("port_range"),
							"Invalid Port Range",
							fmt.Sprintf("Failed to parse port range: %s", err.Error()),
						)
						continue
					}

					if sysRule, ok := MatchSystemEgressRuleConfig(
						rule.Protocol.ValueString(),
						rule.PortRange.ValueString(),
						rule.DestinationCIDR.ValueString(),
					); ok {
						AddSystemEgressRuleError(&diags, i, sysRule)
						continue
					}

					protocol := strings.ToLower(rule.Protocol.ValueString())
					sdkRule := sgmodels.SecurityGroupRuleCreateRequest{
						Direction:  sgmodels.DirectionEgress,
						Protocol:   sgmodels.Protocol(protocol),
						RemoteCIDR: rule.DestinationCIDR.ValueString(),
					}

					// Only set ports for TCP/UDP (not ICMP/any)
					if protocol == "tcp" || protocol == "udp" {
						sdkRule.PortMin = portMin
						sdkRule.PortMax = portMax
					}

					rules = append(rules, sdkRule)
				}
			}
		}
	}

	if diags.HasError() {
		return nil, diags
	}

	return rules, diags
}

// MapSDKRulesToTerraform converts SDK rules to Terraform models, separating by direction.
// Mandatory VPS system-managed egress rules are excluded from managed resource state.
func MapSDKRulesToTerraform(ctx context.Context, sdkRules []sgmodels.SecurityGroupRule) (types.List, types.List, diag.Diagnostics) {
	var diags diag.Diagnostics
	var ingressRules []resourcemodels.SecurityRuleModel
	var egressRules []resourcemodels.SecurityRuleModel

	for _, sdkRule := range sdkRules {
		if IsSystemSecurityGroupRule(sdkRule) {
			continue
		}

		tfRule := resourcemodels.SecurityRuleModel{
			Protocol:  types.StringValue(string(sdkRule.Protocol)),
			PortRange: types.StringValue(formatPortRange(sdkRule.PortMin, sdkRule.PortMax)),
		}

		if sdkRule.Direction == sgmodels.DirectionIngress {
			tfRule.SourceCIDR = types.StringValue(sdkRule.RemoteCIDR)
			tfRule.DestinationCIDR = types.StringNull()
			ingressRules = append(ingressRules, tfRule)
		} else {
			tfRule.SourceCIDR = types.StringNull()
			tfRule.DestinationCIDR = types.StringValue(sdkRule.RemoteCIDR)
			egressRules = append(egressRules, tfRule)
		}
	}

	// Convert to types.List
	ruleObjType := securityRuleObjectType()
	ingressList, ingressDiags := types.ListValueFrom(ctx, ruleObjType, ingressRules)
	diags.Append(ingressDiags...)

	egressList, egressDiags := types.ListValueFrom(ctx, ruleObjType, egressRules)
	diags.Append(egressDiags...)

	return ingressList, egressList, diags
}

// parsePortRange converts port range string to min/max integers.
// Formats: "all" -> (1, 65535), "80" -> (80, 80), "8000-8100" -> (8000, 8100).
func parsePortRange(portRange string) (*int, *int, error) {
	// Handle "all"
	if strings.ToLower(portRange) == "all" {
		minPort, maxPort := 1, 65535
		return &minPort, &maxPort, nil
	}

	// Handle range "start-end"
	if strings.Contains(portRange, "-") {
		parts := strings.Split(portRange, "-")
		if len(parts) != 2 {
			return nil, nil, fmt.Errorf("invalid port range format: %s", portRange)
		}

		start, err1 := strconv.Atoi(parts[0])
		end, err2 := strconv.Atoi(parts[1])
		if err1 != nil || err2 != nil {
			return nil, nil, fmt.Errorf("invalid port numbers in range: %s", portRange)
		}

		return &start, &end, nil
	}

	// Handle single port
	port, err := strconv.Atoi(portRange)
	if err != nil {
		return nil, nil, fmt.Errorf("invalid port number: %s", portRange)
	}

	return &port, &port, nil
}

// formatPortRange converts min/max port integers to string format.
func formatPortRange(portMin, portMax int) string {
	if portMin == 0 && portMax == 0 {
		return "all"
	}
	if portMin == 1 && portMax == 65535 {
		return "all"
	}
	if portMin == portMax {
		return strconv.Itoa(portMin)
	}
	return fmt.Sprintf("%d-%d", portMin, portMax)
}

// FilterSystemEgressRulesFromList removes mandatory VPS system-managed egress rules
// from a Terraform egress_rule list (for example, legacy state created by an older
// provider version) while preserving the relative order of remaining user rules.
func FilterSystemEgressRulesFromList(ctx context.Context, egressList types.List) types.List {
	if egressList.IsNull() || egressList.IsUnknown() {
		return egressList
	}

	var rules []resourcemodels.SecurityRuleModel
	if diags := egressList.ElementsAs(ctx, &rules, false); diags.HasError() || len(rules) == 0 {
		return egressList
	}

	filtered := make([]resourcemodels.SecurityRuleModel, 0, len(rules))
	for _, r := range rules {
		if !r.Protocol.IsNull() && !r.Protocol.IsUnknown() &&
			!r.PortRange.IsNull() && !r.PortRange.IsUnknown() &&
			!r.DestinationCIDR.IsNull() && !r.DestinationCIDR.IsUnknown() {
			if _, isSystem := MatchSystemEgressRuleConfig(
				r.Protocol.ValueString(),
				r.PortRange.ValueString(),
				r.DestinationCIDR.ValueString(),
			); isSystem {
				continue
			}
		}
		filtered = append(filtered, r)
	}

	if len(filtered) == len(rules) {
		return egressList
	}
	if len(filtered) == 0 {
		return types.ListNull(securityRuleObjectType())
	}

	out, diags := types.ListValueFrom(ctx, securityRuleObjectType(), filtered)
	if diags.HasError() {
		return egressList
	}
	return out
}

// ReorderRulesToMatchPlan reorders API rules to match the order in the plan.
// This prevents Terraform from detecting phantom changes due to API reordering
// and preserves plan/state-compatible null vs known-empty representation when zero rules exist.
func ReorderRulesToMatchPlan(ctx context.Context, planList types.List, apiList types.List) types.List {
	apiEmpty := apiList.IsNull() || (!apiList.IsUnknown() && len(apiList.Elements()) == 0)
	if apiEmpty {
		if planList.IsNull() {
			return types.ListNull(securityRuleObjectType())
		}
		if !planList.IsUnknown() && len(planList.Elements()) == 0 {
			return planList
		}
		return apiList
	}

	// If plan is null/unknown or has different length, return API list as-is
	if planList.IsNull() || planList.IsUnknown() {
		return apiList
	}

	var planRules []resourcemodels.SecurityRuleModel
	var apiRules []resourcemodels.SecurityRuleModel

	planList.ElementsAs(ctx, &planRules, false)
	apiList.ElementsAs(ctx, &apiRules, false)

	if len(planRules) != len(apiRules) {
		return apiList
	}

	// Create a map of API rules for quick lookup
	// Key: protocol+portRange+cidr (using the non-null CIDR field)
	apiRuleMap := make(map[string]resourcemodels.SecurityRuleModel)
	for _, rule := range apiRules {
		var cidr string
		if !rule.SourceCIDR.IsNull() && !rule.SourceCIDR.IsUnknown() {
			cidr = rule.SourceCIDR.ValueString()
		} else if !rule.DestinationCIDR.IsNull() && !rule.DestinationCIDR.IsUnknown() {
			cidr = rule.DestinationCIDR.ValueString()
		}
		key := rule.Protocol.ValueString() + "|" + rule.PortRange.ValueString() + "|" + cidr
		apiRuleMap[key] = rule
	}

	// Reorder API rules to match plan order
	var reorderedRules []resourcemodels.SecurityRuleModel
	for _, planRule := range planRules {
		var cidr string
		if !planRule.SourceCIDR.IsNull() && !planRule.SourceCIDR.IsUnknown() {
			cidr = planRule.SourceCIDR.ValueString()
		} else if !planRule.DestinationCIDR.IsNull() && !planRule.DestinationCIDR.IsUnknown() {
			cidr = planRule.DestinationCIDR.ValueString()
		}
		key := planRule.Protocol.ValueString() + "|" + planRule.PortRange.ValueString() + "|" + cidr

		if apiRule, found := apiRuleMap[key]; found {
			// Use the API rule which has all computed fields properly set
			reorderedRules = append(reorderedRules, apiRule)
		} else {
			// If not found, this shouldn't happen in normal cases
			// Fall back to API list without reordering
			return apiList
		}
	}

	// Convert back to types.List
	reorderedList, _ := types.ListValueFrom(ctx, securityRuleObjectType(), reorderedRules)

	return reorderedList
}

// MapSDKSecurityGroupToModel converts an SDK security group to the data source model.
func MapSDKSecurityGroupToModel(sg sgmodels.SecurityGroup) (model.SecurityGroupDataModel, diag.Diagnostics) {
	var diags diag.Diagnostics

	_model := model.SecurityGroupDataModel{
		ID:          types.StringValue(sg.ID),
		Name:        types.StringValue(sg.Name),
		Description: types.StringValue(sg.Description),
	}

	// Map rules - initialize as empty slices to ensure they're never nil
	type tmpRule struct {
		model model.SecurityRuleModel
		min   int
		max   int
	}

	ingressTmp := make([]tmpRule, 0)
	egressTmp := make([]tmpRule, 0)

	for _, sdkRule := range sg.Rules {
		rule := model.SecurityRuleModel{
			Protocol:  types.StringValue(string(sdkRule.Protocol)),
			PortRange: types.StringValue(formatPortRange(sdkRule.PortMin, sdkRule.PortMax)),
		}

		if sdkRule.Direction == sgmodels.DirectionIngress {
			rule.SourceCIDR = types.StringValue(sdkRule.RemoteCIDR)
			rule.DestinationCIDR = types.StringNull()
			ingressTmp = append(ingressTmp, tmpRule{model: rule, min: sdkRule.PortMin, max: sdkRule.PortMax})
		} else {
			rule.SourceCIDR = types.StringNull()
			rule.DestinationCIDR = types.StringValue(sdkRule.RemoteCIDR)
			egressTmp = append(egressTmp, tmpRule{model: rule, min: sdkRule.PortMin, max: sdkRule.PortMax})
		}
	}

	// Sort rules deterministically: by port min, then port max, then protocol, then cidr
	sort.SliceStable(ingressTmp, func(i, j int) bool {
		if ingressTmp[i].min != ingressTmp[j].min {
			return ingressTmp[i].min < ingressTmp[j].min
		}
		if ingressTmp[i].max != ingressTmp[j].max {
			return ingressTmp[i].max < ingressTmp[j].max
		}
		if ingressTmp[i].model.Protocol.ValueString() != ingressTmp[j].model.Protocol.ValueString() {
			return ingressTmp[i].model.Protocol.ValueString() < ingressTmp[j].model.Protocol.ValueString()
		}
		return ingressTmp[i].model.SourceCIDR.ValueString() < ingressTmp[j].model.SourceCIDR.ValueString()
	})

	sort.SliceStable(egressTmp, func(i, j int) bool {
		if egressTmp[i].min != egressTmp[j].min {
			return egressTmp[i].min < egressTmp[j].min
		}
		if egressTmp[i].max != egressTmp[j].max {
			return egressTmp[i].max < egressTmp[j].max
		}
		if egressTmp[i].model.Protocol.ValueString() != egressTmp[j].model.Protocol.ValueString() {
			return egressTmp[i].model.Protocol.ValueString() < egressTmp[j].model.Protocol.ValueString()
		}
		return egressTmp[i].model.DestinationCIDR.ValueString() < egressTmp[j].model.DestinationCIDR.ValueString()
	})

	ingressRules := make([]model.SecurityRuleModel, 0, len(ingressTmp))
	for _, t := range ingressTmp {
		ingressRules = append(ingressRules, t.model)
	}

	egressRules := make([]model.SecurityRuleModel, 0, len(egressTmp))
	for _, t := range egressTmp {
		egressRules = append(egressRules, t.model)
	}

	_model.IngressRule = ingressRules
	_model.EgressRule = egressRules

	return _model, diags
}

// SortSecurityGroupsByID sorts a slice of SecurityGroupDataModel in-place by ID (ascending).
func SortSecurityGroupsByID(sgs []model.SecurityGroupDataModel) {
	sort.SliceStable(sgs, func(i, j int) bool {
		return sgs[i].ID.ValueString() < sgs[j].ID.ValueString()
	})
}
