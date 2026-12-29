// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package data_test

import (
	"net"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

// skipUnlessAccTest skips the test before allocating acceptance-only fixtures when TF_ACC is unset.
func skipUnlessAccTest(t *testing.T) {
	t.Helper()

	if os.Getenv(resource.EnvTfAcc) == "" {
		t.Skipf("Acceptance tests skipped unless env '%s' set", resource.EnvTfAcc)
	}
}

// intraParagraphWS matches horizontal whitespace or at most one line break (LF or CRLF)
// with optional surrounding spaces/tabs, preventing matches from crossing blank lines.
const intraParagraphWS = `(?:[ \t]+|[ \t]*\r?\n[ \t]*)`

// intraParagraphGap matches arbitrary text within a single wrapped paragraph without
// crossing empty or whitespace-only blank lines, while allowing the next required token
// to begin at the start of a wrapped continuation line.
const intraParagraphGap = `[^\r\n]*(?:\r?\n[ \t]*[^\r\n \t][^\r\n]*)*(?:\r?\n[ \t]*)?`

// intraParagraphPhrase joins words with intraParagraphWS so wrapped phrases match within one paragraph.
func intraParagraphPhrase(words ...string) string {
	return strings.Join(words, intraParagraphWS)
}

// buildDataSourceAPIErrorRegex builds a paragraph-bounded regex anchored to a data source's
// list-error diagnostic detail and SDK transport error marker.
func buildDataSourceAPIErrorRegex(resourcePlural string) *regexp.Regexp {
	pattern := `(?i)` +
		intraParagraphPhrase("Failed", "to", "list", regexp.QuoteMeta(resourcePlural), "using", "SDK:") +
		intraParagraphGap +
		intraParagraphPhrase("SDK", "error:", "network", "error:") +
		intraParagraphGap +
		`(?:\bEOF\b|` +
		intraParagraphPhrase("connection", "reset", "by", "peer") + `|` +
		intraParagraphPhrase("connection", "refused") + `)`

	return regexp.MustCompile(pattern)
}

// startAcceptAndCloseLoopbackServer starts a loopback TCP listener whose accept loop
// immediately closes every accepted connection so HTTP requests deterministically fail
// with a transport error without port-1 assumptions or closed-port reuse races.
func startAcceptAndCloseLoopbackServer(t *testing.T) string {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to start loopback listener: %v", err)
	}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()

	t.Cleanup(func() {
		_ = ln.Close()
		wg.Wait()
	})

	return "http://" + ln.Addr().String()
}
