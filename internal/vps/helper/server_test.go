// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package helper

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cloudsdk "github.com/Zillaforge/cloud-sdk"
	floatingipmodels "github.com/Zillaforge/cloud-sdk/models/vps/floatingips"
	servermodels "github.com/Zillaforge/cloud-sdk/models/vps/servers"
	serversdk "github.com/Zillaforge/cloud-sdk/modules/vps/servers"
	resourcemodels "github.com/Zillaforge/terraform-provider-zillaforge/internal/vps/model"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type stubFloatingIPClient struct {
	mu                sync.Mutex
	getFn             func(ctx context.Context, fipID string) (*floatingipmodels.FloatingIP, error)
	disassociateFn    func(ctx context.Context, fipID string) error
	getCalls          []string
	disassociateCalls []string
}

func (s *stubFloatingIPClient) Get(ctx context.Context, fipID string) (*floatingipmodels.FloatingIP, error) {
	s.mu.Lock()
	s.getCalls = append(s.getCalls, fipID)
	fn := s.getFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, fipID)
	}
	return nil, nil
}

func (s *stubFloatingIPClient) Disassociate(ctx context.Context, fipID string) error {
	s.mu.Lock()
	s.disassociateCalls = append(s.disassociateCalls, fipID)
	fn := s.disassociateFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, fipID)
	}
	return nil
}

