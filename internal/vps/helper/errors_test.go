// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package helper

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"testing"

	cloudsdk "github.com/Zillaforge/cloud-sdk"
)

type stubNetError struct {
	msg     string
	timeout bool
}

func (e stubNetError) Error() string   { return e.msg }
func (e stubNetError) Timeout() bool   { return e.timeout }
func (e stubNetError) Temporary() bool { return true }

func TestIsNotFound(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{
			name: "nil error",
			err:  nil,
			want: false,
		},
		{
			name: "wrapped 404 with VPS errorCode 15000001",
			err:  fmt.Errorf("failed to get server: %w", cloudsdk.NewSDKError(http.StatusNotFound, 15000001, "resource not found", nil, nil)),
			want: true,
		},
		{
			name: "wrapped 404 without errorCode",
			err:  fmt.Errorf("failed to get floatingip: %w", cloudsdk.NewHTTPError(http.StatusNotFound, "404 page not found")),
			want: true,
		},
		{
			name: "400 containing 404 and not found text",
			err:  fmt.Errorf("failed to delete: %w", cloudsdk.NewSDKError(http.StatusBadRequest, 15000002, "error 404: target not found in payload", nil, nil)),
			want: false,
		},
		{
			name: "500 containing 404 and not found text",
			err:  fmt.Errorf("failed to read: %w", cloudsdk.NewSDKError(http.StatusInternalServerError, 0, "upstream returned 404 not found", nil, nil)),
			want: false,
		},
		{
			name: "401 unauthorized",
			err:  cloudsdk.NewSDKError(http.StatusUnauthorized, 0, "unauthorized", nil, nil),
			want: false,
		},
		{
			name: "403 forbidden",
			err:  cloudsdk.NewSDKError(http.StatusForbidden, 0, "forbidden", nil, nil),
			want: false,
		},
		{
			name: "409 conflict",
			err:  cloudsdk.NewSDKError(http.StatusConflict, 0, "conflict", nil, nil),
			want: false,
		},
		{
			name: "plain error containing 404 not found",
			err:  errors.New("HTTP 404: resource not found"),
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsNotFound(tt.err); got != tt.want {
				t.Fatalf("IsNotFound(%v) = %v, want %v", tt.err, got, tt.want)
			}
		})
	}
}

func TestIsConflict(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil error", err: nil, want: false},
		{name: "wrapped 409", err: fmt.Errorf("delete failed: %w", cloudsdk.NewSDKError(http.StatusConflict, 0, "in use", nil, nil)), want: true},
		{name: "400 with 409 text", err: cloudsdk.NewSDKError(http.StatusBadRequest, 0, "409 conflict", nil, nil), want: false},
		{name: "404 not found", err: cloudsdk.NewSDKError(http.StatusNotFound, 15000001, "not found", nil, nil), want: false},
		{name: "plain error with 409", err: errors.New("409 conflict"), want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsConflict(tt.err); got != tt.want {
				t.Fatalf("IsConflict(%v) = %v, want %v", tt.err, got, tt.want)
			}
		})
	}
}

func TestIsAuthError(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil error", err: nil, want: false},
		{name: "wrapped 401", err: fmt.Errorf("auth failed: %w", cloudsdk.NewSDKError(http.StatusUnauthorized, 0, "unauthorized", nil, nil)), want: true},
		{name: "wrapped 403", err: fmt.Errorf("auth failed: %w", cloudsdk.NewSDKError(http.StatusForbidden, 0, "forbidden", nil, nil)), want: true},
		{name: "404 not found", err: cloudsdk.NewSDKError(http.StatusNotFound, 15000001, "not found", nil, nil), want: false},
		{name: "503 unavailable", err: cloudsdk.NewSDKError(http.StatusServiceUnavailable, 0, "unavailable", nil, nil), want: false},
		{name: "plain error with 401", err: errors.New("HTTP 401 unauthorized"), want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsAuthError(tt.err); got != tt.want {
				t.Fatalf("IsAuthError(%v) = %v, want %v", tt.err, got, tt.want)
			}
		})
	}
}

