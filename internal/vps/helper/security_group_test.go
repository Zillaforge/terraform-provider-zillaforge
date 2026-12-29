// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package helper

import (
	"strings"
	"testing"

	sgmodels "github.com/Zillaforge/cloud-sdk/models/vps/securitygroups"
	resourcemodels "github.com/Zillaforge/terraform-provider-zillaforge/internal/vps/model"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestIsSystemSecurityGroupRule(t *testing.T) {
	tests := []struct {
		name string
		rule sgmodels.SecurityGroupRule
		want bool
	}{
		{
			name: "cloud-init exact match",
			rule: sgmodels.SecurityGroupRule{
				Direction:  sgmodels.DirectionEgress,
				Protocol:   sgmodels.ProtocolTCP,
				PortMin:    80,
				PortMax:    80,
				RemoteCIDR: "169.254.169.254/32",
			},
			want: true,
		},
		{
			name: "cloud-init uppercase protocol",
			rule: sgmodels.SecurityGroupRule{
				Direction:  sgmodels.DirectionEgress,
				Protocol:   sgmodels.Protocol("TCP"),
				PortMin:    80,
				PortMax:    80,
				RemoteCIDR: "169.254.169.254/32",
			},
			want: true,
		},
		{
			name: "dhcp exact match",
			rule: sgmodels.SecurityGroupRule{
				Direction:  sgmodels.DirectionEgress,
				Protocol:   sgmodels.ProtocolUDP,
				PortMin:    67,
				PortMax:    68,
				RemoteCIDR: "0.0.0.0/0",
			},
			want: true,
		},
		{
			name: "dhcp uppercase protocol and IPv4 host bits",
			rule: sgmodels.SecurityGroupRule{
				Direction:  sgmodels.DirectionEgress,
				Protocol:   sgmodels.Protocol("UDP"),
				PortMin:    67,
				PortMax:    68,
				RemoteCIDR: "192.0.2.7/0",
			},
			want: true,
		},
		{
			name: "ingress cloud-init tuple is not system rule",
			rule: sgmodels.SecurityGroupRule{
				Direction:  sgmodels.DirectionIngress,
				Protocol:   sgmodels.ProtocolTCP,
				PortMin:    80,
				PortMax:    80,
				RemoteCIDR: "169.254.169.254/32",
			},
			want: false,
		},
		{
			name: "ingress dhcp tuple is not system rule",
			rule: sgmodels.SecurityGroupRule{
				Direction:  sgmodels.DirectionIngress,
				Protocol:   sgmodels.ProtocolUDP,
				PortMin:    67,
				PortMax:    68,
				RemoteCIDR: "0.0.0.0/0",
			},
			want: false,
		},
		{
			name: "egress any all to 0.0.0.0/0 is not system rule",
			rule: sgmodels.SecurityGroupRule{
				Direction:  sgmodels.DirectionEgress,
				Protocol:   sgmodels.ProtocolAny,
				PortMin:    0,
				PortMax:    0,
				RemoteCIDR: "0.0.0.0/0",
			},
			want: false,
		},
		{
			name: "egress tcp 80 to 0.0.0.0/0 is not system rule",
			rule: sgmodels.SecurityGroupRule{
				Direction:  sgmodels.DirectionEgress,
				Protocol:   sgmodels.ProtocolTCP,
				PortMin:    80,
				PortMax:    80,
				RemoteCIDR: "0.0.0.0/0",
			},
			want: false,
		},
		{
			name: "egress udp 67 only to 0.0.0.0/0 is not system rule",
			rule: sgmodels.SecurityGroupRule{
				Direction:  sgmodels.DirectionEgress,
				Protocol:   sgmodels.ProtocolUDP,
				PortMin:    67,
				PortMax:    67,
				RemoteCIDR: "0.0.0.0/0",
			},
			want: false,
		},
		{
			name: "native IPv6 egress is not system rule",
			rule: sgmodels.SecurityGroupRule{
				Direction:  sgmodels.DirectionEgress,
				Protocol:   sgmodels.ProtocolUDP,
				PortMin:    67,
				PortMax:    68,
				RemoteCIDR: "::/0",
			},
			want: false,
		},
		{
			name: "IPv4-mapped IPv6 cloud-init is not system rule",
			rule: sgmodels.SecurityGroupRule{
				Direction:  sgmodels.DirectionEgress,
				Protocol:   sgmodels.ProtocolTCP,
				PortMin:    80,
				PortMax:    80,
				RemoteCIDR: "::ffff:169.254.169.254/128",
			},
			want: false,
		},
		{
			name: "IPv4-mapped IPv6 dhcp is not system rule",
			rule: sgmodels.SecurityGroupRule{
				Direction:  sgmodels.DirectionEgress,
				Protocol:   sgmodels.ProtocolUDP,
				PortMin:    67,
				PortMax:    68,
				RemoteCIDR: "::ffff:0.0.0.0/96",
			},
			want: false,
		},
		{
			name: "invalid CIDR is not system rule",
			rule: sgmodels.SecurityGroupRule{
				Direction:  sgmodels.DirectionEgress,
				Protocol:   sgmodels.ProtocolTCP,
				PortMin:    80,
				PortMax:    80,
				RemoteCIDR: "not-a-cidr",
			},
			want: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsSystemSecurityGroupRule(tc.rule); got != tc.want {
				t.Fatalf("IsSystemSecurityGroupRule(%+v) = %v, want %v", tc.rule, got, tc.want)
			}
		})
	}
}

