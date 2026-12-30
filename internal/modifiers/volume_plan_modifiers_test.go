// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package modifiers

import (
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestRejectVolumeTypeChangePlanModifier(t *testing.T) {
	mod := RejectVolumeTypeChangePlanModifier()

	t.Run("allows null prior state (create)", func(t *testing.T) {
		req := planmodifier.StringRequest{
			Path:       path.Root("type"),
			StateValue: types.StringNull(),
			PlanValue:  types.StringValue("SSD"),
		}
		var resp planmodifier.StringResponse
		mod.PlanModifyString(t.Context(), req, &resp)
		if resp.Diagnostics.HasError() {
			t.Fatalf("unexpected error: %v", resp.Diagnostics)
		}
	})

	t.Run("allows unknown plan value", func(t *testing.T) {
		req := planmodifier.StringRequest{
			Path:       path.Root("type"),
			StateValue: types.StringValue("SSD"),
			PlanValue:  types.StringUnknown(),
		}
		var resp planmodifier.StringResponse
		mod.PlanModifyString(t.Context(), req, &resp)
		if resp.Diagnostics.HasError() {
			t.Fatalf("unexpected error: %v", resp.Diagnostics)
		}
	})

	t.Run("allows unchanged type", func(t *testing.T) {
		req := planmodifier.StringRequest{
			Path:       path.Root("type"),
			StateValue: types.StringValue("SSD"),
			PlanValue:  types.StringValue("SSD"),
		}
		var resp planmodifier.StringResponse
		mod.PlanModifyString(t.Context(), req, &resp)
		if resp.Diagnostics.HasError() {
			t.Fatalf("unexpected error: %v", resp.Diagnostics)
		}
	})

	t.Run("rejects type change naming terraform taint and data loss without -replace", func(t *testing.T) {
		req := planmodifier.StringRequest{
			Path:       path.Root("type"),
			StateValue: types.StringValue("SSD"),
			PlanValue:  types.StringValue("HDD"),
		}
		var resp planmodifier.StringResponse
		mod.PlanModifyString(t.Context(), req, &resp)
		if !resp.Diagnostics.HasError() {
			t.Fatal("expected error diagnostic, got none")
		}
		detail := resp.Diagnostics.Errors()[0].Detail()
		if !strings.Contains(detail, "terraform taint") {
			t.Fatalf("diagnostic detail %q must mention 'terraform taint'", detail)
		}
		if !strings.Contains(strings.ToLower(detail), "data loss") && !strings.Contains(strings.ToLower(detail), "destroy") {
			t.Fatalf("diagnostic detail %q must mention data loss", detail)
		}
		if strings.Contains(detail, "-replace") {
			t.Fatalf("diagnostic detail %q must not mention '-replace'", detail)
		}
	})
}

func TestRejectVolumeSizeDecreasePlanModifier(t *testing.T) {
	mod := RejectVolumeSizeDecreasePlanModifier()

	t.Run("allows null prior state", func(t *testing.T) {
		req := planmodifier.Int64Request{
			Path:       path.Root("size"),
			StateValue: types.Int64Null(),
			PlanValue:  types.Int64Value(10),
		}
		var resp planmodifier.Int64Response
		mod.PlanModifyInt64(t.Context(), req, &resp)
		if resp.Diagnostics.HasError() {
			t.Fatalf("unexpected error: %v", resp.Diagnostics)
		}
	})

	t.Run("allows unknown plan value", func(t *testing.T) {
		req := planmodifier.Int64Request{
			Path:       path.Root("size"),
			StateValue: types.Int64Value(20),
			PlanValue:  types.Int64Unknown(),
		}
		var resp planmodifier.Int64Response
		mod.PlanModifyInt64(t.Context(), req, &resp)
		if resp.Diagnostics.HasError() {
			t.Fatalf("unexpected error: %v", resp.Diagnostics)
		}
	})

	t.Run("allows equal or larger size", func(t *testing.T) {
		for _, planned := range []int64{20, 50} {
			req := planmodifier.Int64Request{
				Path:       path.Root("size"),
				StateValue: types.Int64Value(20),
				PlanValue:  types.Int64Value(planned),
			}
			var resp planmodifier.Int64Response
			mod.PlanModifyInt64(t.Context(), req, &resp)
			if resp.Diagnostics.HasError() {
				t.Fatalf("planned=%d: unexpected error: %v", planned, resp.Diagnostics)
			}
		}
	})

	t.Run("rejects smaller size showing both sizes", func(t *testing.T) {
		req := planmodifier.Int64Request{
			Path:       path.Root("size"),
			StateValue: types.Int64Value(50),
			PlanValue:  types.Int64Value(20),
		}
		var resp planmodifier.Int64Response
		mod.PlanModifyInt64(t.Context(), req, &resp)
		if !resp.Diagnostics.HasError() {
			t.Fatal("expected error diagnostic, got none")
		}
		detail := resp.Diagnostics.Errors()[0].Detail()
		if !strings.Contains(detail, "50") || !strings.Contains(detail, "20") {
			t.Fatalf("diagnostic detail %q must show both sizes (50 and 20)", detail)
		}
	})
}

func TestRejectVolumeDescriptionClearPlanModifier(t *testing.T) {
	mod := RejectVolumeDescriptionClearPlanModifier()

	t.Run("allows null prior state", func(t *testing.T) {
		req := planmodifier.StringRequest{
			Path:       path.Root("description"),
			StateValue: types.StringNull(),
			PlanValue:  types.StringNull(),
		}
		var resp planmodifier.StringResponse
		mod.PlanModifyString(t.Context(), req, &resp)
		if resp.Diagnostics.HasError() {
			t.Fatalf("unexpected error: %v", resp.Diagnostics)
		}
	})

	t.Run("allows unknown plan value", func(t *testing.T) {
		req := planmodifier.StringRequest{
			Path:       path.Root("description"),
			StateValue: types.StringValue("old"),
			PlanValue:  types.StringUnknown(),
		}
		var resp planmodifier.StringResponse
		mod.PlanModifyString(t.Context(), req, &resp)
		if resp.Diagnostics.HasError() {
			t.Fatalf("unexpected error: %v", resp.Diagnostics)
		}
	})

	t.Run("allows non-empty description update", func(t *testing.T) {
		req := planmodifier.StringRequest{
			Path:       path.Root("description"),
			StateValue: types.StringValue("old"),
			PlanValue:  types.StringValue("new"),
		}
		var resp planmodifier.StringResponse
		mod.PlanModifyString(t.Context(), req, &resp)
		if resp.Diagnostics.HasError() {
			t.Fatalf("unexpected error: %v", resp.Diagnostics)
		}
	})

	t.Run("rejects clearing previously set description to null", func(t *testing.T) {
		req := planmodifier.StringRequest{
			Path:       path.Root("description"),
			StateValue: types.StringValue("existing"),
			PlanValue:  types.StringNull(),
		}
		var resp planmodifier.StringResponse
		mod.PlanModifyString(t.Context(), req, &resp)
		if !resp.Diagnostics.HasError() {
			t.Fatal("expected error diagnostic, got none")
		}
	})
}
