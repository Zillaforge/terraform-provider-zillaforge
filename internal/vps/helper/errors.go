// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package helper

import (
	"context"
	"errors"
	"net"
	"net/http"

	cloudsdk "github.com/Zillaforge/cloud-sdk"
)

// IsNotFound reports whether err represents a confirmed HTTP 404 response from the platform API.
func IsNotFound(err error) bool {
	if err == nil {
		return false
	}
	var sdkErr *cloudsdk.SDKError
	if errors.As(err, &sdkErr) && sdkErr != nil {
		return sdkErr.StatusCode == http.StatusNotFound
	}
	return false
}

// IsConflict reports whether err represents an HTTP 409 Conflict response from the platform API.
func IsConflict(err error) bool {
	if err == nil {
		return false
	}
	var sdkErr *cloudsdk.SDKError
	if errors.As(err, &sdkErr) && sdkErr != nil {
		return sdkErr.StatusCode == http.StatusConflict
	}
	return false
}

// IsAuthError reports whether err represents an HTTP 401 Unauthorized or 403 Forbidden response.
func IsAuthError(err error) bool {
	if err == nil {
		return false
	}
	var sdkErr *cloudsdk.SDKError
	if errors.As(err, &sdkErr) && sdkErr != nil {
		return sdkErr.StatusCode == http.StatusUnauthorized || sdkErr.StatusCode == http.StatusForbidden
	}
	return false
}

// IsTransientError reports whether err represents a temporary server, rate-limit, or transport failure
// that is safe to retry. Context cancellation and client-side request/marshaling errors return false.
func IsTransientError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) {
		return false
	}

	var sdkErr *cloudsdk.SDKError
	if errors.As(err, &sdkErr) && sdkErr != nil {
		if sdkErr.StatusCode >= http.StatusInternalServerError || sdkErr.StatusCode == http.StatusTooManyRequests {
			return true
		}
		if sdkErr.StatusCode == 0 {
			if sdkErr.Meta != nil {
				if category, ok := sdkErr.Meta["category"].(string); ok {
					switch category {
					case "network", "timeout":
						return true
					case "canceled":
						return false
					default:
						return false
					}
				}
			}
			if sdkErr.Cause != nil {
				if errors.Is(sdkErr.Cause, context.DeadlineExceeded) {
					return true
				}
				var netErr net.Error
				if errors.As(sdkErr.Cause, &netErr) && netErr.Timeout() {
					return true
				}
			}
			return false
		}
		return false
	}

	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}

	var netErr net.Error
	return errors.As(err, &netErr)
}