func TestMatchSystemEgressRuleConfig(t *testing.T) {
	tests := []struct {
		name            string
		protocol        string
		portRange       string
		destinationCIDR string
		wantMatch       bool
		wantContains    string
	}{
		{
			name:            "cloud-init exact",
			protocol:        "tcp",
			portRange:       "80",
			destinationCIDR: "169.254.169.254/32",
			wantMatch:       true,
			wantContains:    "cloud-init metadata",
		},
		{
			name:            "cloud-init uppercase protocol and range 80-80",
			protocol:        "TCP",
			portRange:       "80-80",
			destinationCIDR: "169.254.169.254/32",
			wantMatch:       true,
			wantContains:    "cloud-init metadata",
		},
		{
			name:            "dhcp exact",
			protocol:        "udp",
			portRange:       "67-68",
			destinationCIDR: "0.0.0.0/0",
			wantMatch:       true,
			wantContains:    "DHCP",
		},
		{
			name:            "dhcp uppercase protocol and IPv4 host bits",
			protocol:        "UDP",
			portRange:       "67-68",
			destinationCIDR: "192.0.2.7/0",
			wantMatch:       true,
			wantContains:    "DHCP",
		},
		{
			name:            "any all to 0.0.0.0/0 allowed",
			protocol:        "any",
			portRange:       "all",
			destinationCIDR: "0.0.0.0/0",
			wantMatch:       false,
		},
		{
			name:            "tcp 80 to 0.0.0.0/0 allowed",
			protocol:        "tcp",
			portRange:       "80",
			destinationCIDR: "0.0.0.0/0",
			wantMatch:       false,
		},
		{
			name:            "udp 67 to 0.0.0.0/0 allowed",
			protocol:        "udp",
			portRange:       "67",
			destinationCIDR: "0.0.0.0/0",
			wantMatch:       false,
		},
		{
			name:            "native IPv6 allowed",
			protocol:        "udp",
			portRange:       "67-68",
			destinationCIDR: "::/0",
			wantMatch:       false,
		},
		{
			name:            "IPv4-mapped IPv6 cloud-init excluded",
			protocol:        "tcp",
			portRange:       "80",
			destinationCIDR: "::ffff:169.254.169.254/128",
			wantMatch:       false,
		},
		{
			name:            "IPv4-mapped IPv6 dhcp excluded",
			protocol:        "udp",
			portRange:       "67-68",
			destinationCIDR: "::ffff:0.0.0.0/96",
			wantMatch:       false,
		},
		{
			name:            "invalid CIDR returns false",
			protocol:        "tcp",
			portRange:       "80",
			destinationCIDR: "invalid-cidr",
			wantMatch:       false,
		},
		{
			name:            "invalid port range returns false",
			protocol:        "tcp",
			portRange:       "not-a-port",
			destinationCIDR: "169.254.169.254/32",
			wantMatch:       false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotName, gotMatch := MatchSystemEgressRuleConfig(tc.protocol, tc.portRange, tc.destinationCIDR)
			if gotMatch != tc.wantMatch {
				t.Fatalf("MatchSystemEgressRuleConfig(%q, %q, %q) match = %v, want %v (desc=%q)",
					tc.protocol, tc.portRange, tc.destinationCIDR, gotMatch, tc.wantMatch, gotName)
			}
			if tc.wantContains != "" && !strings.Contains(gotName, tc.wantContains) {
				t.Fatalf("expected rule description %q to contain %q", gotName, tc.wantContains)
			}
		})
	}
}

