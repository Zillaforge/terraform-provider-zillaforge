// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	flavormodels "github.com/Zillaforge/cloud-sdk/models/vps/flavors"
	networksmodels "github.com/Zillaforge/cloud-sdk/models/vps/networks"
	vrmcommon "github.com/Zillaforge/cloud-sdk/models/vrm/common"
	networksclient "github.com/Zillaforge/cloud-sdk/modules/vps/networks"
	"github.com/Zillaforge/terraform-provider-zillaforge/internal/acceptancetest"
)

type fakeCloudClient struct {
	flavorsFn     func(ctx context.Context) ([]*flavormodels.Flavor, error)
	volumeTypesFn func(ctx context.Context) ([]string, error)
	tagsFn        func(ctx context.Context) ([]*vrmcommon.Tag, error)
	repoTagsFn    func(ctx context.Context, repoName string) ([]*vrmcommon.Tag, error)
	networksFn    func(ctx context.Context) ([]*networksclient.NetworkResource, error)

	flavorCalls     atomic.Int32
	volumeTypeCalls atomic.Int32
	tagCalls        atomic.Int32
	repoTagCalls    atomic.Int32
	networkCalls    atomic.Int32
}

func (f *fakeCloudClient) ListFlavors(ctx context.Context) ([]*flavormodels.Flavor, error) {
	f.flavorCalls.Add(1)
	if f.flavorsFn != nil {
		return f.flavorsFn(ctx)
	}
	return []*flavormodels.Flavor{{ID: "flav-1", Name: "small"}}, nil
}

func (f *fakeCloudClient) ListVolumeTypes(ctx context.Context) ([]string, error) {
	f.volumeTypeCalls.Add(1)
	if f.volumeTypesFn != nil {
		return f.volumeTypesFn(ctx)
	}
	return []string{"__DEFAULT__"}, nil
}

func (f *fakeCloudClient) ListTags(ctx context.Context) ([]*vrmcommon.Tag, error) {
	f.tagCalls.Add(1)
	if f.tagsFn != nil {
		return f.tagsFn(ctx)
	}
	return []*vrmcommon.Tag{
		{
			ID:         "tag-1",
			Name:       "22.04",
			Status:     vrmcommon.TagStatusActive,
			Repository: &vrmcommon.Repository{ID: "repo-1", Name: "ubuntu"},
		},
	}, nil
}

func (f *fakeCloudClient) ListTagsForRepository(
	ctx context.Context,
	repoName string,
	fallbackListAll func(context.Context) ([]*vrmcommon.Tag, error),
) ([]*vrmcommon.Tag, error) {
	f.repoTagCalls.Add(1)
	if f.repoTagsFn != nil {
		return f.repoTagsFn(ctx, repoName)
	}
	var all []*vrmcommon.Tag
	var err error
	if fallbackListAll != nil {
		all, err = fallbackListAll(ctx)
	} else {
		all, err = f.ListTags(ctx)
	}
	if err != nil {
		return nil, err
	}
	var out []*vrmcommon.Tag
	for _, tag := range all {
		if tag != nil && tag.Repository != nil && tag.Repository.Name == repoName {
			out = append(out, tag)
		}
	}
	return out, nil
}

func (f *fakeCloudClient) ListNetworksDetail(ctx context.Context) ([]*networksclient.NetworkResource, error) {
	f.networkCalls.Add(1)
	if f.networksFn != nil {
		return f.networksFn(ctx)
	}
	return []*networksclient.NetworkResource{
		makeTestNetwork("net-1", "net-one", "ACTIVE", "router-1", "ext-1"),
		makeTestNetwork("net-2", "net-two", "ACTIVE", "router-2", "ext-2"),
	}, nil
}

func makeTestNetwork(id, name, status, routerID, extNetID string) *networksclient.NetworkResource {
	var router *networksmodels.RouterInfo
	if routerID != "" {
		router = &networksmodels.RouterInfo{
			ID:           routerID,
			Name:         "r-" + routerID,
			ExtNetworkID: extNetID,
		}
	}
	return &networksclient.NetworkResource{
		Network: &networksmodels.Network{
			ID:       id,
			Name:     name,
			Status:   status,
			RouterID: routerID,
			Router:   router,
		},
	}
}

func makeEnvGetter(m map[string]string) func(string) string {
	return func(k string) string {
		return m[k]
	}
}

func newTestEngine(t *testing.T, env map[string]string, cloud *fakeCloudClient, projectErr error, sdkCalls *atomic.Int32) (*precheckEngine, *string, *string) {
	t.Helper()
	var mu sync.Mutex
	var gotAPI, gotIdentity string
	eng := &precheckEngine{
		cache:  newPrecheckCache(),
		getenv: makeEnvGetter(env),
		newClient: func(apiEndpoint, identityEndpoint, apiKey string) (clientWrapper, error) {
			if sdkCalls != nil {
				sdkCalls.Add(1)
			}
			mu.Lock()
			gotAPI = apiEndpoint
			gotIdentity = identityEndpoint
			mu.Unlock()
			return &testClient{projectResult: cloud, projectErr: projectErr}, nil
		},
	}
	return eng, &gotAPI, &gotIdentity
}

func TestPrecheck_Stage1_TripleInvalidAggregatedAndZeroSDKCalls(t *testing.T) {
	var sdkCalls atomic.Int32
	env := map[string]string{
		"ZILLAFORGE_API_KEY":           generateTestJWT(t, ""),
		"ZILLAFORGE_PROJECT_ID":        "proj-1",
		"ZILLAFORGE_REGION":            "unknown-region",
		"ZILLAFORGE_API_ENDPOINT":      "not-a-url",
		"ZILLAFORGE_IDENTITY_ENDPOINT": "://bad-url",
	}
	eng, _, _ := newTestEngine(t, env, &fakeCloudClient{}, nil, &sdkCalls)

	res := eng.evaluate(t.Context(), true, RequireFlavors())
	if sdkCalls.Load() != 0 {
		t.Fatalf("expected 0 SDK calls on Stage 1 failure, got %d", sdkCalls.Load())
	}
	if len(res.failures) != 3 {
		t.Fatalf("expected 3 aggregated Stage 1 failures, got %d: %v", len(res.failures), res.failures)
	}
	banner := res.formatFailureBanner()
	for _, want := range []string{"ZILLAFORGE_REGION", "ZILLAFORGE_API_ENDPOINT", "ZILLAFORGE_IDENTITY_ENDPOINT"} {
		if !strings.Contains(banner, want) {
			t.Errorf("expected failure banner to mention %q, got:\n%s", want, banner)
		}
	}
}

