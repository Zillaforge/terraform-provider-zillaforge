// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package resource

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	servermodels "github.com/Zillaforge/cloud-sdk/models/vps/servers"
	serversdk "github.com/Zillaforge/cloud-sdk/modules/vps/servers"
	"github.com/Zillaforge/terraform-provider-zillaforge/internal/vps/helper"
	resourcemodels "github.com/Zillaforge/terraform-provider-zillaforge/internal/vps/model"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

type stubPrivateState struct {
	data    map[string][]byte
	getErr  diag.Diagnostics
	setErr  diag.Diagnostics
	setKeys []string
}

func newStubPrivateState() *stubPrivateState {
	return &stubPrivateState{
		data: make(map[string][]byte),
	}
}

func (s *stubPrivateState) GetKey(_ context.Context, key string) ([]byte, diag.Diagnostics) {
	if s.getErr.HasError() {
		return nil, s.getErr
	}
	return s.data[key], nil
}

func (s *stubPrivateState) SetKey(_ context.Context, key string, value []byte) diag.Diagnostics {
	s.setKeys = append(s.setKeys, key)
	if s.setErr.HasError() {
		return s.setErr
	}
	if len(value) == 0 {
		delete(s.data, key)
	} else {
		s.data[key] = append([]byte(nil), value...)
	}
	return nil
}

