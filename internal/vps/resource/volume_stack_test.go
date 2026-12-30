// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package resource_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/Zillaforge/terraform-provider-zillaforge/internal/acceptancetest"
	"github.com/Zillaforge/terraform-provider-zillaforge/internal/provider"
	"github.com/Zillaforge/terraform-provider-zillaforge/internal/vps/helper"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func TestAccVolumeStack_FullLifecycle(t *testing.T) {
	t.Parallel()
	volType := testAccVolumePrerequisites(t,
		provider.RequireFlavors(),
		provider.RequireImages(),
	)
	prefix := fmt.Sprintf("tf-acc-volstack-%d", time.Now().UnixNano()%100000)
	srvName := prefix + "-srv"
	net := acceptancetest.NewTestNetwork("volume-stack")
	cfg := testAccVolumeStackConfig(net.HCL("test"), prefix, srvName, volType)

	var serverID, volumeID string

	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			provider.TestAccPreCheckWithRequirements(t,
				provider.RequireFlavors(),
				provider.RequireVolumeTypes(),
				provider.RequireImages(),
			)
		},
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		CheckDestroy: func(_ *terraform.State) error {
			proj := provider.TestAccProjectClient(t)
			if volumeID != "" {
				if _, err := proj.VPS().Volumes().Get(t.Context(), volumeID); !helper.IsNotFound(err) {
					return fmt.Errorf("expected HTTP 404 for destroyed volume %s, got err=%v", volumeID, err)
				}
			}
			if serverID != "" {
				if _, err := proj.VPS().Servers().Get(t.Context(), serverID); !helper.IsNotFound(err) {
					return fmt.Errorf("expected HTTP 404 for destroyed server %s, got err=%v", serverID, err)
				}
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: cfg,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.zillaforge_volumes.by_id", "volumes.#", "1"),
					resource.TestCheckResourceAttrPair("data.zillaforge_volumes.by_id", "volumes.0.id", "zillaforge_volume.test", "id"),
					resource.TestCheckResourceAttr("data.zillaforge_volumes.by_id", "volumes.0.attachments.#", "1"),
					resource.TestCheckResourceAttrPair("data.zillaforge_volumes.by_id", "volumes.0.attachments.0.server_id", "zillaforge_server.test", "id"),
					resource.TestCheckResourceAttr("data.zillaforge_volumes.by_id", "volumes.0.attachments.0.server_name", srvName),
					resource.TestCheckFunc(func(s *terraform.State) error {
						srvRS, ok := s.RootModule().Resources["zillaforge_server.test"]
						if !ok {
							return fmt.Errorf("zillaforge_server.test not found in state")
						}
						volRS, ok := s.RootModule().Resources["zillaforge_volume.test"]
						if !ok {
							return fmt.Errorf("zillaforge_volume.test not found in state")
						}
						serverID = srvRS.Primary.ID
						volumeID = volRS.Primary.ID

						proj := provider.TestAccProjectClient(t)
						if _, err := proj.VPS().Servers().Get(t.Context(), serverID); err != nil {
							return fmt.Errorf("VPS GET server %s failed after apply: %w", serverID, err)
						}
						if _, err := proj.VPS().Volumes().Get(t.Context(), volumeID); err != nil {
							return fmt.Errorf("VPS GET volume %s failed after apply: %w", volumeID, err)
						}
						return nil
					}),
				),
			},
			{
				Config:   cfg,
				PlanOnly: true,
			},
		},
	})
}

func testAccVolumeStackConfig(netHCL, prefix, srvName, volType string) string {
	return fmt.Sprintf(`
data "zillaforge_flavors" "test" {}
data "zillaforge_images" "test" {}
%s
resource "zillaforge_security_group" "sg" {
  name = "%s-sg"
}

resource "zillaforge_server" "test" {
  name             = %q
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

resource "zillaforge_volume_attachment" "test" {
  server_id = zillaforge_server.test.id
  volume_id = zillaforge_volume.test.id
}

data "zillaforge_volumes" "by_id" {
  id = zillaforge_volume.test.id

  depends_on = [zillaforge_volume_attachment.test]
}
`, netHCL, prefix, srvName, prefix, volType)
}