func TestPrecheck_Stage1_DefaultRegionAndExplicitOverride(t *testing.T) {
	t.Run("unset region defaults to legacy and passes when endpoints unset", func(t *testing.T) {
		var sdkCalls atomic.Int32
		env := map[string]string{
			"ZILLAFORGE_API_KEY":    generateTestJWT(t, ""),
			"ZILLAFORGE_PROJECT_ID": "proj-1",
		}
		eng, gotAPI, gotIdentity := newTestEngine(t, env, &fakeCloudClient{}, nil, &sdkCalls)

		res := eng.evaluate(t.Context(), true)
		if len(res.failures) != 0 {
			t.Fatalf("expected success, got failures: %v", res.failures)
		}
		if res.region != "legacy" {
			t.Errorf("expected default region 'legacy', got %q", res.region)
		}
		if *gotAPI != regionalEndpoints["legacy"].api || *gotIdentity != regionalEndpoints["legacy"].identity {
			t.Errorf("expected legacy endpoints, got api=%q identity=%q", *gotAPI, *gotIdentity)
		}
		if sdkCalls.Load() != 1 {
			t.Errorf("expected 1 SDK call, got %d", sdkCalls.Load())
		}
	})

	t.Run("explicit api_endpoint overrides regional default", func(t *testing.T) {
		var sdkCalls atomic.Int32
		env := map[string]string{
			"ZILLAFORGE_API_KEY":      generateTestJWT(t, ""),
			"ZILLAFORGE_PROJECT_ID":   "proj-1",
			"ZILLAFORGE_REGION":       "ai-cloud",
			"ZILLAFORGE_API_ENDPOINT": "https://custom-api.example.test",
		}
		eng, gotAPI, gotIdentity := newTestEngine(t, env, &fakeCloudClient{}, nil, &sdkCalls)

		res := eng.evaluate(t.Context(), true)
		if len(res.failures) != 0 {
			t.Fatalf("expected success, got failures: %v", res.failures)
		}
		if *gotAPI != "https://custom-api.example.test" {
			t.Errorf("expected explicit api endpoint override, got %q", *gotAPI)
		}
		if *gotIdentity != regionalEndpoints["ai-cloud"].identity {
			t.Errorf("expected ai-cloud default identity endpoint, got %q", *gotIdentity)
		}
	})
}

func TestPrecheck_Stage1_JWTAndProjectExclusivity(t *testing.T) {
	t.Run("invalid JWT and both project selectors aggregated", func(t *testing.T) {
		var sdkCalls atomic.Int32
		env := map[string]string{
			"ZILLAFORGE_API_KEY":          "not-a-jwt",
			"ZILLAFORGE_PROJECT_ID":       "proj-1",
			"ZILLAFORGE_PROJECT_SYS_CODE": "SYS-1",
		}
		eng, _, _ := newTestEngine(t, env, &fakeCloudClient{}, nil, &sdkCalls)

		res := eng.evaluate(t.Context(), true)
		if sdkCalls.Load() != 0 {
			t.Fatalf("expected 0 SDK calls, got %d", sdkCalls.Load())
		}
		if len(res.failures) != 2 {
			t.Fatalf("expected 2 failures (JWT + both project selectors), got %d: %v", len(res.failures), res.failures)
		}
		banner := res.formatFailureBanner()
		if !strings.Contains(banner, "invalid JWT format") || !strings.Contains(banner, "both set") {
			t.Fatalf("unexpected banner:\n%s", banner)
		}
	})

	t.Run("missing credentials skip when not gate mode", func(t *testing.T) {
		var sdkCalls atomic.Int32
		eng, _, _ := newTestEngine(t, map[string]string{}, &fakeCloudClient{}, nil, &sdkCalls)

		res := eng.evaluate(t.Context(), false)
		if len(res.failures) != 0 {
			t.Fatalf("expected no hard failures when skipping, got %v", res.failures)
		}
		if res.skipReason == "" {
			t.Fatal("expected skipReason when credentials are absent and gate is off")
		}
		if sdkCalls.Load() != 0 {
			t.Fatalf("expected 0 SDK calls, got %d", sdkCalls.Load())
		}
	})

	t.Run("missing credentials fail when gate mode", func(t *testing.T) {
		var sdkCalls atomic.Int32
		eng, _, _ := newTestEngine(t, map[string]string{}, &fakeCloudClient{}, nil, &sdkCalls)

		res := eng.evaluate(t.Context(), true)
		if len(res.failures) != 2 {
			t.Fatalf("expected 2 Stage 1 failures (API key + project selector), got %d: %v", len(res.failures), res.failures)
		}
		if res.skipReason != "" {
			t.Fatalf("expected no skipReason in gate mode, got %q", res.skipReason)
		}
	})
}

func TestPrecheck_Stage2_ConnectivityFailureStopsBeforeStage3(t *testing.T) {
	cloud := &fakeCloudClient{}
	env := map[string]string{
		"ZILLAFORGE_API_KEY":    generateTestJWT(t, ""),
		"ZILLAFORGE_PROJECT_ID": "proj-1",
	}
	eng, _, _ := newTestEngine(t, env, cloud, errors.New("401 unauthorized"), nil)

	res := eng.evaluate(t.Context(), true, RequireFlavors(), RequireVolumeTypes(), RequireImages(), RequireNetworks(1))
	if len(res.failures) != 1 {
		t.Fatalf("expected 1 Stage 2 failure, got %d: %v", len(res.failures), res.failures)
	}
	if !strings.Contains(res.stage, "Stage 2") {
		t.Errorf("expected Stage 2 failure, got %q", res.stage)
	}
	banner := res.formatFailureBanner()
	if !strings.Contains(banner, regionalEndpoints["legacy"].api) || !strings.Contains(banner, "401 unauthorized") {
		t.Errorf("expected resolved endpoint and error in banner:\n%s", banner)
	}
	if cloud.flavorCalls.Load() != 0 || cloud.networkCalls.Load() != 0 || cloud.tagCalls.Load() != 0 || cloud.volumeTypeCalls.Load() != 0 {
		t.Fatalf("expected zero Stage 3 calls after Stage 2 failure")
	}
}

func TestPrecheck_Stage3_ImageOrderingCounterExample(t *testing.T) {
	cloud := &fakeCloudClient{
		tagsFn: func(ctx context.Context) ([]*vrmcommon.Tag, error) {
			return []*vrmcommon.Tag{
				{
					ID:         "tag-b",
					Name:       "tag-b",
					Status:     vrmcommon.TagStatusActive,
					Repository: &vrmcommon.Repository{Name: "repo-a"},
				},
				{
					ID:         "tag-a",
					Name:       "tag-a",
					Status:     vrmcommon.TagStatusQueued,
					Repository: &vrmcommon.Repository{Name: "repo-a"},
				},
			}, nil
		},
	}
	env := map[string]string{
		"ZILLAFORGE_API_KEY":    generateTestJWT(t, ""),
		"ZILLAFORGE_PROJECT_ID": "proj-1",
	}
	eng, _, _ := newTestEngine(t, env, cloud, nil, nil)

	res := eng.evaluate(t.Context(), true, RequireImages())
	if len(res.failures) != 1 {
		t.Fatalf("expected sorted[0]=queued to fail even though sorted[1]=active, got failures: %v", res.failures)
	}
	if !strings.Contains(res.failures[0], "sorted[0]") || !strings.Contains(res.failures[0], "queued") {
		t.Fatalf("expected diagnostic naming sorted[0] and status queued, got: %s", res.failures[0])
	}
}