func TestPendingInlineFIPHelpers(t *testing.T) {
	ctx := t.Context()

	t.Run("JSON round-trip deduplicates and sorts deterministically", func(t *testing.T) {
		priv := newStubPrivateState()
		input := map[string][]string{
			"net-2": {"fip-c", "fip-a", "fip-c", ""},
			"net-1": {"fip-b"},
			"net-3": {""},
		}
		if diags := savePendingInlineFIPIDs(ctx, priv, input); diags.HasError() {
			t.Fatalf("savePendingInlineFIPIDs unexpected error: %v", diags)
		}

		got, diags := loadPendingInlineFIPIDs(ctx, priv)
		if diags.HasError() {
			t.Fatalf("loadPendingInlineFIPIDs unexpected error: %v", diags)
		}
		want := map[string][]string{
			"net-1": {"fip-b"},
			"net-2": {"fip-a", "fip-c"},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("round-trip = %#v, want %#v", got, want)
		}

		flat := flattenPendingInlineFIPIDs(got)
		wantFlat := []string{"fip-a", "fip-b", "fip-c"}
		if !reflect.DeepEqual(flat, wantFlat) {
			t.Fatalf("flatten = %#v, want %#v", flat, wantFlat)
		}
	})

	t.Run("empty and missing keys", func(t *testing.T) {
		priv := newStubPrivateState()
		got, diags := loadPendingInlineFIPIDs(ctx, priv)
		if diags.HasError() || len(got) != 0 {
			t.Fatalf("missing key: got=%#v diags=%v, want empty map without error", got, diags)
		}

		if diags := savePendingInlineFIPIDs(ctx, priv, map[string][]string{"net-1": {"fip-1"}}); diags.HasError() {
			t.Fatalf("save failed: %v", diags)
		}
		if diags := savePendingInlineFIPIDs(ctx, priv, map[string][]string{}); diags.HasError() {
			t.Fatalf("save empty failed: %v", diags)
		}
		if _, exists := priv.data[pendingInlineFIPIDsPrivateKey]; exists {
			t.Fatal("expected empty save to delete private key")
		}

		gotNil, nilDiags := loadPendingInlineFIPIDs(ctx, nil)
		if nilDiags.HasError() || len(gotNil) != 0 {
			t.Fatalf("nil getter: got=%#v diags=%v", gotNil, nilDiags)
		}
		if d := savePendingInlineFIPIDs(ctx, nil, map[string][]string{"net-1": {"fip-1"}}); d.HasError() {
			t.Fatalf("nil setter returned error: %v", d)
		}
	})

	t.Run("legacy flat-array JSON compatibility", func(t *testing.T) {
		priv := newStubPrivateState()
		priv.data[pendingInlineFIPIDsPrivateKey] = []byte(`["fip-2","fip-1","fip-2",""]`)

		got, diags := loadPendingInlineFIPIDs(ctx, priv)
		if diags.HasError() {
			t.Fatalf("load flat array unexpected error: %v", diags)
		}
		want := map[string][]string{
			legacyPendingInlineFIPWildcardKey: {"fip-1", "fip-2"},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("flat array load = %#v, want %#v", got, want)
		}
		if flat := flattenPendingInlineFIPIDs(got); !reflect.DeepEqual(flat, []string{"fip-1", "fip-2"}) {
			t.Fatalf("flatten flat array = %#v", flat)
		}
	})

	t.Run("malformed JSON is ignored without error", func(t *testing.T) {
		priv := newStubPrivateState()
		priv.data[pendingInlineFIPIDsPrivateKey] = []byte(`{not-json`)

		got, diags := loadPendingInlineFIPIDs(ctx, priv)
		if diags.HasError() || len(got) != 0 {
			t.Fatalf("malformed JSON: got=%#v diags=%v", got, diags)
		}
	})

	t.Run("extractPlannedInlineFIPs and extractStateInlineFIPs", func(t *testing.T) {
		attachments := []resourcemodels.NetworkAttachmentModel{
			{NetworkID: types.StringValue("net-1"), FloatingIPID: types.StringValue("fip-1")},
			{NetworkID: types.StringValue("net-2"), FloatingIPID: types.StringNull()},
			{NetworkID: types.StringValue("net-3"), FloatingIPID: types.StringUnknown()},
			{NetworkID: types.StringValue("net-4"), FloatingIPID: types.StringValue("")},
			{NetworkID: types.StringValue("net-5"), FloatingIPID: types.StringValue("fip-5")},
		}
		got := extractPlannedInlineFIPs(attachments)
		want := map[string][]string{
			"net-1": {"fip-1"},
			"net-5": {"fip-5"},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("extractPlannedInlineFIPs = %#v, want %#v", got, want)
		}

		attrTypes := helper.NetworkAttachmentAttrTypes()
		obj1, d1 := types.ObjectValue(attrTypes, map[string]attr.Value{
			"network_id":         types.StringValue("net-1"),
			"ip_address":         types.StringNull(),
			"primary":            types.BoolValue(true),
			"security_group_ids": types.ListNull(types.StringType),
			"floating_ip_id":     types.StringValue("fip-1"),
			"floating_ip":        types.StringNull(),
		})
		obj2, d2 := types.ObjectValue(attrTypes, map[string]attr.Value{
			"network_id":         types.StringValue("net-2"),
			"ip_address":         types.StringNull(),
			"primary":            types.BoolValue(false),
			"security_group_ids": types.ListNull(types.StringType),
			"floating_ip_id":     types.StringNull(),
			"floating_ip":        types.StringNull(),
		})
		if d1.HasError() || d2.HasError() {
			t.Fatalf("unexpected object diags: %v %v", d1, d2)
		}
		listVal, d3 := types.ListValue(types.ObjectType{AttrTypes: attrTypes}, []attr.Value{obj1, obj2})
		if d3.HasError() {
			t.Fatalf("unexpected list diags: %v", d3)
		}
		stateGot, stateDiags := extractStateInlineFIPs(ctx, listVal)
		if stateDiags.HasError() {
			t.Fatalf("extractStateInlineFIPs error: %v", stateDiags)
		}
		if !reflect.DeepEqual(stateGot, map[string][]string{"net-1": {"fip-1"}}) {
			t.Fatalf("extractStateInlineFIPs = %#v", stateGot)
		}

		nullGot, nullDiags := extractStateInlineFIPs(ctx, types.ListNull(types.ObjectType{AttrTypes: attrTypes}))
		if nullDiags.HasError() || len(nullGot) != 0 {
			t.Fatalf("null list extract: got=%#v diags=%v", nullGot, nullDiags)
		}
	})

	t.Run("additive merge preserves existing candidates and reports changed", func(t *testing.T) {
		base := map[string][]string{
			"net-1": {"fip-1"},
		}
		merged, changed := mergePendingInlineFIPs(base, map[string][]string{
			"net-1": {"fip-1"},
		})
		if changed {
			t.Fatal("expected identical merge to report changed=false")
		}
		if !reflect.DeepEqual(merged, map[string][]string{"net-1": {"fip-1"}}) {
			t.Fatalf("identical merge = %#v", merged)
		}

		merged2, changed2 := mergePendingInlineFIPs(base, map[string][]string{
			"net-1": {"fip-2"},
			"net-2": {"fip-3"},
		})
		if !changed2 {
			t.Fatal("expected additive merge with new FIPs to report changed=true")
		}
		want2 := map[string][]string{
			"net-1": {"fip-1", "fip-2"},
			"net-2": {"fip-3"},
		}
		if !reflect.DeepEqual(merged2, want2) {
			t.Fatalf("additive merge = %#v, want %#v", merged2, want2)
		}
		// Ensure base was not mutated.
		if !reflect.DeepEqual(base, map[string][]string{"net-1": {"fip-1"}}) {
			t.Fatalf("base mutated: %#v", base)
		}
	})
}

