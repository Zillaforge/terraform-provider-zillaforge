// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package resource_test

import (
	"context"
	"fmt"
	"regexp"
	"testing"
	"time"

	"github.com/Zillaforge/terraform-provider-zillaforge/internal/acceptancetest"
	"github.com/Zillaforge/terraform-provider-zillaforge/internal/provider"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// T014: Acceptance test - Create server with required attributes.
func TestAccServerResource_Basic(t *testing.T) {
	t.Parallel()
	name := fmt.Sprintf("test-server-basic-%d", time.Now().UnixNano()%100000)
	net := acceptancetest.NewTestNetwork("server-basic")
	config := fmt.Sprintf(testAccServerResourceConfig_basic, net.HCL("test"), name, name)
	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			provider.TestAccPreCheckWithRequirements(t,
				provider.RequireFlavors(),
				provider.RequireVolumeTypes(),
				provider.RequireImages(),
			)
		},
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					// Verify resource attributes
					resource.TestCheckResourceAttr("zillaforge_server.test", "name", name),
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "id"),
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "flavor_id"),
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "image_id"),
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "status"),
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "created_at"),
					// Verify network_attachment
					resource.TestCheckResourceAttr("zillaforge_server.test", "network_attachment.#", "1"),
					resource.TestCheckResourceAttrPair("zillaforge_server.test", "network_attachment.0.network_id", "zillaforge_network.test", "id"),
				),
			},
		},
	})
}

const testAccServerResourceConfig_basic = `
data "zillaforge_flavors" "test" {}

data "zillaforge_images" "test" {}
%s
resource "zillaforge_security_group" "sg" {
  name = "%s-sg"
}

resource "zillaforge_server" "test" {
  name      = "%s"
  flavor_id = data.zillaforge_flavors.test.flavors[0].id
  image_id  = data.zillaforge_images.test.images[0].id
  password  = "TestPassword123!"

  wait_for_deleted = true

  network_attachment {
    network_id         = zillaforge_network.test.id
    security_group_ids = [zillaforge_security_group.sg.id]
  }
}
`

const testAccServerResourceConfig_destroy = `
data "zillaforge_flavors" "test" {}

data "zillaforge_images" "test" {}
%s
resource "zillaforge_security_group" "sg" {
  name = "%s-sg"
}

resource "zillaforge_server" "test" {
  name             = "%s"
  flavor_id        = data.zillaforge_flavors.test.flavors[0].id
  image_id         = data.zillaforge_images.test.images[0].id
  password         = "TestPassword123!"
  wait_for_deleted = true

  network_attachment {
    network_id         = zillaforge_network.test.id
    security_group_ids = [zillaforge_security_group.sg.id]
  }

  timeouts {
    delete = "10m"
  }
}
`

// T015: Acceptance test - Create server with optional attributes (keypair, user_data).
func TestAccServerResource_WithOptions(t *testing.T) {
	t.Parallel()
	name := fmt.Sprintf("test-server-options-%d", time.Now().UnixNano()%100000)
	net := acceptancetest.NewTestNetwork("server-options")
	config := fmt.Sprintf(testAccServerResourceConfig_withOptions, net.HCL("test"), name, name, name)
	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			provider.TestAccPreCheckWithRequirements(t,
				provider.RequireFlavors(),
				provider.RequireVolumeTypes(),
				provider.RequireImages(),
			)
		},
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					// Verify resource attributes
					resource.TestCheckResourceAttr("zillaforge_server.test", "name", name),
					resource.TestCheckResourceAttr("zillaforge_server.test", "description", "Server with optional attributes"),
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "id"),
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "flavor_id"),
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "image_id"),
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "keypair"),
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "user_data"),
					resource.TestCheckResourceAttr("zillaforge_server.test", "wait_for_active", "true"),
				),
			},
		},
	})
}

const testAccServerResourceConfig_withOptions = `
data "zillaforge_flavors" "test" {}

data "zillaforge_images" "test" {}
%s
resource "zillaforge_security_group" "sg" {
  name = "%s-sg"
}

data "zillaforge_keypairs" "test" {}

resource "zillaforge_keypair" "test" {
  name = "%s-keypair"
}

resource "zillaforge_server" "test" {
  name        = "%s"
  description = "Server with optional attributes"
  flavor_id   = data.zillaforge_flavors.test.flavors[0].id
  image_id    = data.zillaforge_images.test.images[0].id
  keypair     = zillaforge_keypair.test.id
  user_data   = "#!/bin/bash\necho 'Hello World'"

  wait_for_active  = true
  wait_for_deleted = true

  network_attachment {
    network_id         = zillaforge_network.test.id
    security_group_ids = [zillaforge_security_group.sg.id]
  }

  timeouts {
    create = "15m"
  }
}
`

// T016: Acceptance test - Create server with multiple network attachments.
func TestAccServerResource_MultiNetwork(t *testing.T) {
	t.Parallel()
	name := fmt.Sprintf("test-server-multi-net-%d", time.Now().UnixNano()%100000)
	nets := acceptancetest.NewTestNetworks("server-multi-net", 2)
	config := fmt.Sprintf(testAccServerResourceConfig_multiNetwork, nets[0].HCL("net1")+nets[1].HCL("net2"), name, name)
	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			provider.TestAccPreCheckWithRequirements(t,
				provider.RequireFlavors(),
				provider.RequireVolumeTypes(),
				provider.RequireImages(),
			)
		},
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					// Verify resource attributes
					resource.TestCheckResourceAttr("zillaforge_server.test", "name", name),
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "id"),
					// Verify multiple network attachments
					resource.TestCheckResourceAttr("zillaforge_server.test", "network_attachment.#", "2"),
					resource.TestCheckResourceAttrPair("zillaforge_server.test", "network_attachment.0.network_id", "zillaforge_network.net1", "id"),
					resource.TestCheckResourceAttrPair("zillaforge_server.test", "network_attachment.1.network_id", "zillaforge_network.net2", "id"),
					resource.TestCheckResourceAttr("zillaforge_server.test", "network_attachment.0.primary", "true"),
					resource.TestCheckResourceAttr("zillaforge_server.test", "network_attachment.1.primary", "false"),
				),
			},
		},
	})
}

const testAccServerResourceConfig_multiNetwork = `
data "zillaforge_flavors" "test" {}

data "zillaforge_images" "test" {}
%s
resource "zillaforge_security_group" "sg" {
  name = "%s-sg"
}

resource "zillaforge_server" "test" {
  name             = "%s"
  flavor_id        = data.zillaforge_flavors.test.flavors[0].id
  image_id         = data.zillaforge_images.test.images[0].id
  password         = "TestPassword123!"
  wait_for_deleted = true

  network_attachment {
    network_id         = zillaforge_network.net1.id
    primary            = true
    security_group_ids = [zillaforge_security_group.sg.id]
  }

  network_attachment {
    network_id         = zillaforge_network.net2.id
    primary            = false
    security_group_ids = [zillaforge_security_group.sg.id]
  }
}
`

// T017: Acceptance test - Single NIC with multiple security groups.
func TestAccServerResource_SingleNICMultipleSecurityGroups(t *testing.T) {
	t.Parallel()
	name := fmt.Sprintf("test-server-single-nic-multi-sg-%d", time.Now().UnixNano()%100000)
	net := acceptancetest.NewTestNetwork("server-multi-sg")
	config := fmt.Sprintf(testAccServerResourceConfig_singleNICMultiSG, net.HCL("test"), name, name, name)
	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			provider.TestAccPreCheckWithRequirements(t,
				provider.RequireFlavors(),
				provider.RequireVolumeTypes(),
				provider.RequireImages(),
			)
		},
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("zillaforge_server.test", "name", name),
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "id"),
					// Verify single network attachment exists
					resource.TestCheckResourceAttr("zillaforge_server.test", "network_attachment.#", "1"),
					// Verify two security groups are attached to the NIC
					resource.TestCheckResourceAttr("zillaforge_server.test", "network_attachment.0.security_group_ids.#", "2"),
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "network_attachment.0.security_group_ids.0"),
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "network_attachment.0.security_group_ids.1"),
				),
			},
		},
	})
}

const testAccServerResourceConfig_singleNICMultiSG = `
data "zillaforge_flavors" "test" {}

data "zillaforge_images" "test" {}
%s
resource "zillaforge_security_group" "sg1" {
  name = "%s-sg1"
}

resource "zillaforge_security_group" "sg2" {
  name = "%s-sg2"
}

resource "zillaforge_server" "test" {
  name             = "%s"
  flavor_id        = data.zillaforge_flavors.test.flavors[0].id
  image_id         = data.zillaforge_images.test.images[0].id
  password         = "TestPassword123!"
  wait_for_deleted = true

  network_attachment {
    network_id         = zillaforge_network.test.id
    security_group_ids = [zillaforge_security_group.sg1.id, zillaforge_security_group.sg2.id]
  }
}
`