func TestPrecheck_Stage3_NetworkOrderingAndThirdActiveDoesNotCompensate(t *testing.T) {
	cloud := &fakeCloudClient{
		networksFn: func(ctx context.Context) ([]*networksclient.NetworkResource, error) {
			// Returned out of order; after sorting by ID: id-1 (ACTIVE), id-2 (DOWN), id-3 (ACTIVE).
			return []*networksclient.NetworkResource{
				makeTestNetwork("id-3", "third", "ACTIVE", "r3", "ext-3"),
				makeTestNetwork("id-1", "first", "ACTIVE", "r1", "ext-1"),
				makeTestNetwork("id-2", "second", "DOWN", "r2", "ext-2"),
			}, nil
		},
	}
	env := map[string]string{
		"ZILLAFORGE_API_KEY":    generateTestJWT(t, ""),
		"ZILLAFORGE_PROJECT_ID": "proj-1",
	}
	eng, _, _ := newTestEngine(t, env, cloud, nil, nil)

	// RequireNetworks(1) should pass because sorted[0] (id-1) is ACTIVE.
	res1 := eng.evaluate(t.Context(), true, RequireNetworks(1))
	if len(res1.failures) != 0 {
		t.Fatalf("expected RequireNetworks(1) to pass, got: %v", res1.failures)
	}

	// RequireNetworks(2) must fail because sorted[1] (id-2) is DOWN, even though id-3 is ACTIVE.
	// Also verifies different thresholds reuse the same cached network list (networkCalls stays 1).
	res2 := eng.evaluate(t.Context(), true, RequireNetworks(2))
	if len(res2.failures) != 1 {
		t.Fatalf("expected RequireNetworks(2) to fail for sorted[1]=DOWN, got: %v", res2.failures)
	}
	if !strings.Contains(res2.failures[0], "sorted[1]") || !strings.Contains(res2.failures[0], "id-2") || !strings.Contains(res2.failures[0], "DOWN") {
		t.Fatalf("expected failure identifying sorted[1] id-2 DOWN, got: %s", res2.failures[0])
	}
	if cloud.networkCalls.Load() != 1 {
		t.Fatalf("expected cached network list reused across thresholds (1 call), got %d", cloud.networkCalls.Load())
	}
}

func TestPrecheck_Stage3_ExternalNetworkPerFixture(t *testing.T) {
	cloud := &fakeCloudClient{
		networksFn: func(ctx context.Context) ([]*networksclient.NetworkResource, error) {
			return []*networksclient.NetworkResource{
				makeTestNetwork("id-1", "wired-net", "ACTIVE", "router-1", "ext-1"),
				makeTestNetwork("id-2", "isolated-net", "ACTIVE", "", ""),
			}, nil
		},
	}
	env := map[string]string{
		"ZILLAFORGE_API_KEY":    generateTestJWT(t, ""),
		"ZILLAFORGE_PROJECT_ID": "proj-1",
	}
	eng, _, _ := newTestEngine(t, env, cloud, nil, nil)

	// Non-FIP 2-network fixture passes.
	if res := eng.evaluate(t.Context(), true, RequireNetworks(2)); len(res.failures) != 0 {
		t.Fatalf("expected RequireNetworks(2) to pass, got: %v", res.failures)
	}

	// Single-NIC FIP fixture passes (sorted[0] has router + extnetwork).
	if res := eng.evaluate(t.Context(), true, RequireNetworksWithExternalNetwork(1)); len(res.failures) != 0 {
		t.Fatalf("expected RequireNetworksWithExternalNetwork(1) to pass, got: %v", res.failures)
	}

	// Multi-NIC FIP fixture fails because sorted[1] lacks router/external-network wiring.
	res := eng.evaluate(t.Context(), true, RequireNetworksWithExternalNetwork(2))
	if len(res.failures) != 1 {
		t.Fatalf("expected RequireNetworksWithExternalNetwork(2) to fail on sorted[1], got: %v", res.failures)
	}
	if !strings.Contains(res.failures[0], "sorted[1]") || !strings.Contains(res.failures[0], "id-2") {
		t.Fatalf("expected failure naming sorted[1] id-2, got: %s", res.failures[0])
	}
}

