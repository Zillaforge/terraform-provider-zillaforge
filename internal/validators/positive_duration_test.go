// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package validators

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestPositiveDurationValidator(t *testing.T) {
	v := PositiveDurationValidator()

	validCases := []struct {
		name string
		val  types.String
	}{
		{name: "null", val: types.StringNull()},
		{name: "unknown", val: types.StringUnknown()},
		{name: "10m", val: types.StringValue("10m")},
		{name: "30s", val: types.StringValue("30s")},
		{name: "1h30m", val: types.StringValue("1h30m")},
		{name: "100ms", val: types.StringValue("100ms")},
	}

	for _, tc := range validCases {
		t.Run("valid_"+tc.name, func(t *testing.T) {
			req := validator.StringRequest{
				Path:        path.Root("timeouts").AtName("create"),
				ConfigValue: tc.val,
			}
			var resp validator.StringResponse
			v.ValidateString(t.Context(), req, &resp)
			if resp.Diagnostics.HasError() {
				t.Fatalf("expected no error for %v, got %v", tc.val, resp.Diagnostics)
			}
		})
	}

	invalidCases := []struct {
		name string
		val  string
	}{
		{name: "empty", val: ""},
		{name: "zero", val: "0s"},
		{name: "zero_minutes", val: "0m"},
		{name: "negative", val: "-5m"},
		{name: "invalid_unit", val: "10d"},
		{name: "garbage", val: "not-a-duration"},
	}

	for _, tc := range invalidCases {
		t.Run("invalid_"+tc.name, func(t *testing.T) {
			req := validator.StringRequest{
				Path:        path.Root("timeouts").AtName("create"),
				ConfigValue: types.StringValue(tc.val),
			}
			var resp validator.StringResponse
			v.ValidateString(t.Context(), req, &resp)
			if !resp.Diagnostics.HasError() {
				t.Fatalf("expected error for %q, got none", tc.val)
			}
		})
	}
}