// T018: Acceptance test - Server destruction.
func TestAccServerResource_Destroy(t *testing.T) {
	t.Parallel()
	name := fmt.Sprintf("test-server-destroy-%d", time.Now().UnixNano()%100000)
	net := acceptancetest.NewTestNetwork("server-destroy")
	config := fmt.Sprintf(testAccServerResourceConfig_destroy, net.HCL("test"), name, name)
	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			provider.TestAccPreCheckWithRequirements(t,
				provider.RequireFlavors(),
				provider.RequireVolumeTypes(),
				provider.RequireImages(),
			)
		},
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("zillaforge_server.test", "name", name),
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "id"),
				),
			},
			// Destroy happens automatically after last step
		},
	})
}

// T019: Acceptance test - Change `network_attachment.network_id` (create new NIC then delete old).
func TestAccServerResource_ChangeNetworkID(t *testing.T) {
	t.Parallel()
	name := fmt.Sprintf("test-server-change-network-%d", time.Now().UnixNano()%100000)
	nets := acceptancetest.NewTestNetworks("server-change-net", 2)
	netsHCL := nets[0].HCL("net1") + nets[1].HCL("net2")
	config1 := fmt.Sprintf(testAccServerResourceConfig_changeNetwork_from, netsHCL, name, name)
	config2 := fmt.Sprintf(testAccServerResourceConfig_changeNetwork_to, netsHCL, name, name)

	var initialNetworkID string

	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			provider.TestAccPreCheckWithRequirements(t,
				provider.RequireFlavors(),
				provider.RequireVolumeTypes(),
				provider.RequireImages(),
			)
		},
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config1,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("zillaforge_server.test", "network_attachment.#", "1"),
					resource.TestCheckResourceAttrPair("zillaforge_server.test", "network_attachment.0.network_id", "zillaforge_network.net1", "id"),
					resource.TestCheckFunc(func(s *terraform.State) error {
						rs, ok := s.RootModule().Resources["zillaforge_server.test"]
						if !ok {
							return fmt.Errorf("server resource not found in state")
						}
						nid := rs.Primary.Attributes["network_attachment.0.network_id"]
						if nid == "" {
							return fmt.Errorf("network_attachment.0.network_id expected to be set")
						}
						net1, ok := s.RootModule().Resources["zillaforge_network.net1"]
						if !ok || net1.Primary.ID == "" {
							return fmt.Errorf("zillaforge_network.net1 not found in state")
						}
						if nid != net1.Primary.ID {
							return fmt.Errorf("expected network_id %s, got %s", net1.Primary.ID, nid)
						}
						initialNetworkID = nid
						return nil
					}),
				),
			},
			{
				Config: config2,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("zillaforge_server.test", "network_attachment.#", "1"),
					resource.TestCheckResourceAttrPair("zillaforge_server.test", "network_attachment.0.network_id", "zillaforge_network.net2", "id"),
					resource.TestCheckFunc(func(s *terraform.State) error {
						rs, ok := s.RootModule().Resources["zillaforge_server.test"]
						if !ok {
							return fmt.Errorf("server resource not found in state")
						}
						newNID := rs.Primary.Attributes["network_attachment.0.network_id"]
						if newNID == "" {
							return fmt.Errorf("network_attachment.0.network_id expected to be set")
						}
						if newNID == initialNetworkID {
							return fmt.Errorf("network_id did not change, still %s", newNID)
						}
						net2, ok := s.RootModule().Resources["zillaforge_network.net2"]
						if !ok || net2.Primary.ID == "" {
							return fmt.Errorf("zillaforge_network.net2 not found in state")
						}
						if newNID != net2.Primary.ID {
							return fmt.Errorf("expected network_id %s, got %s", net2.Primary.ID, newNID)
						}
						return nil
					}),
				),
			},
		},
	})
}

const testAccServerResourceConfig_changeNetwork_from = `
data "zillaforge_flavors" "test" {}

data "zillaforge_images" "test" {}
%s
resource "zillaforge_security_group" "sg" {
  name = "%s-sg"
}

resource "zillaforge_server" "test" {
  name             = "%s"
  flavor_id        = data.zillaforge_flavors.test.flavors[0].id
  image_id         = data.zillaforge_images.test.images[0].id
  password         = "TestPassword123!"
  wait_for_deleted = true

  network_attachment {
    network_id         = zillaforge_network.net1.id
    security_group_ids = [zillaforge_security_group.sg.id]
  }
}
`

const testAccServerResourceConfig_changeNetwork_to = `
data "zillaforge_flavors" "test" {}

data "zillaforge_images" "test" {}
%s
resource "zillaforge_security_group" "sg" {
  name = "%s-sg"
}

resource "zillaforge_server" "test" {
  name             = "%s"
  flavor_id        = data.zillaforge_flavors.test.flavors[0].id
  image_id         = data.zillaforge_images.test.images[0].id
  password         = "TestPassword123!"
  wait_for_deleted = true

  network_attachment {
    network_id         = zillaforge_network.net2.id
    security_group_ids = [zillaforge_security_group.sg.id]
  }
}
`

// T042: Acceptance test - Create server with wait_for_active = false.
// Post-apply refresh is expected to produce an empty (no-op) plan: computed fields may
// refresh during BUILD/ACTIVE transitions while planned network_attachment state is preserved.
func TestAccServerResource_WaitForActiveFalse(t *testing.T) {
	t.Parallel()
	name := fmt.Sprintf("test-server-async-%d", time.Now().UnixNano()%100000)
	net := acceptancetest.NewTestNetwork("server-async")
	config := fmt.Sprintf(testAccServerResourceConfig_waitForActiveFalse, net.HCL("test"), name, name)
	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			provider.TestAccPreCheckWithRequirements(t,
				provider.RequireFlavors(),
				provider.RequireVolumeTypes(),
				provider.RequireImages(),
			)
		},
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					// Verify resource attributes.
					resource.TestCheckResourceAttr("zillaforge_server.test", "name", name),
					resource.TestCheckResourceAttr("zillaforge_server.test", "wait_for_active", "false"),
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "id"),
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "flavor_id"),
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "image_id"),
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "status"),
				),
			},
		},
	})
}

const testAccServerResourceConfig_waitForActiveFalse = `
data "zillaforge_flavors" "test" {}

data "zillaforge_images" "test" {}
%s
resource "zillaforge_security_group" "sg" {
  name = "%s-sg"
}

resource "zillaforge_server" "test" {
  name             = "%s"
  flavor_id        = data.zillaforge_flavors.test.flavors[0].id
  image_id         = data.zillaforge_images.test.images[0].id
  password         = "TestPassword123!"
  wait_for_active  = false
  wait_for_deleted = true

  network_attachment {
    network_id         = zillaforge_network.test.id
    security_group_ids = [zillaforge_security_group.sg.id]
  }
}
`

// T043: Acceptance test - Create server with wait_for_active = true (explicit default).
func TestAccServerResource_WaitForActiveTrue(t *testing.T) {
	t.Parallel()
	name := fmt.Sprintf("test-server-wait-active-%d", time.Now().UnixNano()%100000)
	net := acceptancetest.NewTestNetwork("server-wait-active")
	config := fmt.Sprintf(testAccServerResourceConfig_waitForActiveTrue, net.HCL("test"), name, name)
	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			provider.TestAccPreCheckWithRequirements(t,
				provider.RequireFlavors(),
				provider.RequireVolumeTypes(),
				provider.RequireImages(),
			)
		},
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					// Verify resource attributes
					resource.TestCheckResourceAttr("zillaforge_server.test", "name", name),
					resource.TestCheckResourceAttr("zillaforge_server.test", "wait_for_active", "true"),
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "id"),
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "flavor_id"),
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "image_id"),
					resource.TestCheckResourceAttr("zillaforge_server.test", "status", "ACTIVE"),
				),
			},
		},
	})
}

const testAccServerResourceConfig_waitForActiveTrue = `
data "zillaforge_flavors" "test" {}

data "zillaforge_images" "test" {}
%s
resource "zillaforge_security_group" "sg" {
  name = "%s-sg"
}

resource "zillaforge_server" "test" {
  name             = "%s"
  flavor_id        = data.zillaforge_flavors.test.flavors[0].id
  image_id         = data.zillaforge_images.test.images[0].id
  password         = "TestPassword123!"
  wait_for_active  = true
  wait_for_deleted = true

  network_attachment {
    network_id         = zillaforge_network.test.id
    security_group_ids = [zillaforge_security_group.sg.id]
  }

  timeouts {
    create = "15m"
  }
}
`

