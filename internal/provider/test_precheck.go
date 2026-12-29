// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"

	cloudsdk "github.com/Zillaforge/cloud-sdk"
	flavormodels "github.com/Zillaforge/cloud-sdk/models/vps/flavors"
	networksmodels "github.com/Zillaforge/cloud-sdk/models/vps/networks"
	vrmcommon "github.com/Zillaforge/cloud-sdk/models/vrm/common"
	networksclient "github.com/Zillaforge/cloud-sdk/modules/vps/networks"
	"github.com/Zillaforge/terraform-provider-zillaforge/internal/acceptancetest"
	vpshelper "github.com/Zillaforge/terraform-provider-zillaforge/internal/vps/helper"
	vrmhelper "github.com/Zillaforge/terraform-provider-zillaforge/internal/vrm/helper"
)

// RequireOpt configures a prerequisite checked by TestAccPreCheckWithRequirements.
type RequireOpt func(*precheckRequirements)

type precheckRequirements struct {
	flavors          bool
	volumeTypes      bool
	images           bool
	networks         int
	networksExternal int
	imageFilterCases []string
	allImageFilters  bool
}

// RequireFlavors requires at least one flavor to be available in the project.
func RequireFlavors() RequireOpt {
	return func(r *precheckRequirements) {
		r.flavors = true
	}
}

// RequireVolumeTypes requires at least one volume type to be available in the project.
func RequireVolumeTypes() RequireOpt {
	return func(r *precheckRequirements) {
		r.volumeTypes = true
	}
}

// RequireImages requires at least one VRM tag whose deterministic sorted[0] entry
// has status "active" or "available".
func RequireImages() RequireOpt {
	return func(r *precheckRequirements) {
		r.images = true
	}
}

// RequireNetworks requires at least n networks sorted deterministically by ID
// ascending, where each of sorted[0..n-1] has status "ACTIVE".
func RequireNetworks(n int) RequireOpt {
	return func(r *precheckRequirements) {
		if n > r.networks {
			r.networks = n
		}
	}
}

// RequireNetworksWithExternalNetwork requires at least n networks sorted
// deterministically by ID ascending, where each of sorted[0..n-1] is "ACTIVE"
// and attached to a router with an external network (RouterID + ExtNetworkID/ExtNetwork).
func RequireNetworksWithExternalNetwork(n int) RequireOpt {
	return func(r *precheckRequirements) {
		if n > r.networksExternal {
			r.networksExternal = n
		}
		if n > r.networks {
			r.networks = n
		}
	}
}

// RequireImageFilterCase validates a filtered VRM images data-source test case
// by looking up its canonical definition in acceptancetest.FilteredImageTests.
// Missing optional TF_ACC_IMAGES_* variables skip the test (ErrMissingEnv);
// invalid glob patterns (ErrInvalidGlob) or unmatched intersections (ErrNoMatch) fail.
func RequireImageFilterCase(name string) RequireOpt {
	return func(r *precheckRequirements) {
		r.imageFilterCases = append(r.imageFilterCases, name)
	}
}

func requireAllImageFilterCases() RequireOpt {
	return func(r *precheckRequirements) {
		r.allImageFilters = true
	}
}

func fullSuitePrecheckOpts() []RequireOpt {
	return []RequireOpt{
		RequireFlavors(),
		RequireVolumeTypes(),
		RequireImages(),
		RequireNetworks(2),
		RequireNetworksWithExternalNetwork(2),
		requireAllImageFilterCases(),
	}
}

// precheckCloudClient abstracts Stage 3 SDK List calls so unit tests can inject
// deterministic doubles without live network access.
type precheckCloudClient interface {
	ListFlavors(ctx context.Context) ([]*flavormodels.Flavor, error)
	ListVolumeTypes(ctx context.Context) ([]string, error)
	ListTags(ctx context.Context) ([]*vrmcommon.Tag, error)
	ListTagsForRepository(ctx context.Context, repoName string, fallbackListAll func(context.Context) ([]*vrmcommon.Tag, error)) ([]*vrmcommon.Tag, error)
	ListNetworksDetail(ctx context.Context) ([]*networksclient.NetworkResource, error)
}

type sdkPrecheckCloudClient struct {
	project *cloudsdk.ProjectClient
}

