// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package validators

import (
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestIPv4NetworkCIDRValidator(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name               string
		value              string
		expectError        bool
		expectErrorContain string
	}{
		{
			name:        "valid class A private network",
			value:       "10.0.0.0/8",
			expectError: false,
		},
		{
			name:        "valid class B private network",
			value:       "172.16.0.0/12",
			expectError: false,
		},
		{
			name:        "valid class C subnet",
			value:       "192.168.1.0/24",
			expectError: false,
		},
		{
			name:        "valid /28 subnet",
			value:       "10.20.30.16/28",
			expectError: false,
		},
		{
			name:        "valid /32 single host",
			value:       "10.0.0.1/32",
			expectError: false,
		},
		{
			name:        "valid /0 default route",
			value:       "0.0.0.0/0",
			expectError: false,
		},
		{
			name:               "host bits set /24",
			value:              "10.0.0.5/24",
			expectError:        true,
			expectErrorContain: "10.0.0.0/24",
		},
		{
			name:               "host bits set /16",
			value:              "172.16.1.1/16",
			expectError:        true,
			expectErrorContain: "172.16.0.0/16",
		},
		{
			name:               "host bits set /28",
			value:              "192.168.1.19/28",
			expectError:        true,
			expectErrorContain: "192.168.1.16/28",
		},
		{
			name:        "IPv6 CIDR rejected",
			value:       "2001:db8::/32",
			expectError: true,
		},
		{
			name:        "IPv6 default route rejected",
			value:       "::/0",
			expectError: true,
		},
		{
			name:        "IPv4-mapped IPv6 CIDR rejected",
			value:       "::ffff:10.0.0.0/120",
			expectError: true,
		},
		{
			name:        "missing prefix length",
			value:       "10.0.0.0",
			expectError: true,
		},
		{
			name:        "prefix length too large",
			value:       "10.0.0.0/33",
			expectError: true,
		},
		{
			name:        "negative prefix length",
			value:       "10.0.0.0/-1",
			expectError: true,
		},
		{
			name:        "invalid octet",
			value:       "256.0.0.0/24",
			expectError: true,
		},
		{
			name:        "empty string",
			value:       "",
			expectError: true,
		},
		{
			name:        "plain text",
			value:       "not-a-cidr",
			expectError: true,
		},
		{
			name:        "leading whitespace",
			value:       " 10.0.0.0/24",
			expectError: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			req := validator.StringRequest{
				Path:        path.Root("cidr"),
				ConfigValue: types.StringValue(tt.value),
			}
			resp := &validator.StringResponse{}

			IPv4NetworkCIDR().ValidateString(t.Context(), req, resp)

			if tt.expectError {
				if !resp.Diagnostics.HasError() {
					t.Fatalf("expected error for value %q, got none", tt.value)
				}
				if tt.expectErrorContain != "" {
					found := false
					for _, d := range resp.Diagnostics.Errors() {
						if strings.Contains(d.Detail(), tt.expectErrorContain) || strings.Contains(d.Summary(), tt.expectErrorContain) {
							found = true
							break
						}
					}
					if !found {
						t.Fatalf("expected error for %q to contain %q, got: %v", tt.value, tt.expectErrorContain, resp.Diagnostics.Errors())
					}
				}
			} else if resp.Diagnostics.HasError() {
				t.Fatalf("expected no error for value %q, got: %v", tt.value, resp.Diagnostics.Errors())
			}
		})
	}
}

func TestIPv4NetworkCIDRValidator_UnknownAndNull(t *testing.T) {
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
				Path:        path.Root("cidr"),
				ConfigValue: tc.value,
			}
			resp := &validator.StringResponse{}

			IPv4NetworkCIDR().ValidateString(t.Context(), req, resp)

			if resp.Diagnostics.HasError() {
				t.Fatalf("expected no error for %s value, got: %v", tc.name, resp.Diagnostics.Errors())
			}
		})
	}
}
