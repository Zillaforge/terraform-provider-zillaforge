// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package helper

import (
	cloudsdk "github.com/Zillaforge/cloud-sdk"
)

// IsNotFound reports whether err represents a confirmed HTTP 404 response from the platform API.
func IsNotFound(err error) bool {
	return cloudsdk.IsNotFound(err)
}

// IsConflict reports whether err represents an HTTP 409 Conflict response from the platform API.
func IsConflict(err error) bool {
	return cloudsdk.IsConflict(err)
}

// IsAuthError reports whether err represents an HTTP 401 Unauthorized or 403 Forbidden response.
func IsAuthError(err error) bool {
	return cloudsdk.IsAuthError(err)
}

// IsTransientError reports whether err represents a temporary server, rate-limit, or transport failure
// that is safe to retry. Context cancellation and client-side request/marshaling errors return false.
func IsTransientError(err error) bool {
	return cloudsdk.IsTransientError(err)
}