func (s *sdkPrecheckCloudClient) ListFlavors(ctx context.Context) ([]*flavormodels.Flavor, error) {
	return s.project.VPS().Flavors().List(ctx, nil)
}

func (s *sdkPrecheckCloudClient) ListVolumeTypes(ctx context.Context) ([]string, error) {
	return s.project.VPS().VolumeTypes().List(ctx)
}

func (s *sdkPrecheckCloudClient) ListTags(ctx context.Context) ([]*vrmcommon.Tag, error) {
	return vrmhelper.ListAllTags(ctx, s.project.VRM())
}

func (s *sdkPrecheckCloudClient) ListTagsForRepository(
	ctx context.Context,
	repoName string,
	fallbackListAll func(context.Context) ([]*vrmcommon.Tag, error),
) ([]*vrmcommon.Tag, error) {
	return vrmhelper.ListTagsForRepositoryWithFallback(ctx, s.project.VRM(), repoName, fallbackListAll)
}

func (s *sdkPrecheckCloudClient) ListNetworksDetail(ctx context.Context) (nets []*networksclient.NetworkResource, err error) {
	defer func() {
		if r := recover(); r != nil {
			nets = nil
			err = fmt.Errorf("malformed VPS networks response (SDK panic: %v)", r)
		}
	}()

	detail := true
	nets, err = s.project.VPS().Networks().List(ctx, &networksmodels.ListNetworksOptions{Detail: &detail})
	if err != nil {
		return nil, err
	}
	for i, n := range nets {
		if n == nil || n.Network == nil {
			return nil, fmt.Errorf("malformed VPS networks response: entry %d is null", i)
		}
	}
	return nets, nil
}

func isPrecheckGateEnabled(getenv func(string) string) bool {
	return getenv("ZILLAFORGE_PRECHECK_GATE") == "1"
}

func validateAndSortTags(tags []*vrmcommon.Tag, scope string) ([]*vrmcommon.Tag, error) {
	for i, tag := range tags {
		if tag == nil {
			return nil, fmt.Errorf("malformed VRM tags response (%s): entry %d is null", scope, i)
		}
	}
	sorted := make([]*vrmcommon.Tag, len(tags))
	copy(sorted, tags)
	vrmhelper.SortTagsDeterministic(sorted)
	return sorted, nil
}

type precheckCacheEntry struct {
	val any
}

type precheckInflight struct {
	done chan struct{}
	val  any
	err  error
}

// precheckCache caches successful Stage 3 List results (including empty slices)
// per (project, apiEndpoint, identityEndpoint, prereqType) key while never caching
// fetch errors and deduplicating concurrent in-flight calls via a mutex-protected map.
type precheckCache struct {
	mu       sync.Mutex
	entries  map[string]precheckCacheEntry
	inflight map[string]*precheckInflight
	onWait   func() // optional test hook invoked when a caller joins an in-flight fetch
}

func newPrecheckCache() *precheckCache {
	return &precheckCache{
		entries:  make(map[string]precheckCacheEntry),
		inflight: make(map[string]*precheckInflight),
	}
}

func (c *precheckCache) getOrFetch(key string, fetch func() (any, error)) (any, error) {
	c.mu.Lock()
	if entry, ok := c.entries[key]; ok {
		c.mu.Unlock()
		return entry.val, nil
	}
	if call, ok := c.inflight[key]; ok {
		hook := c.onWait
		c.mu.Unlock()
		if hook != nil {
			hook()
		}
		<-call.done
		return call.val, call.err
	}
	call := &precheckInflight{done: make(chan struct{})}
	c.inflight[key] = call
	c.mu.Unlock()

	completed := false
	defer func() {
		if !completed {
			c.mu.Lock()
			call.err = fmt.Errorf("precheck fetch panicked")
			delete(c.inflight, key)
			close(call.done)
			c.mu.Unlock()
		}
	}()

	val, err := fetch()

	c.mu.Lock()
	call.val = val
	call.err = err
	if err == nil {
		c.entries[key] = precheckCacheEntry{val: val}
	}
	delete(c.inflight, key)
	close(call.done)
	completed = true
	c.mu.Unlock()

	return val, err
}

type precheckEngine struct {
	cache     *precheckCache
	getenv    func(string) string
	newClient func(apiEndpoint, identityEndpoint, apiKey string) (clientWrapper, error)
}