func TestPrecheck_Stage3_RegistryBackedImageFilters(t *testing.T) {
	tags := []*vrmcommon.Tag{
		{
			ID:         "t1",
			Name:       "tag-x",
			Status:     vrmcommon.TagStatusActive,
			Repository: &vrmcommon.Repository{Name: "repo-a"},
		},
		{
			ID:         "t2",
			Name:       "tag-b",
			Status:     vrmcommon.TagStatusAvailable,
			Repository: &vrmcommon.Repository{Name: "repo-y"},
		},
	}

	t.Run("inconsistent repo+tag intersection fails RepositoryAndTag and AttributeReference", func(t *testing.T) {
		cloud := &fakeCloudClient{
			tagsFn: func(ctx context.Context) ([]*vrmcommon.Tag, error) { return tags, nil },
		}
		env := map[string]string{
			"ZILLAFORGE_API_KEY":       generateTestJWT(t, ""),
			"ZILLAFORGE_PROJECT_ID":    "proj-1",
			"TF_ACC_IMAGES_REPOSITORY": "repo-a",
			"TF_ACC_IMAGES_TAG":        "tag-b",
		}
		eng, _, _ := newTestEngine(t, env, cloud, nil, nil)

		res := eng.evaluate(t.Context(), true, fullSuitePrecheckOpts()...)
		if len(res.failures) != 2 {
			t.Fatalf("expected 2 failures (RepositoryAndTag + AttributeReference), got %d: %v", len(res.failures), res.failures)
		}
		banner := res.formatFailureBanner()
		for _, want := range []string{"RepositoryAndTag", "AttributeReference", "TF_ACC_IMAGES_REPOSITORY", "TF_ACC_IMAGES_TAG"} {
			if !strings.Contains(banner, want) {
				t.Errorf("expected banner to mention %q, got:\n%s", want, banner)
			}
		}
		// TagPattern_Wildcard and SpecialCharacters are unset => 2 skipped.
		if len(res.notices) != 1 || !strings.Contains(res.notices[0], "2 filtered image test(s) will skip") {
			t.Errorf("expected notice with 2 skipped tests, got: %v", res.notices)
		}
	})

	t.Run("invalid glob pattern fails with diagnostic", func(t *testing.T) {
		cloud := &fakeCloudClient{
			tagsFn: func(ctx context.Context) ([]*vrmcommon.Tag, error) { return tags, nil },
		}
		env := map[string]string{
			"ZILLAFORGE_API_KEY":        generateTestJWT(t, ""),
			"ZILLAFORGE_PROJECT_ID":     "proj-1",
			"TF_ACC_IMAGES_TAG_PATTERN": "[invalid-glob",
		}
		eng, _, _ := newTestEngine(t, env, cloud, nil, nil)

		res := eng.evaluate(t.Context(), true, RequireImageFilterCase("TagPattern_Wildcard"))
		if len(res.failures) != 1 {
			t.Fatalf("expected 1 failure for invalid glob, got %d: %v", len(res.failures), res.failures)
		}
		if !strings.Contains(res.failures[0], "TF_ACC_IMAGES_TAG_PATTERN") || !strings.Contains(res.failures[0], "[invalid-glob") {
			t.Fatalf("unexpected failure message: %s", res.failures[0])
		}
	})

	t.Run("targeted RepositoryOnly validates only TF_ACC_IMAGES_REPOSITORY and ignores invalid unrelated vars", func(t *testing.T) {
		cloud := &fakeCloudClient{
			tagsFn: func(ctx context.Context) ([]*vrmcommon.Tag, error) { return tags, nil },
		}
		env := map[string]string{
			"ZILLAFORGE_API_KEY":        generateTestJWT(t, ""),
			"ZILLAFORGE_PROJECT_ID":     "proj-1",
			"TF_ACC_IMAGES_REPOSITORY":  "repo-a",
			"TF_ACC_IMAGES_TAG_PATTERN": "[invalid-glob",
			"TF_ACC_IMAGES_TAG":         "nonexistent",
		}
		eng, _, _ := newTestEngine(t, env, cloud, nil, nil)

		res := eng.evaluate(t.Context(), true, RequireImageFilterCase("RepositoryOnly"))
		if len(res.failures) != 0 {
			t.Fatalf("expected RepositoryOnly to pass ignoring unrelated env vars, got: %v", res.failures)
		}
	})

	t.Run("unset optional vars compute dynamic skip count from registry without failing", func(t *testing.T) {
		cloud := &fakeCloudClient{
			tagsFn: func(ctx context.Context) ([]*vrmcommon.Tag, error) { return tags, nil },
		}
		env := map[string]string{
			"ZILLAFORGE_API_KEY":    generateTestJWT(t, ""),
			"ZILLAFORGE_PROJECT_ID": "proj-1",
		}
		eng, _, _ := newTestEngine(t, env, cloud, nil, nil)

		expectedEnvFiltered := 0
		for _, tc := range acceptancetest.FilteredImageTests {
			if len(tc.EnvVars) > 0 {
				expectedEnvFiltered++
			}
		}
		if len(acceptancetest.FilteredImageTests) != 10 {
			t.Fatalf("expected 10 canonical entries in FilteredImageTests, got %d", len(acceptancetest.FilteredImageTests))
		}

		res := eng.evaluate(t.Context(), true, fullSuitePrecheckOpts()...)
		if len(res.failures) != 0 {
			t.Fatalf("expected pass with unset optional vars, got: %v", res.failures)
		}
		if len(res.notices) != 1 || !strings.Contains(res.notices[0], "6 filtered image test(s) will skip") || expectedEnvFiltered != 6 {
			t.Fatalf("expected dynamic skip count 6, got notices=%v expectedEnvFiltered=%d", res.notices, expectedEnvFiltered)
		}
	})

	t.Run("per-test missing env var produces ErrMissingEnv skip reason", func(t *testing.T) {
		cloud := &fakeCloudClient{
			tagsFn: func(ctx context.Context) ([]*vrmcommon.Tag, error) { return tags, nil },
		}
		env := map[string]string{
			"ZILLAFORGE_API_KEY":       generateTestJWT(t, ""),
			"ZILLAFORGE_PROJECT_ID":    "proj-1",
			"TF_ACC_IMAGES_REPOSITORY": "repo-a",
			// TF_ACC_IMAGES_TAG intentionally omitted
		}
		eng, _, _ := newTestEngine(t, env, cloud, nil, nil)

		res := eng.evaluate(t.Context(), true, RequireImageFilterCase("RepositoryAndTag"))
		if len(res.failures) != 0 {
			t.Fatalf("expected skip, not failure: %v", res.failures)
		}
		if res.skipReason == "" || !strings.Contains(res.skipReason, "TF_ACC_IMAGES_TAG") {
			t.Fatalf("expected skip reason mentioning TF_ACC_IMAGES_TAG, got %q", res.skipReason)
		}
	})
}

func TestPrecheck_Stage3_FetchErrorVsZeroCountRendering(t *testing.T) {
	cloud := &fakeCloudClient{
		flavorsFn: func(ctx context.Context) ([]*flavormodels.Flavor, error) {
			return nil, errors.New("connection refused")
		},
		volumeTypesFn: func(ctx context.Context) ([]string, error) {
			return []string{}, nil
		},
		tagsFn: func(ctx context.Context) ([]*vrmcommon.Tag, error) {
			return nil, errors.New("vrm 503 unavailable")
		},
		networksFn: func(ctx context.Context) ([]*networksclient.NetworkResource, error) {
			return []*networksclient.NetworkResource{}, nil
		},
	}
	env := map[string]string{
		"ZILLAFORGE_API_KEY":    generateTestJWT(t, ""),
		"ZILLAFORGE_PROJECT_ID": "proj-1",
	}
	eng, _, _ := newTestEngine(t, env, cloud, nil, nil)

	res := eng.evaluate(t.Context(), true, RequireFlavors(), RequireVolumeTypes(), RequireImages(), RequireNetworks(1))
	if len(res.failures) != 4 {
		t.Fatalf("expected 4 aggregated Stage 3 failures, got %d: %v", len(res.failures), res.failures)
	}
	banner := res.formatFailureBanner()
	if !strings.Contains(banner, "flavors: fetch failed: connection refused") {
		t.Errorf("expected flavors fetch error (not zero count), got:\n%s", banner)
	}
	if strings.Contains(banner, "flavors: observed 0") {
		t.Errorf("flavors fetch error must not render as zero count:\n%s", banner)
	}
	if !strings.Contains(banner, "volume_types: observed 0, required >= 1") {
		t.Errorf("expected volume_types zero-count insufficiency, got:\n%s", banner)
	}
	if !strings.Contains(banner, "images (VRM tags): fetch failed: vrm 503 unavailable") {
		t.Errorf("expected images fetch error, got:\n%s", banner)
	}
	if !strings.Contains(banner, "networks: observed 0, required >= 1") {
		t.Errorf("expected networks zero-count insufficiency, got:\n%s", banner)
	}
}