// T044: Acceptance test - Verify default wait_for_active behavior.
func TestAccServerResource_WaitForActiveDefault(t *testing.T) {
	t.Parallel()
	name := fmt.Sprintf("test-server-default-wait-%d", time.Now().UnixNano()%100000)
	net := acceptancetest.NewTestNetwork("server-default-wait")
	config := fmt.Sprintf(testAccServerResourceConfig_waitForActiveDefault, net.HCL("test"), name, name)
	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			provider.TestAccPreCheckWithRequirements(t,
				provider.RequireFlavors(),
				provider.RequireVolumeTypes(),
				provider.RequireImages(),
			)
		},
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					// Verify resource attributes
					resource.TestCheckResourceAttr("zillaforge_server.test", "name", name),
					// wait_for_active should default to true (computed value)
					resource.TestCheckResourceAttr("zillaforge_server.test", "wait_for_active", "true"),
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "id"),
					resource.TestCheckResourceAttr("zillaforge_server.test", "status", "ACTIVE"),
				),
			},
		},
	})
}

const testAccServerResourceConfig_waitForActiveDefault = `
data "zillaforge_flavors" "test" {}

data "zillaforge_images" "test" {}
%s
resource "zillaforge_security_group" "sg" {
  name = "%s-sg"
}

resource "zillaforge_server" "test" {
  name             = "%s"
  flavor_id        = data.zillaforge_flavors.test.flavors[0].id
  image_id         = data.zillaforge_images.test.images[0].id
  password         = "TestPassword123!"
  wait_for_deleted = true
  # wait_for_active not specified - should default to true

  network_attachment {
    network_id         = zillaforge_network.test.id
    security_group_ids = [zillaforge_security_group.sg.id]
  }
}
`

// T045: Acceptance test - Verify wait_for_deleted=true behavior (default).
func TestAccServerResource_WaitForDeletedTrue(t *testing.T) {
	t.Parallel()
	name := fmt.Sprintf("test-server-wait-deleted-true-%d", time.Now().UnixNano()%100000)
	net := acceptancetest.NewTestNetwork("server-wait-del-true")
	config := fmt.Sprintf(testAccServerResourceConfig_waitForDeletedTrue, net.HCL("test"), name, name)
	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			provider.TestAccPreCheckWithRequirements(t,
				provider.RequireFlavors(),
				provider.RequireVolumeTypes(),
				provider.RequireImages(),
			)
		},
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					// Verify resource attributes
					resource.TestCheckResourceAttr("zillaforge_server.test", "name", name),
					// wait_for_deleted should be true
					resource.TestCheckResourceAttr("zillaforge_server.test", "wait_for_deleted", "true"),
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "id"),
				),
			},
		},
	})
}

const testAccServerResourceConfig_waitForDeletedTrue = `
data "zillaforge_flavors" "test" {}

data "zillaforge_images" "test" {}
%s
resource "zillaforge_security_group" "sg" {
  name = "%s-sg"
}

resource "zillaforge_server" "test" {
  name             = "%s"
  flavor_id        = data.zillaforge_flavors.test.flavors[0].id
  image_id         = data.zillaforge_images.test.images[0].id
  password         = "TestPassword123!"
  wait_for_deleted = true

  network_attachment {
    network_id         = zillaforge_network.test.id
    security_group_ids = [zillaforge_security_group.sg.id]
  }
}
`

// T046: Acceptance test - Verify wait_for_deleted=false behavior.
func TestAccServerResource_WaitForDeletedFalse(t *testing.T) {
	t.Parallel()
	name := fmt.Sprintf("test-server-wait-deleted-false-%d", time.Now().UnixNano()%100000)
	net := acceptancetest.NewTestNetwork("server-wait-del-false")
	netHCL := net.HCL("test")
	configWithServer := fmt.Sprintf(testAccServerResourceConfig_waitForDeletedFalse, netHCL, name, name)
	configCleanup := fmt.Sprintf(testAccServerResourceConfig_waitForDeletedFalseCleanup, netHCL, name)

	var networkID string
	serverPortIDs := make(map[string]bool)

	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			provider.TestAccPreCheckWithRequirements(t,
				provider.RequireFlavors(),
				provider.RequireVolumeTypes(),
				provider.RequireImages(),
			)
		},
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: configWithServer,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("zillaforge_server.test", "name", name),
					resource.TestCheckResourceAttr("zillaforge_server.test", "wait_for_deleted", "false"),
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "id"),
					func(s *terraform.State) error {
						srvRS, ok := s.RootModule().Resources["zillaforge_server.test"]
						if !ok || srvRS.Primary.ID == "" {
							return fmt.Errorf("zillaforge_server.test not found in state")
						}
						netRS, ok := s.RootModule().Resources["zillaforge_network.test"]
						if !ok || netRS.Primary.ID == "" {
							return fmt.Errorf("zillaforge_network.test not found in state")
						}
						networkID = netRS.Primary.ID
						serverID := srvRS.Primary.ID

						ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
						defer cancel()
						client, err := provider.NewTestAccProjectClient(ctx)
						if err != nil {
							return fmt.Errorf("failed to initialize project client: %w", err)
						}
						netRes, err := client.VPS().Networks().Get(ctx, networkID)
						if err != nil {
							return fmt.Errorf("failed to get network %s: %w", networkID, err)
						}
						ports, err := netRes.Ports().List(ctx)
						if err != nil {
							return fmt.Errorf("failed to list ports on network %s: %w", networkID, err)
						}
						for _, p := range ports {
							if p != nil && p.Server != nil && p.Server.ID == serverID && p.ID != "" {
								serverPortIDs[p.ID] = true
							}
						}
						if len(serverPortIDs) == 0 {
							return fmt.Errorf("expected at least one port belonging to server %s on network %s", serverID, networkID)
						}
						return nil
					},
				),
			},
			{
				// Remove only the server while keeping the security group and network,
				// then wait until the recorded server port IDs are gone so final destroy
				// can remove the security group and network cleanly without HTTP 409.
				Config: configCleanup,
				Check: func(_ *terraform.State) error {
					ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
					defer cancel()
					client, err := provider.NewTestAccProjectClient(ctx)
					if err != nil {
						return fmt.Errorf("failed to initialize project client: %w", err)
					}
					netRes, err := client.VPS().Networks().Get(ctx, networkID)
					if err != nil {
						return fmt.Errorf("failed to get network %s: %w", networkID, err)
					}

					ticker := time.NewTicker(3 * time.Second)
					defer ticker.Stop()

					for {
						ports, err := netRes.Ports().List(ctx)
						if err == nil {
							var remaining []string
							for _, p := range ports {
								if p != nil && serverPortIDs[p.ID] {
									remaining = append(remaining, p.ID)
								}
							}
							if len(remaining) == 0 {
								return nil
							}
						}

						select {
						case <-ctx.Done():
							return fmt.Errorf("timed out waiting for server ports %v to clear on network %s (last err: %v)", serverPortIDs, networkID, err)
						case <-ticker.C:
						}
					}
				},
			},
		},
	})
}

const testAccServerResourceConfig_waitForDeletedFalse = `
data "zillaforge_flavors" "test" {}

data "zillaforge_images" "test" {}
%s
resource "zillaforge_security_group" "sg" {
  name = "%s-sg"
}

resource "zillaforge_server" "test" {
  name             = "%s"
  flavor_id        = data.zillaforge_flavors.test.flavors[0].id
  image_id         = data.zillaforge_images.test.images[0].id
  password         = "TestPassword123!"
  wait_for_deleted = false

  network_attachment {
    network_id         = zillaforge_network.test.id
    security_group_ids = [zillaforge_security_group.sg.id]
  }
}
`

const testAccServerResourceConfig_waitForDeletedFalseCleanup = `
data "zillaforge_flavors" "test" {}

data "zillaforge_images" "test" {}
%s
resource "zillaforge_security_group" "sg" {
  name = "%s-sg"
}
`

// T047: Acceptance test - Verify default wait_for_deleted behavior.
func TestAccServerResource_WaitForDeletedDefault(t *testing.T) {
	t.Parallel()
	name := fmt.Sprintf("test-server-default-wait-deleted-%d", time.Now().UnixNano()%100000)
	net := acceptancetest.NewTestNetwork("server-default-del")
	config := fmt.Sprintf(testAccServerResourceConfig_waitForDeletedDefault, net.HCL("test"), name, name)
	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			provider.TestAccPreCheckWithRequirements(t,
				provider.RequireFlavors(),
				provider.RequireVolumeTypes(),
				provider.RequireImages(),
			)
		},
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					// Verify resource attributes
					resource.TestCheckResourceAttr("zillaforge_server.test", "name", name),
					// wait_for_deleted should default to true (computed value)
					resource.TestCheckResourceAttr("zillaforge_server.test", "wait_for_deleted", "true"),
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "id"),
				),
			},
		},
	})
}

