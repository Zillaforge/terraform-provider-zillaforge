// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"os"
	"strings"
	"testing"

	vrmcommon "github.com/Zillaforge/cloud-sdk/models/vrm/common"
)

// TestAccFullSuitePreCheck is the full-suite acceptance precheck gate invoked by
// `make testacc` (when no -run filter is provided) and `make testacc-precheck`.
// It is explicitly gated behind ZILLAFORGE_PRECHECK_GATE=1 so generic `go test` and
// CI invocations without credentials retain skip semantics.
func TestAccFullSuitePreCheck(t *testing.T) {
	if !isPrecheckGateEnabled(os.Getenv) {
		t.Skip("ZILLAFORGE_PRECHECK_GATE is not set to 1; skipping full-suite acceptance precheck")
	}

	runPrecheckOnT(t, defaultPrecheckEngine, true, fullSuitePrecheckOpts()...)
}

func TestFullSuitePreCheck_GateFailsWhenFixedResourcesPassButRepoTagIntersectionMissing(t *testing.T) {
	cloud := &fakeCloudClient{
		tagsFn: func(ctx context.Context) ([]*vrmcommon.Tag, error) {
			return []*vrmcommon.Tag{
				{
					ID:         "tag-1",
					Name:       "22.04",
					Status:     vrmcommon.TagStatusActive,
					Repository: &vrmcommon.Repository{Name: "ubuntu"},
				},
				{
					ID:         "tag-2",
					Name:       "9.4",
					Status:     vrmcommon.TagStatusActive,
					Repository: &vrmcommon.Repository{Name: "rocky"},
				},
			}, nil
		},
	}
	env := map[string]string{
		"ZILLAFORGE_API_KEY":       generateTestJWT(t, ""),
		"ZILLAFORGE_PROJECT_ID":    "proj-1",
		"TF_ACC_IMAGES_REPOSITORY": "ubuntu",
		"TF_ACC_IMAGES_TAG":        "9.4",
	}
	eng, _, _ := newTestEngine(t, env, cloud, nil, nil)

	res := eng.evaluate(t.Context(), true, fullSuitePrecheckOpts()...)
	if len(res.failures) == 0 {
		t.Fatal("expected full-suite gate to fail when repo+tag intersection is missing even though fixed resources pass")
	}
	banner := res.formatFailureBanner()
	for _, want := range []string{"Stage 3", "RepositoryAndTag", "AttributeReference", "ubuntu", "9.4"} {
		if !strings.Contains(banner, want) {
			t.Errorf("expected gate banner to contain %q, got:\n%s", want, banner)
		}
	}
}

func TestFullSuitePreCheck_GateFailsWithBannerWhenCredentialsAbsent(t *testing.T) {
	eng, _, _ := newTestEngine(t, map[string]string{}, &fakeCloudClient{}, nil, nil)

	res := eng.evaluate(t.Context(), true, fullSuitePrecheckOpts()...)
	if len(res.failures) != 2 {
		t.Fatalf("expected 2 aggregated Stage 1 failures for missing API key and project selector, got %d: %v", len(res.failures), res.failures)
	}
	banner := res.formatFailureBanner()
	for _, want := range []string{"Stage 1", "ZILLAFORGE_API_KEY", "ZILLAFORGE_PROJECT_ID"} {
		if !strings.Contains(banner, want) {
			t.Errorf("expected banner to contain %q, got:\n%s", want, banner)
		}
	}
}

func TestFullSuitePreCheck_GateActivationStrictEqualsOne(t *testing.T) {
	cases := []struct {
		val  string
		want bool
	}{
		{val: "", want: false},
		{val: "0", want: false},
		{val: "false", want: false},
		{val: "true", want: false},
		{val: "1", want: true},
	}
	for _, tc := range cases {
		got := isPrecheckGateEnabled(func(k string) string {
			if k == "ZILLAFORGE_PRECHECK_GATE" {
				return tc.val
			}
			return ""
		})
		if got != tc.want {
			t.Errorf("isPrecheckGateEnabled(%q) = %v, want %v", tc.val, got, tc.want)
		}
	}

	// Verify actual TestAccFullSuitePreCheck entry point skips for unset and "0" even without credentials.
	for _, val := range []string{"", "0"} {
		t.Run("entry_point_skips_when_gate="+val, func(t *testing.T) {
			t.Setenv("ZILLAFORGE_PRECHECK_GATE", val)
			t.Setenv("ZILLAFORGE_API_KEY", "")
			t.Setenv("ZILLAFORGE_PROJECT_ID", "")
			t.Setenv("ZILLAFORGE_PROJECT_SYS_CODE", "")
			TestAccFullSuitePreCheck(t)
			t.Fatal("expected TestAccFullSuitePreCheck to skip when ZILLAFORGE_PRECHECK_GATE is not \"1\"")
		})
	}

	// Verify actual TestAccFullSuitePreCheck entry point activates when ZILLAFORGE_PRECHECK_GATE="1".
	t.Run("entry_point_runs_when_gate=1", func(t *testing.T) {
		oldFactory := newClientWrapper
		defer func() { newClientWrapper = oldFactory }()
		var called bool
		newClientWrapper = func(apiEndpoint, identityEndpoint, apiKey string) (clientWrapper, error) {
			called = true
			return &testClient{projectResult: &fakeCloudClient{}}, nil
		}

		t.Setenv("ZILLAFORGE_PRECHECK_GATE", "1")
		t.Setenv("ZILLAFORGE_API_KEY", generateTestJWT(t, ""))
		t.Setenv("ZILLAFORGE_PROJECT_ID", "proj-gate-activation")
		t.Setenv("ZILLAFORGE_PROJECT_SYS_CODE", "")
		t.Setenv("ZILLAFORGE_REGION", "")
		t.Setenv("ZILLAFORGE_API_ENDPOINT", "")
		t.Setenv("ZILLAFORGE_IDENTITY_ENDPOINT", "")
		t.Setenv("TF_ACC_IMAGES_REPOSITORY", "")
		t.Setenv("TF_ACC_IMAGES_TAG", "")
		t.Setenv("TF_ACC_IMAGES_TAG_PATTERN", "")
		t.Setenv("TF_ACC_IMAGES_TAG_SPECIAL", "")

		TestAccFullSuitePreCheck(t)
		if !called {
			t.Fatal("expected TestAccFullSuitePreCheck to invoke SDK precheck when ZILLAFORGE_PRECHECK_GATE=1")
		}
	})
}