func TestPrecheck_CacheSemantics(t *testing.T) {
	t.Run("empty list is cached without re-querying", func(t *testing.T) {
		cloud := &fakeCloudClient{
			flavorsFn: func(ctx context.Context) ([]*flavormodels.Flavor, error) {
				return []*flavormodels.Flavor{}, nil
			},
		}
		env := map[string]string{
			"ZILLAFORGE_API_KEY":    generateTestJWT(t, ""),
			"ZILLAFORGE_PROJECT_ID": "proj-1",
		}
		eng, _, _ := newTestEngine(t, env, cloud, nil, nil)

		res1 := eng.evaluate(t.Context(), true, RequireFlavors())
		res2 := eng.evaluate(t.Context(), true, RequireFlavors())
		if len(res1.failures) != 1 || len(res2.failures) != 1 {
			t.Fatalf("expected both calls to report 0 flavors, got %v / %v", res1.failures, res2.failures)
		}
		if cloud.flavorCalls.Load() != 1 {
			t.Fatalf("expected empty list to be cached (1 call), got %d", cloud.flavorCalls.Load())
		}
	})

	t.Run("fetch error is not cached and next declaration retries", func(t *testing.T) {
		var attempt atomic.Int32
		cloud := &fakeCloudClient{
			flavorsFn: func(ctx context.Context) ([]*flavormodels.Flavor, error) {
				if attempt.Add(1) == 1 {
					return nil, errors.New("transient timeout")
				}
				return []*flavormodels.Flavor{{ID: "flav-1"}}, nil
			},
		}
		env := map[string]string{
			"ZILLAFORGE_API_KEY":    generateTestJWT(t, ""),
			"ZILLAFORGE_PROJECT_ID": "proj-1",
		}
		eng, _, _ := newTestEngine(t, env, cloud, nil, nil)

		res1 := eng.evaluate(t.Context(), true, RequireFlavors())
		if len(res1.failures) != 1 || !strings.Contains(res1.failures[0], "transient timeout") {
			t.Fatalf("expected first call to fail with transient timeout, got %v", res1.failures)
		}

		res2 := eng.evaluate(t.Context(), true, RequireFlavors())
		if len(res2.failures) != 0 {
			t.Fatalf("expected retry to succeed, got %v", res2.failures)
		}
		if cloud.flavorCalls.Load() != 2 {
			t.Fatalf("expected 2 SDK calls (1 failed + 1 retry), got %d", cloud.flavorCalls.Load())
		}

		// Third call uses cached success.
		res3 := eng.evaluate(t.Context(), true, RequireFlavors())
		if len(res3.failures) != 0 || cloud.flavorCalls.Load() != 2 {
			t.Fatalf("expected 3rd call to hit cache (calls=%d), failures=%v", cloud.flavorCalls.Load(), res3.failures)
		}
	})

	t.Run("concurrent declarations deduplicate and share error result then retry afterward", func(t *testing.T) {
		started := make(chan struct{})
		release := make(chan struct{})
		waiterJoined := make(chan struct{}, 2)
		var attempt atomic.Int32
		fetchErr := errors.New("shared boom")

		cloud := &fakeCloudClient{
			flavorsFn: func(ctx context.Context) ([]*flavormodels.Flavor, error) {
				if attempt.Add(1) == 1 {
					close(started)
					<-release
					return nil, fetchErr
				}
				return []*flavormodels.Flavor{{ID: "flav-1"}}, nil
			},
		}
		env := map[string]string{
			"ZILLAFORGE_API_KEY":    generateTestJWT(t, ""),
			"ZILLAFORGE_PROJECT_ID": "proj-1",
		}
		eng, _, _ := newTestEngine(t, env, cloud, nil, nil)
		eng.cache.onWait = func() {
			waiterJoined <- struct{}{}
		}

		const callers = 3
		results := make([]*precheckResult, callers)
		var wg sync.WaitGroup
		wg.Add(callers)

		go func() {
			defer wg.Done()
			results[0] = eng.evaluate(t.Context(), true, RequireFlavors())
		}()
		<-started

		for i := 1; i < callers; i++ {
			idx := i
			go func() {
				defer wg.Done()
				results[idx] = eng.evaluate(t.Context(), true, RequireFlavors())
			}()
		}

		// Wait deterministically until both concurrent callers join the single in-flight entry.
		<-waiterJoined
		<-waiterJoined
		close(release)
		wg.Wait()

		if cloud.flavorCalls.Load() != 1 {
			t.Fatalf("expected exactly 1 SDK call for %d concurrent declarations, got %d", callers, cloud.flavorCalls.Load())
		}
		for i, r := range results {
			if len(r.failures) != 1 || !strings.Contains(r.failures[0], "shared boom") {
				t.Fatalf("caller %d expected shared error %q, got %v", i, fetchErr, r.failures)
			}
		}

		// Subsequent declaration after the shared error must retry and succeed.
		resAfter := eng.evaluate(t.Context(), true, RequireFlavors())
		if len(resAfter.failures) != 0 {
			t.Fatalf("expected post-error retry to succeed, got %v", resAfter.failures)
		}
		if cloud.flavorCalls.Load() != 2 {
			t.Fatalf("expected 2 total SDK calls (1 deduplicated failure + 1 retry), got %d", cloud.flavorCalls.Load())
		}
	})

	t.Run("separate endpoint or project keys are isolated", func(t *testing.T) {
		cloud := &fakeCloudClient{}
		var currentEnv map[string]string
		var envMu sync.RWMutex
		eng := &precheckEngine{
			cache: newPrecheckCache(),
			getenv: func(k string) string {
				envMu.RLock()
				defer envMu.RUnlock()
				return currentEnv[k]
			},
			newClient: func(apiEndpoint, identityEndpoint, apiKey string) (clientWrapper, error) {
				return &testClient{projectResult: cloud}, nil
			},
		}

		envMu.Lock()
		currentEnv = map[string]string{
			"ZILLAFORGE_API_KEY":      generateTestJWT(t, ""),
			"ZILLAFORGE_PROJECT_ID":   "proj-1",
			"ZILLAFORGE_API_ENDPOINT": "https://api-a.example.test",
		}
		envMu.Unlock()
		if res := eng.evaluate(t.Context(), true, RequireFlavors()); len(res.failures) != 0 {
			t.Fatalf("unexpected failure: %v", res.failures)
		}

		// Same key hits cache (1 call).
		if res := eng.evaluate(t.Context(), true, RequireFlavors()); len(res.failures) != 0 {
			t.Fatalf("unexpected failure: %v", res.failures)
		}
		if cloud.flavorCalls.Load() != 1 {
			t.Fatalf("expected 1 call for same key, got %d", cloud.flavorCalls.Load())
		}

		// Different API endpoint misses cache (2 calls).
		envMu.Lock()
		currentEnv["ZILLAFORGE_API_ENDPOINT"] = "https://api-b.example.test"
		envMu.Unlock()
		if res := eng.evaluate(t.Context(), true, RequireFlavors()); len(res.failures) != 0 {
			t.Fatalf("unexpected failure: %v", res.failures)
		}
		if cloud.flavorCalls.Load() != 2 {
			t.Fatalf("expected 2 calls after changing API endpoint, got %d", cloud.flavorCalls.Load())
		}

		// Different project ID misses cache (3 calls).
		envMu.Lock()
		currentEnv["ZILLAFORGE_PROJECT_ID"] = "proj-2"
		envMu.Unlock()
		if res := eng.evaluate(t.Context(), true, RequireFlavors()); len(res.failures) != 0 {
			t.Fatalf("unexpected failure: %v", res.failures)
		}
		if cloud.flavorCalls.Load() != 3 {
			t.Fatalf("expected 3 calls after changing project ID, got %d", cloud.flavorCalls.Load())
		}
	})
}