func TestIsTransientError(t *testing.T) {
	var _ net.Error = stubNetError{}

	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil error", err: nil, want: false},
		{name: "429 too many requests", err: fmt.Errorf("wrap: %w", cloudsdk.NewSDKError(http.StatusTooManyRequests, 0, "rate limited", nil, nil)), want: true},
		{name: "500 internal server error", err: cloudsdk.NewSDKError(http.StatusInternalServerError, 0, "internal error", nil, nil), want: true},
		{name: "503 service unavailable", err: fmt.Errorf("wrap: %w", cloudsdk.NewSDKError(http.StatusServiceUnavailable, 0, "unavailable", nil, nil)), want: true},
		{name: "SDK network error", err: fmt.Errorf("wrap: %w", cloudsdk.NewNetworkError("connection reset", errors.New("eof"))), want: true},
		{name: "SDK timeout error", err: fmt.Errorf("wrap: %w", cloudsdk.NewTimeoutError(context.DeadlineExceeded)), want: true},
		{name: "SDK canceled error", err: fmt.Errorf("wrap: %w", cloudsdk.NewCanceledError(context.Canceled)), want: false},
		{name: "SDK canceled error without context.Canceled cause", err: cloudsdk.NewCanceledError(errors.New("canceled")), want: false},
		{name: "SDK StatusCode 0 with Meta nil (marshal/request error)", err: cloudsdk.NewSDKError(0, 0, "failed to marshal request body", nil, errors.New("json error")), want: false},
		{name: "SDK StatusCode 0 with Meta nil and non-timeout net.Error", err: cloudsdk.NewSDKError(0, 0, "failed to create request", nil, stubNetError{msg: "invalid url", timeout: false}), want: false},
		{name: "SDK StatusCode 0 with Meta nil and DeadlineExceeded cause", err: cloudsdk.NewSDKError(0, 0, "deadline hit", nil, context.DeadlineExceeded), want: true},
		{name: "SDK StatusCode 0 with Meta nil and net.Error timeout cause", err: cloudsdk.NewSDKError(0, 0, "i/o timeout", nil, stubNetError{msg: "i/o timeout", timeout: true}), want: true},
		{name: "SDK StatusCode 0 with unrecognized category", err: cloudsdk.NewSDKError(0, 0, "client bug", map[string]interface{}{"category": "validation"}, nil), want: false},
		{name: "SDK StatusCode 0 with non-string category", err: cloudsdk.NewSDKError(0, 0, "client bug", map[string]interface{}{"category": 123}, nil), want: false},
		{name: "400 bad request", err: cloudsdk.NewSDKError(http.StatusBadRequest, 0, "bad request", nil, nil), want: false},
		{name: "401 unauthorized", err: cloudsdk.NewSDKError(http.StatusUnauthorized, 0, "unauthorized", nil, nil), want: false},
		{name: "403 forbidden", err: cloudsdk.NewSDKError(http.StatusForbidden, 0, "forbidden", nil, nil), want: false},
		{name: "404 not found", err: cloudsdk.NewSDKError(http.StatusNotFound, 15000001, "not found", nil, nil), want: false},
		{name: "409 conflict", err: cloudsdk.NewSDKError(http.StatusConflict, 0, "conflict", nil, nil), want: false},
		{name: "context.Canceled", err: context.Canceled, want: false},
		{name: "context.DeadlineExceeded", err: context.DeadlineExceeded, want: true},
		{name: "plain net.Error", err: stubNetError{msg: "i/o timeout", timeout: true}, want: true},
		{name: "plain non-transient error", err: errors.New("unexpected failure"), want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsTransientError(tt.err); got != tt.want {
				t.Fatalf("IsTransientError(%v) = %v, want %v", tt.err, got, tt.want)
			}
		})
	}
}