func TestDisassociateFloatingIPsForServer(t *testing.T) {
	ctx := t.Context()

	tests := []struct {
		name                 string
		targetServerID       string
		fipIDs               []string
		getFn                func(context.Context, string) (*floatingipmodels.FloatingIP, error)
		disassociateFn       func(context.Context, string) error
		wantErr              bool
		wantGetCount         int
		wantDisassocCallList []string
	}{
		{
			name:           "owned by target server disassociates successfully",
			targetServerID: "srv-1",
			fipIDs:         []string{"fip-1"},
			getFn: func(_ context.Context, id string) (*floatingipmodels.FloatingIP, error) {
				return &floatingipmodels.FloatingIP{ID: id, DeviceType: "server", DeviceID: "srv-1"}, nil
			},
			wantErr:              false,
			wantGetCount:         1,
			wantDisassocCallList: []string{"fip-1"},
		},
		{
			name:           "get returns 404 skips disassociation",
			targetServerID: "srv-1",
			fipIDs:         []string{"fip-missing"},
			getFn: func(_ context.Context, _ string) (*floatingipmodels.FloatingIP, error) {
				return nil, fmt.Errorf("wrap: %w", cloudsdk.NewSDKError(http.StatusNotFound, 15000001, "not found", nil, nil))
			},
			wantErr:              false,
			wantGetCount:         1,
			wantDisassocCallList: nil,
		},
		{
			name:           "detached floating IP skips disassociation",
			targetServerID: "srv-1",
			fipIDs:         []string{"fip-detached"},
			getFn: func(_ context.Context, id string) (*floatingipmodels.FloatingIP, error) {
				return &floatingipmodels.FloatingIP{ID: id, DeviceType: "", DeviceID: ""}, nil
			},
			wantErr:              false,
			wantGetCount:         1,
			wantDisassocCallList: nil,
		},
		{
			name:           "reassigned to another server skips disassociation",
			targetServerID: "srv-1",
			fipIDs:         []string{"fip-other"},
			getFn: func(_ context.Context, id string) (*floatingipmodels.FloatingIP, error) {
				return &floatingipmodels.FloatingIP{ID: id, DeviceType: "server", DeviceID: "srv-other"}, nil
			},
			wantErr:              false,
			wantGetCount:         1,
			wantDisassocCallList: nil,
		},
		{
			name:           "attached to non-server device skips disassociation",
			targetServerID: "srv-1",
			fipIDs:         []string{"fip-router"},
			getFn: func(_ context.Context, id string) (*floatingipmodels.FloatingIP, error) {
				return &floatingipmodels.FloatingIP{ID: id, DeviceType: "router", DeviceID: "srv-1"}, nil
			},
			wantErr:              false,
			wantGetCount:         1,
			wantDisassocCallList: nil,
		},
		{
			name:           "nil floating IP response returns error without disassociating",
			targetServerID: "srv-1",
			fipIDs:         []string{"fip-nil"},
			getFn: func(_ context.Context, _ string) (*floatingipmodels.FloatingIP, error) {
				return nil, nil
			},
			wantErr:              true,
			wantGetCount:         1,
			wantDisassocCallList: nil,
		},
		{
			name:           "empty floating IP payload with empty ID returns error without disassociating",
			targetServerID: "srv-1",
			fipIDs:         []string{"fip-empty"},
			getFn: func(_ context.Context, _ string) (*floatingipmodels.FloatingIP, error) {
				return &floatingipmodels.FloatingIP{}, nil
			},
			wantErr:              true,
			wantGetCount:         1,
			wantDisassocCallList: nil,
		},
		{
			name:           "mismatched floating IP ID claiming target server ownership returns error without disassociating",
			targetServerID: "srv-1",
			fipIDs:         []string{"fip-requested"},
			getFn: func(_ context.Context, _ string) (*floatingipmodels.FloatingIP, error) {
				return &floatingipmodels.FloatingIP{ID: "fip-different", DeviceType: "server", DeviceID: "srv-1"}, nil
			},
			wantErr:              true,
			wantGetCount:         1,
			wantDisassocCallList: nil,
		},
		{
			name:           "disassociate returns 404 skips without error",
			targetServerID: "srv-1",
			fipIDs:         []string{"fip-race-404"},
			getFn: func(_ context.Context, id string) (*floatingipmodels.FloatingIP, error) {
				return &floatingipmodels.FloatingIP{ID: id, DeviceType: "server", DeviceID: "srv-1"}, nil
			},
			disassociateFn: func(_ context.Context, _ string) error {
				return fmt.Errorf("wrap: %w", cloudsdk.NewSDKError(http.StatusNotFound, 15000001, "not found", nil, nil))
			},
			wantErr:              false,
			wantGetCount:         1,
			wantDisassocCallList: []string{"fip-race-404"},
		},
		{
			name:           "get returns 401 propagates error without disassociating",
			targetServerID: "srv-1",
			fipIDs:         []string{"fip-401"},
			getFn: func(_ context.Context, _ string) (*floatingipmodels.FloatingIP, error) {
				return nil, cloudsdk.NewSDKError(http.StatusUnauthorized, 0, "unauthorized", nil, nil)
			},
			wantErr:              true,
			wantGetCount:         1,
			wantDisassocCallList: nil,
		},
		{
			name:           "get returns 403 propagates error without disassociating",
			targetServerID: "srv-1",
			fipIDs:         []string{"fip-403"},
			getFn: func(_ context.Context, _ string) (*floatingipmodels.FloatingIP, error) {
				return nil, cloudsdk.NewSDKError(http.StatusForbidden, 0, "forbidden", nil, nil)
			},
			wantErr:              true,
			wantGetCount:         1,
			wantDisassocCallList: nil,
		},
		{
			name:           "get returns 503 propagates error without disassociating",
			targetServerID: "srv-1",
			fipIDs:         []string{"fip-503"},
			getFn: func(_ context.Context, _ string) (*floatingipmodels.FloatingIP, error) {
				return nil, cloudsdk.NewSDKError(http.StatusServiceUnavailable, 0, "unavailable", nil, nil)
			},
			wantErr:              true,
			wantGetCount:         1,
			wantDisassocCallList: nil,
		},
		{
			name:           "disassociate returns 500 propagates error",
			targetServerID: "srv-1",
			fipIDs:         []string{"fip-500"},
			getFn: func(_ context.Context, id string) (*floatingipmodels.FloatingIP, error) {
				return &floatingipmodels.FloatingIP{ID: id, DeviceType: "server", DeviceID: "srv-1"}, nil
			},
			disassociateFn: func(_ context.Context, _ string) error {
				return cloudsdk.NewSDKError(http.StatusInternalServerError, 0, "internal error", nil, nil)
			},
			wantErr:              true,
			wantGetCount:         1,
			wantDisassocCallList: []string{"fip-500"},
		},
		{
			name:           "mixed union batch disassociates only target-server owned FIPs in deterministic order",
			targetServerID: "srv-1",
			fipIDs:         []string{"fip-1-owned", "fip-2-404", "fip-3-detached", "fip-4-other", "fip-5-owned"},
			getFn: func(_ context.Context, id string) (*floatingipmodels.FloatingIP, error) {
				switch id {
				case "fip-1-owned", "fip-5-owned":
					return &floatingipmodels.FloatingIP{ID: id, DeviceType: "server", DeviceID: "srv-1"}, nil
				case "fip-2-404":
					return nil, cloudsdk.NewSDKError(http.StatusNotFound, 15000001, "not found", nil, nil)
				case "fip-3-detached":
					return &floatingipmodels.FloatingIP{ID: id, DeviceType: "", DeviceID: ""}, nil
				case "fip-4-other":
					return &floatingipmodels.FloatingIP{ID: id, DeviceType: "server", DeviceID: "srv-other"}, nil
				default:
					return nil, nil
				}
			},
			wantErr:              false,
			wantGetCount:         5,
			wantDisassocCallList: []string{"fip-1-owned", "fip-5-owned"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := &stubFloatingIPClient{
				getFn:          tt.getFn,
				disassociateFn: tt.disassociateFn,
			}

			diags := DisassociateFloatingIPsForServer(ctx, client, tt.targetServerID, tt.fipIDs)
			if diags.HasError() != tt.wantErr {
				t.Fatalf("HasError() = %v, want %v (diags: %v)", diags.HasError(), tt.wantErr, diags)
			}
			if len(client.getCalls) != tt.wantGetCount {
				t.Fatalf("Get call count = %d, want %d", len(client.getCalls), tt.wantGetCount)
			}
			if len(client.disassociateCalls) != len(tt.wantDisassocCallList) {
				t.Fatalf("Disassociate calls = %v, want %v", client.disassociateCalls, tt.wantDisassocCallList)
			}
			for i := range tt.wantDisassocCallList {
				if client.disassociateCalls[i] != tt.wantDisassocCallList[i] {
					t.Fatalf("Disassociate call[%d] = %q, want %q", i, client.disassociateCalls[i], tt.wantDisassocCallList[i])
				}
			}
		})
	}
}