func TestPrecheck_Stage3_RepositoryScopedLookupAndCaching(t *testing.T) {
	t.Run("repo-scoped lookup passes when project-wide page omits repo tag", func(t *testing.T) {
		cloud := &fakeCloudClient{
			tagsFn: func(ctx context.Context) ([]*vrmcommon.Tag, error) {
				// First page of project-wide listing has only another repo.
				return []*vrmcommon.Tag{
					{
						ID:         "t-other",
						Name:       "latest",
						Status:     vrmcommon.TagStatusActive,
						Repository: &vrmcommon.Repository{Name: "other-repo"},
					},
				}, nil
			},
			repoTagsFn: func(ctx context.Context, repoName string) ([]*vrmcommon.Tag, error) {
				if repoName == "paged-repo" {
					return []*vrmcommon.Tag{
						{
							ID:         "t-paged",
							Name:       "24.04",
							Status:     vrmcommon.TagStatusActive,
							Repository: &vrmcommon.Repository{Name: "paged-repo"},
						},
					}, nil
				}
				return nil, nil
			},
		}
		env := map[string]string{
			"ZILLAFORGE_API_KEY":       generateTestJWT(t, ""),
			"ZILLAFORGE_PROJECT_ID":    "proj-1",
			"TF_ACC_IMAGES_REPOSITORY": "paged-repo",
			"TF_ACC_IMAGES_TAG":        "24.04",
		}
		eng, _, _ := newTestEngine(t, env, cloud, nil, nil)

		res := eng.evaluate(t.Context(), true,
			RequireImageFilterCase("RepositoryOnly"),
			RequireImageFilterCase("RepositoryAndTag"),
			RequireImageFilterCase("AttributeReference"),
		)
		if len(res.failures) != 0 {
			t.Fatalf("expected repo-scoped cases to pass, got: %v", res.failures)
		}
		if cloud.repoTagCalls.Load() != 1 {
			t.Fatalf("expected 1 cached repo-scoped fetch shared across 3 cases, got %d", cloud.repoTagCalls.Load())
		}
		if cloud.tagCalls.Load() != 0 {
			t.Fatalf("expected 0 project-wide tag fetches for repo-scoped cases, got %d", cloud.tagCalls.Load())
		}
	})

	t.Run("repo-scoped empty or error fails even when project-wide list has matching tag", func(t *testing.T) {
		cloud := &fakeCloudClient{
			tagsFn: func(ctx context.Context) ([]*vrmcommon.Tag, error) {
				return []*vrmcommon.Tag{
					{
						ID:         "t1",
						Name:       "22.04",
						Status:     vrmcommon.TagStatusActive,
						Repository: &vrmcommon.Repository{Name: "stale-repo"},
					},
				}, nil
			},
			repoTagsFn: func(ctx context.Context, repoName string) ([]*vrmcommon.Tag, error) {
				if repoName == "stale-repo" {
					return []*vrmcommon.Tag{}, nil
				}
				return nil, errors.New("repo 500 error")
			},
		}
		env := map[string]string{
			"ZILLAFORGE_API_KEY":       generateTestJWT(t, ""),
			"ZILLAFORGE_PROJECT_ID":    "proj-1",
			"TF_ACC_IMAGES_REPOSITORY": "stale-repo",
		}
		eng, _, _ := newTestEngine(t, env, cloud, nil, nil)

		resEmpty := eng.evaluate(t.Context(), true, RequireImageFilterCase("RepositoryOnly"))
		if len(resEmpty.failures) != 1 || !strings.Contains(resEmpty.failures[0], "stale-repo") {
			t.Fatalf("expected no-match failure for empty repo-scoped result, got: %v", resEmpty.failures)
		}

		// Switching repository isolates cache key and surfaces repo fetch error.
		env["TF_ACC_IMAGES_REPOSITORY"] = "broken-repo"
		resErr := eng.evaluate(t.Context(), true, RequireImageFilterCase("RepositoryOnly"))
		if len(resErr.failures) != 1 || !strings.Contains(resErr.failures[0], "repo 500 error") {
			t.Fatalf("expected repo-scoped fetch error, got: %v", resErr.failures)
		}
		if cloud.repoTagCalls.Load() != 2 {
			t.Fatalf("expected 2 distinct repo-scoped calls for 2 repositories, got %d", cloud.repoTagCalls.Load())
		}
	})
}

func TestPrecheck_Stage3_VRMFetchErrorDoesNotSuppressFilterDiagnostics(t *testing.T) {
	cloud := &fakeCloudClient{
		tagsFn: func(ctx context.Context) ([]*vrmcommon.Tag, error) {
			return nil, errors.New("vrm connection refused")
		},
	}
	env := map[string]string{
		"ZILLAFORGE_API_KEY":        generateTestJWT(t, ""),
		"ZILLAFORGE_PROJECT_ID":     "proj-1",
		"TF_ACC_IMAGES_TAG_PATTERN": "[",
	}
	eng, _, _ := newTestEngine(t, env, cloud, nil, nil)

	res := eng.evaluate(t.Context(), true, fullSuitePrecheckOpts()...)
	banner := res.formatFailureBanner()
	if !strings.Contains(banner, "vrm connection refused") {
		t.Errorf("expected VRM fetch error in banner, got:\n%s", banner)
	}
	if !strings.Contains(banner, "TF_ACC_IMAGES_TAG_PATTERN") || !strings.Contains(banner, "not a valid glob pattern") {
		t.Errorf("expected invalid glob diagnostic alongside VRM fetch error, got:\n%s", banner)
	}
	if len(res.notices) != 1 || !strings.Contains(res.notices[0], "5 filtered image test(s) will skip") {
		t.Errorf("expected optional skip notice (5 skipped) even when VRM fetch fails, got: %v", res.notices)
	}
}

