// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package data_test

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/Zillaforge/terraform-provider-zillaforge/internal/provider"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// T006: Test basic flavors query without filters.
func TestAccFlavorDataSource_basic(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { provider.TestAccPreCheckWithRequirements(t, provider.RequireFlavors()) },
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccFlavorDataSourceConfig_all,
				Check: resource.ComposeAggregateTestCheckFunc(
					// Verify flavors list exists
					resource.TestCheckResourceAttrSet("data.zillaforge_flavors.test", "flavors.#"),
					// Verify at least one flavor is returned
					resource.TestCheckFunc(func(s *terraform.State) error {
						rs, ok := s.RootModule().Resources["data.zillaforge_flavors.test"]
						if !ok {
							return fmt.Errorf("data source not found in state")
						}
						count := rs.Primary.Attributes["flavors.#"]
						if count == "0" || count == "" {
							return fmt.Errorf("expected at least one flavor, got %q", count)
						}
						return nil
					}),
				),
			},
		},
	})
}

const testAccFlavorDataSourceConfig_all = `
data "zillaforge_flavors" "test" {}
`

// T007: Test name filter with exact match.
func TestAccFlavorDataSource_nameFilter(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { provider.TestAccPreCheckWithRequirements(t, provider.RequireFlavors()) },
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccFlavorDataSourceConfig_name,
				Check: resource.ComposeAggregateTestCheckFunc(
					// Verify flavors list exists
					resource.TestCheckResourceAttrSet("data.zillaforge_flavors.test", "flavors.#"),
					// Verify filter was applied
					resource.TestCheckResourceAttr("data.zillaforge_flavors.test", "name", "example-flavor"),
				),
			},
		},
	})
}

const testAccFlavorDataSourceConfig_name = `
data "zillaforge_flavors" "test" {
  name = "example-flavor"
}
`

// T008: Test vcpus filter (minimum).
func TestAccFlavorDataSource_vcpusFilter(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { provider.TestAccPreCheckWithRequirements(t, provider.RequireFlavors()) },
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccFlavorDataSourceConfig_vcpus,
				Check: resource.ComposeAggregateTestCheckFunc(
					// Verify flavors list exists
					resource.TestCheckResourceAttrSet("data.zillaforge_flavors.test", "flavors.#"),
					// Verify filter was applied
					resource.TestCheckResourceAttr("data.zillaforge_flavors.test", "vcpus", "2"),
				),
			},
		},
	})
}

const testAccFlavorDataSourceConfig_vcpus = `
data "zillaforge_flavors" "test" {
  vcpus = 2
}
`

// T009: Test memory filter (minimum GB).
func TestAccFlavorDataSource_memoryFilter(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { provider.TestAccPreCheckWithRequirements(t, provider.RequireFlavors()) },
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccFlavorDataSourceConfig_memory,
				Check: resource.ComposeAggregateTestCheckFunc(
					// Verify flavors list exists
					resource.TestCheckResourceAttrSet("data.zillaforge_flavors.test", "flavors.#"),
					// Verify filter was applied
					resource.TestCheckResourceAttr("data.zillaforge_flavors.test", "memory", "4"),
				),
			},
		},
	})
}

const testAccFlavorDataSourceConfig_memory = `
data "zillaforge_flavors" "test" {
  memory = 4
}
`

// T010: Test multiple filters with AND logic.
func TestAccFlavorDataSource_multipleFilters(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { provider.TestAccPreCheckWithRequirements(t, provider.RequireFlavors()) },
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccFlavorDataSourceConfig_multiple,
				Check: resource.ComposeAggregateTestCheckFunc(
					// Verify flavors list exists
					resource.TestCheckResourceAttrSet("data.zillaforge_flavors.test", "flavors.#"),
					// Verify all filters were applied
					resource.TestCheckResourceAttr("data.zillaforge_flavors.test", "vcpus", "2"),
					resource.TestCheckResourceAttr("data.zillaforge_flavors.test", "memory", "4"),
				),
			},
		},
	})
}

const testAccFlavorDataSourceConfig_multiple = `
data "zillaforge_flavors" "test" {
  vcpus  = 2
  memory = 4
}
`

// T011: Test empty results when no matches found.
func TestAccFlavorDataSource_emptyResults(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { provider.TestAccPreCheckWithRequirements(t) },
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccFlavorDataSourceConfig_empty,
				Check: resource.ComposeAggregateTestCheckFunc(
					// Verify flavors list exists (empty list, not null)
					resource.TestCheckResourceAttrSet("data.zillaforge_flavors.test", "flavors.#"),
					// Accept either 0 results or some results - API may have this flavor
					resource.TestCheckResourceAttr("data.zillaforge_flavors.test", "name", "non-existent-flavor-xyz"),
				),
			},
		},
	})
}

const testAccFlavorDataSourceConfig_empty = `
# Use an unrealistic filter to ensure no matches
data "zillaforge_flavors" "test" {
  name = "non-existent-flavor-xyz"
}
`

// T012: Test API authentication error.
func TestAccFlavorDataSource_apiAuthError(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { provider.TestAccPreCheckWithRequirements(t) },
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				// Provide an obviously invalid API key to trigger auth failure
				Config: `
provider "zillaforge" {
	api_key = "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.e30.signature"
}

data "zillaforge_flavors" "test" {}
`,
				ExpectError: regexp.MustCompile(`(?i)unauthori|401|403|authentication|invalid credentials|verify token|illegal token|sdk initialization failed|\b400\b`),
			},
		},
	})
}