func newPrecheckEngine() *precheckEngine {
	return &precheckEngine{
		cache:  newPrecheckCache(),
		getenv: os.Getenv,
		newClient: func(apiEndpoint, identityEndpoint, apiKey string) (clientWrapper, error) {
			return newClientWrapper(apiEndpoint, identityEndpoint, apiKey)
		},
	}
}

var defaultPrecheckEngine = newPrecheckEngine()

type precheckResult struct {
	stage       string
	region      string
	apiEndpoint string
	idEndpoint  string
	project     string
	failures    []string
	notices     []string
	skipReason  string
}

func (r *precheckResult) formatFailureBanner() string {
	var b strings.Builder
	fmt.Fprintf(&b, "\n=== Zillaforge Acceptance Precheck Failed (%s) ===\n", r.stage)
	if r.region != "" {
		fmt.Fprintf(&b, "Region:            %s\n", r.region)
	}
	if r.apiEndpoint != "" {
		fmt.Fprintf(&b, "API Endpoint:      %s\n", r.apiEndpoint)
	}
	if r.idEndpoint != "" {
		fmt.Fprintf(&b, "Identity Endpoint: %s\n", r.idEndpoint)
	}
	if r.project != "" {
		fmt.Fprintf(&b, "Project:           %s\n", r.project)
	}
	b.WriteString("Failures:\n")
	for _, f := range r.failures {
		fmt.Fprintf(&b, "  [x] %s\n", f)
	}
	if len(r.notices) > 0 {
		b.WriteString("Notices:\n")
		for _, n := range r.notices {
			fmt.Fprintf(&b, "  %s\n", n)
		}
	}
	b.WriteString("==================================================\n")
	return b.String()
}