func TestIsValidServerResponse(t *testing.T) {
	tests := []struct {
		name       string
		res        *serversdk.ServerResource
		expectedID string
		want       bool
	}{
		{
			name:       "nil resource rejected",
			res:        nil,
			expectedID: "",
			want:       false,
		},
		{
			name:       "nil Server field rejected",
			res:        &serversdk.ServerResource{Server: nil},
			expectedID: "",
			want:       false,
		},
		{
			name:       "empty JSON object with empty ID rejected when expectedID empty",
			res:        &serversdk.ServerResource{Server: &servermodels.Server{}},
			expectedID: "",
			want:       false,
		},
		{
			name:       "empty JSON object with empty ID rejected when expectedID set",
			res:        &serversdk.ServerResource{Server: &servermodels.Server{}},
			expectedID: "srv-1",
			want:       false,
		},
		{
			name:       "valid ID accepted when expectedID empty",
			res:        &serversdk.ServerResource{Server: &servermodels.Server{ID: "srv-1"}},
			expectedID: "",
			want:       true,
		},
		{
			name:       "matching expectedID accepted",
			res:        &serversdk.ServerResource{Server: &servermodels.Server{ID: "srv-1"}},
			expectedID: "srv-1",
			want:       true,
		},
		{
			name:       "mismatched expectedID rejected",
			res:        &serversdk.ServerResource{Server: &servermodels.Server{ID: "srv-other"}},
			expectedID: "srv-1",
			want:       false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := isValidServerResponse(tc.res, tc.expectedID); got != tc.want {
				t.Fatalf("isValidServerResponse(%+v, %q) = %v, want %v", tc.res, tc.expectedID, got, tc.want)
			}
		})
	}
}

type stubStateSetter struct {
	called bool
	saved  *resourcemodels.ServerResourceModel
	err    diag.Diagnostics
}

func (s *stubStateSetter) Set(_ context.Context, val any) diag.Diagnostics {
	s.called = true
	if m, ok := val.(*resourcemodels.ServerResourceModel); ok && m != nil {
		cp := *m
		s.saved = &cp
	}
	return s.err
}