func TestDisassociateFloatingIPsForServerPorts(t *testing.T) {
	ctx := t.Context()

	t.Run("matching expected source port disassociates", func(t *testing.T) {
		client := &stubFloatingIPClient{
			getFn: func(_ context.Context, id string) (*floatingipmodels.FloatingIP, error) {
				return &floatingipmodels.FloatingIP{ID: id, DeviceType: "server", DeviceID: "srv-1", PortID: "nic-a"}, nil
			},
		}
		diags := DisassociateFloatingIPsForServerPorts(ctx, client, "srv-1", []string{"fip-1"}, map[string]string{"fip-1": "nic-a"}, nil)
		if diags.HasError() {
			t.Fatalf("unexpected error: %v", diags)
		}
		if len(client.disassociateCalls) != 1 || client.disassociateCalls[0] != "fip-1" {
			t.Fatalf("Disassociate calls = %v, want [fip-1]", client.disassociateCalls)
		}
	})

	t.Run("changed or unverified empty port refuses disassociation and returns error", func(t *testing.T) {
		for _, portID := range []string{"nic-b", ""} {
			client := &stubFloatingIPClient{
				getFn: func(_ context.Context, id string) (*floatingipmodels.FloatingIP, error) {
					return &floatingipmodels.FloatingIP{ID: id, DeviceType: "server", DeviceID: "srv-1", PortID: portID}, nil
				},
			}
			diags := DisassociateFloatingIPsForServerPorts(ctx, client, "srv-1", []string{"fip-1"}, map[string]string{"fip-1": "nic-a"}, nil)
			if !diags.HasError() {
				t.Fatalf("expected error when PortID=%q != expected nic-a", portID)
			}
			if len(client.disassociateCalls) != 0 {
				t.Fatalf("expected 0 disassociate calls when PortID=%q, got %v", portID, client.disassociateCalls)
			}
		}
	})

	t.Run("empty port verified by fresh NIC check disassociates; unconfirmed or errored verifier refuses", func(t *testing.T) {
		client := &stubFloatingIPClient{
			getFn: func(_ context.Context, id string) (*floatingipmodels.FloatingIP, error) {
				return &floatingipmodels.FloatingIP{ID: id, DeviceType: "server", DeviceID: "srv-1", PortID: ""}, nil
			},
		}
		diags := DisassociateFloatingIPsForServerPorts(ctx, client, "srv-1", []string{"fip-1"}, map[string]string{"fip-1": "nic-a"}, func(_ context.Context, fipID, port string) (bool, error) {
			return fipID == "fip-1" && port == "nic-a", nil
		})
		if diags.HasError() {
			t.Fatalf("expected verified empty-port disassociation to succeed, got %v", diags)
		}
		if len(client.disassociateCalls) != 1 || client.disassociateCalls[0] != "fip-1" {
			t.Fatalf("Disassociate calls = %v, want [fip-1]", client.disassociateCalls)
		}

		client2 := &stubFloatingIPClient{
			getFn: func(_ context.Context, id string) (*floatingipmodels.FloatingIP, error) {
				return &floatingipmodels.FloatingIP{ID: id, DeviceType: "server", DeviceID: "srv-1", PortID: ""}, nil
			},
		}
		diags2 := DisassociateFloatingIPsForServerPorts(ctx, client2, "srv-1", []string{"fip-1"}, map[string]string{"fip-1": "nic-a"}, func(_ context.Context, _, _ string) (bool, error) {
			return false, nil
		})
		if !diags2.HasError() || len(client2.disassociateCalls) != 0 {
			t.Fatalf("expected refusal when fresh NIC verifier returns false (err=%v calls=%v)", diags2.HasError(), client2.disassociateCalls)
		}
	})
}

func TestDisassociateFloatingIPsForServer_NonAtomicInterleaving(t *testing.T) {
	// Demonstrates the documented non-atomic Get -> Disassociate sequence:
	// when ownership changes concurrently AFTER Get returns srv-1 and BEFORE Disassociate runs,
	// Get still sees srv-1 and proceeds to Disassociate (bounded by upstream VPS lacking a
	// conditional disassociate API).
	ctx := t.Context()

	var mu sync.Mutex
	owner := "srv-1"
	afterGet := make(chan struct{})
	allowDisassociate := make(chan struct{})
	var events []string

	client := &stubFloatingIPClient{
		getFn: func(_ context.Context, id string) (*floatingipmodels.FloatingIP, error) {
			mu.Lock()
			currentOwner := owner
			events = append(events, "get:"+currentOwner)
			mu.Unlock()
			close(afterGet)
			<-allowDisassociate
			return &floatingipmodels.FloatingIP{ID: id, DeviceType: "server", DeviceID: currentOwner}, nil
		},
		disassociateFn: func(_ context.Context, _ string) error {
			mu.Lock()
			events = append(events, "disassociate:"+owner)
			mu.Unlock()
			return nil
		},
	}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-afterGet
		mu.Lock()
		owner = "srv-2"
		events = append(events, "reassigned:srv-2")
		mu.Unlock()
		close(allowDisassociate)
	}()

	diags := DisassociateFloatingIPsForServer(ctx, client, "srv-1", []string{"fip-race"})
	wg.Wait()

	if diags.HasError() {
		t.Fatalf("unexpected diagnostics: %v", diags)
	}
	wantEvents := []string{"get:srv-1", "reassigned:srv-2", "disassociate:srv-2"}
	if len(events) != len(wantEvents) {
		t.Fatalf("events = %v, want %v", events, wantEvents)
	}
	for i := range wantEvents {
		if events[i] != wantEvents[i] {
			t.Fatalf("events[%d] = %q, want %q (all: %v)", i, events[i], wantEvents[i], events)
		}
	}
}

type stubServerGetClient struct {
	mu    sync.Mutex
	calls int
	fn    func(ctx context.Context, call int, serverID string) (*serversdk.ServerResource, error)
}

func (s *stubServerGetClient) Get(ctx context.Context, serverID string) (*serversdk.ServerResource, error) {
	s.mu.Lock()
	s.calls++
	call := s.calls
	fn := s.fn
	s.mu.Unlock()
	return fn(ctx, call, serverID)
}

func (s *stubServerGetClient) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

