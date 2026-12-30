// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package acceptancetest

import (
	"net/netip"
	"strings"
	"testing"
)

func TestNewTestNetwork_Properties(t *testing.T) {
	t.Parallel()

	seenNames := make(map[string]bool)
	for i := 0; i < 64; i++ {
		n := NewTestNetwork("server-basic")
		if !strings.HasPrefix(n.Name, "test-") {
			t.Fatalf("expected name %q to start with test-", n.Name)
		}
		if seenNames[n.Name] {
			t.Fatalf("expected unique network names, got duplicate %q", n.Name)
		}
		seenNames[n.Name] = true

		prefix, err := netip.ParsePrefix(n.CIDR)
		if err != nil {
			t.Fatalf("CIDR %q failed to parse: %v", n.CIDR, err)
		}
		if !prefix.Addr().Is4() || prefix.Bits() != 24 || prefix != prefix.Masked() {
			t.Fatalf("CIDR %q is not a canonical IPv4 /24 network address", n.CIDR)
		}

		// Stable values across repeated calls (steps of one test).
		hcl1 := n.HCL("test")
		hcl2 := n.HCL("test")
		if hcl1 != hcl2 {
			t.Fatalf("expected stable HCL across steps, got:\n%s\nvs\n%s", hcl1, hcl2)
		}
		if !strings.Contains(hcl1, `resource "zillaforge_network" "test"`) ||
			!strings.Contains(hcl1, n.Name) ||
			!strings.Contains(hcl1, n.CIDR) {
			t.Fatalf("unexpected HCL:\n%s", hcl1)
		}
	}
}

func TestNewTestNetworks_DistinctWithinTest(t *testing.T) {
	t.Parallel()

	nets := NewTestNetworks("multi", 10)
	if len(nets) != 10 {
		t.Fatalf("expected 10 networks, got %d", len(nets))
	}

	seenCIDRs := make(map[string]bool, len(nets))
	seenNames := make(map[string]bool, len(nets))
	for i, n := range nets {
		if !strings.HasPrefix(n.Name, "test-") {
			t.Fatalf("network[%d] name %q missing test- prefix", i, n.Name)
		}
		if seenNames[n.Name] {
			t.Fatalf("duplicate name %q within one test", n.Name)
		}
		seenNames[n.Name] = true

		prefix, err := netip.ParsePrefix(n.CIDR)
		if err != nil || !prefix.Addr().Is4() || prefix.Bits() != 24 || prefix != prefix.Masked() {
			t.Fatalf("network[%d] CIDR %q is not a valid IPv4 /24 network address", i, n.CIDR)
		}
		if seenCIDRs[n.CIDR] {
			t.Fatalf("duplicate CIDR %q within one test", n.CIDR)
		}
		seenCIDRs[n.CIDR] = true

		gw := n.Gateway(254)
		addr, err := netip.ParseAddr(gw)
		if err != nil || !prefix.Contains(addr) {
			t.Fatalf("Gateway(254)=%q is not inside %q", gw, n.CIDR)
		}
	}
}
