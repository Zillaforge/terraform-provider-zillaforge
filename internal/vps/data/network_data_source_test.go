// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package data_test

import (
	"fmt"
	"regexp"
	"strconv"
	"testing"

	"github.com/Zillaforge/terraform-provider-zillaforge/internal/acceptancetest"
	"github.com/Zillaforge/terraform-provider-zillaforge/internal/provider"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func testAccCheckNetworkDataSourceContainsID(dataSourceAddr string, wantPresent bool) resource.TestCheckFunc {
	const networkResourceAddr = "zillaforge_network.test"
	return func(s *terraform.State) error {
		netRS, ok := s.RootModule().Resources[networkResourceAddr]
		if !ok || netRS.Primary.ID == "" {
			return fmt.Errorf("network resource %s not found in state", networkResourceAddr)
		}
		targetID := netRS.Primary.ID

		dsRS, ok := s.RootModule().Resources[dataSourceAddr]
		if !ok {
			return fmt.Errorf("data source %s not found in state", dataSourceAddr)
		}

		countStr, ok := dsRS.Primary.Attributes["networks.#"]
		if !ok {
			return fmt.Errorf("%s missing networks.# attribute", dataSourceAddr)
		}
		count, err := strconv.Atoi(countStr)
		if err != nil {
			return fmt.Errorf("%s invalid networks.# %q: %w", dataSourceAddr, countStr, err)
		}

		found := false
		for i := 0; i < count; i++ {
			if dsRS.Primary.Attributes[fmt.Sprintf("networks.%d.id", i)] == targetID {
				found = true
				break
			}
		}

		if wantPresent && !found {
			return fmt.Errorf("expected %s to include network ID %s (count=%d)", dataSourceAddr, targetID, count)
		}
		if !wantPresent && found {
			return fmt.Errorf("expected %s NOT to include network ID %s", dataSourceAddr, targetID)
		}
		return nil
	}
}

// T035: Test basic networks query without filters.
func TestAccNetworkDataSource_basic(t *testing.T) {
	net := acceptancetest.NewTestNetwork("ds-basic")

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { provider.TestAccPreCheckWithRequirements(t) },
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: net.HCL("test") + `
data "zillaforge_networks" "test" {
  depends_on = [zillaforge_network.test]
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("data.zillaforge_networks.test", "networks.#"),
					testAccCheckNetworkDataSourceContainsID("data.zillaforge_networks.test", true),
				),
			},
		},
	})
}

// T036: Test name filter with exact match and non-matching name exclusion.
func TestAccNetworkDataSource_nameFilter(t *testing.T) {
	net := acceptancetest.NewTestNetwork("ds-name")
	otherName := net.Name + "-other"

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { provider.TestAccPreCheckWithRequirements(t) },
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`%s
data "zillaforge_networks" "match" {
  name       = %q
  depends_on = [zillaforge_network.test]
}

data "zillaforge_networks" "other_name" {
  name       = %q
  depends_on = [zillaforge_network.test]
}
`, net.HCL("test"), net.Name, otherName),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.zillaforge_networks.match", "name", net.Name),
					testAccCheckNetworkDataSourceContainsID("data.zillaforge_networks.match", true),
					resource.TestCheckResourceAttr("data.zillaforge_networks.other_name", "name", otherName),
					testAccCheckNetworkDataSourceContainsID("data.zillaforge_networks.other_name", false),
				),
			},
		},
	})
}

// T037: Test status filter with matching and non-matching status exclusion.
func TestAccNetworkDataSource_statusFilter(t *testing.T) {
	net := acceptancetest.NewTestNetwork("ds-status")

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { provider.TestAccPreCheckWithRequirements(t) },
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: net.HCL("test") + `
data "zillaforge_networks" "match" {
  status     = "ACTIVE"
  depends_on = [zillaforge_network.test]
}

data "zillaforge_networks" "other_status" {
  status     = "ERROR"
  depends_on = [zillaforge_network.test]
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.zillaforge_networks.match", "status", "ACTIVE"),
					testAccCheckNetworkDataSourceContainsID("data.zillaforge_networks.match", true),
					resource.TestCheckResourceAttr("data.zillaforge_networks.other_status", "status", "ERROR"),
					testAccCheckNetworkDataSourceContainsID("data.zillaforge_networks.other_status", false),
				),
			},
		},
	})
}

// T038: Test multiple filters with AND logic, varying one filter at a time while both stay set.
func TestAccNetworkDataSource_multipleFilters(t *testing.T) {
	net := acceptancetest.NewTestNetwork("ds-multi")
	otherName := net.Name + "-other"

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { provider.TestAccPreCheckWithRequirements(t) },
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`%s
data "zillaforge_networks" "match" {
  name       = %q
  status     = "ACTIVE"
  depends_on = [zillaforge_network.test]
}

data "zillaforge_networks" "other_name" {
  name       = %q
  status     = "ACTIVE"
  depends_on = [zillaforge_network.test]
}

data "zillaforge_networks" "other_status" {
  name       = %q
  status     = "ERROR"
  depends_on = [zillaforge_network.test]
}
`, net.HCL("test"), net.Name, otherName, net.Name),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.zillaforge_networks.match", "name", net.Name),
					resource.TestCheckResourceAttr("data.zillaforge_networks.match", "status", "ACTIVE"),
					testAccCheckNetworkDataSourceContainsID("data.zillaforge_networks.match", true),
					resource.TestCheckResourceAttr("data.zillaforge_networks.other_name", "name", otherName),
					resource.TestCheckResourceAttr("data.zillaforge_networks.other_name", "status", "ACTIVE"),
					testAccCheckNetworkDataSourceContainsID("data.zillaforge_networks.other_name", false),
					resource.TestCheckResourceAttr("data.zillaforge_networks.other_status", "name", net.Name),
					resource.TestCheckResourceAttr("data.zillaforge_networks.other_status", "status", "ERROR"),
					testAccCheckNetworkDataSourceContainsID("data.zillaforge_networks.other_status", false),
				),
			},
		},
	})
}

// T039: Test empty results when no matches found.
func TestAccNetworkDataSource_emptyResults(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { provider.TestAccPreCheckWithRequirements(t) },
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccNetworkDataSourceConfig_empty,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.zillaforge_networks.test", "networks.#", "0"),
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