func TestWaitForServerDeletedWithInterval(t *testing.T) {
	t.Run("immediate 404 returns nil", func(t *testing.T) {
		client := &stubServerGetClient{
			fn: func(_ context.Context, _ int, _ string) (*serversdk.ServerResource, error) {
				return nil, fmt.Errorf("wrap: %w", cloudsdk.NewSDKError(http.StatusNotFound, 15000001, "not found", nil, nil))
			},
		}
		if err := WaitForServerDeletedWithInterval(t.Context(), client, "srv-1", 500*time.Millisecond, 10*time.Millisecond); err != nil {
			t.Fatalf("expected nil, got %v", err)
		}
		if got := client.callCount(); got != 1 {
			t.Fatalf("callCount = %d, want 1", got)
		}
	})

	t.Run("HTTP 200 DELETED does not complete early and waits for 404", func(t *testing.T) {
		client := &stubServerGetClient{
			fn: func(_ context.Context, call int, id string) (*serversdk.ServerResource, error) {
				switch call {
				case 1:
					return &serversdk.ServerResource{Server: &servermodels.Server{ID: id, Status: servermodels.ServerStatusDeleting}}, nil
				case 2, 3:
					return &serversdk.ServerResource{Server: &servermodels.Server{ID: id, Status: servermodels.ServerStatusDeleted}}, nil
				default:
					return nil, cloudsdk.NewSDKError(http.StatusNotFound, 15000001, "not found", nil, nil)
				}
			},
		}
		if err := WaitForServerDeletedWithInterval(t.Context(), client, "srv-1", 500*time.Millisecond, 10*time.Millisecond); err != nil {
			t.Fatalf("expected nil after eventual 404, got %v", err)
		}
		if got := client.callCount(); got != 4 {
			t.Fatalf("callCount = %d, want 4", got)
		}
	})

	t.Run("HTTP 200 DELETED until timeout returns timeout error", func(t *testing.T) {
		client := &stubServerGetClient{
			fn: func(_ context.Context, _ int, id string) (*serversdk.ServerResource, error) {
				return &serversdk.ServerResource{Server: &servermodels.Server{ID: id, Status: servermodels.ServerStatusDeleted}}, nil
			},
		}
		err := WaitForServerDeletedWithInterval(t.Context(), client, "srv-1", 60*time.Millisecond, 15*time.Millisecond)
		if err == nil {
			t.Fatal("expected timeout error when server only returns 200 DELETED")
		}
		if !strings.Contains(err.Error(), "timeout waiting for server") {
			t.Fatalf("unexpected error: %v", err)
		}
		if got := client.callCount(); got < 2 {
			t.Fatalf("expected multiple polls before timeout, got %d", got)
		}
	})

	t.Run("503 followed by HTTP 200 clears stale lastErr before timeout", func(t *testing.T) {
		client := &stubServerGetClient{
			fn: func(_ context.Context, call int, id string) (*serversdk.ServerResource, error) {
				if call == 1 {
					return nil, cloudsdk.NewSDKError(http.StatusServiceUnavailable, 0, "service unavailable", nil, nil)
				}
				return &serversdk.ServerResource{Server: &servermodels.Server{ID: id, Status: servermodels.ServerStatusDeleting}}, nil
			},
		}
		err := WaitForServerDeletedWithInterval(t.Context(), client, "srv-1", 60*time.Millisecond, 10*time.Millisecond)
		if err == nil {
			t.Fatal("expected timeout error after 503 -> 200 -> timeout")
		}
		if !strings.Contains(err.Error(), "timeout waiting for server") {
			t.Fatalf("unexpected error: %v", err)
		}
		if strings.Contains(err.Error(), "last error") || strings.Contains(err.Error(), "503") {
			t.Fatalf("expected stale transient error to be cleared after HTTP 200, got: %v", err)
		}
		if got := client.callCount(); got < 2 {
			t.Fatalf("expected at least 2 calls (503 then 200), got %d", got)
		}
	})

	nonTransientCases := []struct {
		name string
		err  error
	}{
		{name: "401 unauthorized", err: cloudsdk.NewSDKError(http.StatusUnauthorized, 0, "unauthorized", nil, nil)},
		{name: "403 forbidden", err: cloudsdk.NewSDKError(http.StatusForbidden, 0, "forbidden", nil, nil)},
		{name: "400 bad request", err: cloudsdk.NewSDKError(http.StatusBadRequest, 0, "bad request", nil, nil)},
		{name: "409 conflict", err: cloudsdk.NewSDKError(http.StatusConflict, 0, "conflict", nil, nil)},
		{name: "canceled SDK error", err: cloudsdk.NewCanceledError(context.Canceled)},
		{name: "permanent StatusCode 0 Meta nil", err: cloudsdk.NewSDKError(0, 0, "failed to marshal request body", nil, errors.New("marshal"))},
		{name: "client category SDK error", err: cloudsdk.NewSDKError(0, 0, "failed to marshal request body", map[string]interface{}{"category": "client"}, errors.New("marshal"))},
		{name: "non-standard HTTP status >= 600", err: cloudsdk.NewSDKError(600, 0, "non-standard status", nil, nil)},
		{name: "non-timeout net.Error outside OpError/DNSError", err: stubNetError{msg: "non-timeout net error", timeout: false}},
		{name: "malformed url.Error", err: &url.Error{Op: "Get", URL: "://bad-url", Err: errors.New("missing protocol scheme")}},
	}

	for _, tc := range nonTransientCases {
		t.Run("immediate failure on "+tc.name, func(t *testing.T) {
			client := &stubServerGetClient{
				fn: func(_ context.Context, _ int, _ string) (*serversdk.ServerResource, error) {
					return nil, fmt.Errorf("wrap: %w", tc.err)
				},
			}
			err := WaitForServerDeletedWithInterval(t.Context(), client, "srv-1", 500*time.Millisecond, 10*time.Millisecond)
			if err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
			if got := client.callCount(); got != 1 {
				t.Fatalf("expected immediate failure on 1st call, got %d calls", got)
			}
		})
	}

	t.Run("503 retries and succeeds when 404 arrives", func(t *testing.T) {
		client := &stubServerGetClient{
			fn: func(_ context.Context, call int, _ string) (*serversdk.ServerResource, error) {
				if call <= 2 {
					return nil, cloudsdk.NewSDKError(http.StatusServiceUnavailable, 0, "service unavailable", nil, nil)
				}
				return nil, cloudsdk.NewSDKError(http.StatusNotFound, 15000001, "not found", nil, nil)
			},
		}
		if err := WaitForServerDeletedWithInterval(t.Context(), client, "srv-1", 500*time.Millisecond, 10*time.Millisecond); err != nil {
			t.Fatalf("expected nil after 503->404 recovery, got %v", err)
		}
		if got := client.callCount(); got != 3 {
			t.Fatalf("callCount = %d, want 3", got)
		}
	})

	t.Run("503 retries until timeout", func(t *testing.T) {
		client := &stubServerGetClient{
			fn: func(_ context.Context, _ int, _ string) (*serversdk.ServerResource, error) {
				return nil, cloudsdk.NewSDKError(http.StatusServiceUnavailable, 0, "service unavailable", nil, nil)
			},
		}
		err := WaitForServerDeletedWithInterval(t.Context(), client, "srv-1", 60*time.Millisecond, 15*time.Millisecond)
		if err == nil {
			t.Fatal("expected timeout error on continuous 503")
		}
		if !strings.Contains(err.Error(), "timeout waiting for server") || !strings.Contains(err.Error(), "503") {
			t.Fatalf("unexpected error: %v", err)
		}
		if got := client.callCount(); got < 2 {
			t.Fatalf("expected retries on 503, got %d calls", got)
		}
	})

	t.Run("network error retries until 404", func(t *testing.T) {
		client := &stubServerGetClient{
			fn: func(_ context.Context, call int, _ string) (*serversdk.ServerResource, error) {
				if call == 1 {
					return nil, cloudsdk.NewNetworkError("connection reset", errors.New("eof"))
				}
				return nil, cloudsdk.NewHTTPError(http.StatusNotFound, "not found")
			},
		}
		if err := WaitForServerDeletedWithInterval(t.Context(), client, "srv-1", 500*time.Millisecond, 10*time.Millisecond); err != nil {
			t.Fatalf("expected nil, got %v", err)
		}
		if got := client.callCount(); got != 2 {
			t.Fatalf("callCount = %d, want 2", got)
		}
	})

	transientRetryCases := []struct {
		name    string
		err     error
		wantSub string
		wantIs  error
	}{
		{
			name:    "net.OpError",
			err:     &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")},
			wantSub: "connection refused",
		},
		{
			name:    "net.DNSError",
			err:     &net.DNSError{Err: "temporary failure in name resolution", Name: "api.example.invalid"},
			wantSub: "api.example.invalid",
		},
		{
			name:    "SDK timeout error from retry-backoff deadline",
			err:     cloudsdk.NewTimeoutError(context.DeadlineExceeded),
			wantSub: "request timeout",
			wantIs:  context.DeadlineExceeded,
		},
	}

	for _, tc := range transientRetryCases {
		t.Run(tc.name+" retries until 404", func(t *testing.T) {
			client := &stubServerGetClient{
				fn: func(_ context.Context, call int, _ string) (*serversdk.ServerResource, error) {
					if call == 1 {
						return nil, fmt.Errorf("wrap: %w", tc.err)
					}
					return nil, cloudsdk.NewHTTPError(http.StatusNotFound, "not found")
				},
			}
			if err := WaitForServerDeletedWithInterval(t.Context(), client, "srv-1", 500*time.Millisecond, 10*time.Millisecond); err != nil {
				t.Fatalf("expected nil after recovery for %s, got %v", tc.name, err)
			}
			if got := client.callCount(); got != 2 {
				t.Fatalf("callCount = %d, want 2", got)
			}
		})

		t.Run(tc.name+" retries until timeout", func(t *testing.T) {
			client := &stubServerGetClient{
				fn: func(_ context.Context, _ int, _ string) (*serversdk.ServerResource, error) {
					return nil, fmt.Errorf("wrap: %w", tc.err)
				},
			}
			err := WaitForServerDeletedWithInterval(t.Context(), client, "srv-1", 60*time.Millisecond, 15*time.Millisecond)
			if err == nil {
				t.Fatalf("expected timeout error on continuous %s", tc.name)
			}
			if !strings.Contains(err.Error(), "timeout waiting for server") || !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("unexpected timeout error for %s: %v", tc.name, err)
			}
			if tc.wantIs != nil && !errors.Is(err, tc.wantIs) {
				t.Fatalf("expected timeout error for %s to wrap %v, got: %v", tc.name, tc.wantIs, err)
			}
			if got := client.callCount(); got < 2 {
				t.Fatalf("expected retries on %s, got %d calls", tc.name, got)
			}
		})
	}

	t.Run("SDK retry-backoff deadline expiration during Get returns timeout error", func(t *testing.T) {
		client := &stubServerGetClient{
			fn: func(ctx context.Context, _ int, _ string) (*serversdk.ServerResource, error) {
				<-ctx.Done()
				return nil, cloudsdk.NewTimeoutError(ctx.Err())
			},
		}
		err := WaitForServerDeletedWithInterval(t.Context(), client, "srv-1", 30*time.Millisecond, 10*time.Millisecond)
		if err == nil {
			t.Fatal("expected timeout error when waitCtx expires during SDK retry backoff")
		}
		if !strings.Contains(err.Error(), "timeout waiting for server") || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("parent context canceled returns context.Canceled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		client := &stubServerGetClient{
			fn: func(_ context.Context, _ int, _ string) (*serversdk.ServerResource, error) {
				t.Fatal("should not call Get when context is already canceled")
				return nil, nil
			},
		}
		err := WaitForServerDeletedWithInterval(ctx, client, "srv-1", 500*time.Millisecond, 10*time.Millisecond)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	})
}

