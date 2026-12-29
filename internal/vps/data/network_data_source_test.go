// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package data_test

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/Zillaforge/terraform-provider-zillaforge/internal/provider"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

// T035: Test basic networks query without filters.
func TestAccNetworkDataSource_basic(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { provider.TestAccPreCheckWithRequirements(t, provider.RequireNetworks(1)) },
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccNetworkDataSourceConfig_all,
				Check: resource.ComposeAggregateTestCheckFunc(
					// Verify networks list exists
					resource.TestCheckResourceAttrSet("data.zillaforge_networks.test", "networks.#"),
				),
			},
		},
	})
}

const testAccNetworkDataSourceConfig_all = `
data "zillaforge_networks" "test" {}
`

// T036: Test name filter with exact match.
func TestAccNetworkDataSource_nameFilter(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { provider.TestAccPreCheckWithRequirements(t, provider.RequireNetworks(1)) },
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccNetworkDataSourceConfig_name,
				Check: resource.ComposeAggregateTestCheckFunc(
					// Verify networks list exists
					resource.TestCheckResourceAttrSet("data.zillaforge_networks.test", "networks.#"),
					// Verify filter was applied
					resource.TestCheckResourceAttr("data.zillaforge_networks.test", "name", "private-network"),
				),
			},
		},
	})
}

const testAccNetworkDataSourceConfig_name = `
data "zillaforge_networks" "test" {
  name = "private-network"
}
`

// T037: Test status filter.
func TestAccNetworkDataSource_statusFilter(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { provider.TestAccPreCheckWithRequirements(t, provider.RequireNetworks(1)) },
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccNetworkDataSourceConfig_status,
				Check: resource.ComposeAggregateTestCheckFunc(
					// Verify networks list exists
					resource.TestCheckResourceAttrSet("data.zillaforge_networks.test", "networks.#"),
					// Verify filter was applied
					resource.TestCheckResourceAttr("data.zillaforge_networks.test", "status", "ACTIVE"),
				),
			},
		},
	})
}

const testAccNetworkDataSourceConfig_status = `
data "zillaforge_networks" "test" {
  status = "ACTIVE"
}
`

// T038: Test multiple filters with AND logic.
func TestAccNetworkDataSource_multipleFilters(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { provider.TestAccPreCheckWithRequirements(t, provider.RequireNetworks(1)) },
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccNetworkDataSourceConfig_multiple,
				Check: resource.ComposeAggregateTestCheckFunc(
					// Verify networks list exists
					resource.TestCheckResourceAttrSet("data.zillaforge_networks.test", "networks.#"),
					// Verify all filters were applied
					resource.TestCheckResourceAttr("data.zillaforge_networks.test", "name", "dmz"),
					resource.TestCheckResourceAttr("data.zillaforge_networks.test", "status", "ACTIVE"),
				),
			},
		},
	})
}

const testAccNetworkDataSourceConfig_multiple = `
data "zillaforge_networks" "test" {
  name   = "dmz"
  status = "ACTIVE"
}
`

// T039: Test empty results when no matches found.
func TestAccNetworkDataSource_emptyResults(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { provider.TestAccPreCheckWithRequirements(t) },
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccNetworkDataSourceConfig_empty,
				Check: resource.ComposeAggregateTestCheckFunc(
					// Verify networks list exists (empty list, not null)
					resource.TestCheckResourceAttrSet("data.zillaforge_networks.test", "networks.#"),
					// Verify filter was applied
					resource.TestCheckResourceAttr("data.zillaforge_networks.test", "name", "non-existent-network-xyz"),
				),
			},
		},
	})
}

const testAccNetworkDataSourceConfig_empty = `
# Use an unrealistic filter to ensure no matches
data "zillaforge_networks" "test" {
  name = "non-existent-network-xyz"
}
`

// T040: Test API authentication error.
func TestAccNetworkDataSource_apiAuthError(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { provider.TestAccPreCheckWithRequirements(t) },
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: `
provider "zillaforge" {
	api_key = "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.e30.signature"
}

data "zillaforge_networks" "test" {}
`,
				ExpectError: regexp.MustCompile(`(?i)unauthori|401|403|authentication|invalid credentials|verify token|illegal token|sdk initialization failed|\b400\b`),
			},
		},
	})
}

var networkDataSourceAPIErrorRegex = buildDataSourceAPIErrorRegex("networks")

