// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package resource_test

import (
	"fmt"
	"testing"

	"github.com/Zillaforge/terraform-provider-zillaforge/internal/acceptancetest"
	"github.com/Zillaforge/terraform-provider-zillaforge/internal/provider"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func TestAccNetworkResource_Basic(t *testing.T) {
	t.Parallel()
	net := acceptancetest.NewTestNetwork("net-basic")

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { provider.TestAccPreCheckWithRequirements(t) },
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: net.HCL("test"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("zillaforge_network.test", "id"),
					resource.TestCheckResourceAttr("zillaforge_network.test", "name", net.Name),
					resource.TestCheckResourceAttr("zillaforge_network.test", "cidr", net.CIDR),
					resource.TestCheckResourceAttrSet("zillaforge_network.test", "gateway"),
					resource.TestCheckResourceAttrSet("zillaforge_network.test", "status"),
				),
			},
			{
				ResourceName:      "zillaforge_network.test",
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

func TestAccNetworkResource_AllAttributes(t *testing.T) {
	t.Parallel()
	net := acceptancetest.NewTestNetwork("net-full")
	gateway := net.Gateway(254)

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { provider.TestAccPreCheckWithRequirements(t) },
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
resource "zillaforge_network" "test" {
  name        = %q
  cidr        = %q
  description = "acceptance test network with all attributes"
  gateway     = %q
}
`, net.Name, net.CIDR, gateway),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("zillaforge_network.test", "id"),
					resource.TestCheckResourceAttr("zillaforge_network.test", "name", net.Name),
					resource.TestCheckResourceAttr("zillaforge_network.test", "cidr", net.CIDR),
					resource.TestCheckResourceAttr("zillaforge_network.test", "description", "acceptance test network with all attributes"),
					resource.TestCheckResourceAttr("zillaforge_network.test", "gateway", gateway),
					resource.TestCheckResourceAttrSet("zillaforge_network.test", "status"),
				),
			},
		},
	})
}

func TestAccNetworkResource_Update(t *testing.T) {
	t.Parallel()
	net := acceptancetest.NewTestNetwork("net-upd")
	updatedName := net.Name + "-renamed"

	var firstID string

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { provider.TestAccPreCheckWithRequirements(t) },
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
resource "zillaforge_network" "test" {
  name        = %q
  cidr        = %q
  description = "initial description"
}
`, net.Name, net.CIDR),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("zillaforge_network.test", "name", net.Name),
					resource.TestCheckResourceAttr("zillaforge_network.test", "description", "initial description"),
					func(s *terraform.State) error {
						rs, ok := s.RootModule().Resources["zillaforge_network.test"]
						if !ok {
							return fmt.Errorf("resource zillaforge_network.test not found in state")
						}
						firstID = rs.Primary.ID
						if firstID == "" {
							return fmt.Errorf("expected non-empty network ID")
						}
						return nil
					},
				),
			},
			{
				Config: fmt.Sprintf(`
resource "zillaforge_network" "test" {
  name        = %q
  cidr        = %q
  description = "updated description"
}
`, updatedName, net.CIDR),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("zillaforge_network.test", "name", updatedName),
					resource.TestCheckResourceAttr("zillaforge_network.test", "description", "updated description"),
					func(s *terraform.State) error {
						rs, ok := s.RootModule().Resources["zillaforge_network.test"]
						if !ok {
							return fmt.Errorf("resource zillaforge_network.test not found in state")
						}
						if rs.Primary.ID != firstID {
							return fmt.Errorf("expected in-place update keeping ID %q, got %q", firstID, rs.Primary.ID)
						}
						return nil
					},
				),
			},
		},
	})
}

func TestAccNetworkResource_ReplaceCIDR(t *testing.T) {
	t.Parallel()
	nets := acceptancetest.NewTestNetworks("net-replace", 2)

	var firstID string

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { provider.TestAccPreCheckWithRequirements(t) },
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
resource "zillaforge_network" "test" {
  name = %q
  cidr = %q
}
`, nets[0].Name, nets[0].CIDR),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("zillaforge_network.test", "cidr", nets[0].CIDR),
					func(s *terraform.State) error {
						rs, ok := s.RootModule().Resources["zillaforge_network.test"]
						if !ok {
							return fmt.Errorf("resource zillaforge_network.test not found in state")
						}
						firstID = rs.Primary.ID
						if firstID == "" {
							return fmt.Errorf("expected non-empty network ID")
						}
						return nil
					},
				),
			},
			{
				Config: fmt.Sprintf(`
resource "zillaforge_network" "test" {
  name = %q
  cidr = %q
}
`, nets[0].Name, nets[1].CIDR),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("zillaforge_network.test", "cidr", nets[1].CIDR),
					func(s *terraform.State) error {
						rs, ok := s.RootModule().Resources["zillaforge_network.test"]
						if !ok {
							return fmt.Errorf("resource zillaforge_network.test not found in state")
						}
						if rs.Primary.ID == "" || rs.Primary.ID == firstID {
							return fmt.Errorf("expected replacement network with new ID different from %q, got %q", firstID, rs.Primary.ID)
						}
						return nil
					},
				),
			},
		},
	})
}