func TestServerResource_PersistPartialCreatedServerState(t *testing.T) {
	ctx := t.Context()

	emptySGList, d := types.ListValue(types.StringType, []attr.Value{})
	if d.HasError() {
		t.Fatalf("unexpected list diag: %v", d)
	}
	planAttachments := []resourcemodels.NetworkAttachmentModel{
		{
			NetworkID:        types.StringValue("net-1"),
			IPAddress:        types.StringUnknown(),
			Primary:          types.BoolValue(true),
			SecurityGroupIDs: emptySGList,
			FloatingIPID:     types.StringValue("fip-1"),
			FloatingIP:       types.StringUnknown(),
		},
	}
	plannedList, d := helper.BuildPlannedNetworkAttachments(ctx, planAttachments)
	if d.HasError() {
		t.Fatalf("unexpected planned list diag: %v", d)
	}
	timeoutsNull := types.ObjectNull(map[string]attr.Type{
		"create": types.StringType,
		"update": types.StringType,
		"delete": types.StringType,
	})
	plan := resourcemodels.ServerResourceModel{
		Name:              types.StringValue("vm-partial"),
		FlavorID:          types.StringValue("flv-1"),
		ImageID:           types.StringValue("img-1"),
		NetworkAttachment: plannedList,
		Keypair:           types.StringValue("kp-1"),
		Password:          types.StringValue("secret"),
		UserData:          types.StringValue("#cloud-config"),
		WaitForActive:     types.BoolValue(true),
		WaitForDeleted:    types.BoolValue(true),
		Timeouts:          timeoutsNull,
	}
	serverRes := &serversdk.ServerResource{
		Server: &servermodels.Server{
			ID:        "srv-partial-1",
			Name:      "vm-partial",
			Status:    servermodels.ServerStatusError,
			FlavorID:  "flv-1",
			ImageID:   "img-1",
			CreatedAt: "2026-01-01T00:00:00Z",
		},
	}

	t.Run("persists state and coexisting private keys", func(t *testing.T) {
		stateOut := &stubStateSetter{}
		privOut := newStubPrivateState()

		diags := persistPartialCreatedServerState(ctx, serverRes, plan, planAttachments, stateOut, privOut)
		if diags.HasError() {
			t.Fatalf("unexpected diags: %v", diags)
		}
		if !stateOut.called || stateOut.saved == nil {
			t.Fatal("expected stateOut.Set to be called")
		}
		if stateOut.saved.ID.ValueString() != "srv-partial-1" || stateOut.saved.Status.ValueString() != "ERROR" {
			t.Fatalf("unexpected saved state: id=%q status=%q", stateOut.saved.ID.ValueString(), stateOut.saved.Status.ValueString())
		}
		if stateOut.saved.Password.ValueString() != "secret" || stateOut.saved.UserData.ValueString() != "#cloud-config" || stateOut.saved.Keypair.ValueString() != "kp-1" {
			t.Fatalf("expected write-only/plan fields preserved, got %+v", stateOut.saved)
		}

		// Verify default_security_group_ids and pending_inline_fip_ids coexist.
		var gotSGs map[string]defaultSGState
		if err := json.Unmarshal(privOut.data[defaultSecurityGroupIDsPrivateKey], &gotSGs); err != nil {
			t.Fatalf("failed to unmarshal default SGs: %v", err)
		}
		if !gotSGs["net-1"].Pending {
			t.Fatalf("expected net-1 default SG pending=true, got %+v", gotSGs)
		}
		gotFIPs, fipDiags := loadPendingInlineFIPIDs(ctx, privOut)
		if fipDiags.HasError() {
			t.Fatalf("loadPendingInlineFIPIDs error: %v", fipDiags)
		}
		if !reflect.DeepEqual(gotFIPs, map[string][]string{"net-1": {"fip-1"}}) {
			t.Fatalf("pending FIPs = %#v, want net-1:[fip-1]", gotFIPs)
		}
	})

	t.Run("U5 stub stateSetter error surfaces diagnostic", func(t *testing.T) {
		var setErr diag.Diagnostics
		setErr.AddError("Mock State Set Failure", "injected state write error")
		stateOut := &stubStateSetter{err: setErr}
		privOut := newStubPrivateState()

		diags := persistPartialCreatedServerState(ctx, serverRes, plan, planAttachments, stateOut, privOut)
		if !diags.HasError() {
			t.Fatal("expected error diagnostic from stub stateSetter")
		}
		if !stateOut.called {
			t.Fatal("expected stateOut.Set to be called")
		}
		found := false
		for _, d := range diags.Errors() {
			if d.Summary() == "Mock State Set Failure" {
				found = true
			}
		}
		if !found {
			t.Fatalf("expected Mock State Set Failure in diags, got: %v", diags)
		}
	})

	t.Run("U5 real tfsdk.State.Set failure against incompatible schema surfaces diagnostic", func(t *testing.T) {
		incompatibleSchema := schema.Schema{
			Attributes: map[string]schema.Attribute{
				"id": schema.Int64Attribute{Computed: true},
			},
		}
		tfState := tfsdk.State{
			Schema: incompatibleSchema,
			Raw:    tftypes.NewValue(incompatibleSchema.Type().TerraformType(ctx), nil),
		}
		privOut := newStubPrivateState()

		diags := persistPartialCreatedServerState(ctx, serverRes, plan, planAttachments, &tfState, privOut)
		if !diags.HasError() {
			t.Fatal("expected error diagnostic from incompatible tfsdk.State.Set")
		}
	})

	t.Run("invalid server payload returns diagnostic without calling Set", func(t *testing.T) {
		stateOut := &stubStateSetter{}
		privOut := newStubPrivateState()

		diags := persistPartialCreatedServerState(ctx, &serversdk.ServerResource{Server: &servermodels.Server{}}, plan, planAttachments, stateOut, privOut)
		if !diags.HasError() {
			t.Fatal("expected error diagnostic for empty server ID")
		}
		if stateOut.called {
			t.Fatal("expected stateOut.Set not to be called for invalid server payload")
		}
	})
}