func TestMapSDKRulesToTerraform_FiltersSystemRules(t *testing.T) {
	ctx := t.Context()

	t.Run("system rules only yields zero user egress rules", func(t *testing.T) {
		sdkRules := []sgmodels.SecurityGroupRule{
			{
				ID:         "sys-1",
				Direction:  sgmodels.DirectionEgress,
				Protocol:   sgmodels.ProtocolTCP,
				PortMin:    80,
				PortMax:    80,
				RemoteCIDR: "169.254.169.254/32",
			},
			{
				ID:         "sys-2",
				Direction:  sgmodels.DirectionEgress,
				Protocol:   sgmodels.ProtocolUDP,
				PortMin:    67,
				PortMax:    68,
				RemoteCIDR: "0.0.0.0/0",
			},
		}

		ingressList, egressList, diags := MapSDKRulesToTerraform(ctx, sdkRules)
		if diags.HasError() {
			t.Fatalf("unexpected diagnostics: %v", diags)
		}
		if !ingressList.IsNull() || len(ingressList.Elements()) != 0 {
			t.Fatalf("expected null/empty ingress list, got %v", ingressList)
		}
		if !egressList.IsNull() || len(egressList.Elements()) != 0 {
			t.Fatalf("expected null/empty egress list after filtering system rules, got %v", egressList)
		}
	})

	t.Run("preserves user ingress and egress rules while filtering both system rules", func(t *testing.T) {
		sdkRules := []sgmodels.SecurityGroupRule{
			{
				ID:         "sys-cloud-init",
				Direction:  sgmodels.DirectionEgress,
				Protocol:   sgmodels.ProtocolTCP,
				PortMin:    80,
				PortMax:    80,
				RemoteCIDR: "169.254.169.254/32",
			},
			{
				ID:         "user-in-1",
				Direction:  sgmodels.DirectionIngress,
				Protocol:   sgmodels.ProtocolTCP,
				PortMin:    80,
				PortMax:    80,
				RemoteCIDR: "169.254.169.254/32", // ingress with same tuple must NOT be filtered
			},
			{
				ID:         "user-out-1",
				Direction:  sgmodels.DirectionEgress,
				Protocol:   sgmodels.ProtocolAny,
				PortMin:    0,
				PortMax:    0,
				RemoteCIDR: "0.0.0.0/0",
			},
			{
				ID:         "sys-dhcp",
				Direction:  sgmodels.DirectionEgress,
				Protocol:   sgmodels.ProtocolUDP,
				PortMin:    67,
				PortMax:    68,
				RemoteCIDR: "0.0.0.0/0",
			},
			{
				ID:         "user-out-2",
				Direction:  sgmodels.DirectionEgress,
				Protocol:   sgmodels.ProtocolTCP,
				PortMin:    443,
				PortMax:    443,
				RemoteCIDR: "0.0.0.0/0",
			},
		}

		ingressList, egressList, diags := MapSDKRulesToTerraform(ctx, sdkRules)
		if diags.HasError() {
			t.Fatalf("unexpected diagnostics: %v", diags)
		}

		var ingress []resourcemodels.SecurityRuleModel
		if d := ingressList.ElementsAs(ctx, &ingress, false); d.HasError() {
			t.Fatalf("decode ingress: %v", d)
		}
		if len(ingress) != 1 || ingress[0].SourceCIDR.ValueString() != "169.254.169.254/32" {
			t.Fatalf("expected 1 ingress rule preserved, got %+v", ingress)
		}

		var egress []resourcemodels.SecurityRuleModel
		if d := egressList.ElementsAs(ctx, &egress, false); d.HasError() {
			t.Fatalf("decode egress: %v", d)
		}
		if len(egress) != 2 {
			t.Fatalf("expected 2 user egress rules after filtering, got %d: %+v", len(egress), egress)
		}
		if egress[0].Protocol.ValueString() != "any" || egress[0].PortRange.ValueString() != "all" {
			t.Fatalf("unexpected first egress rule: %+v", egress[0])
		}
		if egress[1].Protocol.ValueString() != "tcp" || egress[1].PortRange.ValueString() != "443" {
			t.Fatalf("unexpected second egress rule: %+v", egress[1])
		}
	})
}

