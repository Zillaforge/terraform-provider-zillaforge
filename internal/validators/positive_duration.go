// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package validators

import (
	"context"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

var _ validator.String = &positiveDurationValidator{}

type positiveDurationValidator struct{}

// PositiveDurationValidator validates that a string is a valid positive Go duration (e.g., "10m", "30s").
func PositiveDurationValidator() validator.String {
	return &positiveDurationValidator{}
}

func (v *positiveDurationValidator) Description(_ context.Context) string {
	return "value must be a positive Go duration string (e.g., \"30s\", \"10m\", \"1h\")"
}

func (v *positiveDurationValidator) MarkdownDescription(_ context.Context) string {
	return "value must be a positive Go duration string (e.g., `\"30s\"`, `\"10m\"`, `\"1h\"`)"
}

func (v *positiveDurationValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsUnknown() || req.ConfigValue.IsNull() {
		return
	}

	raw := req.ConfigValue.ValueString()
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		resp.Diagnostics.AddAttributeError(
			req.Path,
			"Invalid Duration",
			fmt.Sprintf("The value %q is not a valid positive duration. Expected a Go duration greater than zero (e.g., \"30s\", \"10m\", \"1h\").", raw),
		)
	}
}
