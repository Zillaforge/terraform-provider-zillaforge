// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"fmt"
	"os"
	"sort"
	"testing"

	cloudsdk "github.com/Zillaforge/cloud-sdk"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/echoprovider"
)

// TestAccProtoV6ProviderFactories is used to instantiate a provider during acceptance testing.
// The factory function is called for each Terraform CLI command to create a provider
// server that the CLI can connect to and interact with.
// This is exported for use in other test packages (e.g., vps_test).
var TestAccProtoV6ProviderFactories = map[string]func() (tfprotov6.ProviderServer, error){
	"zillaforge": providerserver.NewProtocol6WithError(New("test")()),
}

// TestAccProtoV6ProviderFactoriesWithEcho includes the echo provider alongside the scaffolding provider.
// It allows for testing assertions on data returned by an ephemeral resource during Open.
// The echoprovider is used to arrange tests by echoing ephemeral data into the Terraform state.
// This lets the data be referenced in test assertions with state checks.
// This is exported for use in other test packages (e.g., scaffolding_test).
var TestAccProtoV6ProviderFactoriesWithEcho = map[string]func() (tfprotov6.ProviderServer, error){
	"zillaforge": providerserver.NewProtocol6WithError(New("test")()),
	"echo":       echoprovider.NewProviderServer(),
}

// TestAccPreCheck runs auth and project connectivity pre-check validation before acceptance tests.
// This is exported as an alias to TestAccPreCheckWithRequirements(t) for auth-only tests.
func TestAccPreCheck(t *testing.T) {
	t.Helper()
	TestAccPreCheckWithRequirements(t)
}

// NewTestAccProjectClient initializes an SDK ProjectClient using the same
// environment variables as the provider configuration.
func NewTestAccProjectClient(ctx context.Context) (*cloudsdk.ProjectClient, error) {
	region := os.Getenv("ZILLAFORGE_REGION")
	if region == "" {
		region = "legacy"
	}
	apiEndpoint, identityEndpoint, err := resolveEndpoints(
		region,
		os.Getenv("ZILLAFORGE_API_ENDPOINT"),
		os.Getenv("ZILLAFORGE_IDENTITY_ENDPOINT"),
	)
	if err != nil {
		return nil, err
	}
	apiKey := os.Getenv("ZILLAFORGE_API_KEY")
	if apiKey == "" {
		return nil, fmt.Errorf("ZILLAFORGE_API_KEY is not set")
	}
	projectIDOrCode := os.Getenv("ZILLAFORGE_PROJECT_ID")
	if projectIDOrCode == "" {
		projectIDOrCode = os.Getenv("ZILLAFORGE_PROJECT_SYS_CODE")
	}
	if projectIDOrCode == "" {
		return nil, fmt.Errorf("ZILLAFORGE_PROJECT_ID or ZILLAFORGE_PROJECT_SYS_CODE must be set")
	}
	sdkClient, err := cloudsdk.NewWithIdentityURL(apiEndpoint, identityEndpoint, apiKey)
	if err != nil {
		return nil, err
	}
	return sdkClient.Project(ctx, projectIDOrCode)
}

// TestAccProjectClient constructs a live SDK ProjectClient using the same environment variables
// and regional endpoint resolution as the provider and acceptance precheck.
func TestAccProjectClient(t *testing.T) *cloudsdk.ProjectClient {
	t.Helper()

	proj, err := NewTestAccProjectClient(t.Context())
	if err != nil {
		t.Fatalf("create acceptance project client: %v", err)
	}
	return proj
}

// TestAccFirstVolumeType returns the deterministic first available volume type in the acceptance project.
func TestAccFirstVolumeType(t *testing.T) string {
	t.Helper()

	proj := TestAccProjectClient(t)
	volTypes, err := proj.VPS().VolumeTypes().List(t.Context())
	if err != nil {
		t.Fatalf("list volume types: %v", err)
	}
	sorted := make([]string, 0, len(volTypes))
	for _, vt := range volTypes {
		if vt != "" {
			sorted = append(sorted, vt)
		}
	}
	sort.Strings(sorted)
	if len(sorted) == 0 {
		t.Fatal("no volume types available in acceptance project")
	}
	return sorted[0]
}