func makeRuleList(t *testing.T, elems ...attr.Value) types.List {
	t.Helper()
	list, diags := types.ListValue(securityRuleObjectType(), elems)
	if diags.HasError() {
		t.Fatalf("types.ListValue: %v", diags)
	}
	return list
}

func makeRuleObj(t *testing.T, protocol, portRange, srcCIDR, dstCIDR types.String) types.Object {
	t.Helper()
	obj, diags := types.ObjectValue(securityRuleObjectType().AttrTypes, map[string]attr.Value{
		"protocol":         protocol,
		"port_range":       portRange,
		"source_cidr":      srcCIDR,
		"destination_cidr": dstCIDR,
	})
	if diags.HasError() {
		t.Fatalf("types.ObjectValue: %v", diags)
	}
	return obj
}

func hasAttributeErrorAt(diags diag.Diagnostics, wantPath path.Path, wantSubstring string) bool {
	for _, d := range diags {
		if d.Severity() != diag.SeverityError {
			continue
		}
		withPath, ok := d.(diag.DiagnosticWithPath)
		if !ok {
			continue
		}
		if withPath.Path().Equal(wantPath) {
			if wantSubstring == "" || strings.Contains(d.Detail(), wantSubstring) || strings.Contains(d.Summary(), wantSubstring) {
				return true
			}
		}
	}
	return false
}