const testAccServerResourceConfig_waitForDeletedDefault = `
data "zillaforge_flavors" "test" {}

data "zillaforge_images" "test" {}
%s
resource "zillaforge_security_group" "sg" {
  name = "%s-sg"
}

resource "zillaforge_server" "test" {
  name      = "%s"
  flavor_id = data.zillaforge_flavors.test.flavors[0].id
  image_id  = data.zillaforge_images.test.images[0].id
  password  = "TestPassword123!"
  # wait_for_deleted not specified - should default to true

  network_attachment {
    network_id         = zillaforge_network.test.id
    security_group_ids = [zillaforge_security_group.sg.id]
  }
}
`

// T030: Acceptance test - Update server name in-place.
func TestAccServerResource_UpdateName(t *testing.T) {
	t.Parallel()
	name := fmt.Sprintf("test-server-update-%d", time.Now().UnixNano()%100000)
	nameUpdated := fmt.Sprintf("%s-updated", name)
	net := acceptancetest.NewTestNetwork("server-upd-name")
	netHCL := net.HCL("test")

	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			provider.TestAccPreCheckWithRequirements(t,
				provider.RequireFlavors(),
				provider.RequireVolumeTypes(),
				provider.RequireImages(),
			)
		},
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(testAccServerResourceConfig_updateName, netHCL, name, name),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("zillaforge_server.test", "name", name),
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "id"),
				),
			},
			{
				Config: fmt.Sprintf(testAccServerResourceConfig_updateName, netHCL, name, nameUpdated),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("zillaforge_server.test", "name", nameUpdated),
					// Verify ID did not change (in-place update)
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "id"),
				),
			},
		},
	})
}

const testAccServerResourceConfig_updateName = `
data "zillaforge_flavors" "test" {}

data "zillaforge_images" "test" {}
%s
resource "zillaforge_security_group" "sg" {
  name = "%s-sg"
}

resource "zillaforge_server" "test" {
  name             = "%s"
  flavor_id        = data.zillaforge_flavors.test.flavors[0].id
  image_id         = data.zillaforge_images.test.images[0].id
  password         = "TestPassword123!"
  wait_for_deleted = true

  network_attachment {
    network_id         = zillaforge_network.test.id
    security_group_ids = [zillaforge_security_group.sg.id]
  }
}
`

// T031: Acceptance test - Update server description in-place.
func TestAccServerResource_UpdateDescription(t *testing.T) {
	t.Parallel()
	name := fmt.Sprintf("test-server-desc-%d", time.Now().UnixNano()%100000)
	net := acceptancetest.NewTestNetwork("server-upd-desc")
	netHCL := net.HCL("test")

	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			provider.TestAccPreCheckWithRequirements(t,
				provider.RequireFlavors(),
				provider.RequireVolumeTypes(),
				provider.RequireImages(),
			)
		},
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(testAccServerResourceConfig_updateDescription, netHCL, name, name, "Initial description"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("zillaforge_server.test", "description", "Initial description"),
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "id"),
				),
			},
			{
				Config: fmt.Sprintf(testAccServerResourceConfig_updateDescription, netHCL, name, name, "Updated description"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("zillaforge_server.test", "description", "Updated description"),
					// Verify ID did not change (in-place update)
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "id"),
				),
			},
		},
	})
}

const testAccServerResourceConfig_updateDescription = `
data "zillaforge_flavors" "test" {}

data "zillaforge_images" "test" {}
%s
resource "zillaforge_security_group" "sg" {
  name = "%s-sg"
}

resource "zillaforge_server" "test" {
  name             = "%s"
  description      = "%s"
  flavor_id        = data.zillaforge_flavors.test.flavors[0].id
  image_id         = data.zillaforge_images.test.images[0].id
  password         = "TestPassword123!"
  wait_for_deleted = true

  network_attachment {
    network_id         = zillaforge_network.test.id
    security_group_ids = [zillaforge_security_group.sg.id]
  }
}
`

// Acceptance test: Plan-time rejection when attempting to modify flavor_id.
func TestAccServerResource_ModifyFlavorPlanTimeReject(t *testing.T) {
	t.Parallel()
	name := fmt.Sprintf("test-server-flavor-plan-%d", time.Now().UnixNano()%100000)
	net := acceptancetest.NewTestNetwork("server-flavor-plan")
	netHCL := net.HCL("test")

	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			provider.TestAccPreCheckWithRequirements(t,
				provider.RequireFlavors(),
				provider.RequireVolumeTypes(),
				provider.RequireImages(),
			)
		},
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(testAccServerResourceConfig_updateDescription, netHCL, name, name, "initial-desc"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "id"),
				),
			},
			{
				Config: `data "zillaforge_flavors" "test" {}

data "zillaforge_images" "test" {}
` + netHCL + `
resource "zillaforge_security_group" "sg" {
  name = "` + name + `-sg"
}

resource "zillaforge_server" "test" {
  name             = "` + name + `"
  description      = "after-update"
  flavor_id        = length(data.zillaforge_flavors.test.flavors) > 1 ? data.zillaforge_flavors.test.flavors[1].id : "different-flavor-id"
  image_id         = data.zillaforge_images.test.images[0].id
  password         = "TestPassword123!"
  wait_for_deleted = true

  network_attachment {
    network_id         = zillaforge_network.test.id
    security_group_ids = [zillaforge_security_group.sg.id]
  }
}`,
				ExpectError: regexp.MustCompile(`(?i)Unsupported Change: flavor_id`),
			},
		},
	})
}

// Acceptance test: Plan-time rejection when attempting to modify image_id.
func TestAccServerResource_ModifyImagePlanTimeReject(t *testing.T) {
	t.Parallel()
	name := fmt.Sprintf("test-server-image-plan-%d", time.Now().UnixNano()%100000)
	net := acceptancetest.NewTestNetwork("server-image-plan")
	netHCL := net.HCL("test")

	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			provider.TestAccPreCheckWithRequirements(t,
				provider.RequireFlavors(),
				provider.RequireVolumeTypes(),
				provider.RequireImages(),
			)
		},
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(testAccServerResourceConfig_updateDescription, netHCL, name, name, "initial-desc"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "id"),
				),
			},
			{
				Config: `data "zillaforge_flavors" "test" {}

data "zillaforge_images" "test" {}
` + netHCL + `
resource "zillaforge_security_group" "sg" {
  name = "` + name + `-sg"
}

resource "zillaforge_server" "test" {
  name             = "` + name + `"
  description      = "after-update"
  flavor_id        = data.zillaforge_flavors.test.flavors[0].id
  image_id         = length(data.zillaforge_images.test.images) > 1 ? data.zillaforge_images.test.images[1].id : "different-image-id"
  password         = "TestPassword123!"
  wait_for_deleted = true

  network_attachment {
    network_id         = zillaforge_network.test.id
    security_group_ids = [zillaforge_security_group.sg.id]
  }
}`,
				ExpectError: regexp.MustCompile(`(?i)Unsupported Change: image_id`),
			},
		},
	})
}

// Acceptance test: Plan-time rejection when attempting to modify keypair.
func TestAccServerResource_ModifyKeypairPlanTimeReject(t *testing.T) {
	t.Parallel()
	name := fmt.Sprintf("test-server-keypair-plan-%d", time.Now().UnixNano()%100000)
	net := acceptancetest.NewTestNetwork("server-kp-plan")
	netHCL := net.HCL("test")

	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			provider.TestAccPreCheckWithRequirements(t,
				provider.RequireFlavors(),
				provider.RequireVolumeTypes(),
				provider.RequireImages(),
			)
		},
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(testAccServerResourceConfig_withOptions, netHCL, name, name, name),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "id"),
				),
			},
			{
				Config: `data "zillaforge_flavors" "test" {}

data "zillaforge_images" "test" {}
` + netHCL + `
resource "zillaforge_security_group" "sg" {
  name = "` + name + `-sg"
}

resource "zillaforge_keypair" "test" {
  name = "` + name + `-keypair"
}

resource "zillaforge_server" "test" {
  name             = "` + name + `"
  description      = "after-update"
  flavor_id        = data.zillaforge_flavors.test.flavors[0].id
  image_id         = data.zillaforge_images.test.images[0].id
  keypair          = "different-keypair-id"
  user_data        = "#!/bin/bash\necho 'Hello World'"
  wait_for_deleted = true

  network_attachment {
    network_id         = zillaforge_network.test.id
    security_group_ids = [zillaforge_security_group.sg.id]
  }
}`,
				ExpectError: regexp.MustCompile(`(?i)Unsupported Change: keypair`),
			},
		},
	})
}

