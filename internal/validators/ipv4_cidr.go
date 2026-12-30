// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package validators

import (
	"context"
	"fmt"
	"net/netip"

	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

var _ validator.String = &ipv4NetworkCIDRValidator{}

// ipv4NetworkCIDRValidator validates canonical IPv4 network CIDR notation without host bits.
type ipv4NetworkCIDRValidator struct{}

// IPv4NetworkCIDR returns a validator that requires an IPv4 CIDR in network-address form (no host bits set).
func IPv4NetworkCIDR() validator.String {
	return &ipv4NetworkCIDRValidator{}
}

func (v *ipv4NetworkCIDRValidator) Description(_ context.Context) string {
	return "value must be a valid IPv4 network CIDR without host bits set (e.g., '10.0.0.0/24', '192.168.1.0/24')"
}

func (v *ipv4NetworkCIDRValidator) MarkdownDescription(_ context.Context) string {
	return "value must be a valid IPv4 network CIDR without host bits set (e.g., `10.0.0.0/24`, `192.168.1.0/24`)"
}

func (v *ipv4NetworkCIDRValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsUnknown() || req.ConfigValue.IsNull() {
		return
	}

	value := req.ConfigValue.ValueString()

	prefix, err := netip.ParsePrefix(value)
	if err != nil {
		resp.Diagnostics.AddAttributeError(
			req.Path,
			"Invalid IPv4 CIDR Notation",
			fmt.Sprintf("Value %q is not a valid IPv4 CIDR notation (expected format like '10.0.0.0/24'): %s", value, err.Error()),
		)
		return
	}

	if !prefix.Addr().Is4() {
		resp.Diagnostics.AddAttributeError(
			req.Path,
			"Invalid IPv4 CIDR Notation",
			fmt.Sprintf("Value %q must be an IPv4 CIDR; IPv6 is not supported.", value),
		)
		return
	}

	masked := prefix.Masked()
	if prefix != masked {
		resp.Diagnostics.AddAttributeError(
			req.Path,
			"CIDR Contains Host Bits",
			fmt.Sprintf("Value %q has host bits set. Use the network address %q instead.", value, masked.String()),
		)
		return
	}
}