func TestBuildSecurityGroupRules_SystemRulesAndUnknowns(t *testing.T) {
	ctx := t.Context()
	nullList := types.ListNull(securityRuleObjectType())

	t.Run("rejects cloud-init egress rule with normalized variants", func(t *testing.T) {
		m := resourcemodels.SecurityGroupResourceModel{
			IngressRule: nullList,
			EgressRule: makeRuleList(t,
				makeRuleObj(t, types.StringValue("any"), types.StringValue("all"), types.StringNull(), types.StringValue("0.0.0.0/0")),
				makeRuleObj(t, types.StringValue("TCP"), types.StringValue("80-80"), types.StringNull(), types.StringValue("169.254.169.254/32")),
			),
		}
		rules, diags := BuildSecurityGroupRules(ctx, m)
		if !diags.HasError() {
			t.Fatalf("expected error diagnostic for cloud-init egress rule, got rules=%+v", rules)
		}
		if rules != nil {
			t.Fatalf("expected nil rules on error, got %+v", rules)
		}
		if !hasAttributeErrorAt(diags, path.Root("egress_rule").AtListIndex(1), "cloud-init metadata") {
			t.Fatalf("expected attribute error at egress_rule[1] mentioning cloud-init metadata, got: %v", diags)
		}
	})

	t.Run("rejects DHCP egress rule with IPv4 host bits", func(t *testing.T) {
		m := resourcemodels.SecurityGroupResourceModel{
			IngressRule: nullList,
			EgressRule: makeRuleList(t,
				makeRuleObj(t, types.StringValue("UDP"), types.StringValue("67-68"), types.StringNull(), types.StringValue("192.0.2.7/0")),
			),
		}
		rules, diags := BuildSecurityGroupRules(ctx, m)
		if !diags.HasError() || rules != nil {
			t.Fatalf("expected error diagnostic for DHCP egress rule, got rules=%+v diags=%v", rules, diags)
		}
		if !hasAttributeErrorAt(diags, path.Root("egress_rule").AtListIndex(0), "DHCP") {
			t.Fatalf("expected attribute error at egress_rule[0] mentioning DHCP, got: %v", diags)
		}
	})

	t.Run("allows non-system rules including ingress with system tuple and IPv4-mapped IPv6", func(t *testing.T) {
		m := resourcemodels.SecurityGroupResourceModel{
			IngressRule: makeRuleList(t,
				makeRuleObj(t, types.StringValue("tcp"), types.StringValue("80"), types.StringValue("169.254.169.254/32"), types.StringNull()),
				makeRuleObj(t, types.StringValue("udp"), types.StringValue("67-68"), types.StringValue("0.0.0.0/0"), types.StringNull()),
			),
			EgressRule: makeRuleList(t,
				makeRuleObj(t, types.StringValue("any"), types.StringValue("all"), types.StringNull(), types.StringValue("0.0.0.0/0")),
				makeRuleObj(t, types.StringValue("tcp"), types.StringValue("80"), types.StringNull(), types.StringValue("::ffff:169.254.169.254/128")),
			),
		}
		rules, diags := BuildSecurityGroupRules(ctx, m)
		if diags.HasError() {
			t.Fatalf("unexpected diagnostics: %v", diags)
		}
		if len(rules) != 4 {
			t.Fatalf("expected 4 rules, got %d: %+v", len(rules), rules)
		}
	})

	t.Run("rejects unknown ingress_rule and egress_rule lists", func(t *testing.T) {
		m := resourcemodels.SecurityGroupResourceModel{
			IngressRule: types.ListUnknown(securityRuleObjectType()),
			EgressRule:  types.ListUnknown(securityRuleObjectType()),
		}
		rules, diags := BuildSecurityGroupRules(ctx, m)
		if !diags.HasError() || rules != nil {
			t.Fatalf("expected error diagnostics for unknown rule lists, got rules=%+v diags=%v", rules, diags)
		}
		if !hasAttributeErrorAt(diags, path.Root("ingress_rule"), "unknown") {
			t.Fatalf("expected attribute error at ingress_rule, got: %v", diags)
		}
		if !hasAttributeErrorAt(diags, path.Root("egress_rule"), "unknown") {
			t.Fatalf("expected attribute error at egress_rule, got: %v", diags)
		}
	})

	t.Run("rejects unknown object element in egress_rule", func(t *testing.T) {
		m := resourcemodels.SecurityGroupResourceModel{
			IngressRule: nullList,
			EgressRule:  makeRuleList(t, types.ObjectUnknown(securityRuleObjectType().AttrTypes)),
		}
		rules, diags := BuildSecurityGroupRules(ctx, m)
		if !diags.HasError() || rules != nil {
			t.Fatalf("expected error for unknown object element, got rules=%+v diags=%v", rules, diags)
		}
		if !hasAttributeErrorAt(diags, path.Root("egress_rule").AtListIndex(0), "unknown") {
			t.Fatalf("expected attribute error at egress_rule[0], got: %v", diags)
		}
	})

	t.Run("rejects unknown fields in ingress_rule and egress_rule", func(t *testing.T) {
		m := resourcemodels.SecurityGroupResourceModel{
			IngressRule: makeRuleList(t,
				makeRuleObj(t, types.StringUnknown(), types.StringValue("22"), types.StringValue("10.0.0.0/8"), types.StringNull()),
			),
			EgressRule: makeRuleList(t,
				makeRuleObj(t, types.StringValue("tcp"), types.StringUnknown(), types.StringNull(), types.StringUnknown()),
			),
		}
		rules, diags := BuildSecurityGroupRules(ctx, m)
		if !diags.HasError() || rules != nil {
			t.Fatalf("expected error for unknown fields, got rules=%+v diags=%v", rules, diags)
		}
		if !hasAttributeErrorAt(diags, path.Root("ingress_rule").AtListIndex(0).AtName("protocol"), "unknown") {
			t.Fatalf("expected attribute error at ingress_rule[0].protocol, got: %v", diags)
		}
		if !hasAttributeErrorAt(diags, path.Root("egress_rule").AtListIndex(0).AtName("port_range"), "unknown") {
			t.Fatalf("expected attribute error at egress_rule[0].port_range, got: %v", diags)
		}
		if !hasAttributeErrorAt(diags, path.Root("egress_rule").AtListIndex(0).AtName("destination_cidr"), "unknown") {
			t.Fatalf("expected attribute error at egress_rule[0].destination_cidr, got: %v", diags)
		}
	})
}