func TestMapServerWithNICsToState(t *testing.T) {
	ctx := t.Context()

	t.Run("nil server returns error diagnostic", func(t *testing.T) {
		_, diags := MapServerWithNICsToState(ctx, &serversdk.ServerResource{}, nil)
		if !diags.HasError() {
			t.Fatal("expected error diagnostic for nil Server")
		}
	})

	t.Run("maps server and NICs deterministically without mutating input slices", func(t *testing.T) {
		origPriv := []string{"10.0.0.2"}
		serverRes := &serversdk.ServerResource{
			Server: &servermodels.Server{
				ID:          "srv-1",
				Name:        "web-1",
				Description: "test server",
				Status:      servermodels.ServerStatusActive,
				FlavorID:    "flv-1",
				ImageID:     "img-1",
				KeypairID:   "kp-1",
				PrivateIPs:  origPriv,
				PublicIPs:   []string{"203.0.113.10"},
				CreatedAt:   "2026-01-01T00:00:00Z",
			},
		}
		nics := []*servermodels.ServerNIC{
			{
				ID:        "nic-b",
				NetworkID: "net-b",
				Addresses: []string{"10.0.2.5"},
				SGIDs:     []string{"sg-z", "sg-a"},
			},
			{
				ID:        "nic-a",
				NetworkID: "net-a",
				Addresses: []string{"10.0.0.2"},
				SGIDs:     []string{"sg-2", "sg-1"},
				FloatingIP: &floatingipmodels.FloatingIP{
					ID:      "fip-1",
					Address: "203.0.113.10",
				},
			},
		}

		state, diags := MapServerWithNICsToState(ctx, serverRes, nics)
		if diags.HasError() {
			t.Fatalf("unexpected diagnostics: %v", diags)
		}
		if state.ID.ValueString() != "srv-1" || state.Keypair.ValueString() != "kp-1" || state.Status.ValueString() != "ACTIVE" {
			t.Fatalf("unexpected scalar fields: %+v", state)
		}
		if !state.Password.IsNull() || !state.UserData.IsNull() {
			t.Fatal("expected password and user_data to be null")
		}

		var attachments []resourcemodels.NetworkAttachmentModel
		if d := state.NetworkAttachment.ElementsAs(ctx, &attachments, false); d.HasError() {
			t.Fatalf("failed to extract attachments: %v", d)
		}
		if len(attachments) != 2 {
			t.Fatalf("attachments len = %d, want 2", len(attachments))
		}
		// Sorted by network_id: net-a first (primary=true), net-b second (primary=false).
		if attachments[0].NetworkID.ValueString() != "net-a" || !attachments[0].Primary.ValueBool() {
			t.Fatalf("unexpected first attachment: %+v", attachments[0])
		}
		if attachments[0].FloatingIPID.ValueString() != "fip-1" || attachments[0].FloatingIP.ValueString() != "203.0.113.10" {
			t.Fatalf("unexpected floating IP mapping: %+v", attachments[0])
		}
		if attachments[1].NetworkID.ValueString() != "net-b" || attachments[1].Primary.ValueBool() {
			t.Fatalf("unexpected second attachment: %+v", attachments[1])
		}
		// Ensure input slice was not mutated in place.
		if nics[0].NetworkID != "net-b" {
			t.Fatal("MapServerWithNICsToState mutated caller's nics slice")
		}
	})
}