func TestPrecheck_Stage3_NullTagEntriesDoNotPanicAndContinueAggregation(t *testing.T) {
	cases := []struct {
		name string
		tags []*vrmcommon.Tag
	}{
		{
			name: "single null entry",
			tags: []*vrmcommon.Tag{nil},
		},
		{
			name: "mixed valid and null entry",
			tags: []*vrmcommon.Tag{
				{
					ID:         "tag-1",
					Name:       "22.04",
					Status:     vrmcommon.TagStatusActive,
					Repository: &vrmcommon.Repository{Name: "ubuntu"},
				},
				nil,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cloud := &fakeCloudClient{
				flavorsFn: func(ctx context.Context) ([]*flavormodels.Flavor, error) {
					return []*flavormodels.Flavor{}, nil
				},
				tagsFn: func(ctx context.Context) ([]*vrmcommon.Tag, error) {
					return tc.tags, nil
				},
			}
			env := map[string]string{
				"ZILLAFORGE_API_KEY":    generateTestJWT(t, ""),
				"ZILLAFORGE_PROJECT_ID": "proj-1",
			}
			eng, _, _ := newTestEngine(t, env, cloud, nil, nil)

			res := eng.evaluate(t.Context(), true, RequireFlavors(), RequireImages(), RequireNetworks(1))
			banner := res.formatFailureBanner()
			if !strings.Contains(banner, "malformed VRM tags response") {
				t.Errorf("expected malformed VRM tags diagnostic, got:\n%s", banner)
			}
			if !strings.Contains(banner, "flavors: observed 0") {
				t.Errorf("expected other Stage 3 failures (flavors) to still be aggregated, got:\n%s", banner)
			}
		})
	}
}

func TestPrecheck_GetenvSpyReadsOnlyRelevantFilterVars(t *testing.T) {
	baseEnv := map[string]string{
		"ZILLAFORGE_API_KEY":        generateTestJWT(t, ""),
		"ZILLAFORGE_PROJECT_ID":     "proj-1",
		"TF_ACC_IMAGES_REPOSITORY":  "ubuntu",
		"TF_ACC_IMAGES_TAG":         "22.04",
		"TF_ACC_IMAGES_TAG_PATTERN": "22.*",
		"TF_ACC_IMAGES_TAG_SPECIAL": "22.04",
	}

	recordReads := func(opts ...RequireOpt) map[string]bool {
		readKeys := make(map[string]bool)
		eng := &precheckEngine{
			cache: newPrecheckCache(),
			getenv: func(k string) string {
				readKeys[k] = true
				return baseEnv[k]
			},
			newClient: func(apiEndpoint, identityEndpoint, apiKey string) (clientWrapper, error) {
				return &testClient{projectResult: &fakeCloudClient{}}, nil
			},
		}
		res := eng.evaluate(t.Context(), true, opts...)
		if len(res.failures) != 0 {
			t.Fatalf("unexpected failures: %v", res.failures)
		}
		return readKeys
	}

	t.Run("server test reads zero TF_ACC_IMAGES_* variables", func(t *testing.T) {
		read := recordReads(RequireFlavors(), RequireVolumeTypes(), RequireImages(), RequireNetworks(1))
		for _, k := range []string{"TF_ACC_IMAGES_REPOSITORY", "TF_ACC_IMAGES_TAG", "TF_ACC_IMAGES_TAG_PATTERN", "TF_ACC_IMAGES_TAG_SPECIAL"} {
			if read[k] {
				t.Errorf("expected server test not to read %s", k)
			}
		}
	})

	t.Run("RepositoryOnly reads only TF_ACC_IMAGES_REPOSITORY", func(t *testing.T) {
		read := recordReads(RequireImageFilterCase("RepositoryOnly"))
		if !read["TF_ACC_IMAGES_REPOSITORY"] {
			t.Errorf("expected RepositoryOnly to read TF_ACC_IMAGES_REPOSITORY")
		}
		for _, k := range []string{"TF_ACC_IMAGES_TAG", "TF_ACC_IMAGES_TAG_PATTERN", "TF_ACC_IMAGES_TAG_SPECIAL"} {
			if read[k] {
				t.Errorf("expected RepositoryOnly not to read %s", k)
			}
		}
	})

	t.Run("full-suite gate reads all TF_ACC_IMAGES_* variables", func(t *testing.T) {
		read := recordReads(fullSuitePrecheckOpts()...)
		for _, k := range []string{"TF_ACC_IMAGES_REPOSITORY", "TF_ACC_IMAGES_TAG", "TF_ACC_IMAGES_TAG_PATTERN", "TF_ACC_IMAGES_TAG_SPECIAL"} {
			if !read[k] {
				t.Errorf("expected full-suite gate to read %s", k)
			}
		}
	})
}

func TestHasRunScript(t *testing.T) {
	script := filepath.Join("..", "..", "scripts", "test_has_run.sh")
	cases := []struct {
		name     string
		args     []string
		wantExit int
	}{
		{name: "no args", args: nil, wantExit: 1},
		{name: "valid -run=", args: []string{"-run=^TestAccKeypair$"}, wantExit: 0},
		{name: "valid --run space", args: []string{"--run", "TestAccKeypair"}, wantExit: 0},
		{name: "valid -v -run", args: []string{"-v", "-run", "Test"}, wantExit: 0},
		{name: "valid -buildvcs -run", args: []string{"-buildvcs", "-run", "^TestPrecheck_CacheSemantics$"}, wantExit: 0},
		{name: "valid --buildvcs -run", args: []string{"--buildvcs", "-run", "Test"}, wantExit: 0},
		{name: "valid space and dollar", args: []string{"-run", "a b$"}, wantExit: 0},
		{name: "valued flag consumes -run", args: []string{"-coverprofile", "-run"}, wantExit: 1},
		{name: "after -args ignored", args: []string{"-args", "-run", "foo"}, wantExit: 1},
		{name: "after -- ignored", args: []string{"--", "-run", "foo"}, wantExit: 1},
		{name: "bare -run exits 2", args: []string{"-run"}, wantExit: 2},
		{name: "empty -run= exits 2", args: []string{"-run="}, wantExit: 2},
		{name: "-run followed by flag exits 2", args: []string{"-run", "-v"}, wantExit: 2},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.Command(script, tc.args...)
			err := cmd.Run()
			gotExit := 0
			if err != nil {
				var exitErr *exec.ExitError
				if !errors.As(err, &exitErr) {
					t.Fatalf("failed to execute %s: %v", script, err)
				}
				gotExit = exitErr.ExitCode()
			}
			if gotExit != tc.wantExit {
				t.Fatalf("%s %v exited %d, want %d", script, tc.args, gotExit, tc.wantExit)
			}
		})
	}
}

