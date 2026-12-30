// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package helper

import (
	"testing"

	networksmodels "github.com/Zillaforge/cloud-sdk/models/vps/networks"
	"github.com/Zillaforge/terraform-provider-zillaforge/internal/vps/model"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestMapNetworkToResourceModel_FullPayload(t *testing.T) {
	t.Parallel()

	net := &networksmodels.Network{
		ID:          "net-123",
		Name:        "app-net",
		Description: "application network",
		CIDR:        "10.10.0.0/24",
		Gateway:     "10.10.0.1",
		RouterID:    "router-456",
		Status:      "ACTIVE",
	}

	var data model.NetworkResourceModel
	if err := MapNetworkToResourceModel(net, "net-123", &data); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if data.ID.ValueString() != "net-123" {
		t.Errorf("ID = %v, want net-123", data.ID)
	}
	if data.Name.ValueString() != "app-net" {
		t.Errorf("Name = %v, want app-net", data.Name)
	}
	if data.Description.ValueString() != "application network" {
		t.Errorf("Description = %v, want application network", data.Description)
	}
	if data.CIDR.ValueString() != "10.10.0.0/24" {
		t.Errorf("CIDR = %v, want 10.10.0.0/24", data.CIDR)
	}
	if data.Gateway.ValueString() != "10.10.0.1" {
		t.Errorf("Gateway = %v, want 10.10.0.1", data.Gateway)
	}
	if data.RouterID.ValueString() != "router-456" {
		t.Errorf("RouterID = %v, want router-456", data.RouterID)
	}
	if data.Status.ValueString() != "ACTIVE" {
		t.Errorf("Status = %v, want ACTIVE", data.Status)
	}
}

func TestMapNetworkToResourceModel_EmptyOptionalFieldsMapToNull(t *testing.T) {
	t.Parallel()

	net := &networksmodels.Network{
		ID:          "net-123",
		Name:        "minimal-net",
		Description: "",
		CIDR:        "10.20.0.0/24",
		Gateway:     "",
		RouterID:    "",
		Status:      "ACTIVE",
	}

	data := model.NetworkResourceModel{
		Description: types.StringValue("stale"),
		Gateway:     types.StringValue("10.20.0.1"),
		RouterID:    types.StringValue("stale-router"),
	}

	if err := MapNetworkToResourceModel(net, "", &data); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !data.Description.IsNull() {
		t.Errorf("expected Description null, got %v", data.Description)
	}
	if !data.Gateway.IsNull() {
		t.Errorf("expected Gateway null, got %v", data.Gateway)
	}
	if !data.RouterID.IsNull() {
		t.Errorf("expected RouterID null, got %v", data.RouterID)
	}
}

func TestMapNetworkToResourceModel_RejectsEmptyOrMismatchedID(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		net        *networksmodels.Network
		expectedID string
	}{
		{
			name:       "nil network on create",
			net:        nil,
			expectedID: "",
		},
		{
			name:       "nil network on read",
			net:        nil,
			expectedID: "net-123",
		},
		{
			name:       "empty ID on create",
			net:        &networksmodels.Network{Name: "n", CIDR: "10.0.0.0/24"},
			expectedID: "",
		},
		{
			name:       "empty ID on read",
			net:        &networksmodels.Network{Name: "n", CIDR: "10.0.0.0/24"},
			expectedID: "net-123",
		},
		{
			name:       "mismatched ID on read",
			net:        &networksmodels.Network{ID: "net-other", Name: "n", CIDR: "10.0.0.0/24"},
			expectedID: "net-123",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			original := model.NetworkResourceModel{
				ID:   types.StringValue("net-123"),
				Name: types.StringValue("keep-me"),
			}
			data := original

			err := MapNetworkToResourceModel(tt.net, tt.expectedID, &data)
			if err == nil {
				t.Fatalf("expected error, got nil")
			}
			if data != original {
				t.Fatalf("model was mutated on error: got %+v, want %+v", data, original)
			}
		})
	}
}

func TestBuildNetworkCreateRequest(t *testing.T) {
	t.Parallel()

	t.Run("all fields set", func(t *testing.T) {
		t.Parallel()

		data := &model.NetworkResourceModel{
			Name:        types.StringValue("app-net"),
			Description: types.StringValue("desc"),
			CIDR:        types.StringValue("10.10.0.0/24"),
			Gateway:     types.StringValue("10.10.0.1"),
			RouterID:    types.StringValue("should-not-be-sent"),
		}

		req := BuildNetworkCreateRequest(data)
		if req.Name != "app-net" || req.Description != "desc" || req.CIDR != "10.10.0.0/24" || req.Gateway != "10.10.0.1" {
			t.Fatalf("unexpected create request: %+v", req)
		}
		if req.RouterID != "" {
			t.Fatalf("expected RouterID to remain empty in create request, got %q", req.RouterID)
		}
	})

	t.Run("null and unknown fields omitted", func(t *testing.T) {
		t.Parallel()

		data := &model.NetworkResourceModel{
			Name:        types.StringValue("app-net"),
			Description: types.StringNull(),
			CIDR:        types.StringValue("10.10.0.0/24"),
			Gateway:     types.StringUnknown(),
			RouterID:    types.StringUnknown(),
		}

		req := BuildNetworkCreateRequest(data)
		if req.Name != "app-net" || req.CIDR != "10.10.0.0/24" {
			t.Fatalf("unexpected required fields: %+v", req)
		}
		if req.Description != "" || req.Gateway != "" || req.RouterID != "" {
			t.Fatalf("expected null/unknown optional fields to be empty, got %+v", req)
		}
	})
}

func TestBuildNetworkUpdateRequest(t *testing.T) {
	t.Parallel()

	t.Run("name and description set", func(t *testing.T) {
		t.Parallel()

		data := &model.NetworkResourceModel{
			Name:        types.StringValue("renamed"),
			Description: types.StringValue("new desc"),
		}

		req := BuildNetworkUpdateRequest(data)
		if req.Name != "renamed" || req.Description != "new desc" {
			t.Fatalf("unexpected update request: %+v", req)
		}
	})

	t.Run("null and unknown fields omitted", func(t *testing.T) {
		t.Parallel()

		data := &model.NetworkResourceModel{
			Name:        types.StringValue("renamed"),
			Description: types.StringUnknown(),
		}

		req := BuildNetworkUpdateRequest(data)
		if req.Name != "renamed" || req.Description != "" {
			t.Fatalf("unexpected update request with unknown description: %+v", req)
		}

		dataNull := &model.NetworkResourceModel{
			Name:        types.StringNull(),
			Description: types.StringNull(),
		}
		reqNull := BuildNetworkUpdateRequest(dataNull)
		if reqNull.Name != "" || reqNull.Description != "" {
			t.Fatalf("unexpected update request with null fields: %+v", reqNull)
		}
	})
}
