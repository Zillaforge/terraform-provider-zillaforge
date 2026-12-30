// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package resource_test

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/Zillaforge/terraform-provider-zillaforge/internal/acceptancetest"
	"github.com/Zillaforge/terraform-provider-zillaforge/internal/provider"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

func TestAccVolumeAttachmentResource_AttachMoveDetachImport(t *testing.T) {
	t.Parallel()
	volType := testAccVolumePrerequisites(t,
		provider.RequireFlavors(),
		provider.RequireImages(),
	)
	prefix := fmt.Sprintf("tf-acc-volatt-%d", time.Now().UnixNano()%100000)
	netHCL := acceptancetest.NewTestNetwork("volume-attach").HCL("test")
	var volID string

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
				// Attach volume to server 1.
				Config: testAccVolumeAttachmentMoveConfig(netHCL, prefix, volType, "srv1", true),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("zillaforge_volume_attachment.test", "id"),
					resource.TestCheckResourceAttrPair("zillaforge_volume_attachment.test", "server_id", "zillaforge_server.srv1", "id"),
					resource.TestCheckResourceAttrPair("zillaforge_volume_attachment.test", "volume_id", "zillaforge_volume.test", "id"),
					resource.TestCheckResourceAttrWith("zillaforge_volume.test", "id", func(v string) error {
						volID = v
						return nil
					}),
				),
			},
			{
				// Import existing attachment.
				ResourceName:      "zillaforge_volume_attachment.test",
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				// Move attachment from server 1 to server 2 without replacing volume.
				Config: testAccVolumeAttachmentMoveConfig(netHCL, prefix, volType, "srv2", true),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair("zillaforge_volume_attachment.test", "server_id", "zillaforge_server.srv2", "id"),
					resource.TestCheckResourceAttrPair("zillaforge_volume_attachment.test", "volume_id", "zillaforge_volume.test", "id"),
					resource.TestCheckResourceAttrWith("zillaforge_volume.test", "id", func(v string) error {
						if v != volID {
							return fmt.Errorf("expected volume ID %s unchanged across move, got %s", volID, v)
						}
						return nil
					}),
				),
			},
			{
				// Detach by removing attachment while keeping servers and volume.
				Config: testAccVolumeAttachmentMoveConfig(netHCL, prefix, volType, "srv2", false),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrWith("zillaforge_volume.test", "id", func(v string) error {
						if v != volID {
							return fmt.Errorf("expected volume ID %s unchanged after detach, got %s", volID, v)
						}
						return nil
					}),
					resource.TestCheckResourceAttrSet("zillaforge_server.srv1", "id"),
					resource.TestCheckResourceAttrSet("zillaforge_server.srv2", "id"),
				),
			},
		},
	})
}

func TestAccVolumeAttachmentResource_ExtendInUse(t *testing.T) {
	t.Parallel()
	if os.Getenv(resource.EnvTfAcc) == "" {
		t.Skip("Acceptance tests skipped unless env 'TF_ACC' set")
	}
	if os.Getenv("TF_ACC_VOLUME_EXTEND_IN_USE") != "1" {
		t.Log("TF_ACC_VOLUME_EXTEND_IN_USE!=1: skipping extend-while-attached acceptance test")
		t.Skip("skipping extend-while-attached test: set TF_ACC_VOLUME_EXTEND_IN_USE=1 when the storage backend supports in-use volume extension")
	}
	t.Log("TF_ACC_VOLUME_EXTEND_IN_USE=1: running extend-while-attached acceptance test")

	volType := testAccVolumePrerequisites(t,
		provider.RequireFlavors(),
		provider.RequireImages(),
	)
	prefix := fmt.Sprintf("tf-acc-volext-%d", time.Now().UnixNano()%100000)
	netHCL := acceptancetest.NewTestNetwork("volume-extend").HCL("test")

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
				Config: testAccVolumeAttachmentExtendConfig(netHCL, prefix, volType, 10),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("zillaforge_volume.test", "size", "10"),
					resource.TestCheckResourceAttrSet("zillaforge_volume_attachment.test", "id"),
				),
			},
			{
				Config: testAccVolumeAttachmentExtendConfig(netHCL, prefix, volType, 15),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("zillaforge_volume.test", "size", "15"),
					resource.TestCheckResourceAttr("zillaforge_volume.test", "status", "in-use"),
					resource.TestCheckResourceAttrSet("zillaforge_volume_attachment.test", "id"),
				),
			},
		},
	})
}

func testAccVolumeAttachmentMoveConfig(netHCL, prefix, volType, targetServer string, includeAttachment bool) string {
	attBlock := ""
	if includeAttachment {
		attBlock = fmt.Sprintf(`
resource "zillaforge_volume_attachment" "test" {
  server_id = zillaforge_server.%s.id
  volume_id = zillaforge_volume.test.id
}
`, targetServer)
	}
	return fmt.Sprintf(`
data "zillaforge_flavors" "test" {}
data "zillaforge_images" "test" {}
%s
resource "zillaforge_security_group" "sg" {
  name = "%s-sg"
}

resource "zillaforge_server" "srv1" {
  name             = "%s-srv1"
  flavor_id        = data.zillaforge_flavors.test.flavors[0].id
  image_id         = data.zillaforge_images.test.images[0].id
  password         = "TestPassword123!"
  wait_for_deleted = true

  network_attachment {
    network_id         = zillaforge_network.test.id
    security_group_ids = [zillaforge_security_group.sg.id]
  }
}

resource "zillaforge_server" "srv2" {
  name             = "%s-srv2"
  flavor_id        = data.zillaforge_flavors.test.flavors[0].id
  image_id         = data.zillaforge_images.test.images[0].id
  password         = "TestPassword123!"
  wait_for_deleted = true

  network_attachment {
    network_id         = zillaforge_network.test.id
    security_group_ids = [zillaforge_security_group.sg.id]
  }
}

resource "zillaforge_volume" "test" {
  name = "%s-vol"
  type = %q
  size = 10
}
%s
`, netHCL, prefix, prefix, prefix, prefix, volType, attBlock)
}

func testAccVolumeAttachmentExtendConfig(netHCL, prefix, volType string, size int) string {
	return fmt.Sprintf(`
data "zillaforge_flavors" "test" {}
data "zillaforge_images" "test" {}
%s
resource "zillaforge_security_group" "sg" {
  name = "%s-sg"
}

resource "zillaforge_server" "srv" {
  name             = "%s-srv"
  flavor_id        = data.zillaforge_flavors.test.flavors[0].id
  image_id         = data.zillaforge_images.test.images[0].id
  password         = "TestPassword123!"
  wait_for_deleted = true

  network_attachment {
    network_id         = zillaforge_network.test.id
    security_group_ids = [zillaforge_security_group.sg.id]
  }
}

resource "zillaforge_volume" "test" {
  name = "%s-vol"
  type = %q
  size = %d
}

resource "zillaforge_volume_attachment" "test" {
  server_id = zillaforge_server.srv.id
  volume_id = zillaforge_volume.test.id
}
`, netHCL, prefix, prefix, prefix, volType, size)
}
