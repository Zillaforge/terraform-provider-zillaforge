// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package data_test

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/Zillaforge/terraform-provider-zillaforge/internal/provider"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

func TestAccVolumesDataSource_ListAndFilter(t *testing.T) {
	t.Parallel()
	if os.Getenv(resource.EnvTfAcc) == "" {
		t.Skip("Acceptance tests skipped unless env 'TF_ACC' set")
	}
	provider.TestAccPreCheckWithRequirements(t, provider.RequireVolumeTypes())
	volType := provider.TestAccFirstVolumeType(t)
	name := fmt.Sprintf("tf-acc-ds-vol-%d", time.Now().UnixNano()%100000)

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { provider.TestAccPreCheckWithRequirements(t, provider.RequireVolumeTypes()) },
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccVolumesDataSourceConfig(name, volType),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.zillaforge_volumes.by_id", "volumes.#", "1"),
					resource.TestCheckResourceAttrPair("data.zillaforge_volumes.by_id", "volumes.0.id", "zillaforge_volume.test", "id"),
					resource.TestCheckResourceAttr("data.zillaforge_volumes.by_id", "volumes.0.name", name),
					resource.TestCheckResourceAttr("data.zillaforge_volumes.by_id", "volumes.0.type", volType),
					resource.TestCheckResourceAttr("data.zillaforge_volumes.by_id", "volumes.0.size", "10"),
					resource.TestCheckResourceAttr("data.zillaforge_volumes.by_id", "volumes.0.status", "available"),
					resource.TestCheckResourceAttr("data.zillaforge_volumes.by_id", "volumes.0.attachments.#", "0"),
					resource.TestCheckResourceAttr("data.zillaforge_volumes.by_filters", "volumes.#", "1"),
					resource.TestCheckResourceAttrPair("data.zillaforge_volumes.by_filters", "volumes.0.id", "zillaforge_volume.test", "id"),
					resource.TestCheckResourceAttr("data.zillaforge_volumes.missing", "volumes.#", "0"),
				),
			},
		},
	})
}

func testAccVolumesDataSourceConfig(name, volType string) string {
	return fmt.Sprintf(`
resource "zillaforge_volume" "test" {
  name = %q
  type = %q
  size = 10
}

data "zillaforge_volumes" "by_id" {
  id = zillaforge_volume.test.id

  depends_on = [zillaforge_volume.test]
}

data "zillaforge_volumes" "by_filters" {
  name   = zillaforge_volume.test.name
  type   = zillaforge_volume.test.type
  status = "AVAILABLE"

  depends_on = [zillaforge_volume.test]
}

data "zillaforge_volumes" "missing" {
  id = "00000000-0000-4000-8000-000000000000"
}
`, name, volType)
}