func TestBuildPlannedNetworkAttachments(t *testing.T) {
	ctx := t.Context()

	sgList, d := types.ListValue(types.StringType, []attr.Value{types.StringValue("sg-2"), types.StringValue("sg-1")})
	if d.HasError() {
		t.Fatalf("unexpected diag: %v", d)
	}

	planned := []resourcemodels.NetworkAttachmentModel{
		{
			NetworkID:        types.StringValue("net-1"),
			IPAddress:        types.StringUnknown(),
			Primary:          types.BoolUnknown(),
			SecurityGroupIDs: sgList,
			FloatingIPID:     types.StringNull(),
			FloatingIP:       types.StringUnknown(),
		},
		{
			NetworkID:        types.StringValue("net-2"),
			IPAddress:        types.StringValue("10.0.2.9"),
			Primary:          types.BoolValue(false),
			SecurityGroupIDs: types.ListNull(types.StringType),
			FloatingIPID:     types.StringNull(),
			FloatingIP:       types.StringUnknown(),
		},
	}

	listVal, diags := BuildPlannedNetworkAttachments(ctx, planned)
	if diags.HasError() {
		t.Fatalf("unexpected diagnostics: %v", diags)
	}

	var got []resourcemodels.NetworkAttachmentModel
	if d := listVal.ElementsAs(ctx, &got, false); d.HasError() {
		t.Fatalf("failed to decode list: %v", d)
	}
	if len(got) != 2 {
		t.Fatalf("len = %d, want 2", len(got))
	}
	if got[0].NetworkID.ValueString() != "net-1" || !got[0].IPAddress.IsNull() || !got[0].Primary.ValueBool() || !got[0].FloatingIP.IsNull() || !got[0].FloatingIPID.IsNull() {
		t.Fatalf("unexpected first planned attachment: %+v", got[0])
	}
	if got[1].NetworkID.ValueString() != "net-2" || got[1].IPAddress.ValueString() != "10.0.2.9" || got[1].Primary.ValueBool() || !got[1].SecurityGroupIDs.IsNull() {
		t.Fatalf("unexpected second planned attachment: %+v", got[1])
	}
}