func allowedRegionsSorted() string {
	keys := make([]string, 0, len(regionalEndpoints))
	for k := range regionalEndpoints {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return strings.Join(keys, ", ")
}

func (e *precheckEngine) evaluate(ctx context.Context, failOnMissingCreds bool, opts ...RequireOpt) *precheckResult {
	var reqs precheckRequirements
	for _, opt := range opts {
		if opt != nil {
			opt(&reqs)
		}
	}

	apiKey := e.getenv("ZILLAFORGE_API_KEY")
	projectID := e.getenv("ZILLAFORGE_PROJECT_ID")
	projectSysCode := e.getenv("ZILLAFORGE_PROJECT_SYS_CODE")
	rawRegion := e.getenv("ZILLAFORGE_REGION")
	rawAPIEndpoint := e.getenv("ZILLAFORGE_API_ENDPOINT")
	rawIdentityEndpoint := e.getenv("ZILLAFORGE_IDENTITY_ENDPOINT")

	effectiveRegion := rawRegion
	if effectiveRegion == "" {
		effectiveRegion = "legacy"
	}

	res := &precheckResult{
		region: effectiveRegion,
	}

	// Preserve CI skip semantics when credentials are completely absent and gate mode is off.
	if !failOnMissingCreds && apiKey == "" && projectID == "" && projectSysCode == "" {
		res.skipReason = "Zillaforge API credentials or project not configured; skipping acceptance test"
		return res
	}

	// Stage 1: Local input completeness (no I/O, independent checks aggregated together).
	var stage1Failures []string
	if apiKey == "" {
		stage1Failures = append(stage1Failures, "ZILLAFORGE_API_KEY: missing (set a valid JWT token in header.payload.signature format)")
	} else if !isValidJWTFormat(apiKey) {
		stage1Failures = append(stage1Failures, "ZILLAFORGE_API_KEY: invalid JWT format (must be header.payload.signature with three non-empty segments)")
	}

	hasProjectID := projectID != ""
	hasProjectSys := projectSysCode != ""
	switch {
	case !hasProjectID && !hasProjectSys:
		stage1Failures = append(stage1Failures, "ZILLAFORGE_PROJECT_ID / ZILLAFORGE_PROJECT_SYS_CODE: missing (set exactly one project identifier)")
	case hasProjectID && hasProjectSys:
		stage1Failures = append(stage1Failures, "ZILLAFORGE_PROJECT_ID / ZILLAFORGE_PROJECT_SYS_CODE: both set (specify only one of ZILLAFORGE_PROJECT_ID or ZILLAFORGE_PROJECT_SYS_CODE)")
	}

	if _, ok := regionalEndpoints[effectiveRegion]; !ok {
		stage1Failures = append(stage1Failures, fmt.Sprintf("ZILLAFORGE_REGION: invalid value %q (must be one of: %s)", effectiveRegion, allowedRegionsSorted()))
	}

	if rawAPIEndpoint != "" && !isValidEndpoint(rawAPIEndpoint) {
		stage1Failures = append(stage1Failures, fmt.Sprintf("ZILLAFORGE_API_ENDPOINT: invalid URL %q (must be a valid absolute URL with scheme and host)", rawAPIEndpoint))
	}

	if rawIdentityEndpoint != "" && !isValidEndpoint(rawIdentityEndpoint) {
		stage1Failures = append(stage1Failures, fmt.Sprintf("ZILLAFORGE_IDENTITY_ENDPOINT: invalid URL %q (must be a valid absolute URL with scheme and host)", rawIdentityEndpoint))
	}

	if len(stage1Failures) > 0 {
		res.stage = "Stage 1: Local Configuration"
		res.failures = stage1Failures
		return res
	}

	effectiveAPI, effectiveIdentity, err := resolveEndpoints(effectiveRegion, rawAPIEndpoint, rawIdentityEndpoint)
	if err != nil {
		res.stage = "Stage 1: Local Configuration"
		res.failures = []string{fmt.Sprintf("endpoint resolution failed: %v", err)}
		return res
	}

	projectIDOrCode := projectID
	if projectIDOrCode == "" {
		projectIDOrCode = projectSysCode
	}
	res.apiEndpoint = effectiveAPI
	res.idEndpoint = effectiveIdentity
	res.project = projectIDOrCode

	// Stage 2: Project connectivity (SDK client initialization + Project() lookup).
	sdkClient, err := e.newClient(effectiveAPI, effectiveIdentity, apiKey)
	if err != nil {
		res.stage = "Stage 2: Project Connectivity"
		res.failures = []string{fmt.Sprintf("SDK client initialization failed: %v (verify ZILLAFORGE_API_ENDPOINT, ZILLAFORGE_IDENTITY_ENDPOINT, and ZILLAFORGE_API_KEY)", err)}
		return res
	}

	projObj, err := sdkClient.Project(ctx, projectIDOrCode)
	if err != nil {
		res.stage = "Stage 2: Project Connectivity"
		res.failures = []string{fmt.Sprintf("project lookup failed for %q: %v (verify ZILLAFORGE_API_KEY validity, project access, and identity/API endpoints)", projectIDOrCode, err)}
		return res
	}

	// Check if Stage 3 has any cloud prerequisites or image-filter cases to evaluate.
	needsStage3 := reqs.flavors || reqs.volumeTypes || reqs.images || reqs.networks > 0 || reqs.networksExternal > 0 || len(reqs.imageFilterCases) > 0 || reqs.allImageFilters
	if !needsStage3 {
		return res
	}

	var cloud precheckCloudClient
	switch c := projObj.(type) {
	case precheckCloudClient:
		cloud = c
	case *cloudsdk.ProjectClient:
		if c != nil {
			cloud = &sdkPrecheckCloudClient{project: c}
		}
	}
	if cloud == nil {
		res.stage = "Stage 2: Project Connectivity"
		res.failures = []string{fmt.Sprintf("unexpected project client type %T returned by SDK", projObj)}
		return res
	}

	// Stage 3: Cloud prerequisites (aggregated across all requested resources).
	cacheKey := func(prereqType string) string {
		return fmt.Sprintf("%s\x00%s\x00%s\x00%s", projectIDOrCode, effectiveAPI, effectiveIdentity, prereqType)
	}

	var stage3Failures []string
	var stage3Skip string

	if reqs.flavors {
		raw, fetchErr := e.cache.getOrFetch(cacheKey("flavors"), func() (any, error) {
			flavors, err := cloud.ListFlavors(ctx)
			if err != nil {
				return nil, err
			}
			for i, f := range flavors {
				if f == nil {
					return nil, fmt.Errorf("malformed VPS flavors response: entry %d is null", i)
				}
			}
			return flavors, nil
		})
		if fetchErr != nil {
			stage3Failures = append(stage3Failures, fmt.Sprintf("flavors: fetch failed: %v (verify VPS endpoint reachability and permissions)", fetchErr))
		} else {
			flavors, _ := raw.([]*flavormodels.Flavor)
			if len(flavors) < 1 {
				stage3Failures = append(stage3Failures, "flavors: observed 0, required >= 1 (provision at least one flavor in this project)")
			}
		}
	}

	if reqs.volumeTypes {
		raw, fetchErr := e.cache.getOrFetch(cacheKey("volume_types"), func() (any, error) {
			return cloud.ListVolumeTypes(ctx)
		})
		if fetchErr != nil {
			stage3Failures = append(stage3Failures, fmt.Sprintf("volume_types: fetch failed: %v (verify VPS endpoint reachability and volume service)", fetchErr))
		} else {
			volTypes, _ := raw.([]string)
			if len(volTypes) < 1 {
				stage3Failures = append(stage3Failures, "volume_types: observed 0, required >= 1 (configure at least one volume type in this environment)")
			}
		}
	}

	// Read only the image-filter env vars relevant to the declared cases (or full
	// registry for full-suite gate) and validate presence + glob syntax independently
	// of any VRM tag fetch so fetch errors never suppress local filter diagnostics.
	var filterEnv map[string]string
	resolvedPerTestCases := make([]acceptancetest.ImageFilterCase, 0, len(reqs.imageFilterCases))
	for _, name := range reqs.imageFilterCases {
		tc, ok := acceptancetest.LookupImageFilterCase(name)
		if !ok {
			stage3Failures = append(stage3Failures, fmt.Sprintf("image_filter: unknown filter case %q (must match an entry in acceptancetest.FilteredImageTests)", name))
			continue
		}
		resolvedPerTestCases = append(resolvedPerTestCases, tc)
	}

	switch {
	case reqs.allImageFilters:
		filterEnv = acceptancetest.ReadImageFilterEnv(e.getenv)
	case len(resolvedPerTestCases) > 0:
		filterEnv = acceptancetest.ReadImageFilterEnvForCases(resolvedPerTestCases, e.getenv)
	}

	var projectWideMatchCases []acceptancetest.ImageFilterCase
	var repoScopedMatchCases []acceptancetest.ImageFilterCase

	for _, tc := range resolvedPerTestCases {
		if len(tc.EnvVars) == 0 {
			continue
		}
		inputErr := tc.Validate(nil, filterEnv)
		switch {
		case errors.Is(inputErr, acceptancetest.ErrMissingEnv):
			if stage3Skip == "" {
				stage3Skip = inputErr.Error()
			}
		case errors.Is(inputErr, acceptancetest.ErrInvalidGlob):
			stage3Failures = append(stage3Failures, formatImageFilterError(tc, inputErr))
		default:
			if tc.UsesRepositoryScope() {
				repoScopedMatchCases = append(repoScopedMatchCases, tc)
			} else {
				projectWideMatchCases = append(projectWideMatchCases, tc)
			}
		}
	}

	if reqs.allImageFilters {
		var skipped []string
		for _, tc := range acceptancetest.FilteredImageTests {
			if len(tc.EnvVars) == 0 {
				continue
			}
			inputErr := tc.Validate(nil, filterEnv)
			switch {
			case errors.Is(inputErr, acceptancetest.ErrMissingEnv):
				skipped = append(skipped, tc.TestName)
			case errors.Is(inputErr, acceptancetest.ErrInvalidGlob):
				stage3Failures = append(stage3Failures, formatImageFilterError(tc, inputErr))
			default:
				if tc.UsesRepositoryScope() {
					repoScopedMatchCases = append(repoScopedMatchCases, tc)
				} else {
					projectWideMatchCases = append(projectWideMatchCases, tc)
				}
			}
		}
		if len(skipped) > 0 {
			res.notices = append(res.notices, fmt.Sprintf(
				"[i] Optional TF_ACC_IMAGES_* variables not fully set: %d filtered image test(s) will skip (%s)",
				len(skipped),
				strings.Join(skipped, ", "),
			))
		}
	}

	fetchProjectWideTags := func(callCtx context.Context) ([]*vrmcommon.Tag, error) {
		raw, fetchErr := e.cache.getOrFetch(cacheKey("tags"), func() (any, error) {
			tags, err := cloud.ListTags(callCtx)
			if err != nil {
				return nil, err
			}
			return validateAndSortTags(tags, "project-wide")
		})
		if fetchErr != nil {
			return nil, fetchErr
		}
		sortedTags, _ := raw.([]*vrmcommon.Tag)
		return sortedTags, nil
	}

	if reqs.images || len(projectWideMatchCases) > 0 {
		sortedTags, fetchErr := fetchProjectWideTags(ctx)
		if fetchErr != nil {
			stage3Failures = append(stage3Failures, fmt.Sprintf("images (VRM tags): fetch failed: %v (verify VRM endpoint reachability and permissions)", fetchErr))
		} else {
			if reqs.images {
				if len(sortedTags) < 1 {
					stage3Failures = append(stage3Failures, "images: observed 0 VRM tags, required >= 1 with sorted[0] status active/available (upload an image to VRM)")
				} else if !acceptancetest.IsTagReady(sortedTags[0].Status) {
					stage3Failures = append(stage3Failures, fmt.Sprintf(
						"images: sorted[0] tag %s has status %q, required \"active\" or \"available\" (fixtures select data.zillaforge_images.all.images[0]; activate or remove non-ready leading image)",
						formatTagLabel(sortedTags[0]),
						sortedTags[0].Status.String(),
					))
				}
			}

			for _, tc := range projectWideMatchCases {
				if err := tc.Validate(sortedTags, filterEnv); err != nil {
					stage3Failures = append(stage3Failures, formatImageFilterError(tc, err))
				}
			}
		}
	}

	if len(repoScopedMatchCases) > 0 {
		repoName := filterEnv["TF_ACC_IMAGES_REPOSITORY"]
		raw, fetchErr := e.cache.getOrFetch(cacheKey("tags:repo:"+repoName), func() (any, error) {
			tags, err := cloud.ListTagsForRepository(ctx, repoName, fetchProjectWideTags)
			if err != nil {
				return nil, err
			}
			return validateAndSortTags(tags, "repository="+repoName)
		})
		if fetchErr != nil {
			stage3Failures = append(stage3Failures, fmt.Sprintf("images (VRM repository %q tags): fetch failed: %v (verify VRM endpoint reachability and repository permissions)", repoName, fetchErr))
		} else {
			repoTags, _ := raw.([]*vrmcommon.Tag)
			for _, tc := range repoScopedMatchCases {
				if err := tc.Validate(repoTags, filterEnv); err != nil {
					stage3Failures = append(stage3Failures, formatImageFilterError(tc, err))
				}
			}
		}
	}

	if reqs.networks > 0 || reqs.networksExternal > 0 {
		requiredCount := reqs.networks
		if reqs.networksExternal > requiredCount {
			requiredCount = reqs.networksExternal
		}
		raw, fetchErr := e.cache.getOrFetch(cacheKey("networks"), func() (any, error) {
			nets, err := cloud.ListNetworksDetail(ctx)
			if err != nil {
				return nil, err
			}
			for i, n := range nets {
				if n == nil || n.Network == nil {
					return nil, fmt.Errorf("malformed VPS networks response: entry %d is null", i)
				}
			}
			sorted := make([]*networksclient.NetworkResource, len(nets))
			copy(sorted, nets)
			vpshelper.SortNetworksDeterministic(sorted)
			return sorted, nil
		})
		if fetchErr != nil {
			stage3Failures = append(stage3Failures, fmt.Sprintf("networks: fetch failed: %v (verify VPS endpoint reachability and network permissions)", fetchErr))
		} else {
			sortedNets, _ := raw.([]*networksclient.NetworkResource)
			if len(sortedNets) < requiredCount {
				stage3Failures = append(stage3Failures, fmt.Sprintf(
					"networks: observed %d, required >= %d ACTIVE network(s) (create at least %d ACTIVE network(s) in this project)",
					len(sortedNets),
					requiredCount,
					requiredCount,
				))
			}

			activeCheckLimit := requiredCount
			if len(sortedNets) < activeCheckLimit {
				activeCheckLimit = len(sortedNets)
			}
			for i := 0; i < activeCheckLimit; i++ {
				net := sortedNets[i]
				if net == nil || net.Network == nil {
					stage3Failures = append(stage3Failures, fmt.Sprintf("networks: sorted[%d] is nil, required status \"ACTIVE\"", i))
					continue
				}
				if net.Status != "ACTIVE" {
					stage3Failures = append(stage3Failures, fmt.Sprintf(
						"networks: sorted[%d] (%s, id=%s) has status %q, required \"ACTIVE\" (fixtures select networks[0..%d] sorted by ID)",
						i,
						net.Name,
						net.ID,
						net.Status,
						requiredCount-1,
					))
				}
			}

			extCheckLimit := reqs.networksExternal
			if len(sortedNets) < extCheckLimit {
				extCheckLimit = len(sortedNets)
			}
			for i := 0; i < extCheckLimit; i++ {
				net := sortedNets[i]
				if !hasExternalNetworkWiring(net) {
					stage3Failures = append(stage3Failures, formatMissingExternalNetwork(i, net))
				}
			}
		}
	}

	if len(stage3Failures) > 0 {
		res.stage = "Stage 3: Cloud Prerequisites"
		res.failures = stage3Failures
		return res
	}
	if stage3Skip != "" {
		res.skipReason = stage3Skip
	}
	return res
}

func formatTagLabel(t *vrmcommon.Tag) string {
	if t == nil {
		return "<nil>"
	}
	repo := "<unknown-repo>"
	if t.Repository != nil && t.Repository.Name != "" {
		repo = t.Repository.Name
	}
	return fmt.Sprintf("%s:%s (id=%s)", repo, t.Name, t.ID)
}

func formatImageFilterError(tc acceptancetest.ImageFilterCase, err error) string {
	if errors.Is(err, acceptancetest.ErrInvalidGlob) {
		return fmt.Sprintf("image_filter[%s]: %v", tc.TestName, err)
	}
	return fmt.Sprintf(
		"image_filter[%s]: %v (remediation: set %s to match an active/available VRM image, or unset them to skip)",
		tc.TestName,
		err,
		strings.Join(tc.EnvVars, ", "),
	)
}

func hasExternalNetworkWiring(nr *networksclient.NetworkResource) bool {
	if nr == nil || nr.Network == nil {
		return false
	}
	if nr.RouterID == "" || nr.Router == nil {
		return false
	}
	return nr.Router.ExtNetworkID != "" || nr.Router.ExtNetwork != nil
}

func formatMissingExternalNetwork(idx int, nr *networksclient.NetworkResource) string {
	if nr == nil || nr.Network == nil {
		return fmt.Sprintf("external_network: sorted[%d] is nil; attach network to a router with an external network", idx)
	}
	reason := "no router attached (router_id/router missing)"
	if nr.RouterID != "" && nr.Router != nil {
		reason = fmt.Sprintf("attached router %q (%s) has no external network (extnetwork_id/extnetwork missing)", nr.Router.Name, nr.RouterID)
	} else if nr.RouterID != "" {
		reason = fmt.Sprintf("router %q detail missing external network association", nr.RouterID)
	}
	return fmt.Sprintf(
		"external_network: sorted[%d] (%s, id=%s) lacks external-network wiring: %s (remediation: attach this network to a router connected to an external network for floating IP tests)",
		idx,
		nr.Name,
		nr.ID,
		reason,
	)
}

func runPrecheckOnT(t *testing.T, engine *precheckEngine, failOnMissingCreds bool, opts ...RequireOpt) {
	t.Helper()

	res := engine.evaluate(t.Context(), failOnMissingCreds, opts...)
	if len(res.failures) > 0 {
		t.Fatalf("%s", res.formatFailureBanner())
	}
	for _, notice := range res.notices {
		t.Log(notice)
	}
	if res.skipReason != "" {
		t.Skip(res.skipReason)
	}
}

// TestAccPreCheckWithRequirements validates Stage 1 (local configuration), Stage 2
// (project connectivity), and only the Stage 3 cloud prerequisites declared via opts.
// Successful Stage 3 List results are cached within the current test package process.
func TestAccPreCheckWithRequirements(t *testing.T, opts ...RequireOpt) {
	t.Helper()

	failOnMissingCreds := isPrecheckGateEnabled(os.Getenv)
	runPrecheckOnT(t, defaultPrecheckEngine, failOnMissingCreds, opts...)
}