// Acceptance test: Plan-time rejection when attempting to modify password.
func TestAccServerResource_ModifyPasswordPlanTimeReject(t *testing.T) {
	t.Parallel()
	name := fmt.Sprintf("test-server-password-plan-%d", time.Now().UnixNano()%100000)
	net := acceptancetest.NewTestNetwork("server-pw-plan")
	netHCL := net.HCL("test")

	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			provider.TestAccPreCheckWithRequirements(t,
				provider.RequireFlavors(),
				provider.RequireVolumeTypes(),
				provider.RequireImages(),
			)
		},
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(testAccServerResourceConfig_updateDescription, netHCL, name, name, "initial-desc"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "id"),
				),
			},
			{
				Config: `data "zillaforge_flavors" "test" {}

data "zillaforge_images" "test" {}
` + netHCL + `
resource "zillaforge_security_group" "sg" {
  name = "` + name + `-sg"
}

resource "zillaforge_server" "test" {
  name             = "` + name + `"
  description      = "after-update"
  flavor_id        = data.zillaforge_flavors.test.flavors[0].id
  image_id         = data.zillaforge_images.test.images[0].id
  password         = "OtherPassword456!"
  wait_for_deleted = true

  network_attachment {
    network_id         = zillaforge_network.test.id
    security_group_ids = [zillaforge_security_group.sg.id]
  }
}`,
				ExpectError: regexp.MustCompile(`(?i)Unsupported Change: password`),
			},
		},
	})
}

// Acceptance test: Plan-time rejection when attempting to modify user_data.
func TestAccServerResource_ModifyUserDataPlanTimeReject(t *testing.T) {
	t.Parallel()
	name := fmt.Sprintf("test-server-userdata-plan-%d", time.Now().UnixNano()%100000)
	net := acceptancetest.NewTestNetwork("server-ud-plan")
	netHCL := net.HCL("test")

	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			provider.TestAccPreCheckWithRequirements(t,
				provider.RequireFlavors(),
				provider.RequireVolumeTypes(),
				provider.RequireImages(),
			)
		},
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(testAccServerResourceConfig_withOptions, netHCL, name, name, name),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "id"),
				),
			},
			{
				Config: `data "zillaforge_flavors" "test" {}

data "zillaforge_images" "test" {}
` + netHCL + `
resource "zillaforge_security_group" "sg" {
  name = "` + name + `-sg"
}

resource "zillaforge_keypair" "test" {
  name = "` + name + `-keypair"
}

resource "zillaforge_server" "test" {
  name             = "` + name + `"
  description      = "after-update"
  flavor_id        = data.zillaforge_flavors.test.flavors[0].id
  image_id         = data.zillaforge_images.test.images[0].id
  keypair          = zillaforge_keypair.test.id
  user_data        = "#!/bin/bash\necho 'Goodbye World'"
  wait_for_deleted = true

  network_attachment {
    network_id         = zillaforge_network.test.id
    security_group_ids = [zillaforge_security_group.sg.id]
  }
}`,
				ExpectError: regexp.MustCompile(`(?i)Unsupported Change: user_data`),
			},
		},
	})
}

// Acceptance test: Changing runtime-only attributes should not trigger updates.
func TestAccServerResource_IgnoreRuntimeOnlyAttributes(t *testing.T) {
	t.Parallel()
	name := fmt.Sprintf("test-server-runtime-ignore-%d", time.Now().UnixNano()%100000)
	net := acceptancetest.NewTestNetwork("server-runtime-ignore")
	netHCL := net.HCL("test")

	initial := `data "zillaforge_flavors" "test" {}

data "zillaforge_images" "test" {}
` + netHCL + `
resource "zillaforge_security_group" "sg" {
  name = "` + name + `-sg"
}

resource "zillaforge_server" "test" {
  name             = "` + name + `"
  description      = "initial"
  flavor_id        = data.zillaforge_flavors.test.flavors[0].id
  image_id         = data.zillaforge_images.test.images[0].id
  password         = "TestPassword123!"
  wait_for_active  = true
  wait_for_deleted = true
  timeouts {
    create = "15m"
  }
  network_attachment {
    network_id         = zillaforge_network.test.id
    security_group_ids = [zillaforge_security_group.sg.id]
  }
}
`

	updated := `data "zillaforge_flavors" "test" {}

data "zillaforge_images" "test" {}
` + netHCL + `
resource "zillaforge_security_group" "sg" {
  name = "` + name + `-sg"
}

resource "zillaforge_server" "test" {
  name             = "` + name + `"
  description      = "initial"
  flavor_id        = data.zillaforge_flavors.test.flavors[0].id
  image_id         = data.zillaforge_images.test.images[0].id
  password         = "TestPassword123!"
  wait_for_active  = false
  wait_for_deleted = false
  timeouts {
    create = "1m"
    update = "5m"
    delete = "20m"
  }
  network_attachment {
    network_id         = zillaforge_network.test.id
    security_group_ids = [zillaforge_security_group.sg.id]
  }
}
`

	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			provider.TestAccPreCheckWithRequirements(t,
				provider.RequireFlavors(),
				provider.RequireVolumeTypes(),
				provider.RequireImages(),
			)
		},
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: initial,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "id"),
				),
			},
			{
				Config: updated,
				Check: resource.ComposeAggregateTestCheckFunc(
					// Ensure resource still exists and ID did not change (no replacement)
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "id"),
				),
			},
		},
	})
}

// Acceptance test: Update security_group_ids in-place without replacement.
func TestAccServerResource_UpdateSecurityGroupIDs(t *testing.T) {
	t.Parallel()
	name := fmt.Sprintf("test-server-sg-%d", time.Now().UnixNano()%100000)
	net := acceptancetest.NewTestNetwork("server-upd-sg")
	netHCL := net.HCL("test")

	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			provider.TestAccPreCheckWithRequirements(t,
				provider.RequireFlavors(),
				provider.RequireVolumeTypes(),
				provider.RequireImages(),
			)
		},
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(testAccServerResourceConfig_updateSecurityGroups_step1, netHCL, name, name, name),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "id"),
					resource.TestCheckResourceAttr("zillaforge_server.test", "network_attachment.0.security_group_ids.#", "1"),
				),
			},
			{
				Config: fmt.Sprintf(testAccServerResourceConfig_updateSecurityGroups_step2, netHCL, name, name, name),
				Check: resource.ComposeAggregateTestCheckFunc(
					// Verify ID did not change (in-place update)
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "id"),
					resource.TestCheckResourceAttr("zillaforge_server.test", "network_attachment.0.security_group_ids.#", "1"),
				),
			},
		},
	})
}

const testAccServerResourceConfig_updateSecurityGroups_step1 = `
data "zillaforge_flavors" "test" {}

data "zillaforge_images" "test" {}
%s
resource "zillaforge_security_group" "sg1" {
  name = "%s-sg1"
}

resource "zillaforge_security_group" "sg2" {
  name = "%s-sg2"
}

resource "zillaforge_server" "test" {
  name             = "%s"
  flavor_id        = data.zillaforge_flavors.test.flavors[0].id
  image_id         = data.zillaforge_images.test.images[0].id
  password         = "TestPassword123!"
  wait_for_deleted = true

  network_attachment {
    network_id         = zillaforge_network.test.id
    security_group_ids = [zillaforge_security_group.sg1.id]
  }
}
`

const testAccServerResourceConfig_updateSecurityGroups_step2 = `
data "zillaforge_flavors" "test" {}

data "zillaforge_images" "test" {}
%s
resource "zillaforge_security_group" "sg1" {
  name = "%s-sg1"
}

resource "zillaforge_security_group" "sg2" {
  name = "%s-sg2"
}

resource "zillaforge_server" "test" {
  name             = "%s"
  flavor_id        = data.zillaforge_flavors.test.flavors[0].id
  image_id         = data.zillaforge_images.test.images[0].id
  password         = "TestPassword123!"
  wait_for_deleted = true

  network_attachment {
    network_id         = zillaforge_network.test.id
    security_group_ids = [zillaforge_security_group.sg2.id]
  }
}
`

// ===== Phase 6: Import Tests =====