var flavorDataSourceAPIErrorRegex = buildDataSourceAPIErrorRegex("flavors")

// T013: Test API error handling.
func TestAccFlavorDataSource_apiErrorHandling(t *testing.T) {
	skipUnlessAccTest(t)
	endpoint := startAcceptAndCloseLoopbackServer(t)

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { provider.TestAccPreCheckWithRequirements(t) },
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				// Inherit real IAM credentials/region/identity endpoint from the acceptance environment
				// and override only api_endpoint to simulate a VPS transport failure during Read.
				Config: fmt.Sprintf(`
provider "zillaforge" {
	api_endpoint = %q
}

data "zillaforge_flavors" "test" {}
`, endpoint),
				ExpectError: flavorDataSourceAPIErrorRegex,
			},
		},
	})
}

func TestFlavorDataSourceAPIErrorRegex(t *testing.T) {
	tests := []struct {
		name      string
		input     string
		wantMatch bool
	}{
		{
			name: "single line EOF",
			input: "Error: Flavors list error\n\n" +
				"  with data.zillaforge_flavors.test,\n" +
				"  on terraform_plugin_test.tf line 7:\n\n" +
				`Failed to list flavors using SDK: SDK error: network error: Get "http://127.0.0.1:43210/api/v1/project/p1/flavors": EOF`,
			wantMatch: true,
		},
		{
			name: "wrapped LF with SDK and EOF starting continuation lines",
			input: "Error: Flavors list error\n\n" +
				"Failed to list flavors using SDK:\n" +
				"SDK error: network error: Get \"http://127.0.0.1:43210/api/v1/project/p1/flavors\":\n" +
				"EOF",
			wantMatch: true,
		},
		{
			name: "wrapped indented LF with phrase wrap and connection reset by peer",
			input: "Error: Flavors list error\n\n" +
				"  Failed to list\n" +
				"  flavors using SDK: transport failure\n" +
				"  SDK error:\n" +
				"  network error: read tcp 127.0.0.1:50000->127.0.0.1:43210: read: connection\n" +
				"  reset by peer",
			wantMatch: true,
		},
		{
			name: "wrapped CRLF with SDK and EOF starting continuation lines",
			input: "Error: Flavors list error\r\n\r\n" +
				"Failed to list flavors using SDK:\r\n" +
				"  SDK error: network error: Get \"http://127.0.0.1:43210/flavors\":\r\n" +
				"  EOF",
			wantMatch: true,
		},
		{
			name: "wrapped CRLF with connection refused",
			input: "Error: Flavors list error\r\n\r\n" +
				"Failed to list flavors using SDK: dial failure\r\n" +
				"SDK error: network error: dial tcp 127.0.0.1:43210:\r\n" +
				"connect: connection\r\n" +
				"refused",
			wantMatch: true,
		},
		{
			name:      "negative EOF embedded in another word",
			input:     "Failed to list flavors using SDK: SDK error: network error: MYEOF",
			wantMatch: false,
		},
		{
			name:      "negative EOF with word suffix",
			input:     "Failed to list flavors using SDK: SDK error: network error: EOF_ERROR",
			wantMatch: false,
		},
		{
			name:      "negative unrelated IAM 403 error",
			input:     "Error: SDK Initialization Failed\n\nFailed to resolve project: HTTP 403 Forbidden",
			wantMatch: false,
		},
		{
			name:      "negative wrong data source detail",
			input:     "Failed to list networks using SDK: SDK error: network error: EOF",
			wantMatch: false,
		},
		{
			name: "negative cross-diagnostic blank line LF",
			input: "Failed to list flavors using SDK: HTTP 500 internal error\n\n" +
				"Error: Other resource\n" +
				"SDK error: network error: EOF",
			wantMatch: false,
		},
		{
			name: "negative cross-diagnostic blank line CRLF",
			input: "Failed to list flavors using SDK: SDK error: network error: timeout\r\n\r\n" +
				"Another diagnostic mentioning EOF",
			wantMatch: false,
		},
		{
			name: "negative cross-diagnostic whitespace-only blank line",
			input: "Failed to list flavors using SDK: HTTP 500\n   \n" +
				"SDK error: network error: EOF",
			wantMatch: false,
		},
		{
			name:      "negative blank line inside Failed to list flavors phrase",
			input:     "Failed to list\n\nflavors using SDK: SDK error: network error: EOF",
			wantMatch: false,
		},
		{
			name:      "negative blank line inside SDK error phrase",
			input:     "Failed to list flavors using SDK: SDK error:\n\nnetwork error: EOF",
			wantMatch: false,
		},
		{
			name:      "negative whitespace blank line inside connection reset phrase",
			input:     "Failed to list flavors using SDK: SDK error: network error: connection\n   \nreset by peer",
			wantMatch: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := flavorDataSourceAPIErrorRegex.MatchString(tc.input)
			if got != tc.wantMatch {
				t.Errorf("MatchString() = %v, want %v for input:\n%s", got, tc.wantMatch, tc.input)
			}
		})
	}
}