func TestBuildServerCreateRequest_WireContract(t *testing.T) {
	ctx := t.Context()

	sgList, d := types.ListValue(types.StringType, []attr.Value{types.StringValue("sg-1")})
	if d.HasError() {
		t.Fatalf("unexpected diag: %v", d)
	}
	attObj, d := types.ObjectValue(NetworkAttachmentAttrTypes(), map[string]attr.Value{
		"network_id":         types.StringValue("net-1"),
		"ip_address":         types.StringValue("10.0.0.15"),
		"primary":            types.BoolValue(true),
		"security_group_ids": sgList,
		"floating_ip_id":     types.StringNull(),
		"floating_ip":        types.StringNull(),
	})
	if d.HasError() {
		t.Fatalf("unexpected diag: %v", d)
	}
	attList, d := types.ListValue(types.ObjectType{AttrTypes: NetworkAttachmentAttrTypes()}, []attr.Value{attObj})
	if d.HasError() {
		t.Fatalf("unexpected diag: %v", d)
	}

	rawPassword := "S3cur3P@ss!"
	rawUserData := "#cloud-config\npackage_update: true\n"
	keypairID := "11111111-2222-3333-4444-555555555555"

	plan := resourcemodels.ServerResourceModel{
		Name:              types.StringValue("wire-test"),
		Description:       types.StringValue("wire contract"),
		FlavorID:          types.StringValue("flv-1"),
		ImageID:           types.StringValue("img-1"),
		Keypair:           types.StringValue(keypairID),
		Password:          types.StringValue(rawPassword),
		UserData:          types.StringValue(rawUserData),
		NetworkAttachment: attList,
	}

	req, diags := BuildServerCreateRequest(ctx, plan)
	if diags.HasError() {
		t.Fatalf("unexpected diagnostics: %v", diags)
	}

	if req.KeypairID != keypairID {
		t.Fatalf("KeypairID = %q, want %q", req.KeypairID, keypairID)
	}
	wantPasswordB64 := base64.StdEncoding.EncodeToString([]byte(rawPassword))
	if req.Password != wantPasswordB64 {
		t.Fatalf("Password = %q, want single-Base64 %q", req.Password, wantPasswordB64)
	}
	wantBootScriptB64 := base64.StdEncoding.EncodeToString([]byte(rawUserData))
	if req.BootScript != wantBootScriptB64 {
		t.Fatalf("BootScript = %q, want single-Base64 %q", req.BootScript, wantBootScriptB64)
	}
	if len(req.NICs) != 1 || req.NICs[0].NetworkID != "net-1" || req.NICs[0].FixedIP != "10.0.0.15" || len(req.NICs[0].SGIDs) != 1 || req.NICs[0].SGIDs[0] != "sg-1" {
		t.Fatalf("unexpected NICs: %+v", req.NICs)
	}
}