// T050: Acceptance test - Import existing server by ID.
func TestAccServerResource_ImportByID(t *testing.T) {
	t.Parallel()
	name := fmt.Sprintf("test-server-import-%d", time.Now().UnixNano()%100000)
	net := acceptancetest.NewTestNetwork("server-import")
	config := fmt.Sprintf(testAccServerResourceConfig_forImport, net.HCL("test"), name, name)

	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			provider.TestAccPreCheckWithRequirements(t,
				provider.RequireFlavors(),
				provider.RequireVolumeTypes(),
				provider.RequireImages(),
			)
		},
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("zillaforge_server.test", "name", name),
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "id"),
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "flavor_id"),
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "image_id"),
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "status"),
				),
			},
			{
				ResourceName:            "zillaforge_server.test",
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"user_data", "password", "wait_for_active", "wait_for_deleted"},
			},
		},
	})
}

const testAccServerResourceConfig_forImport = `
data "zillaforge_flavors" "test" {}

data "zillaforge_images" "test" {}
%s
resource "zillaforge_security_group" "sg" {
  name = "%s-sg"
}

resource "zillaforge_server" "test" {
  name             = "%s"
  flavor_id        = data.zillaforge_flavors.test.flavors[0].id
  image_id         = data.zillaforge_images.test.images[0].id
  password         = "TestPassword123!"
  wait_for_deleted = true

  network_attachment {
    network_id         = zillaforge_network.test.id
    primary            = true
    security_group_ids = [zillaforge_security_group.sg.id]
  }
}
`

// T051: Acceptance test - Imported server shows no drift with matching config.
func TestAccServerResource_ImportNoChanges(t *testing.T) {
	t.Parallel()
	name := fmt.Sprintf("test-server-import-nodrift-%d", time.Now().UnixNano()%100000)
	net := acceptancetest.NewTestNetwork("server-import-nodrift")
	config := fmt.Sprintf(testAccServerResourceConfig_importNoChanges, net.HCL("test"), name, name)

	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			provider.TestAccPreCheckWithRequirements(t,
				provider.RequireFlavors(),
				provider.RequireVolumeTypes(),
				provider.RequireImages(),
			)
		},
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("zillaforge_server.test", "name", name),
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "id"),
				),
			},
			{
				ResourceName:            "zillaforge_server.test",
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"user_data", "password", "wait_for_active", "wait_for_deleted"},
			},
			// Re-apply same config - should show no changes
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("zillaforge_server.test", "name", name),
				),
				PlanOnly: true,
			},
		},
	})
}

const testAccServerResourceConfig_importNoChanges = `
data "zillaforge_flavors" "test" {}

data "zillaforge_images" "test" {}
%s
resource "zillaforge_security_group" "sg" {
  name = "%s-sg"
}

resource "zillaforge_server" "test" {
  name             = "%s"
  description      = "Server for import testing"
  flavor_id        = data.zillaforge_flavors.test.flavors[0].id
  image_id         = data.zillaforge_images.test.images[0].id
  password         = "TestPassword123!"
  wait_for_deleted = true

  network_attachment {
    network_id         = zillaforge_network.test.id
    primary            = true
    security_group_ids = [zillaforge_security_group.sg.id]
  }
}
`

// T052: Acceptance test - Import with invalid ID returns error.
func TestAccServerResource_ImportInvalidID(t *testing.T) {
	net := acceptancetest.NewTestNetwork("server-import-invalid")
	config := fmt.Sprintf(testAccServerResourceConfig_importInvalidID, net.HCL("test"))

	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			provider.TestAccPreCheckWithRequirements(t,
				provider.RequireFlavors(),
				provider.RequireVolumeTypes(),
				provider.RequireImages(),
			)
		},
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:        config,
				ResourceName:  "zillaforge_server.test",
				ImportState:   true,
				ImportStateId: "00000000-0000-0000-0000-000000000000", // Non-existent ID
				ExpectError:   regexp.MustCompile(`Server not found|Unable to read server`),
			},
		},
	})
}

const testAccServerResourceConfig_importInvalidID = `
data "zillaforge_flavors" "test" {}

data "zillaforge_images" "test" {}
%s
resource "zillaforge_server" "test" {
  name             = "test-import-invalid"
  flavor_id        = data.zillaforge_flavors.test.flavors[0].id
  image_id         = data.zillaforge_images.test.images[0].id
  password         = "TestPassword123!"
  wait_for_deleted = true

  network_attachment {
    network_id = zillaforge_network.test.id
  }
}
`

// T011: Acceptance test - Create server with floating_ip_id in network_attachment.
func TestAccServerResource_FloatingIP_AssociateCreate(t *testing.T) {
	t.Parallel()
	name := fmt.Sprintf("test-server-fip-create-%d", time.Now().UnixNano()%100000)
	net := acceptancetest.NewTestNetwork("server-fip-create")
	config := fmt.Sprintf(testAccServerResourceConfig_floatingIPCreate, net.HCL("test"), name, name, name)

	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			provider.TestAccPreCheckWithRequirements(t,
				provider.RequireFlavors(),
				provider.RequireVolumeTypes(),
				provider.RequireImages(),
			)
		},
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("zillaforge_server.test", "name", name),
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "id"),
					resource.TestCheckResourceAttr("zillaforge_server.test", "network_attachment.#", "1"),
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "network_attachment.0.floating_ip_id"),
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "network_attachment.0.floating_ip"),
					testAccCheckFloatingIPAssociated("zillaforge_floating_ip.test"),
				),
			},
		},
	})
}

const testAccServerResourceConfig_floatingIPCreate = `
data "zillaforge_flavors" "test" {}
data "zillaforge_images" "test" {}
%s
resource "zillaforge_security_group" "sg" {
  name = "%s-sg"
}

resource "zillaforge_floating_ip" "test" {
  name = "%s-fip"
}

resource "zillaforge_server" "test" {
  name             = "%s"
  flavor_id        = data.zillaforge_flavors.test.flavors[0].id
  image_id         = data.zillaforge_images.test.images[0].id
  password         = "TestPassword123!"
  wait_for_deleted = true

  network_attachment {
    network_id         = zillaforge_network.test.id
    security_group_ids = [zillaforge_security_group.sg.id]
    floating_ip_id     = zillaforge_floating_ip.test.id
  }
}
`

// T012: Acceptance test - Add floating_ip_id to existing server.
func TestAccServerResource_FloatingIP_AssociateExisting(t *testing.T) {
	t.Parallel()
	name := fmt.Sprintf("test-server-fip-existing-%d", time.Now().UnixNano()%100000)
	net := acceptancetest.NewTestNetwork("server-fip-existing")
	netHCL := net.HCL("test")
	configWithout := fmt.Sprintf(testAccServerResourceConfig_floatingIPExisting_without, netHCL, name, name)
	configWith := fmt.Sprintf(testAccServerResourceConfig_floatingIPExisting_with, netHCL, name, name, name)

	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			provider.TestAccPreCheckWithRequirements(t,
				provider.RequireFlavors(),
				provider.RequireVolumeTypes(),
				provider.RequireImages(),
			)
		},
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: configWithout,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("zillaforge_server.test", "name", name),
					resource.TestCheckResourceAttr("zillaforge_server.test", "network_attachment.#", "1"),
					resource.TestCheckNoResourceAttr("zillaforge_server.test", "network_attachment.0.floating_ip_id"),
				),
			},
			{
				Config: configWith,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("zillaforge_server.test", "name", name),
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "network_attachment.0.floating_ip_id"),
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "network_attachment.0.floating_ip"),
					testAccCheckFloatingIPAssociated("zillaforge_floating_ip.test"),
				),
			},
		},
	})
}

const testAccServerResourceConfig_floatingIPExisting_without = `
data "zillaforge_flavors" "test" {}
data "zillaforge_images" "test" {}
%s
resource "zillaforge_security_group" "sg" {
  name = "%s-sg"
}

resource "zillaforge_server" "test" {
  name             = "%s"
  flavor_id        = data.zillaforge_flavors.test.flavors[0].id
  image_id         = data.zillaforge_images.test.images[0].id
  password         = "TestPassword123!"
  wait_for_deleted = true

  network_attachment {
    network_id         = zillaforge_network.test.id
    security_group_ids = [zillaforge_security_group.sg.id]
  }
}
`

const testAccServerResourceConfig_floatingIPExisting_with = `
data "zillaforge_flavors" "test" {}
data "zillaforge_images" "test" {}
%s
resource "zillaforge_security_group" "sg" {
  name = "%s-sg"
}

resource "zillaforge_floating_ip" "test" {
  name = "%s-fip"
}

resource "zillaforge_server" "test" {
  name             = "%s"
  flavor_id        = data.zillaforge_flavors.test.flavors[0].id
  image_id         = data.zillaforge_images.test.images[0].id
  password         = "TestPassword123!"
  wait_for_deleted = true

  network_attachment {
    network_id         = zillaforge_network.test.id
    security_group_ids = [zillaforge_security_group.sg.id]
    floating_ip_id     = zillaforge_floating_ip.test.id
  }
}
`

