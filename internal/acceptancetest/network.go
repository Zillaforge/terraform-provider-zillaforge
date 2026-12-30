// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package acceptancetest

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"math/big"
	"net/netip"
	"strings"
	"sync/atomic"
)

var testNetworkSeq atomic.Uint64

// TestNetwork holds stable configuration values for a self-created zillaforge_network
// used across all steps of one acceptance test.
type TestNetwork struct {
	Name string
	CIDR string
}

// HCL renders a zillaforge_network resource block with the given Terraform resource name.
func (n TestNetwork) HCL(resourceName string) string {
	return fmt.Sprintf(`
resource "zillaforge_network" %q {
  name = %q
  cidr = %q
}
`, resourceName, n.Name, n.CIDR)
}

// Gateway returns an IPv4 address within this /24 network using the given final octet.
func (n TestNetwork) Gateway(lastOctet byte) string {
	prefix := netip.MustParsePrefix(n.CIDR)
	octets := prefix.Addr().As4()
	octets[3] = lastOctet
	return netip.AddrFrom4(octets).String()
}

// NewTestNetwork returns a single TestNetwork with a unique test- prefixed name and random /24 CIDR.
func NewTestNetwork(label string) TestNetwork {
	return NewTestNetworks(label, 1)[0]
}

// NewTestNetworks returns count TestNetworks with unique test- prefixed names and
// random /24 IPv4 CIDRs that are distinct within the returned slice.
func NewTestNetworks(label string, count int) []TestNetwork {
	if count <= 0 {
		return nil
	}

	sanitized := sanitizeNetworkLabel(label)
	seenCIDRs := make(map[string]bool, count)
	out := make([]TestNetwork, 0, count)

	for i := 0; i < count; i++ {
		var cidr string
		for {
			cidr = randomPrivateSlash24()
			if !seenCIDRs[cidr] {
				seenCIDRs[cidr] = true
				break
			}
		}

		seq := testNetworkSeq.Add(1)
		name := fmt.Sprintf("test-%s-%s-%d", sanitized, randomHex(4), seq)
		out = append(out, TestNetwork{
			Name: name,
			CIDR: cidr,
		})
	}

	return out
}

func sanitizeNetworkLabel(label string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(label) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '-', r == '_', r == ' ':
			b.WriteByte('-')
		}
	}
	s := strings.Trim(b.String(), "-")
	if s == "" {
		return "net"
	}
	return s
}

func randomHex(nBytes int) string {
	buf := make([]byte, nBytes)
	if _, err := rand.Read(buf); err != nil {
		panic(fmt.Sprintf("crypto/rand failed: %v", err))
	}
	return hex.EncodeToString(buf)
}

func randomPrivateSlash24() string {
	// Use 10.16.0.0/12..10.250.255.0/24 (235 * 256 = 60,160 distinct /24 ranges).
	secondBig, err := rand.Int(rand.Reader, big.NewInt(235))
	if err != nil {
		panic(fmt.Sprintf("crypto/rand failed: %v", err))
	}
	thirdBig, err := rand.Int(rand.Reader, big.NewInt(256))
	if err != nil {
		panic(fmt.Sprintf("crypto/rand failed: %v", err))
	}
	second := 16 + int(secondBig.Int64())
	third := int(thirdBig.Int64())
	return fmt.Sprintf("10.%d.%d.0/24", second, third)
}