func TestResolveAttachmentPrimary(t *testing.T) {
	t.Run("omitted primary defaults first attachment to true and others to false", func(t *testing.T) {
		attachments := []resourcemodels.NetworkAttachmentModel{
			{NetworkID: types.StringValue("net-1"), Primary: types.BoolUnknown()},
			{NetworkID: types.StringValue("net-2"), Primary: types.BoolNull()},
		}
		hasExplicit := hasExplicitPrimaryAttachment(attachments)
		if hasExplicit {
			t.Fatal("expected hasExplicitPrimaryAttachment=false when all primary fields are unset")
		}
		if got := resolveAttachmentPrimary(attachments[0], 0, hasExplicit); !got.ValueBool() {
			t.Fatalf("idx 0 primary = %v, want true", got)
		}
		if got := resolveAttachmentPrimary(attachments[1], 1, hasExplicit); got.ValueBool() {
			t.Fatalf("idx 1 primary = %v, want false", got)
		}
	})

	t.Run("explicit primary on second attachment keeps first attachment false", func(t *testing.T) {
		attachments := []resourcemodels.NetworkAttachmentModel{
			{NetworkID: types.StringValue("net-1"), Primary: types.BoolUnknown()},
			{NetworkID: types.StringValue("net-2"), Primary: types.BoolValue(true)},
		}
		hasExplicit := hasExplicitPrimaryAttachment(attachments)
		if !hasExplicit {
			t.Fatal("expected hasExplicitPrimaryAttachment=true")
		}
		if got := resolveAttachmentPrimary(attachments[0], 0, hasExplicit); got.ValueBool() {
			t.Fatalf("idx 0 primary = %v, want false", got)
		}
		if got := resolveAttachmentPrimary(attachments[1], 1, hasExplicit); !got.ValueBool() {
			t.Fatalf("idx 1 primary = %v, want true", got)
		}
	})

	t.Run("explicit false on first attachment is preserved", func(t *testing.T) {
		attachments := []resourcemodels.NetworkAttachmentModel{
			{NetworkID: types.StringValue("net-1"), Primary: types.BoolValue(false)},
		}
		hasExplicit := hasExplicitPrimaryAttachment(attachments)
		if hasExplicit {
			t.Fatal("expected hasExplicitPrimaryAttachment=false")
		}
		if got := resolveAttachmentPrimary(attachments[0], 0, hasExplicit); got.ValueBool() {
			t.Fatalf("idx 0 primary = %v, want false", got)
		}
	})
}
