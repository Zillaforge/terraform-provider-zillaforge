// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package validators

import (
	"context"
	"fmt"
	"net/netip"

	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

var _ validator.String = &ipv4AddressValidator{}

// ipv4AddressValidator validates plain IPv4 address strings.
type ipv4AddressValidator struct{}

// IPv4Address returns a validator that requires a valid IPv4 address without prefix length.
func IPv4Address() validator.String {
	return &ipv4AddressValidator{}
}

func (v *ipv4AddressValidator) Description(_ context.Context) string {
	return "value must be a valid IPv4 address (e.g., '10.0.0.1')"
}

func (v *ipv4AddressValidator) MarkdownDescription(_ context.Context) string {
	return "value must be a valid IPv4 address (e.g., `10.0.0.1`)"
}

func (v *ipv4AddressValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsUnknown() || req.ConfigValue.IsNull() {
		return
	}

	value := req.ConfigValue.ValueString()

	addr, err := netip.ParseAddr(value)
	if err != nil {
		resp.Diagnostics.AddAttributeError(
			req.Path,
			"Invalid IPv4 Address",
			fmt.Sprintf("Value %q is not a valid IPv4 address (e.g., '10.0.0.1'): %s", value, err.Error()),
		)
		return
	}

	if !addr.Is4() {
		resp.Diagnostics.AddAttributeError(
			req.Path,
			"Invalid IPv4 Address",
			fmt.Sprintf("Value %q must be an IPv4 address; IPv6 is not supported.", value),
		)
		return
	}
}