// T041: Test API error handling.
func TestAccNetworkDataSource_apiErrorHandling(t *testing.T) {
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

data "zillaforge_networks" "test" {}
`, endpoint),
				ExpectError: networkDataSourceAPIErrorRegex,
			},
		},
	})
}

func TestNetworkDataSourceAPIErrorRegex(t *testing.T) {
	tests := []struct {
		name      string
		input     string
		wantMatch bool
	}{
		{
			name: "single line EOF",
			input: "Error: Networks list error\n\n" +
				"  with data.zillaforge_networks.test,\n" +
				"  on terraform_plugin_test.tf line 7:\n\n" +
				`Failed to list networks using SDK: SDK error: network error: Get "http://127.0.0.1:43210/api/v1/project/p1/networks": EOF`,
			wantMatch: true,
		},
		{
			name: "wrapped LF with SDK and EOF starting continuation lines",
			input: "Error: Networks list error\n\n" +
				"Failed to list networks using SDK:\n" +
				"SDK error: network error: Get \"http://127.0.0.1:43210/api/v1/project/p1/networks\":\n" +
				"EOF",
			wantMatch: true,
		},
		{
			name: "wrapped indented LF with phrase wrap and connection reset by peer",
			input: "Error: Networks list error\n\n" +
				"  Failed to list\n" +
				"  networks using SDK: transport failure\n" +
				"  SDK error:\n" +
				"  network error: read tcp 127.0.0.1:50000->127.0.0.1:43210: read: connection\n" +
				"  reset by peer",
			wantMatch: true,
		},
		{
			name: "wrapped CRLF with SDK and EOF starting continuation lines",
			input: "Error: Networks list error\r\n\r\n" +
				"Failed to list networks using SDK:\r\n" +
				"  SDK error: network error: Get \"http://127.0.0.1:43210/networks\":\r\n" +
				"  EOF",
			wantMatch: true,
		},
		{
			name: "wrapped CRLF with connection refused",
			input: "Error: Networks list error\r\n\r\n" +
				"Failed to list networks using SDK: dial failure\r\n" +
				"SDK error: network error: dial tcp 127.0.0.1:43210:\r\n" +
				"connect: connection\r\n" +
				"refused",
			wantMatch: true,
		},
		{
			name:      "negative EOF embedded in another word",
			input:     "Failed to list networks using SDK: SDK error: network error: MYEOF",
			wantMatch: false,
		},
		{
			name:      "negative EOF with word suffix",
			input:     "Failed to list networks using SDK: SDK error: network error: EOF2",
			wantMatch: false,
		},
		{
			name:      "negative unrelated IAM 403 error",
			input:     "Error: SDK Initialization Failed\n\nFailed to resolve project: HTTP 403 Forbidden",
			wantMatch: false,
		},
		{
			name:      "negative wrong data source detail",
			input:     "Failed to list flavors using SDK: SDK error: network error: EOF",
			wantMatch: false,
		},
		{
			name: "negative cross-diagnostic blank line LF",
			input: "Failed to list networks using SDK: HTTP 500 internal error\n\n" +
				"Error: Other resource\n" +
				"SDK error: network error: EOF",
			wantMatch: false,
		},
		{
			name: "negative cross-diagnostic blank line CRLF",
			input: "Failed to list networks using SDK: SDK error: network error: timeout\r\n\r\n" +
				"Another diagnostic mentioning EOF",
			wantMatch: false,
		},
		{
			name: "negative cross-diagnostic whitespace-only blank line",
			input: "Failed to list networks using SDK: HTTP 500\n   \n" +
				"SDK error: network error: EOF",
			wantMatch: false,
		},
		{
			name:      "negative blank line inside Failed to list networks phrase",
			input:     "Failed to list\n\nnetworks using SDK: SDK error: network error: EOF",
			wantMatch: false,
		},
		{
			name:      "negative blank line inside SDK error phrase",
			input:     "Failed to list networks using SDK: SDK error:\n\nnetwork error: EOF",
			wantMatch: false,
		},
		{
			name:      "negative whitespace blank line inside connection reset phrase",
			input:     "Failed to list networks using SDK: SDK error: network error: connection\n   \nreset by peer",
			wantMatch: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := networkDataSourceAPIErrorRegex.MatchString(tc.input)
			if got != tc.wantMatch {
				t.Errorf("MatchString() = %v, want %v for input:\n%s", got, tc.wantMatch, tc.input)
			}
		})
	}
}