func TestReorderRulesToMatchPlan_ZeroRulePreservation(t *testing.T) {
	ctx := t.Context()
	nullList := types.ListNull(securityRuleObjectType())
	emptyList := makeRuleList(t)
	oneRuleList := makeRuleList(t,
		makeRuleObj(t, types.StringValue("any"), types.StringValue("all"), types.StringNull(), types.StringValue("0.0.0.0/0")),
	)

	if got := ReorderRulesToMatchPlan(ctx, nullList, nullList); !got.IsNull() {
		t.Fatalf("expected null list when plan is null and api is empty, got %v", got)
	}
	if got := ReorderRulesToMatchPlan(ctx, emptyList, nullList); got.IsNull() || len(got.Elements()) != 0 {
		t.Fatalf("expected known empty list when plan is empty and api is null, got %v", got)
	}
	if got := ReorderRulesToMatchPlan(ctx, oneRuleList, nullList); !got.IsNull() {
		t.Fatalf("expected null apiList when prior state had 1 rule and api has 0 (drift), got %v", got)
	}
	if got := ReorderRulesToMatchPlan(ctx, emptyList, oneRuleList); len(got.Elements()) != 1 {
		t.Fatalf("expected 1 rule when prior state was empty and api has 1 (drift), got %v", got)
	}
}

func TestFilterSystemEgressRulesFromList_LegacyReorderPreservesUserOrder(t *testing.T) {
	ctx := t.Context()
	ruleA := makeRuleObj(t, types.StringValue("any"), types.StringValue("all"), types.StringNull(), types.StringValue("0.0.0.0/0"))
	ruleB := makeRuleObj(t, types.StringValue("tcp"), types.StringValue("443"), types.StringNull(), types.StringValue("10.0.0.0/8"))
	sysCloudInit := makeRuleObj(t, types.StringValue("tcp"), types.StringValue("80"), types.StringNull(), types.StringValue("169.254.169.254/32"))
	sysDHCP := makeRuleObj(t, types.StringValue("udp"), types.StringValue("67-68"), types.StringNull(), types.StringValue("0.0.0.0/0"))

	legacyState := makeRuleList(t, sysCloudInit, ruleA, sysDHCP, ruleB)
	apiReversed := makeRuleList(t, ruleB, ruleA)

	priorUserOnly := FilterSystemEgressRulesFromList(ctx, legacyState)
	if got := len(priorUserOnly.Elements()); got != 2 {
		t.Fatalf("expected 2 user rules after filtering legacy state, got %d", got)
	}

	reordered := ReorderRulesToMatchPlan(ctx, priorUserOnly, apiReversed)
	var gotRules []resourcemodels.SecurityRuleModel
	if d := reordered.ElementsAs(ctx, &gotRules, false); d.HasError() {
		t.Fatalf("decode reordered rules: %v", d)
	}
	if len(gotRules) != 2 || gotRules[0].Protocol.ValueString() != "any" || gotRules[1].PortRange.ValueString() != "443" {
		t.Fatalf("expected reordered user rules [any/all, tcp/443], got %+v", gotRules)
	}

	onlySys := FilterSystemEgressRulesFromList(ctx, makeRuleList(t, sysCloudInit, sysDHCP))
	if !onlySys.IsNull() {
		t.Fatalf("expected null list when legacy state contained only system rules, got %v", onlySys)
	}
}

