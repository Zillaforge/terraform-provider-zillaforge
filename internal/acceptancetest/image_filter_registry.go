// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package acceptancetest

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/Zillaforge/cloud-sdk/models/vrm/common"
)

var (
	// ErrMissingEnv indicates one or more optional TF_ACC_IMAGES_* environment variables
	// required by a filtered image acceptance test are unset.
	ErrMissingEnv = errors.New("missing optional image filter environment variable")

	// ErrInvalidGlob indicates TF_ACC_IMAGES_TAG_PATTERN is not a valid filepath.Match glob pattern.
	ErrInvalidGlob = errors.New("invalid image tag glob pattern")

	// ErrNoMatch indicates no active/available VRM tag satisfies the requested filter intersection.
	ErrNoMatch = errors.New("no matching active/available image found")
)

// ImageFilterCase defines the environment variables and validation rules for a
// VRM images data-source acceptance test case.
type ImageFilterCase struct {
	TestName string
	EnvVars  []string
	Validate func(tags []*common.Tag, env map[string]string) error
}

// UsesRepositoryScope reports whether this test case queries the repository-scoped
// VRM tags endpoint (matching internal/vrm/data/images_data_source.go).
func (c ImageFilterCase) UsesRepositoryScope() bool {
	for _, k := range c.EnvVars {
		if k == "TF_ACC_IMAGES_REPOSITORY" {
			return true
		}
	}
	return false
}

// IsTagReady reports whether a VRM tag status is usable by acceptance fixtures
// ("active" or "available", case-insensitive).
func IsTagReady(status common.TagStatus) bool {
	s := strings.TrimSpace(status.String())
	return strings.EqualFold(s, string(common.TagStatusActive)) ||
		strings.EqualFold(s, string(common.TagStatusAvailable))
}

func validateRepoAndTag(tags []*common.Tag, env map[string]string) error {
	repo := env["TF_ACC_IMAGES_REPOSITORY"]
	tag := env["TF_ACC_IMAGES_TAG"]
	if repo == "" || tag == "" {
		return fmt.Errorf("%w: TF_ACC_IMAGES_REPOSITORY and TF_ACC_IMAGES_TAG must both be set", ErrMissingEnv)
	}
	for _, t := range tags {
		if t == nil || t.Repository == nil {
			continue
		}
		if t.Repository.Name == repo && t.Name == tag && IsTagReady(t.Status) {
			return nil
		}
	}
	return fmt.Errorf(
		"%w: TF_ACC_IMAGES_REPOSITORY=%q and TF_ACC_IMAGES_TAG=%q matched no active/available image in the same repository",
		ErrNoMatch,
		repo,
		tag,
	)
}

func validateRepoOnly(tags []*common.Tag, env map[string]string) error {
	repo := env["TF_ACC_IMAGES_REPOSITORY"]
	if repo == "" {
		return fmt.Errorf("%w: TF_ACC_IMAGES_REPOSITORY must be set", ErrMissingEnv)
	}
	for _, t := range tags {
		if t == nil || t.Repository == nil {
			continue
		}
		if t.Repository.Name == repo && IsTagReady(t.Status) {
			return nil
		}
	}
	return fmt.Errorf(
		"%w: TF_ACC_IMAGES_REPOSITORY=%q matched no active/available image",
		ErrNoMatch,
		repo,
	)
}

func validateTagOnly(envKey string) func(tags []*common.Tag, env map[string]string) error {
	return func(tags []*common.Tag, env map[string]string) error {
		tag := env[envKey]
		if tag == "" {
			return fmt.Errorf("%w: %s must be set", ErrMissingEnv, envKey)
		}
		for _, t := range tags {
			if t == nil {
				continue
			}
			if t.Name == tag && IsTagReady(t.Status) {
				return nil
			}
		}
		return fmt.Errorf(
			"%w: %s=%q matched no active/available image across repositories",
			ErrNoMatch,
			envKey,
			tag,
		)
	}
}