func TestPrecheck_Stage3_RepositoryFallbackLoopbackSDK(t *testing.T) {
	const projID = "11111111-1111-4111-8111-111111111111"

	t.Run("repo index miss with null tag payload does not panic and continues Stage 3 aggregation", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/iam/api/v1/project/" + projID:
				_ = json.NewEncoder(w).Encode(map[string]any{"projectId": projID, "displayName": "loopback"})
			case "/vps/api/v1/project/" + projID + "/flavors":
				_ = json.NewEncoder(w).Encode(map[string]any{"flavors": []any{}})
			case "/vrm/api/v1/project/" + projID + "/repositories":
				// Empty repository index forces ListTagsForRepositoryWithFallback into fallback path.
				_ = json.NewEncoder(w).Encode(map[string]any{"repositories": []any{}, "total": 0})
			case "/vrm/api/v1/project/" + projID + "/tags":
				_, _ = w.Write([]byte(`{"tags":[null],"total":1}`))
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		env := map[string]string{
			"ZILLAFORGE_API_KEY":           generateTestJWT(t, ""),
			"ZILLAFORGE_PROJECT_ID":        projID,
			"ZILLAFORGE_API_ENDPOINT":      srv.URL,
			"ZILLAFORGE_IDENTITY_ENDPOINT": srv.URL,
			"TF_ACC_IMAGES_REPOSITORY":     "missing-from-index",
		}
		eng := &precheckEngine{
			cache:     newPrecheckCache(),
			getenv:    makeEnvGetter(env),
			newClient: newClientWrapper,
		}

		res := eng.evaluate(t.Context(), true, RequireFlavors(), RequireImageFilterCase("RepositoryOnly"))
		banner := res.formatFailureBanner()
		if !strings.Contains(banner, "malformed VRM tags response") {
			t.Errorf("expected malformed VRM tags diagnostic from real SDK fallback, got:\n%s", banner)
		}
		if !strings.Contains(banner, "flavors: observed 0") {
			t.Errorf("expected remaining Stage 3 failures (flavors) to still be aggregated, got:\n%s", banner)
		}
	})

	t.Run("repo index miss reuses cached project-wide tags with exactly one GET /tags request", func(t *testing.T) {
		var projectWideTagHits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/iam/api/v1/project/" + projID:
				_ = json.NewEncoder(w).Encode(map[string]any{"projectId": projID, "displayName": "loopback"})
			case "/vrm/api/v1/project/" + projID + "/repositories":
				// Index miss forces fallback to project-wide tags.
				_ = json.NewEncoder(w).Encode(map[string]any{"repositories": []any{}, "total": 0})
			case "/vrm/api/v1/project/" + projID + "/tags":
				projectWideTagHits.Add(1)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"tags": []map[string]any{
						{
							"id":           "tag-1",
							"name":         "22.04",
							"repositoryID": "repo-1",
							"type":         "common",
							"size":         1024,
							"status":       "active",
							"createdAt":    "2026-01-01T00:00:00Z",
							"updatedAt":    "2026-01-01T00:00:00Z",
							"repository": map[string]any{
								"id":   "repo-1",
								"name": "unindexed-repo",
							},
						},
					},
					"total": 1,
				})
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		env := map[string]string{
			"ZILLAFORGE_API_KEY":           generateTestJWT(t, ""),
			"ZILLAFORGE_PROJECT_ID":        projID,
			"ZILLAFORGE_API_ENDPOINT":      srv.URL,
			"ZILLAFORGE_IDENTITY_ENDPOINT": srv.URL,
			"TF_ACC_IMAGES_REPOSITORY":     "unindexed-repo",
		}
		eng := &precheckEngine{
			cache:     newPrecheckCache(),
			getenv:    makeEnvGetter(env),
			newClient: newClientWrapper,
		}

		// Both unscoped (RequireImages) and repo-scoped (RepositoryOnly) declarations share
		// the single cached project-wide GET /tags request even on a repository index miss.
		if res := eng.evaluate(t.Context(), true, RequireImages(), RequireImageFilterCase("RepositoryOnly")); len(res.failures) != 0 {
			t.Fatalf("expected unscoped + repo-scoped fallback to pass, got: %v", res.failures)
		}
		// Second separate call in the same engine also hits the cache.
		if res := eng.evaluate(t.Context(), true, RequireImageFilterCase("RepositoryOnly")); len(res.failures) != 0 {
			t.Fatalf("expected second repo-scoped call to pass, got: %v", res.failures)
		}
		if got := projectWideTagHits.Load(); got != 1 {
			t.Fatalf("expected exactly 1 project-wide GET /tags request across unscoped + repo-scoped fallback, got %d", got)
		}
	})

	t.Run("null flavor, repository, and network rows in HTTP 200 payload do not panic, are not cached, and aggregate Stage 3 diagnostics", func(t *testing.T) {
		var flavorHits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/iam/api/v1/project/" + projID:
				_ = json.NewEncoder(w).Encode(map[string]any{"projectId": projID, "displayName": "loopback"})
			case "/vps/api/v1/project/" + projID + "/flavors":
				flavorHits.Add(1)
				_, _ = w.Write([]byte(`{"flavors":[null]}`))
			case "/vps/api/v1/project/" + projID + "/networks":
				_, _ = w.Write([]byte(`{"networks":[null]}`))
			case "/vrm/api/v1/project/" + projID + "/repositories":
				_, _ = w.Write([]byte(`{"repositories":[null],"total":1}`))
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		env := map[string]string{
			"ZILLAFORGE_API_KEY":           generateTestJWT(t, ""),
			"ZILLAFORGE_PROJECT_ID":        projID,
			"ZILLAFORGE_API_ENDPOINT":      srv.URL,
			"ZILLAFORGE_IDENTITY_ENDPOINT": srv.URL,
			"TF_ACC_IMAGES_REPOSITORY":     "ubuntu",
		}
		eng := &precheckEngine{
			cache:     newPrecheckCache(),
			getenv:    makeEnvGetter(env),
			newClient: newClientWrapper,
		}

		res := eng.evaluate(t.Context(), true, RequireFlavors(), RequireNetworks(1), RequireImageFilterCase("RepositoryOnly"))
		banner := res.formatFailureBanner()
		for _, want := range []string{
			"malformed VPS flavors response",
			"malformed VRM repositories response",
			"malformed VPS networks response",
		} {
			if !strings.Contains(banner, want) {
				t.Errorf("expected banner to contain %q, got:\n%s", want, banner)
			}
		}

		// Confirm malformed flavors response was not cached (second call retries).
		res2 := eng.evaluate(t.Context(), true, RequireFlavors())
		if len(res2.failures) != 1 || !strings.Contains(res2.failures[0], "malformed VPS flavors response") {
			t.Fatalf("expected second RequireFlavors call to retry and report malformed response, got: %v", res2.failures)
		}
		if got := flavorHits.Load(); got != 2 {
			t.Fatalf("expected malformed flavors response not to be cached (2 HTTP calls), got %d", got)
		}
	})
}