func TestMapSDKSecurityGroupToModel_KeepsAllRulesUnfilteredAndSorted(t *testing.T) {
	sg := sgmodels.SecurityGroup{
		ID:          "55555555-5555-4555-8555-555555555555",
		Name:        "test-sg",
		Description: "desc",
		Rules: []sgmodels.SecurityGroupRule{
			// Deliberately unsorted: cloud-init (80), DHCP (67-68), user any/all (0-0)
			{
				ID:         "sys-cloud-init",
				Direction:  sgmodels.DirectionEgress,
				Protocol:   sgmodels.ProtocolTCP,
				PortMin:    80,
				PortMax:    80,
				RemoteCIDR: "169.254.169.254/32",
			},
			{
				ID:         "user-in-2",
				Direction:  sgmodels.DirectionIngress,
				Protocol:   sgmodels.ProtocolTCP,
				PortMin:    80,
				PortMax:    443,
				RemoteCIDR: "0.0.0.0/0",
			},
			{
				ID:         "sys-dhcp",
				Direction:  sgmodels.DirectionEgress,
				Protocol:   sgmodels.ProtocolUDP,
				PortMin:    67,
				PortMax:    68,
				RemoteCIDR: "0.0.0.0/0",
			},
			{
				ID:         "user-in-1",
				Direction:  sgmodels.DirectionIngress,
				Protocol:   sgmodels.ProtocolTCP,
				PortMin:    22,
				PortMax:    22,
				RemoteCIDR: "10.0.0.0/8",
			},
			{
				ID:         "user-out-any",
				Direction:  sgmodels.DirectionEgress,
				Protocol:   sgmodels.ProtocolAny,
				PortMin:    0,
				PortMax:    0,
				RemoteCIDR: "0.0.0.0/0",
			},
		},
	}

	got, diags := MapSDKSecurityGroupToModel(sg)
	if diags.HasError() {
		t.Fatalf("unexpected diagnostics: %v", diags)
	}

	if len(got.IngressRule) != 2 {
		t.Fatalf("expected 2 ingress rules, got %d", len(got.IngressRule))
	}
	if got.IngressRule[0].PortRange.ValueString() != "22" || got.IngressRule[1].PortRange.ValueString() != "80-443" {
		t.Fatalf("unexpected sorted ingress rules: %+v", got.IngressRule)
	}

	if len(got.EgressRule) != 3 {
		t.Fatalf("expected all 3 egress rules unfiltered (user + DHCP + cloud-init), got %d: %+v", len(got.EgressRule), got.EgressRule)
	}

	// Deterministic sort order: (0,0) any/all, (67,68) udp/67-68, (80,80) tcp/80
	wantEgress := []struct {
		protocol string
		ports    string
		cidr     string
	}{
		{"any", "all", "0.0.0.0/0"},
		{"udp", "67-68", "0.0.0.0/0"},
		{"tcp", "80", "169.254.169.254/32"},
	}
	for i, w := range wantEgress {
		r := got.EgressRule[i]
		if r.Protocol.ValueString() != w.protocol || r.PortRange.ValueString() != w.ports || r.DestinationCIDR.ValueString() != w.cidr || !r.SourceCIDR.IsNull() {
			t.Fatalf("egress[%d] = %+v, want protocol=%q port_range=%q destination_cidr=%q source_cidr=null", i, r, w.protocol, w.ports, w.cidr)
		}
	}
}