func validateTagPattern(tags []*common.Tag, env map[string]string) error {
	pattern := env["TF_ACC_IMAGES_TAG_PATTERN"]
	if pattern == "" {
		return fmt.Errorf("%w: TF_ACC_IMAGES_TAG_PATTERN must be set", ErrMissingEnv)
	}
	if _, err := filepath.Match(pattern, ""); err != nil {
		return fmt.Errorf(
			"%w: TF_ACC_IMAGES_TAG_PATTERN=%q is not a valid glob pattern (%v); fix the pattern syntax (e.g., 'v1.*')",
			ErrInvalidGlob,
			pattern,
			err,
		)
	}
	for _, t := range tags {
		if t == nil || !IsTagReady(t.Status) {
			continue
		}
		matched, err := filepath.Match(pattern, t.Name)
		if err != nil {
			return fmt.Errorf(
				"%w: TF_ACC_IMAGES_TAG_PATTERN=%q failed to evaluate (%v)",
				ErrInvalidGlob,
				pattern,
				err,
			)
		}
		if matched {
			return nil
		}
	}
	return fmt.Errorf(
		"%w: TF_ACC_IMAGES_TAG_PATTERN=%q matched no active/available image",
		ErrNoMatch,
		pattern,
	)
}

func validateNoOp(_ []*common.Tag, _ map[string]string) error {
	return nil
}

// FilteredImageTests is the canonical 10-entry mapping of VRM images data-source
// acceptance tests shared by both per-test precheck calls and the full-suite gate.
var FilteredImageTests = []ImageFilterCase{
	{
		TestName: "RepositoryAndTag",
		EnvVars:  []string{"TF_ACC_IMAGES_REPOSITORY", "TF_ACC_IMAGES_TAG"},
		Validate: validateRepoAndTag,
	},
	{
		TestName: "AttributeReference",
		EnvVars:  []string{"TF_ACC_IMAGES_REPOSITORY", "TF_ACC_IMAGES_TAG"},
		Validate: validateRepoAndTag,
	},
	{
		TestName: "RepositoryOnly",
		EnvVars:  []string{"TF_ACC_IMAGES_REPOSITORY"},
		Validate: validateRepoOnly,
	},
	{
		TestName: "TagOnly",
		EnvVars:  []string{"TF_ACC_IMAGES_TAG"},
		Validate: validateTagOnly("TF_ACC_IMAGES_TAG"),
	},
	{
		TestName: "TagPattern_Wildcard",
		EnvVars:  []string{"TF_ACC_IMAGES_TAG_PATTERN"},
		Validate: validateTagPattern,
	},
	{
		TestName: "SpecialCharacters",
		EnvVars:  []string{"TF_ACC_IMAGES_TAG_SPECIAL"},
		Validate: validateTagOnly("TF_ACC_IMAGES_TAG_SPECIAL"),
	},
	{
		TestName: "TagPattern_NoMatches",
		EnvVars:  nil,
		Validate: validateNoOp,
	},
	{
		TestName: "NonExistentRepository",
		EnvVars:  nil,
		Validate: validateNoOp,
	},
	{
		TestName: "MutualExclusivity",
		EnvVars:  nil,
		Validate: validateNoOp,
	},
	{
		TestName: "NoFilters",
		EnvVars:  nil,
		Validate: validateNoOp,
	},
}

// LookupImageFilterCase returns the canonical ImageFilterCase by TestName.
func LookupImageFilterCase(name string) (ImageFilterCase, bool) {
	for _, tc := range FilteredImageTests {
		if tc.TestName == name {
			return tc, true
		}
	}
	return ImageFilterCase{}, false
}

// ReadImageFilterEnv collects all environment variables declared across FilteredImageTests.
func ReadImageFilterEnv(getenv func(string) string) map[string]string {
	return ReadImageFilterEnvForCases(FilteredImageTests, getenv)
}

// ReadImageFilterEnvForCases collects only the union of environment variables
// declared by the supplied ImageFilterCase slice.
func ReadImageFilterEnvForCases(cases []ImageFilterCase, getenv func(string) string) map[string]string {
	env := make(map[string]string)
	for _, tc := range cases {
		for _, k := range tc.EnvVars {
			if _, seen := env[k]; !seen {
				env[k] = getenv(k)
			}
		}
	}
	return env
}