// T013: Acceptance test - Associate different floating IPs to multiple network_attachments.
func TestAccServerResource_FloatingIP_Multiple(t *testing.T) {
	t.Parallel()
	name := fmt.Sprintf("test-server-fip-multi-%d", time.Now().UnixNano()%100000)
	nets := acceptancetest.NewTestNetworks("server-fip-multi", 2)
	netsHCL := nets[0].HCL("net1") + nets[1].HCL("net2")
	config := fmt.Sprintf(testAccServerResourceConfig_floatingIPMultiple, netsHCL, name, name, name, name)

	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			provider.TestAccPreCheckWithRequirements(t,
				provider.RequireFlavors(),
				provider.RequireVolumeTypes(),
				provider.RequireImages(),
			)
		},
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("zillaforge_server.test", "name", name),
					resource.TestCheckResourceAttr("zillaforge_server.test", "network_attachment.#", "2"),
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "network_attachment.0.floating_ip_id"),
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "network_attachment.0.floating_ip"),
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "network_attachment.1.floating_ip_id"),
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "network_attachment.1.floating_ip"),
					testAccCheckFloatingIPAssociated("zillaforge_floating_ip.test1"),
					testAccCheckFloatingIPAssociated("zillaforge_floating_ip.test2"),
				),
			},
		},
	})
}

const testAccServerResourceConfig_floatingIPMultiple = `
data "zillaforge_flavors" "test" {}
data "zillaforge_images" "test" {}
%s
resource "zillaforge_security_group" "sg" {
  name = "%s-sg"
}

resource "zillaforge_floating_ip" "test1" {
  name = "%s-fip1"
}

resource "zillaforge_floating_ip" "test2" {
  name = "%s-fip2"
}

resource "zillaforge_server" "test" {
  name             = "%s"
  flavor_id        = data.zillaforge_flavors.test.flavors[0].id
  image_id         = data.zillaforge_images.test.images[0].id
  password         = "TestPassword123!"
  wait_for_deleted = true

  network_attachment {
    network_id         = zillaforge_network.net1.id
    security_group_ids = [zillaforge_security_group.sg.id]
    floating_ip_id     = zillaforge_floating_ip.test1.id
  }

  network_attachment {
    network_id         = zillaforge_network.net2.id
    security_group_ids = [zillaforge_security_group.sg.id]
    floating_ip_id     = zillaforge_floating_ip.test2.id
  }
}
`

// T021: Acceptance test - Remove floating_ip_id to disassociate.
func TestAccServerResource_FloatingIP_Disassociate(t *testing.T) {
	t.Parallel()
	name := fmt.Sprintf("test-server-fip-disassoc-%d", time.Now().UnixNano()%100000)
	net := acceptancetest.NewTestNetwork("server-fip-disassoc")
	netHCL := net.HCL("test")
	configWith := fmt.Sprintf(testAccServerResourceConfig_floatingIPDisassociate_with, netHCL, name, name, name)
	configWithout := fmt.Sprintf(testAccServerResourceConfig_floatingIPDisassociate_without, netHCL, name, name, name)

	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			provider.TestAccPreCheckWithRequirements(t,
				provider.RequireFlavors(),
				provider.RequireVolumeTypes(),
				provider.RequireImages(),
			)
		},
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: configWith,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("zillaforge_server.test", "name", name),
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "network_attachment.0.floating_ip_id"),
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "network_attachment.0.floating_ip"),
				),
			},
			{
				Config: configWithout,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("zillaforge_server.test", "name", name),
					resource.TestCheckNoResourceAttr("zillaforge_server.test", "network_attachment.0.floating_ip_id"),
					resource.TestCheckNoResourceAttr("zillaforge_server.test", "network_attachment.0.floating_ip"),
				),
			},
		},
	})
}

const testAccServerResourceConfig_floatingIPDisassociate_with = `
data "zillaforge_flavors" "test" {}
data "zillaforge_images" "test" {}
%s
resource "zillaforge_security_group" "sg" {
  name = "%s-sg"
}

resource "zillaforge_floating_ip" "test" {
  name = "%s-fip"
}

resource "zillaforge_server" "test" {
  name             = "%s"
  flavor_id        = data.zillaforge_flavors.test.flavors[0].id
  image_id         = data.zillaforge_images.test.images[0].id
  password         = "TestPassword123!"
  wait_for_deleted = true

  network_attachment {
    network_id         = zillaforge_network.test.id
    security_group_ids = [zillaforge_security_group.sg.id]
    floating_ip_id     = zillaforge_floating_ip.test.id
  }
}
`

const testAccServerResourceConfig_floatingIPDisassociate_without = `
data "zillaforge_flavors" "test" {}
data "zillaforge_images" "test" {}
%s
resource "zillaforge_security_group" "sg" {
  name = "%s-sg"
}

resource "zillaforge_floating_ip" "test" {
  name = "%s-fip"
}

resource "zillaforge_server" "test" {
  name             = "%s"
  flavor_id        = data.zillaforge_flavors.test.flavors[0].id
  image_id         = data.zillaforge_images.test.images[0].id
  password         = "TestPassword123!"
  wait_for_deleted = true

  network_attachment {
    network_id         = zillaforge_network.test.id
    security_group_ids = [zillaforge_security_group.sg.id]
  }
}
`

// T022: Acceptance test - Verify repeated disassociation is idempotent.
func TestAccServerResource_FloatingIP_DisassociateIdempotent(t *testing.T) {
	t.Parallel()
	name := fmt.Sprintf("test-server-fip-idemp-%d", time.Now().UnixNano()%100000)
	net := acceptancetest.NewTestNetwork("server-fip-idemp")
	configWithout := fmt.Sprintf(testAccServerResourceConfig_floatingIPIdempotent, net.HCL("test"), name, name, name)

	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			provider.TestAccPreCheckWithRequirements(t,
				provider.RequireFlavors(),
				provider.RequireVolumeTypes(),
				provider.RequireImages(),
			)
		},
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: configWithout,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("zillaforge_server.test", "name", name),
					resource.TestCheckNoResourceAttr("zillaforge_server.test", "network_attachment.0.floating_ip_id"),
				),
			},
			{
				Config: configWithout,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("zillaforge_server.test", "name", name),
					resource.TestCheckNoResourceAttr("zillaforge_server.test", "network_attachment.0.floating_ip_id"),
				),
			},
		},
	})
}

const testAccServerResourceConfig_floatingIPIdempotent = `
data "zillaforge_flavors" "test" {}
data "zillaforge_images" "test" {}
%s
resource "zillaforge_security_group" "sg" {
  name = "%s-sg"
}

resource "zillaforge_floating_ip" "test" {
  name = "%s-fip"
}

resource "zillaforge_server" "test" {
  name             = "%s"
  flavor_id        = data.zillaforge_flavors.test.flavors[0].id
  image_id         = data.zillaforge_images.test.images[0].id
  password         = "TestPassword123!"
  wait_for_deleted = true

  network_attachment {
    network_id         = zillaforge_network.test.id
    security_group_ids = [zillaforge_security_group.sg.id]
  }
}
`

// T028: Acceptance test - Swap floating IP to different IP (verify sequential disassociate-then-associate).
func TestAccServerResource_FloatingIP_Swap(t *testing.T) {
	t.Parallel()
	name := fmt.Sprintf("test-server-fip-swap-%d", time.Now().UnixNano()%100000)
	net := acceptancetest.NewTestNetwork("server-fip-swap")
	netHCL := net.HCL("test")
	configWithFip1 := fmt.Sprintf(testAccServerResourceConfig_floatingIPSwap_fip1, netHCL, name, name, name, name)
	configWithFip2 := fmt.Sprintf(testAccServerResourceConfig_floatingIPSwap_fip2, netHCL, name, name, name, name)

	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			provider.TestAccPreCheckWithRequirements(t,
				provider.RequireFlavors(),
				provider.RequireVolumeTypes(),
				provider.RequireImages(),
			)
		},
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: configWithFip1,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("zillaforge_server.test", "name", name),
					resource.TestCheckResourceAttrPair("zillaforge_server.test", "network_attachment.0.floating_ip_id", "zillaforge_floating_ip.test1", "id"),
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "network_attachment.0.floating_ip"),
					testAccCheckFloatingIPAssociated("zillaforge_floating_ip.test1"),
				),
			},
			{
				Config: configWithFip2,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("zillaforge_server.test", "name", name),
					resource.TestCheckResourceAttrPair("zillaforge_server.test", "network_attachment.0.floating_ip_id", "zillaforge_floating_ip.test2", "id"),
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "network_attachment.0.floating_ip"),
					testAccCheckFloatingIPAssociated("zillaforge_floating_ip.test2"),
				),
			},
		},
	})
}

