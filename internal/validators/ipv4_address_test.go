// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package validators

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestIPv4AddressValidator(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		value       string
		expectError bool
	}{
		{
			name:        "valid private IPv4",
			value:       "10.0.0.1",
			expectError: false,
		},
		{
			name:        "valid 192.168 gateway",
			value:       "192.168.1.254",
			expectError: false,
		},
		{
			name:        "valid 0.0.0.0",
			value:       "0.0.0.0",
			expectError: false,
		},
		{
			name:        "valid 255.255.255.255",
			value:       "255.255.255.255",
			expectError: false,
		},
		{
			name:        "IPv6 address rejected",
			value:       "2001:db8::1",
			expectError: true,
		},
		{
			name:        "IPv6 loopback rejected",
			value:       "::1",
			expectError: true,
		},
		{
			name:        "IPv4-mapped IPv6 rejected",
			value:       "::ffff:10.0.0.1",
			expectError: true,
		},
		{
			name:        "CIDR notation rejected",
			value:       "10.0.0.1/24",
			expectError: true,
		},
		{
			name:        "invalid octet",
			value:       "10.0.0.256",
			expectError: true,
		},
		{
			name:        "too few octets",
			value:       "10.0.0",
			expectError: true,
		},
		{
			name:        "empty string",
			value:       "",
			expectError: true,
		},
		{
			name:        "plain text",
			value:       "not-an-ip",
			expectError: true,
		},
		{
			name:        "leading whitespace",
			value:       " 10.0.0.1",
			expectError: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			req := validator.StringRequest{
				Path:        path.Root("gateway"),
				ConfigValue: types.StringValue(tt.value),
			}
			resp := &validator.StringResponse{}

			IPv4Address().ValidateString(t.Context(), req, resp)

			if tt.expectError {
				if !resp.Diagnostics.HasError() {
					t.Fatalf("expected error for value %q, got none", tt.value)
				}
			} else if resp.Diagnostics.HasError() {
				t.Fatalf("expected no error for value %q, got: %v", tt.value, resp.Diagnostics.Errors())
			}
		})
	}
}

func TestIPv4AddressValidator_UnknownAndNull(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		value types.String
	}{
		{name: "unknown", value: types.StringUnknown()},
		{name: "null", value: types.StringNull()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			req := validator.StringRequest{
				Path:        path.Root("gateway"),
				ConfigValue: tc.value,
			}
			resp := &validator.StringResponse{}

			IPv4Address().ValidateString(t.Context(), req, resp)

			if resp.Diagnostics.HasError() {
				t.Fatalf("expected no error for %s value, got: %v", tc.name, resp.Diagnostics.Errors())
			}
		})
	}
}