func TestWaitForServerActive(t *testing.T) {
	const (
		projectID = "11111111-1111-4111-8111-111111111111"
		serverID  = "aaaa0000-0000-4000-8000-000000000001"
	)

	t.Run("final Get after ACTIVE respects timeout via waitCtx", func(t *testing.T) {
		var getCalls atomic.Int32
		finalGetStarted := make(chan struct{})
		finalGetCanceled := make(chan struct{})
		releaseHandler := make(chan struct{})
		defer close(releaseHandler)

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.Method == http.MethodGet && r.URL.Path == "/iam/api/v1/project/"+projectID {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"projectId":   projectID,
					"displayName": "test-project",
				})
				return
			}
			if r.Method == http.MethodGet && r.URL.Path == "/vps/api/v1/project/"+projectID+"/servers/"+serverID {
				call := getCalls.Add(1)
				if call == 1 {
					// Status polling observes ACTIVE immediately.
					_ = json.NewEncoder(w).Encode(&servermodels.Server{
						ID:     serverID,
						Name:   "test-vm",
						Status: servermodels.ServerStatusActive,
					})
					return
				}
				// Post-wait final Get stalls until canceled by waitCtx (or test teardown).
				if call == 2 {
					close(finalGetStarted)
				}
				select {
				case <-r.Context().Done():
					if call == 2 {
						close(finalGetCanceled)
					}
				case <-releaseHandler:
				}
				return
			}
			w.WriteHeader(http.StatusNotFound)
		}))
		defer srv.Close()

		sdkClient, err := cloudsdk.NewWithIdentityURL(srv.URL, srv.URL, "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ0ZXN0In0.c2lnbmF0dXJl")
		if err != nil {
			t.Fatalf("failed to create sdk client: %v", err)
		}
		projectClient, err := sdkClient.Project(t.Context(), projectID)
		if err != nil {
			t.Fatalf("failed to get project client: %v", err)
		}

		// Use a parent context with a much longer deadline than WaitForServerActive's timeout
		// so that passing unbounded ctx to the final Get would hang well past 150ms.
		parentCtx, parentCancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer parentCancel()

		start := time.Now()
		res, err := WaitForServerActive(parentCtx, projectClient.VPS().Servers(), serverID, 150*time.Millisecond)
		elapsed := time.Since(start)

		if err == nil {
			t.Fatalf("expected timeout error from stalled final Get, got res=%+v", res)
		}
		if res != nil {
			t.Fatalf("expected nil ServerResource on final Get timeout, got %+v", res)
		}
		if !errors.Is(err, context.DeadlineExceeded) && !strings.Contains(strings.ToLower(err.Error()), "timeout") && !strings.Contains(strings.ToLower(err.Error()), "deadline") {
			t.Fatalf("expected timeout/deadline error, got: %v", err)
		}
		if elapsed > 2*time.Second {
			t.Fatalf("WaitForServerActive took %v; expected it to respect 150ms waitCtx timeout", elapsed)
		}
		if got := getCalls.Load(); got < 2 {
			t.Fatalf("expected at least 2 GET calls (poll ACTIVE + stalled final Get), got %d", got)
		}
		select {
		case <-finalGetStarted:
		default:
			t.Fatal("expected final Get request to be issued after waiter saw ACTIVE")
		}
		select {
		case <-finalGetCanceled:
		case <-time.After(1 * time.Second):
			t.Fatal("expected stalled final Get request context to be canceled by waitCtx")
		}
		if parentCtx.Err() != nil {
			t.Fatalf("parent context should still be live after waitCtx timeout, got %v", parentCtx.Err())
		}
	})

	t.Run("mismatched ACTIVE poll followed by matching non-ACTIVE fetch is rejected", func(t *testing.T) {
		var getCalls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.Method == http.MethodGet && r.URL.Path == "/iam/api/v1/project/"+projectID {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"projectId":   projectID,
					"displayName": "test-project",
				})
				return
			}
			if r.Method == http.MethodGet && r.URL.Path == "/vps/api/v1/project/"+projectID+"/servers/"+serverID {
				call := getCalls.Add(1)
				if call == 1 {
					// Mismatched server B claiming ACTIVE.
					_ = json.NewEncoder(w).Encode(&servermodels.Server{
						ID:     "bbbb0000-0000-4000-8000-000000000002",
						Name:   "other-vm",
						Status: servermodels.ServerStatusActive,
					})
					return
				}
				// Matching server A still BUILD.
				_ = json.NewEncoder(w).Encode(&servermodels.Server{
					ID:     serverID,
					Name:   "test-vm",
					Status: servermodels.ServerStatusBuild,
				})
				return
			}
			w.WriteHeader(http.StatusNotFound)
		}))
		defer srv.Close()

		sdkClient, err := cloudsdk.NewWithIdentityURL(srv.URL, srv.URL, "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ0ZXN0In0.c2lnbmF0dXJl")
		if err != nil {
			t.Fatalf("failed to create sdk client: %v", err)
		}
		projectClient, err := sdkClient.Project(t.Context(), projectID)
		if err != nil {
			t.Fatalf("failed to get project client: %v", err)
		}

		res, err := WaitForServerActive(t.Context(), projectClient.VPS().Servers(), serverID, 2*time.Second)
		if err == nil {
			t.Fatalf("expected error on mismatched ACTIVE poll, got res=%+v", res)
		}
		if res != nil {
			t.Fatalf("expected nil ServerResource on mismatched poll, got %+v", res)
		}
		if !strings.Contains(err.Error(), "mismatched") {
			t.Fatalf("expected mismatched-ID error, got: %v", err)
		}
		if got := getCalls.Load(); got != 1 {
			t.Fatalf("expected WaitForServerActive to fail immediately on poll 1 without trusting mismatched ACTIVE, got %d GET calls", got)
		}
	})

	t.Run("matching ACTIVE poll followed by matching non-ACTIVE final fetch is rejected", func(t *testing.T) {
		for _, finalStatus := range []servermodels.ServerStatus{servermodels.ServerStatusBuild, servermodels.ServerStatusError} {
			t.Run(string(finalStatus), func(t *testing.T) {
				var getCalls atomic.Int32
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					if r.Method == http.MethodGet && r.URL.Path == "/iam/api/v1/project/"+projectID {
						_ = json.NewEncoder(w).Encode(map[string]any{
							"projectId":   projectID,
							"displayName": "test-project",
						})
						return
					}
					if r.Method == http.MethodGet && r.URL.Path == "/vps/api/v1/project/"+projectID+"/servers/"+serverID {
						if getCalls.Add(1) == 1 {
							_ = json.NewEncoder(w).Encode(&servermodels.Server{
								ID:     serverID,
								Name:   "test-vm",
								Status: servermodels.ServerStatusActive,
							})
							return
						}
						_ = json.NewEncoder(w).Encode(&servermodels.Server{
							ID:     serverID,
							Name:   "test-vm",
							Status: finalStatus,
						})
						return
					}
					w.WriteHeader(http.StatusNotFound)
				}))
				defer srv.Close()

				sdkClient, err := cloudsdk.NewWithIdentityURL(srv.URL, srv.URL, "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ0ZXN0In0.c2lnbmF0dXJl")
				if err != nil {
					t.Fatalf("failed to create sdk client: %v", err)
				}
				projectClient, err := sdkClient.Project(t.Context(), projectID)
				if err != nil {
					t.Fatalf("failed to get project client: %v", err)
				}

				res, err := WaitForServerActive(t.Context(), projectClient.VPS().Servers(), serverID, 2*time.Second)
				if err == nil {
					t.Fatalf("expected error when final fetch returned %s, got res=%+v", finalStatus, res)
				}
				if res != nil {
					t.Fatalf("expected nil ServerResource, got %+v", res)
				}
				if !strings.Contains(err.Error(), string(finalStatus)) {
					t.Fatalf("expected error mentioning %s, got: %v", finalStatus, err)
				}
			})
		}
	})
}
