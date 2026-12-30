// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package resource_test

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/Zillaforge/terraform-provider-zillaforge/internal/provider"
	"github.com/Zillaforge/terraform-provider-zillaforge/internal/vps/helper"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func testAccVolumePrerequisites(t *testing.T, extra ...provider.RequireOpt) string {
	t.Helper()
	if os.Getenv(resource.EnvTfAcc) == "" {
		t.Skip("Acceptance tests skipped unless env 'TF_ACC' set")
	}
	opts := append([]provider.RequireOpt{provider.RequireVolumeTypes()}, extra...)
	provider.TestAccPreCheckWithRequirements(t, opts...)
	return provider.TestAccFirstVolumeType(t)
}

func TestAccVolumeResource_CRUDExtendImport(t *testing.T) {
	t.Parallel()
	volType := testAccVolumePrerequisites(t)
	name := fmt.Sprintf("tf-acc-vol-%d", time.Now().UnixNano()%100000)
	nameUpdated := name + "-upd"
	var volumeID string

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { provider.TestAccPreCheckWithRequirements(t, provider.RequireVolumeTypes()) },
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		CheckDestroy: func(_ *terraform.State) error {
			if volumeID == "" {
				return nil
			}
			proj := provider.TestAccProjectClient(t)
			_, err := proj.VPS().Volumes().Get(t.Context(), volumeID)
			if helper.IsNotFound(err) {
				return nil
			}
			if err == nil {
				return fmt.Errorf("volume %s still exists after destroy", volumeID)
			}
			return fmt.Errorf("unexpected error checking destroyed volume %s: %w", volumeID, err)
		},
		Steps: []resource.TestStep{
			{
				Config: testAccVolumeConfig(name, "initial description", volType, 10),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("zillaforge_volume.test", "name", name),
					resource.TestCheckResourceAttr("zillaforge_volume.test", "description", "initial description"),
					resource.TestCheckResourceAttr("zillaforge_volume.test", "type", volType),
					resource.TestCheckResourceAttr("zillaforge_volume.test", "size", "10"),
					resource.TestCheckResourceAttr("zillaforge_volume.test", "status", "available"),
					resource.TestCheckResourceAttrSet("zillaforge_volume.test", "id"),
					resource.TestCheckResourceAttrSet("zillaforge_volume.test", "created_at"),
					resource.TestCheckResourceAttrWith("zillaforge_volume.test", "id", func(v string) error {
						volumeID = v
						return nil
					}),
				),
			},
			{
				// In-place metadata update and extension.
				Config: testAccVolumeConfig(nameUpdated, "updated description", volType, 15),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("zillaforge_volume.test", "name", nameUpdated),
					resource.TestCheckResourceAttr("zillaforge_volume.test", "description", "updated description"),
					resource.TestCheckResourceAttr("zillaforge_volume.test", "size", "15"),
					resource.TestCheckResourceAttr("zillaforge_volume.test", "status", "available"),
					resource.TestCheckResourceAttrWith("zillaforge_volume.test", "id", func(v string) error {
						if v != volumeID {
							return fmt.Errorf("expected volume ID %s unchanged, got %s", volumeID, v)
						}
						return nil
					}),
				),
			},
			{
				ResourceName:      "zillaforge_volume.test",
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				Config:   testAccVolumeConfig(nameUpdated, "updated description", volType, 15),
				PlanOnly: true,
			},
		},
	})
}

func testAccVolumeConfig(name, description, volType string, size int) string {
	return fmt.Sprintf(`
resource "zillaforge_volume" "test" {
  name        = %q
  description = %q
  type        = %q
  size        = %d
}
`, name, description, volType, size)
}