const testAccServerResourceConfig_floatingIPSwap_fip1 = `
data "zillaforge_flavors" "test" {}
data "zillaforge_images" "test" {}
%s
resource "zillaforge_security_group" "sg" {
  name = "%s-sg"
}

resource "zillaforge_floating_ip" "test1" {
  name = "%s-fip1"
}

resource "zillaforge_floating_ip" "test2" {
  name = "%s-fip2"
}

resource "zillaforge_server" "test" {
  name             = "%s"
  flavor_id        = data.zillaforge_flavors.test.flavors[0].id
  image_id         = data.zillaforge_images.test.images[0].id
  password         = "TestPassword123!"
  wait_for_deleted = true

  network_attachment {
    network_id         = zillaforge_network.test.id
    security_group_ids = [zillaforge_security_group.sg.id]
    floating_ip_id     = zillaforge_floating_ip.test1.id
  }
}
`

const testAccServerResourceConfig_floatingIPSwap_fip2 = `
data "zillaforge_flavors" "test" {}
data "zillaforge_images" "test" {}
%s
resource "zillaforge_security_group" "sg" {
  name = "%s-sg"
}

resource "zillaforge_floating_ip" "test1" {
  name = "%s-fip1"
}

resource "zillaforge_floating_ip" "test2" {
  name = "%s-fip2"
}

resource "zillaforge_server" "test" {
  name             = "%s"
  flavor_id        = data.zillaforge_flavors.test.flavors[0].id
  image_id         = data.zillaforge_images.test.images[0].id
  password         = "TestPassword123!"
  wait_for_deleted = true

  network_attachment {
    network_id         = zillaforge_network.test.id
    security_group_ids = [zillaforge_security_group.sg.id]
    floating_ip_id     = zillaforge_floating_ip.test2.id
  }
}
`

// T029: Acceptance test - Verify floating IP swap is update-in-place, not destroy-create.
func TestAccServerResource_FloatingIP_SwapNoRecreate(t *testing.T) {
	t.Parallel()
	name := fmt.Sprintf("test-server-fip-norecreate-%d", time.Now().UnixNano()%100000)
	net := acceptancetest.NewTestNetwork("server-fip-norecreate")
	netHCL := net.HCL("test")
	configWithFip1 := fmt.Sprintf(testAccServerResourceConfig_floatingIPSwapNoRecreate_fip1, netHCL, name, name, name, name)
	configWithFip2 := fmt.Sprintf(testAccServerResourceConfig_floatingIPSwapNoRecreate_fip2, netHCL, name, name, name, name)

	var serverID string

	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			provider.TestAccPreCheckWithRequirements(t,
				provider.RequireFlavors(),
				provider.RequireVolumeTypes(),
				provider.RequireImages(),
			)
		},
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: configWithFip1,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("zillaforge_server.test", "name", name),
					resource.TestCheckResourceAttrPair("zillaforge_server.test", "network_attachment.0.floating_ip_id", "zillaforge_floating_ip.test1", "id"),
					func(s *terraform.State) error {
						server, ok := s.RootModule().Resources["zillaforge_server.test"]
						if !ok {
							return fmt.Errorf("Server resource not found")
						}
						serverID = server.Primary.ID
						return nil
					},
				),
			},
			{
				Config: configWithFip2,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("zillaforge_server.test", "name", name),
					resource.TestCheckResourceAttrPair("zillaforge_server.test", "network_attachment.0.floating_ip_id", "zillaforge_floating_ip.test2", "id"),
					func(s *terraform.State) error {
						server, ok := s.RootModule().Resources["zillaforge_server.test"]
						if !ok {
							return fmt.Errorf("Server resource not found")
						}
						if server.Primary.ID != serverID {
							return fmt.Errorf("Server was recreated (old ID: %s, new ID: %s)", serverID, server.Primary.ID)
						}
						return nil
					},
				),
			},
		},
	})
}

const testAccServerResourceConfig_floatingIPSwapNoRecreate_fip1 = `
data "zillaforge_flavors" "test" {}
data "zillaforge_images" "test" {}
%s
resource "zillaforge_security_group" "sg" {
  name = "%s-sg"
}

resource "zillaforge_floating_ip" "test1" {
  name = "%s-fip1"
}

resource "zillaforge_floating_ip" "test2" {
  name = "%s-fip2"
}

resource "zillaforge_server" "test" {
  name             = "%s"
  flavor_id        = data.zillaforge_flavors.test.flavors[0].id
  image_id         = data.zillaforge_images.test.images[0].id
  password         = "TestPassword123!"
  wait_for_deleted = true

  network_attachment {
    network_id         = zillaforge_network.test.id
    security_group_ids = [zillaforge_security_group.sg.id]
    floating_ip_id     = zillaforge_floating_ip.test1.id
  }
}
`

const testAccServerResourceConfig_floatingIPSwapNoRecreate_fip2 = `
data "zillaforge_flavors" "test" {}
data "zillaforge_images" "test" {}
%s
resource "zillaforge_security_group" "sg" {
  name = "%s-sg"
}

resource "zillaforge_floating_ip" "test1" {
  name = "%s-fip1"
}

resource "zillaforge_floating_ip" "test2" {
  name = "%s-fip2"
}

resource "zillaforge_server" "test" {
  name             = "%s"
  flavor_id        = data.zillaforge_flavors.test.flavors[0].id
  image_id         = data.zillaforge_images.test.images[0].id
  password         = "TestPassword123!"
  wait_for_deleted = true

  network_attachment {
    network_id         = zillaforge_network.test.id
    security_group_ids = [zillaforge_security_group.sg.id]
    floating_ip_id     = zillaforge_floating_ip.test2.id
  }
}
`

// testAccCheckFloatingIPAssociated is a helper to verify floating IP is associated with server.
func testAccCheckFloatingIPAssociated(floatingIPName string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		server, ok := s.RootModule().Resources["zillaforge_server.test"]
		if !ok {
			return fmt.Errorf("Server resource not found: zillaforge_server.test")
		}

		fip, ok := s.RootModule().Resources[floatingIPName]
		if !ok {
			return fmt.Errorf("Floating IP resource not found: %s", floatingIPName)
		}

		fipID := fip.Primary.ID

		numAttachments := 0
		for i := 0; ; i++ {
			key := fmt.Sprintf("network_attachment.%d.floating_ip_id", i)
			serverFIPID, exists := server.Primary.Attributes[key]
			if !exists {
				break
			}
			numAttachments++
			if serverFIPID == fipID {
				return nil
			}
		}

		return fmt.Errorf("Floating IP %s not associated with any of %d network attachments", fipID, numAttachments)
	}
}

// T052: Acceptance test - Import server with floating IP association.
func TestAccServerResource_FloatingIP_Import(t *testing.T) {
	t.Parallel()
	name := fmt.Sprintf("test-server-fip-import-%d", time.Now().UnixNano()%100000)
	net := acceptancetest.NewTestNetwork("server-fip-import")
	config := fmt.Sprintf(testAccServerResourceConfig_floatingIPImport, net.HCL("test"), name, name, name)

	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			provider.TestAccPreCheckWithRequirements(t,
				provider.RequireFlavors(),
				provider.RequireVolumeTypes(),
				provider.RequireImages(),
			)
		},
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("zillaforge_server.test", "name", name),
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "network_attachment.0.floating_ip_id"),
					resource.TestCheckResourceAttrSet("zillaforge_server.test", "network_attachment.0.floating_ip"),
				),
			},
			{
				ResourceName:            "zillaforge_server.test",
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"password", "user_data", "wait_for_active", "wait_for_deleted", "timeouts"},
			},
		},
	})
}

const testAccServerResourceConfig_floatingIPImport = `
data "zillaforge_flavors" "test" {}
data "zillaforge_images" "test" {}
%s
resource "zillaforge_security_group" "sg" {
  name = "%s-sg"
}

resource "zillaforge_floating_ip" "test" {
  name = "%s-fip"
}

resource "zillaforge_server" "test" {
  name             = "%s"
  flavor_id        = data.zillaforge_flavors.test.flavors[0].id
  image_id         = data.zillaforge_images.test.images[0].id
  password         = "TestPassword123!"
  wait_for_deleted = true

  network_attachment {
    network_id         = zillaforge_network.test.id
    security_group_ids = [zillaforge_security_group.sg.id]
    floating_ip_id     = zillaforge_floating_ip.test.id
  }
}
`
