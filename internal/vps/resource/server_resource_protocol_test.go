// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package resource_test

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	floatingipmodels "github.com/Zillaforge/cloud-sdk/models/vps/floatingips"
	servermodels "github.com/Zillaforge/cloud-sdk/models/vps/servers"
	"github.com/Zillaforge/terraform-provider-zillaforge/internal/provider"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

const (
	testNetworkID2 = "44444444-4444-4444-8444-444444444445"
	testNetworkID3 = "44444444-4444-4444-8444-444444444446"
	testFIPID1     = "66666666-6666-4666-8666-666666666661"
	testFIPID2     = "66666666-6666-4666-8666-666666666662"
	testFIPID3     = "66666666-6666-4666-8666-666666666663"
)

var (
	protoProviderType = tftypes.Object{
		AttributeTypes: map[string]tftypes.Type{
			"api_endpoint":      tftypes.String,
			"identity_endpoint": tftypes.String,
			"region":            tftypes.String,
			"api_key":           tftypes.String,
			"project_id":        tftypes.String,
			"project_sys_code":  tftypes.String,
		},
	}

	protoNetworkAttachmentType = tftypes.Object{
		AttributeTypes: map[string]tftypes.Type{
			"network_id":         tftypes.String,
			"ip_address":         tftypes.String,
			"primary":            tftypes.Bool,
			"security_group_ids": tftypes.List{ElementType: tftypes.String},
			"floating_ip_id":     tftypes.String,
			"floating_ip":        tftypes.String,
		},
	}

	protoTimeoutsType = tftypes.Object{
		AttributeTypes: map[string]tftypes.Type{
			"create": tftypes.String,
			"update": tftypes.String,
			"delete": tftypes.String,
		},
	}

	protoServerType = tftypes.Object{
		AttributeTypes: map[string]tftypes.Type{
			"id":                 tftypes.String,
			"name":               tftypes.String,
			"flavor_id":          tftypes.String,
			"image_id":           tftypes.String,
			"description":        tftypes.String,
			"keypair":            tftypes.String,
			"password":           tftypes.String,
			"user_data":          tftypes.String,
			"wait_for_active":    tftypes.Bool,
			"wait_for_deleted":   tftypes.Bool,
			"status":             tftypes.String,
			"ip_addresses":       tftypes.List{ElementType: tftypes.String},
			"created_at":         tftypes.String,
			"network_attachment": tftypes.List{ElementType: protoNetworkAttachmentType},
			"timeouts":           protoTimeoutsType,
		},
	}
)

type protoAttachmentSpec struct {
	NetworkID    string
	IPAddress    *string
	Primary      *bool
	SGIDs        []string // nil => null list; empty slice => []
	FloatingIPID *string
	FloatingIP   *string
	UnknownFIPID bool
}

type protoServerSpec struct {
	ID             *string
	Name           string
	Description    *string
	Status         *string
	CreatedAt      *string
	IPAddresses    []string
	WaitForActive  bool
	WaitForDeleted bool
	CreateTimeout  string
	UpdateTimeout  string
	DeleteTimeout  string
	Attachments    []protoAttachmentSpec
	IsPlan         bool // if true, computed fields like id/status/created_at/ip_addresses are unknown unless set
}

func makeProtoServerValue(spec protoServerSpec) tftypes.Value {
	strVal := func(p *string, unknownIfNil bool) tftypes.Value {
		if p != nil {
			return tftypes.NewValue(tftypes.String, *p)
		}
		if unknownIfNil {
			return tftypes.NewValue(tftypes.String, tftypes.UnknownValue)
		}
		return tftypes.NewValue(tftypes.String, nil)
	}

	attVals := make([]tftypes.Value, 0, len(spec.Attachments))
	for _, a := range spec.Attachments {
		var ipVal tftypes.Value
		if a.IPAddress != nil {
			ipVal = tftypes.NewValue(tftypes.String, *a.IPAddress)
		} else if spec.IsPlan {
			ipVal = tftypes.NewValue(tftypes.String, tftypes.UnknownValue)
		} else {
			ipVal = tftypes.NewValue(tftypes.String, nil)
		}

		var primVal tftypes.Value
		if a.Primary != nil {
			primVal = tftypes.NewValue(tftypes.Bool, *a.Primary)
		} else if spec.IsPlan {
			primVal = tftypes.NewValue(tftypes.Bool, tftypes.UnknownValue)
		} else {
			primVal = tftypes.NewValue(tftypes.Bool, false)
		}

		var sgVal tftypes.Value
		if a.SGIDs == nil {
			sgVal = tftypes.NewValue(tftypes.List{ElementType: tftypes.String}, nil)
		} else {
			elems := make([]tftypes.Value, 0, len(a.SGIDs))
			for _, sg := range a.SGIDs {
				elems = append(elems, tftypes.NewValue(tftypes.String, sg))
			}
			sgVal = tftypes.NewValue(tftypes.List{ElementType: tftypes.String}, elems)
		}

		var fipIDVal tftypes.Value
		if a.UnknownFIPID {
			fipIDVal = tftypes.NewValue(tftypes.String, tftypes.UnknownValue)
		} else if a.FloatingIPID != nil {
			fipIDVal = tftypes.NewValue(tftypes.String, *a.FloatingIPID)
		} else {
			fipIDVal = tftypes.NewValue(tftypes.String, nil)
		}

		var fipVal tftypes.Value
		if a.FloatingIP != nil {
			fipVal = tftypes.NewValue(tftypes.String, *a.FloatingIP)
		} else if spec.IsPlan {
			fipVal = tftypes.NewValue(tftypes.String, tftypes.UnknownValue)
		} else {
			fipVal = tftypes.NewValue(tftypes.String, nil)
		}

		attVals = append(attVals, tftypes.NewValue(protoNetworkAttachmentType, map[string]tftypes.Value{
			"network_id":         tftypes.NewValue(tftypes.String, a.NetworkID),
			"ip_address":         ipVal,
			"primary":            primVal,
			"security_group_ids": sgVal,
			"floating_ip_id":     fipIDVal,
			"floating_ip":        fipVal,
		}))
	}

	var ipAddrsVal tftypes.Value
	if spec.IPAddresses != nil {
		elems := make([]tftypes.Value, 0, len(spec.IPAddresses))
		for _, ip := range spec.IPAddresses {
			elems = append(elems, tftypes.NewValue(tftypes.String, ip))
		}
		ipAddrsVal = tftypes.NewValue(tftypes.List{ElementType: tftypes.String}, elems)
	} else if spec.IsPlan {
		ipAddrsVal = tftypes.NewValue(tftypes.List{ElementType: tftypes.String}, tftypes.UnknownValue)
	} else {
		ipAddrsVal = tftypes.NewValue(tftypes.List{ElementType: tftypes.String}, []tftypes.Value{})
	}

	createTO := spec.CreateTimeout
	if createTO == "" {
		createTO = "10m"
	}
	updateTO := spec.UpdateTimeout
	if updateTO == "" {
		updateTO = "10m"
	}
	deleteTO := spec.DeleteTimeout
	if deleteTO == "" {
		deleteTO = "10m"
	}
	timeoutsVal := tftypes.NewValue(protoTimeoutsType, map[string]tftypes.Value{
		"create": tftypes.NewValue(tftypes.String, createTO),
		"update": tftypes.NewValue(tftypes.String, updateTO),
		"delete": tftypes.NewValue(tftypes.String, deleteTO),
	})

	return tftypes.NewValue(protoServerType, map[string]tftypes.Value{
		"id":                 strVal(spec.ID, spec.IsPlan),
		"name":               tftypes.NewValue(tftypes.String, spec.Name),
		"flavor_id":          tftypes.NewValue(tftypes.String, testFlavorID),
		"image_id":           tftypes.NewValue(tftypes.String, testImageID),
		"description":        strVal(spec.Description, false),
		"keypair":            tftypes.NewValue(tftypes.String, nil),
		"password":           tftypes.NewValue(tftypes.String, nil),
		"user_data":          tftypes.NewValue(tftypes.String, nil),
		"wait_for_active":    tftypes.NewValue(tftypes.Bool, spec.WaitForActive),
		"wait_for_deleted":   tftypes.NewValue(tftypes.Bool, spec.WaitForDeleted),
		"status":             strVal(spec.Status, spec.IsPlan),
		"ip_addresses":       ipAddrsVal,
		"created_at":         strVal(spec.CreatedAt, spec.IsPlan),
		"network_attachment": tftypes.NewValue(tftypes.List{ElementType: protoNetworkAttachmentType}, attVals),
		"timeouts":           timeoutsVal,
	})
}

func makeDynamicValue(t *testing.T, typ tftypes.Type, val tftypes.Value) *tfprotov6.DynamicValue {
	t.Helper()
	dv, err := tfprotov6.NewDynamicValue(typ, val)
	if err != nil {
		t.Fatalf("NewDynamicValue failed: %v", err)
	}
	return &dv
}

func decodeServerState(t *testing.T, dv *tfprotov6.DynamicValue) (map[string]tftypes.Value, bool) {
	t.Helper()
	if dv == nil || (len(dv.MsgPack) == 0 && len(dv.JSON) == 0) {
		return nil, false
	}
	val, err := dv.Unmarshal(protoServerType)
	if err != nil {
		t.Fatalf("failed to unmarshal server state: %v", err)
	}
	if val.IsNull() {
		return nil, false
	}
	var attrs map[string]tftypes.Value
	if err := val.As(&attrs); err != nil {
		t.Fatalf("failed to decode server state attrs: %v", err)
	}
	return attrs, true
}

func getAttrString(t *testing.T, attrs map[string]tftypes.Value, key string) (string, bool) {
	t.Helper()
	v, ok := attrs[key]
	if !ok || v.IsNull() || !v.IsKnown() {
		return "", false
	}
	var s string
	if err := v.As(&s); err != nil {
		t.Fatalf("attr %q as string: %v", key, err)
	}
	return s, true
}

func decodeProtoPrivate(t *testing.T, raw []byte) map[string][]byte {
	t.Helper()
	out := make(map[string][]byte)
	if len(raw) == 0 {
		return out
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("failed to decode proto private JSON %q: %v", string(raw), err)
	}
	return out
}

func decodeProtoPendingFIPs(t *testing.T, raw []byte) map[string][]string {
	t.Helper()
	priv := decodeProtoPrivate(t, raw)
	entry, ok := priv["pending_inline_fip_ids"]
	if !ok || len(entry) == 0 {
		return nil
	}
	var m map[string][]string
	if err := json.Unmarshal(entry, &m); err != nil {
		t.Fatalf("failed to decode pending_inline_fip_ids %q: %v", string(entry), err)
	}
	return m
}

func hasProtoDefaultSGs(t *testing.T, raw []byte) bool {
	t.Helper()
	priv := decodeProtoPrivate(t, raw)
	entry, ok := priv["default_security_group_ids"]
	return ok && len(entry) > 0 && string(entry) != "null"
}

func diagText(diags []*tfprotov6.Diagnostic) string {
	var parts []string
	for _, d := range diags {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			parts = append(parts, d.Summary+": "+d.Detail)
		}
	}
	return strings.Join(parts, " | ")
}

func hasErrorDiag(diags []*tfprotov6.Diagnostic) bool {
	for _, d := range diags {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			return true
		}
	}
	return false
}

func newConfiguredProtoServer(t *testing.T, apiURL string) tfprotov6.ProviderServer {
	t.Helper()
	srv, err := providerserver.NewProtocol6WithError(provider.New("test")())()
	if err != nil {
		t.Fatalf("NewProtocol6WithError failed: %v", err)
	}

	cfgVal := tftypes.NewValue(protoProviderType, map[string]tftypes.Value{
		"api_endpoint":      tftypes.NewValue(tftypes.String, apiURL),
		"identity_endpoint": tftypes.NewValue(tftypes.String, apiURL),
		"region":            tftypes.NewValue(tftypes.String, nil),
		"api_key":           tftypes.NewValue(tftypes.String, testJWT),
		"project_id":        tftypes.NewValue(tftypes.String, testProjectID),
		"project_sys_code":  tftypes.NewValue(tftypes.String, nil),
	})
	resp, err := srv.ConfigureProvider(t.Context(), &tfprotov6.ConfigureProviderRequest{
		Config: makeDynamicValue(t, protoProviderType, cfgVal),
	})
	if err != nil {
		t.Fatalf("ConfigureProvider RPC error: %v", err)
	}
	if hasErrorDiag(resp.Diagnostics) {
		t.Fatalf("ConfigureProvider diagnostics: %s", diagText(resp.Diagnostics))
	}
	return srv
}

func protoCreateServer(t *testing.T, srv tfprotov6.ProviderServer, spec protoServerSpec) *tfprotov6.ApplyResourceChangeResponse {
	t.Helper()
	spec.IsPlan = true
	planVal := makeProtoServerValue(spec)
	nullPrior := tftypes.NewValue(protoServerType, nil)
	resp, err := srv.ApplyResourceChange(t.Context(), &tfprotov6.ApplyResourceChangeRequest{
		TypeName:     "zillaforge_server",
		PriorState:   makeDynamicValue(t, protoServerType, nullPrior),
		PlannedState: makeDynamicValue(t, protoServerType, planVal),
		Config:       makeDynamicValue(t, protoServerType, planVal),
	})
	if err != nil {
		t.Fatalf("ApplyResourceChange(Create) RPC error: %v", err)
	}
	return resp
}

func protoReadServer(t *testing.T, srv tfprotov6.ProviderServer, state *tfprotov6.DynamicValue, priv []byte) *tfprotov6.ReadResourceResponse {
	t.Helper()
	resp, err := srv.ReadResource(t.Context(), &tfprotov6.ReadResourceRequest{
		TypeName:     "zillaforge_server",
		CurrentState: state,
		Private:      priv,
	})
	if err != nil {
		t.Fatalf("ReadResource RPC error: %v", err)
	}
	return resp
}

func protoImportServer(t *testing.T, srv tfprotov6.ProviderServer, serverID string) *tfprotov6.ImportResourceStateResponse {
	t.Helper()
	resp, err := srv.ImportResourceState(t.Context(), &tfprotov6.ImportResourceStateRequest{
		TypeName: "zillaforge_server",
		ID:       serverID,
	})
	if err != nil {
		t.Fatalf("ImportResourceState RPC error: %v", err)
	}
	return resp
}

func protoUpdateServer(t *testing.T, srv tfprotov6.ProviderServer, priorState *tfprotov6.DynamicValue, planSpec protoServerSpec, priorPriv []byte) *tfprotov6.ApplyResourceChangeResponse {
	t.Helper()
	planVal := makeProtoServerValue(planSpec)
	resp, err := srv.ApplyResourceChange(t.Context(), &tfprotov6.ApplyResourceChangeRequest{
		TypeName:       "zillaforge_server",
		PriorState:     priorState,
		PlannedState:   makeDynamicValue(t, protoServerType, planVal),
		Config:         makeDynamicValue(t, protoServerType, planVal),
		PlannedPrivate: priorPriv,
	})
	if err != nil {
		t.Fatalf("ApplyResourceChange(Update) RPC error: %v", err)
	}
	return resp
}

func protoDeleteServer(t *testing.T, srv tfprotov6.ProviderServer, priorState *tfprotov6.DynamicValue, priorPriv []byte) *tfprotov6.ApplyResourceChangeResponse {
	t.Helper()
	nullPlan := tftypes.NewValue(protoServerType, nil)
	resp, err := srv.ApplyResourceChange(t.Context(), &tfprotov6.ApplyResourceChangeRequest{
		TypeName:       "zillaforge_server",
		PriorState:     priorState,
		PlannedState:   makeDynamicValue(t, protoServerType, nullPlan),
		Config:         makeDynamicValue(t, protoServerType, nullPlan),
		PlannedPrivate: priorPriv,
	})
	if err != nil {
		t.Fatalf("ApplyResourceChange(Delete) RPC error: %v", err)
	}
	return resp
}

func encodeProtoPrivate(t *testing.T, kv map[string][]byte) []byte {
	t.Helper()
	if len(kv) == 0 {
		return nil
	}
	raw, err := json.Marshal(kv)
	if err != nil {
		t.Fatalf("encodeProtoPrivate failed: %v", err)
	}
	return raw
}

func decodeAttachmentsFromAttrs(t *testing.T, attrs map[string]tftypes.Value) []map[string]tftypes.Value {
	t.Helper()
	v, ok := attrs["network_attachment"]
	if !ok || v.IsNull() || !v.IsKnown() {
		return nil
	}
	var elems []tftypes.Value
	if err := v.As(&elems); err != nil {
		t.Fatalf("decode network_attachment list: %v", err)
	}
	out := make([]map[string]tftypes.Value, 0, len(elems))
	for _, elem := range elems {
		var m map[string]tftypes.Value
		if err := elem.As(&m); err != nil {
			t.Fatalf("decode network_attachment elem: %v", err)
		}
		out = append(out, m)
	}
	return out
}

func strPtr(s string) *string { return &s }
func boolPtr(b bool) *bool    { return &b }

func TestServerResource_Create_PostCreateFailurePersistence(t *testing.T) {
	t.Run("U1 happy path Create saves both pending_inline_fip_ids and default_security_group_ids", func(t *testing.T) {
		api := newMockVPSAPI(t)
		api.mu.Lock()
		api.floatingIPs[testFIPID1] = &floatingipmodels.FloatingIP{
			ID: testFIPID1, UUID: testFIPID1, Address: "203.0.113.11", Status: floatingipmodels.FloatingIPStatusDown,
		}
		api.mu.Unlock()

		srv := newConfiguredProtoServer(t, api.server.URL)
		resp := protoCreateServer(t, srv, protoServerSpec{
			Name:           "happy-vm",
			WaitForActive:  true,
			WaitForDeleted: true,
			Attachments: []protoAttachmentSpec{
				{
					NetworkID:    testNetworkID,
					Primary:      boolPtr(true),
					SGIDs:        []string{},
					FloatingIPID: strPtr(testFIPID1),
				},
			},
		})
		if hasErrorDiag(resp.Diagnostics) {
			t.Fatalf("unexpected error diagnostics: %s", diagText(resp.Diagnostics))
		}
		attrs, ok := decodeServerState(t, resp.NewState)
		if !ok {
			t.Fatal("expected non-null NewState on happy path")
		}
		id, _ := getAttrString(t, attrs, "id")
		if id == "" {
			t.Fatal("expected created server ID in NewState")
		}
		gotFIPs := decodeProtoPendingFIPs(t, resp.Private)
		if !reflect.DeepEqual(gotFIPs, map[string][]string{testNetworkID: {testFIPID1}}) {
			t.Fatalf("pending_inline_fip_ids = %#v, want %s:[%s]", gotFIPs, testNetworkID, testFIPID1)
		}
		if !hasProtoDefaultSGs(t, resp.Private) {
			t.Fatalf("expected default_security_group_ids to coexist in private state, got %s", string(resp.Private))
		}
	})

	t.Run("U1+U2 F1 WaitForServerActive ERROR persists observed ERROR status and private keys", func(t *testing.T) {
		api := newMockVPSAPI(t)
		api.mu.Lock()
		api.createStatus = servermodels.ServerStatusBuild
		api.floatingIPs[testFIPID1] = &floatingipmodels.FloatingIP{
			ID: testFIPID1, UUID: testFIPID1, Address: "203.0.113.11", Status: floatingipmodels.FloatingIPStatusDown,
		}
		api.mu.Unlock()

		api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/servers/") && !strings.Contains(r.URL.Path, "/nics") {
				api.mu.Lock()
				for _, s := range api.servers {
					s.Status = servermodels.ServerStatusError
				}
				api.mu.Unlock()
			}
			return false
		})

		srv := newConfiguredProtoServer(t, api.server.URL)
		resp := protoCreateServer(t, srv, protoServerSpec{
			Name:           "err-vm",
			WaitForActive:  true,
			WaitForDeleted: true,
			Attachments: []protoAttachmentSpec{
				{
					NetworkID:    testNetworkID,
					Primary:      boolPtr(true),
					SGIDs:        []string{},
					FloatingIPID: strPtr(testFIPID1),
				},
			},
		})
		if !hasErrorDiag(resp.Diagnostics) {
			t.Fatal("expected Create Error diagnostic when server enters ERROR")
		}
		attrs, ok := decodeServerState(t, resp.NewState)
		if !ok {
			t.Fatal("expected persisted NewState on ERROR")
		}
		id, _ := getAttrString(t, attrs, "id")
		status, _ := getAttrString(t, attrs, "status")
		if id == "" || status != "ERROR" {
			t.Fatalf("persisted state id=%q status=%q, want non-empty id and ERROR", id, status)
		}
		if !strings.Contains(diagText(resp.Diagnostics), id) {
			t.Fatalf("expected Create Error to contain server ID %q, got: %s", id, diagText(resp.Diagnostics))
		}
		gotFIPs := decodeProtoPendingFIPs(t, resp.Private)
		if !reflect.DeepEqual(gotFIPs, map[string][]string{testNetworkID: {testFIPID1}}) {
			t.Fatalf("pending_inline_fip_ids = %#v, want %s:[%s]", gotFIPs, testNetworkID, testFIPID1)
		}
		if !hasProtoDefaultSGs(t, resp.Private) {
			t.Fatalf("expected default_security_group_ids to survive error response, got %s", string(resp.Private))
		}
	})

	t.Run("U2 F1 waiter timeout uses live parent context for post-wait probe and keeps BUILD without fabricating ERROR", func(t *testing.T) {
		api := newMockVPSAPI(t)
		api.mu.Lock()
		api.createStatus = servermodels.ServerStatusBuild
		api.mu.Unlock()

		var getCount atomic.Int32
		api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/servers/") && !strings.Contains(r.URL.Path, "/nics") {
				getCount.Add(1)
			}
			return false
		})

		srv := newConfiguredProtoServer(t, api.server.URL)
		resp := protoCreateServer(t, srv, protoServerSpec{
			Name:           "timeout-vm",
			WaitForActive:  true,
			WaitForDeleted: true,
			CreateTimeout:  "150ms",
			Attachments: []protoAttachmentSpec{
				{NetworkID: testNetworkID, Primary: boolPtr(true), SGIDs: []string{testSGID}},
			},
		})
		if !hasErrorDiag(resp.Diagnostics) {
			t.Fatal("expected Create Error on waiter timeout")
		}
		attrs, ok := decodeServerState(t, resp.NewState)
		if !ok {
			t.Fatal("expected persisted NewState after waiter timeout")
		}
		id, _ := getAttrString(t, attrs, "id")
		status, _ := getAttrString(t, attrs, "status")
		if id == "" || status != "BUILD" {
			t.Fatalf("expected persisted id and BUILD status (not fabricated ERROR), got id=%q status=%q", id, status)
		}
		if !strings.Contains(diagText(resp.Diagnostics), id) {
			t.Fatalf("expected diagnostic to contain server ID %q, got: %s", id, diagText(resp.Diagnostics))
		}
		if getCount.Load() < 2 {
			t.Fatalf("expected waiter GET plus post-wait probe GET, got %d", getCount.Load())
		}
	})

	t.Run("U2 F1 post-wait probe 404 omits state persistence", func(t *testing.T) {
		api := newMockVPSAPI(t)
		api.mu.Lock()
		api.createStatus = servermodels.ServerStatusBuild
		api.mu.Unlock()

		var getCount atomic.Int32
		api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/servers/") && !strings.Contains(r.URL.Path, "/nics") {
				call := getCount.Add(1)
				if call == 1 {
					api.mu.Lock()
					for _, s := range api.servers {
						s.Status = servermodels.ServerStatusError
					}
					api.mu.Unlock()
					return false
				}
				// Post-wait probe confirms server is gone (404).
				writeVPSNotFound(w, "server vanished")
				return true
			}
			return false
		})

		srv := newConfiguredProtoServer(t, api.server.URL)
		resp := protoCreateServer(t, srv, protoServerSpec{
			Name:           "vanished-vm",
			WaitForActive:  true,
			WaitForDeleted: true,
			Attachments: []protoAttachmentSpec{
				{NetworkID: testNetworkID, Primary: boolPtr(true), SGIDs: []string{testSGID}},
			},
		})
		if !hasErrorDiag(resp.Diagnostics) {
			t.Fatal("expected Create Error when server vanished")
		}
		if _, ok := decodeServerState(t, resp.NewState); ok {
			t.Fatal("expected NewState to be null/omitted when post-wait probe confirms 404")
		}
		var createdID string
		api.mu.Lock()
		for id := range api.servers {
			createdID = id
		}
		api.mu.Unlock()
		if !strings.Contains(diagText(resp.Diagnostics), createdID) {
			t.Fatalf("expected diagnostic to include createdServerID %q, got: %s", createdID, diagText(resp.Diagnostics))
		}
	})

	fallbackCases := []struct {
		name         string
		probeHandler func(w http.ResponseWriter)
	}{
		{
			name: "post-wait probe 503 falls back to createdServerRes",
			probeHandler: func(w http.ResponseWriter) {
				writeVPSError(w, http.StatusServiceUnavailable, 0, "service unavailable")
			},
		},
		{
			name: "post-wait probe empty JSON {} falls back to createdServerRes",
			probeHandler: func(w http.ResponseWriter) {
				writeJSON(w, http.StatusOK, map[string]any{})
			},
		},
		{
			name: "post-wait probe mismatched server ID falls back to createdServerRes",
			probeHandler: func(w http.ResponseWriter) {
				writeJSON(w, http.StatusOK, &servermodels.Server{
					ID:     "ffffffff-ffff-4fff-8fff-ffffffffffff",
					Name:   "wrong-server",
					Status: servermodels.ServerStatusError,
				})
			},
		},
	}

	for _, tc := range fallbackCases {
		t.Run("U2 F1 "+tc.name, func(t *testing.T) {
			api := newMockVPSAPI(t)
			api.mu.Lock()
			api.createStatus = servermodels.ServerStatusBuild
			api.mu.Unlock()

			var getCount atomic.Int32
			api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
				if r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/servers/") && !strings.Contains(r.URL.Path, "/nics") {
					call := getCount.Add(1)
					if call == 1 {
						api.mu.Lock()
						for _, s := range api.servers {
							s.Status = servermodels.ServerStatusError
						}
						api.mu.Unlock()
						return false
					}
					tc.probeHandler(w)
					return true
				}
				return false
			})

			srv := newConfiguredProtoServer(t, api.server.URL)
			resp := protoCreateServer(t, srv, protoServerSpec{
				Name:           "fallback-vm",
				WaitForActive:  true,
				WaitForDeleted: true,
				Attachments: []protoAttachmentSpec{
					{NetworkID: testNetworkID, Primary: boolPtr(true), SGIDs: []string{testSGID}},
				},
			})
			if !hasErrorDiag(resp.Diagnostics) {
				t.Fatal("expected Create Error")
			}
			attrs, ok := decodeServerState(t, resp.NewState)
			if !ok {
				t.Fatal("expected fallback persisted NewState")
			}
			var createdID string
			api.mu.Lock()
			for id := range api.servers {
				createdID = id
			}
			api.mu.Unlock()
			gotID, _ := getAttrString(t, attrs, "id")
			gotStatus, _ := getAttrString(t, attrs, "status")
			if gotID != createdID {
				t.Fatalf("persisted ID = %q, want createdServerID %q", gotID, createdID)
			}
			if gotStatus != "BUILD" {
				t.Fatalf("expected fallback to createdServerRes status BUILD, got %q", gotStatus)
			}
		})
	}

	t.Run("U2 F1 mismatched ACTIVE poll followed by matching BUILD probe fails Create and persists BUILD", func(t *testing.T) {
		api := newMockVPSAPI(t)
		api.mu.Lock()
		api.createStatus = servermodels.ServerStatusBuild
		api.mu.Unlock()

		var getCount atomic.Int32
		api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/servers/") && !strings.Contains(r.URL.Path, "/nics") {
				if getCount.Add(1) == 1 {
					// Mismatched server B claims ACTIVE during polling.
					writeJSON(w, http.StatusOK, &servermodels.Server{
						ID:     "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
						Name:   "other-server",
						Status: servermodels.ServerStatusActive,
					})
					return true
				}
				// Post-wait probe returns matching server A still BUILD.
				return false
			}
			return false
		})

		srv := newConfiguredProtoServer(t, api.server.URL)
		resp := protoCreateServer(t, srv, protoServerSpec{
			Name:           "mismatch-poll-vm",
			WaitForActive:  true,
			WaitForDeleted: true,
			Attachments: []protoAttachmentSpec{
				{NetworkID: testNetworkID, Primary: boolPtr(true), SGIDs: []string{testSGID}},
			},
		})
		if !hasErrorDiag(resp.Diagnostics) {
			t.Fatal("expected Create Error when poll returned mismatched server B ACTIVE")
		}
		attrs, ok := decodeServerState(t, resp.NewState)
		if !ok {
			t.Fatal("expected persisted partial state for matching server A")
		}
		var createdID string
		api.mu.Lock()
		for id := range api.servers {
			createdID = id
		}
		api.mu.Unlock()
		gotID, _ := getAttrString(t, attrs, "id")
		gotStatus, _ := getAttrString(t, attrs, "status")
		if gotID != createdID || gotStatus != "BUILD" {
			t.Fatalf("persisted id=%q status=%q, want id=%q status=BUILD", gotID, gotStatus, createdID)
		}
	})

	t.Run("U2 F1 WaitForServerActive final Get returning empty {} falls back to createdServerRes", func(t *testing.T) {
		api := newMockVPSAPI(t)
		api.mu.Lock()
		api.createStatus = servermodels.ServerStatusActive
		api.mu.Unlock()

		var getCount atomic.Int32
		api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/servers/") && !strings.Contains(r.URL.Path, "/nics") {
				call := getCount.Add(1)
				if call == 1 {
					return false // poll observes ACTIVE
				}
				// Both final Get and post-wait probe return empty JSON {}
				writeJSON(w, http.StatusOK, map[string]any{})
				return true
			}
			return false
		})

		srv := newConfiguredProtoServer(t, api.server.URL)
		resp := protoCreateServer(t, srv, protoServerSpec{
			Name:           "empty-final-get-vm",
			WaitForActive:  true,
			WaitForDeleted: true,
			Attachments: []protoAttachmentSpec{
				{NetworkID: testNetworkID, Primary: boolPtr(true), SGIDs: []string{testSGID}},
			},
		})
		if !hasErrorDiag(resp.Diagnostics) {
			t.Fatal("expected Create Error on empty final Get payload")
		}
		attrs, ok := decodeServerState(t, resp.NewState)
		if !ok {
			t.Fatal("expected persisted fallback NewState")
		}
		var createdID string
		api.mu.Lock()
		for id := range api.servers {
			createdID = id
		}
		api.mu.Unlock()
		gotID, _ := getAttrString(t, attrs, "id")
		if gotID != createdID {
			t.Fatalf("persisted ID = %q, want %q", gotID, createdID)
		}
	})

	t.Run("U1 F2 multi-NIC partial FIP association failure persists state and all planned pending_inline_fip_ids", func(t *testing.T) {
		api := newMockVPSAPI(t)
		api.mu.Lock()
		api.floatingIPs[testFIPID1] = &floatingipmodels.FloatingIP{
			ID: testFIPID1, UUID: testFIPID1, Address: "203.0.113.11", Status: floatingipmodels.FloatingIPStatusDown,
		}
		api.floatingIPs[testFIPID2] = &floatingipmodels.FloatingIP{
			ID: testFIPID2, UUID: testFIPID2, Address: "203.0.113.12", Status: floatingipmodels.FloatingIPStatusDown,
		}
		api.mu.Unlock()

		var assocCount atomic.Int32
		api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/floatingip") {
				if assocCount.Add(1) == 2 {
					writeVPSError(w, http.StatusConflict, 15000009, "floating ip already in use")
					return true
				}
			}
			return false
		})

		srv := newConfiguredProtoServer(t, api.server.URL)
		resp := protoCreateServer(t, srv, protoServerSpec{
			Name:           "partial-fip-vm",
			WaitForActive:  true,
			WaitForDeleted: true,
			Attachments: []protoAttachmentSpec{
				{
					NetworkID:    testNetworkID,
					Primary:      boolPtr(true),
					SGIDs:        []string{},
					FloatingIPID: strPtr(testFIPID1),
				},
				{
					NetworkID:    testNetworkID2,
					Primary:      boolPtr(false),
					SGIDs:        []string{testSGID},
					FloatingIPID: strPtr(testFIPID2),
				},
			},
		})
		if !hasErrorDiag(resp.Diagnostics) {
			t.Fatal("expected error diagnostic on 2nd NIC FIP association failure")
		}
		attrs, ok := decodeServerState(t, resp.NewState)
		if !ok {
			t.Fatal("expected persisted NewState on F2 failure")
		}
		id, _ := getAttrString(t, attrs, "id")
		if id == "" {
			t.Fatal("expected created server ID in NewState")
		}
		if !strings.Contains(diagText(resp.Diagnostics), id) {
			t.Fatalf("expected error diagnostics to include server ID %q, got: %s", id, diagText(resp.Diagnostics))
		}
		gotFIPs := decodeProtoPendingFIPs(t, resp.Private)
		wantFIPs := map[string][]string{
			testNetworkID:  {testFIPID1},
			testNetworkID2: {testFIPID2},
		}
		if !reflect.DeepEqual(gotFIPs, wantFIPs) {
			t.Fatalf("pending_inline_fip_ids = %#v, want %#v", gotFIPs, wantFIPs)
		}
		if !hasProtoDefaultSGs(t, resp.Private) {
			t.Fatalf("expected default_security_group_ids to coexist on F2 error, got %s", string(resp.Private))
		}
	})

	f3Cases := []struct {
		name    string
		handler func(w http.ResponseWriter)
	}{
		{
			name: "503 error",
			handler: func(w http.ResponseWriter) {
				writeVPSError(w, http.StatusServiceUnavailable, 0, "refresh unavailable")
			},
		},
		{
			name: "empty JSON {}",
			handler: func(w http.ResponseWriter) {
				writeJSON(w, http.StatusOK, map[string]any{})
			},
		},
		{
			name: "mismatched server ID",
			handler: func(w http.ResponseWriter) {
				writeJSON(w, http.StatusOK, &servermodels.Server{
					ID:     "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee",
					Name:   "wrong-server",
					Status: servermodels.ServerStatusActive,
				})
			},
		},
	}

	for _, tc := range f3Cases {
		t.Run("U1 F3 post-association Servers.Get "+tc.name+" persists pre-refresh server state", func(t *testing.T) {
			api := newMockVPSAPI(t)
			api.mu.Lock()
			api.floatingIPs[testFIPID1] = &floatingipmodels.FloatingIP{
				ID: testFIPID1, UUID: testFIPID1, Address: "203.0.113.11", Status: floatingipmodels.FloatingIPStatusDown,
			}
			api.mu.Unlock()

			var postAssoc atomic.Bool
			api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
				if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/floatingip") {
					postAssoc.Store(true)
					return false
				}
				if postAssoc.Load() && r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/servers/") && !strings.Contains(r.URL.Path, "/nics") {
					tc.handler(w)
					return true
				}
				return false
			})

			srv := newConfiguredProtoServer(t, api.server.URL)
			resp := protoCreateServer(t, srv, protoServerSpec{
				Name:           "f3-vm",
				WaitForActive:  true,
				WaitForDeleted: true,
				Attachments: []protoAttachmentSpec{
					{
						NetworkID:    testNetworkID,
						Primary:      boolPtr(true),
						SGIDs:        []string{},
						FloatingIPID: strPtr(testFIPID1),
					},
				},
			})
			if !hasErrorDiag(resp.Diagnostics) {
				t.Fatal("expected refresh error diagnostic")
			}
			attrs, ok := decodeServerState(t, resp.NewState)
			if !ok {
				t.Fatal("expected persisted NewState on F3 failure")
			}
			var createdID string
			api.mu.Lock()
			for id := range api.servers {
				createdID = id
			}
			api.mu.Unlock()
			gotID, _ := getAttrString(t, attrs, "id")
			if gotID != createdID {
				t.Fatalf("persisted ID = %q, want %q", gotID, createdID)
			}
			if !strings.Contains(diagText(resp.Diagnostics), createdID) {
				t.Fatalf("expected error diagnostic to contain %q, got: %s", createdID, diagText(resp.Diagnostics))
			}
			gotFIPs := decodeProtoPendingFIPs(t, resp.Private)
			if !reflect.DeepEqual(gotFIPs, map[string][]string{testNetworkID: {testFIPID1}}) {
				t.Fatalf("pending_inline_fip_ids = %#v", gotFIPs)
			}
			if !hasProtoDefaultSGs(t, resp.Private) {
				t.Fatalf("expected default_security_group_ids to coexist on F3 error, got %s", string(resp.Private))
			}
		})
	}

	t.Run("U1 F4 synchronous NICs.List failure persists server state, pending_inline_fip_ids, and default_security_group_ids", func(t *testing.T) {
		api := newMockVPSAPI(t)
		api.mu.Lock()
		api.floatingIPs[testFIPID1] = &floatingipmodels.FloatingIP{
			ID: testFIPID1, UUID: testFIPID1, Address: "203.0.113.11", Status: floatingipmodels.FloatingIPStatusDown,
		}
		api.mu.Unlock()

		var nicListCalls atomic.Int32
		api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/nics") {
				// 1st NICs().List is inside AssociateFloatingIPsForServer; persistently fail the post-association NIC fetch.
				if nicListCalls.Add(1) >= 2 {
					writeVPSError(w, http.StatusServiceUnavailable, 0, "nic listing failed")
					return true
				}
			}
			return false
		})

		srv := newConfiguredProtoServer(t, api.server.URL)
		resp := protoCreateServer(t, srv, protoServerSpec{
			Name:           "f4-vm",
			WaitForActive:  true,
			WaitForDeleted: true,
			Attachments: []protoAttachmentSpec{
				{
					NetworkID:    testNetworkID,
					Primary:      boolPtr(true),
					SGIDs:        []string{},
					FloatingIPID: strPtr(testFIPID1),
				},
			},
		})
		if !hasErrorDiag(resp.Diagnostics) {
			t.Fatal("expected Create Error on NICs().List failure")
		}
		attrs, ok := decodeServerState(t, resp.NewState)
		if !ok {
			t.Fatal("expected persisted NewState on F4 failure")
		}
		id, _ := getAttrString(t, attrs, "id")
		if id == "" {
			t.Fatal("expected server ID in NewState")
		}
		if !strings.Contains(diagText(resp.Diagnostics), id) {
			t.Fatalf("expected error diagnostic to contain %q, got: %s", id, diagText(resp.Diagnostics))
		}
		gotFIPs := decodeProtoPendingFIPs(t, resp.Private)
		if !reflect.DeepEqual(gotFIPs, map[string][]string{testNetworkID: {testFIPID1}}) {
			t.Fatalf("pending_inline_fip_ids = %#v", gotFIPs)
		}
		if !hasProtoDefaultSGs(t, resp.Private) {
			t.Fatalf("expected default_security_group_ids to coexist on F4 error, got %s", string(resp.Private))
		}
	})
}

func TestServerResource_Read_NIC404RecheckAndSeeding(t *testing.T) {
	seedServerInMock := func(api *mockVPSAPI, status servermodels.ServerStatus, withNICFIP bool) (string, *tfprotov6.DynamicValue, []byte) {
		api.mu.Lock()
		srvID := api.nextUUID('a')
		nicID := api.nextUUID('b')
		fip := &floatingipmodels.FloatingIP{
			ID:         testFIPID1,
			UUID:       testFIPID1,
			Address:    "203.0.113.11",
			DeviceType: "server",
			DeviceID:   srvID,
			PortID:     nicID,
			Status:     floatingipmodels.FloatingIPStatusActive,
		}
		api.floatingIPs[testFIPID1] = fip
		api.servers[srvID] = &servermodels.Server{
			ID:         srvID,
			Name:       "read-vm",
			Status:     status,
			FlavorID:   testFlavorID,
			ImageID:    testImageID,
			ProjectID:  testProjectID,
			PrivateIPs: []string{"10.0.0.10"},
			CreatedAt:  "2026-01-01T00:00:00Z",
		}
		var nicFIP *floatingipmodels.FloatingIP
		if withNICFIP {
			cp := *fip
			nicFIP = &cp
		}
		api.serverNICs[srvID] = []*servermodels.ServerNIC{
			{
				ID:         nicID,
				NetworkID:  testNetworkID,
				Addresses:  []string{"10.0.0.10"},
				SGIDs:      []string{testSGID},
				FloatingIP: nicFIP,
			},
		}
		api.mu.Unlock()

		stateVal := makeProtoServerValue(protoServerSpec{
			ID:             strPtr(srvID),
			Name:           "read-vm",
			Status:         strPtr(string(status)),
			CreatedAt:      strPtr("2026-01-01T00:00:00Z"),
			IPAddresses:    []string{"10.0.0.10"},
			WaitForActive:  true,
			WaitForDeleted: true,
			Attachments: []protoAttachmentSpec{
				{
					NetworkID:    testNetworkID,
					IPAddress:    strPtr("10.0.0.10"),
					Primary:      boolPtr(true),
					SGIDs:        []string{testSGID},
					FloatingIPID: strPtr(testFIPID1),
					FloatingIP:   strPtr("203.0.113.11"),
				},
			},
		})
		privJSON, _ := json.Marshal(map[string][]string{testNetworkID: {testFIPID1}})
		priv := encodeProtoPrivate(t, map[string][]byte{
			"pending_inline_fip_ids": privJSON,
		})
		return srvID, makeDynamicValue(t, protoServerType, stateVal), priv
	}

	t.Run("U3 primary Servers.Get empty {} and mismatched ID return Read Error preserving state", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			payload any
		}{
			{name: "empty {}", payload: map[string]any{}},
			{name: "mismatched ID", payload: &servermodels.Server{ID: "ffffffff-ffff-4fff-8fff-ffffffffffff", Name: "wrong", Status: servermodels.ServerStatusActive}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				api := newMockVPSAPI(t)
				srvID, curState, priv := seedServerInMock(api, servermodels.ServerStatusActive, true)
				api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
					if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/servers/"+srvID) {
						writeJSON(w, http.StatusOK, tc.payload)
						return true
					}
					return false
				})
				srv := newConfiguredProtoServer(t, api.server.URL)
				resp := protoReadServer(t, srv, curState, priv)
				if !hasErrorDiag(resp.Diagnostics) {
					t.Fatalf("expected Read Error for %s", tc.name)
				}
				attrs, ok := decodeServerState(t, resp.NewState)
				if !ok {
					t.Fatalf("expected prior state preserved for %s", tc.name)
				}
				if gotID, _ := getAttrString(t, attrs, "id"); gotID != srvID {
					t.Fatalf("preserved ID = %q, want %q", gotID, srvID)
				}
			})
		}
	})

	t.Run("U3 NICs.List 404 followed by Servers.Get 404 removes resource without error", func(t *testing.T) {
		api := newMockVPSAPI(t)
		srvID, curState, priv := seedServerInMock(api, servermodels.ServerStatusActive, true)
		var getCalls atomic.Int32
		api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/servers/"+srvID) {
				if getCalls.Add(1) >= 2 {
					writeVPSNotFound(w, "server gone")
					return true
				}
			}
			if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/nics") {
				writeVPSNotFound(w, "nics 404")
				return true
			}
			return false
		})

		srv := newConfiguredProtoServer(t, api.server.URL)
		resp := protoReadServer(t, srv, curState, priv)
		if hasErrorDiag(resp.Diagnostics) {
			t.Fatalf("unexpected error diagnostics: %s", diagText(resp.Diagnostics))
		}
		if _, ok := decodeServerState(t, resp.NewState); ok {
			t.Fatal("expected resource to be removed from state after follow-up 404")
		}
	})

	t.Run("U3 NICs.List 404 followed by Servers.Get 200 DELETED removes resource without error", func(t *testing.T) {
		api := newMockVPSAPI(t)
		srvID, curState, priv := seedServerInMock(api, servermodels.ServerStatusActive, true)
		var getCalls atomic.Int32
		api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/servers/"+srvID) {
				if getCalls.Add(1) >= 2 {
					api.mu.Lock()
					api.servers[srvID].Status = servermodels.ServerStatusDeleted
					api.mu.Unlock()
				}
			}
			if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/nics") {
				writeVPSNotFound(w, "nics 404")
				return true
			}
			return false
		})

		srv := newConfiguredProtoServer(t, api.server.URL)
		resp := protoReadServer(t, srv, curState, priv)
		if hasErrorDiag(resp.Diagnostics) {
			t.Fatalf("unexpected error diagnostics: %s", diagText(resp.Diagnostics))
		}
		if _, ok := decodeServerState(t, resp.NewState); ok {
			t.Fatal("expected resource to be removed from state after follow-up DELETED")
		}
	})

	t.Run("U3 NICs.List 404 followed by Servers.Get 200 alive retains server, prior network_attachment, and pending_inline_fip_ids", func(t *testing.T) {
		api := newMockVPSAPI(t)
		srvID, curState, priv := seedServerInMock(api, servermodels.ServerStatusError, false)
		api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/nics") {
				writeVPSNotFound(w, "no nics for error vm")
				return true
			}
			return false
		})

		srv := newConfiguredProtoServer(t, api.server.URL)
		resp := protoReadServer(t, srv, curState, priv)
		if hasErrorDiag(resp.Diagnostics) {
			t.Fatalf("unexpected error diagnostics: %s", diagText(resp.Diagnostics))
		}
		attrs, ok := decodeServerState(t, resp.NewState)
		if !ok {
			t.Fatal("expected alive server to remain in state")
		}
		if gotID, _ := getAttrString(t, attrs, "id"); gotID != srvID {
			t.Fatalf("id = %q, want %q", gotID, srvID)
		}
		if gotStatus, _ := getAttrString(t, attrs, "status"); gotStatus != "ERROR" {
			t.Fatalf("status = %q, want ERROR", gotStatus)
		}
		atts := decodeAttachmentsFromAttrs(t, attrs)
		if len(atts) != 1 {
			t.Fatalf("expected prior network_attachment preserved, got %d", len(atts))
		}
		if fipID, _ := getAttrString(t, atts[0], "floating_ip_id"); fipID != testFIPID1 {
			t.Fatalf("expected prior floating_ip_id preserved, got %q", fipID)
		}
		if gotFIPs := decodeProtoPendingFIPs(t, resp.Private); !reflect.DeepEqual(gotFIPs, map[string][]string{testNetworkID: {testFIPID1}}) {
			t.Fatalf("pending_inline_fip_ids = %#v", gotFIPs)
		}
	})

	t.Run("U3 NICs.List 404 followed by Servers.Get error or invalid payload returns Read Error preserving state", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			handler func(w http.ResponseWriter)
		}{
			{
				name: "401 unauthorized",
				handler: func(w http.ResponseWriter) {
					writeVPSError(w, http.StatusUnauthorized, 0, "unauthorized")
				},
			},
			{
				name: "503 unavailable",
				handler: func(w http.ResponseWriter) {
					writeVPSError(w, http.StatusServiceUnavailable, 0, "unavailable")
				},
			},
			{
				name: "empty {}",
				handler: func(w http.ResponseWriter) {
					writeJSON(w, http.StatusOK, map[string]any{})
				},
			},
			{
				name: "mismatched ID",
				handler: func(w http.ResponseWriter) {
					writeJSON(w, http.StatusOK, &servermodels.Server{
						ID:     "dddddddd-dddd-4ddd-8ddd-dddddddddddd",
						Name:   "other",
						Status: servermodels.ServerStatusActive,
					})
				},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				api := newMockVPSAPI(t)
				srvID, curState, priv := seedServerInMock(api, servermodels.ServerStatusActive, true)
				var getCalls atomic.Int32
				api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
					if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/servers/"+srvID) {
						if getCalls.Add(1) >= 2 {
							tc.handler(w)
							return true
						}
					}
					if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/nics") {
						writeVPSNotFound(w, "nics 404")
						return true
					}
					return false
				})

				srv := newConfiguredProtoServer(t, api.server.URL)
				resp := protoReadServer(t, srv, curState, priv)
				if !hasErrorDiag(resp.Diagnostics) {
					t.Fatalf("expected Read Error for %s", tc.name)
				}
				attrs, ok := decodeServerState(t, resp.NewState)
				if !ok {
					t.Fatalf("expected prior state preserved on %s", tc.name)
				}
				if gotID, _ := getAttrString(t, attrs, "id"); gotID != srvID {
					t.Fatalf("id = %q, want %q", gotID, srvID)
				}
			})
		}
	})

	t.Run("upgrade fixture absent private key additively seeds pending_inline_fip_ids before delayed Read clears public floating_ip_id", func(t *testing.T) {
		api := newMockVPSAPI(t)
		_, curState, _ := seedServerInMock(api, servermodels.ServerStatusActive, false) // NIC has FloatingIP == nil (delayed visibility)

		srv := newConfiguredProtoServer(t, api.server.URL)
		// Pass empty Private (simulating state upgraded from 0.0.2-alpha without pending_inline_fip_ids).
		resp := protoReadServer(t, srv, curState, nil)
		if hasErrorDiag(resp.Diagnostics) {
			t.Fatalf("unexpected error diagnostics: %s", diagText(resp.Diagnostics))
		}
		attrs, ok := decodeServerState(t, resp.NewState)
		if !ok {
			t.Fatal("expected NewState")
		}
		atts := decodeAttachmentsFromAttrs(t, attrs)
		if len(atts) != 1 {
			t.Fatalf("expected 1 attachment, got %d", len(atts))
		}
		if _, hasFIP := getAttrString(t, atts[0], "floating_ip_id"); hasFIP {
			t.Fatal("expected delayed Read to clear public floating_ip_id when API NIC FloatingIP is nil")
		}
		// Private state must have been additively seeded from prior state BEFORE overwrite!
		gotFIPs := decodeProtoPendingFIPs(t, resp.Private)
		if !reflect.DeepEqual(gotFIPs, map[string][]string{testNetworkID: {testFIPID1}}) {
			t.Fatalf("seeded pending_inline_fip_ids = %#v, want %s:[%s]", gotFIPs, testNetworkID, testFIPID1)
		}

		// Subsequent Read with another pre-existing private candidate must NEVER clear existing candidates.
		existingPrivJSON, _ := json.Marshal(map[string][]string{testNetworkID2: {testFIPID2}})
		existingPriv := encodeProtoPrivate(t, map[string][]byte{
			"pending_inline_fip_ids": existingPrivJSON,
		})
		resp2 := protoReadServer(t, srv, curState, existingPriv)
		if hasErrorDiag(resp2.Diagnostics) {
			t.Fatalf("unexpected error diagnostics on additive merge read: %s", diagText(resp2.Diagnostics))
		}
		gotFIPs2 := decodeProtoPendingFIPs(t, resp2.Private)
		wantFIPs2 := map[string][]string{
			testNetworkID:  {testFIPID1},
			testNetworkID2: {testFIPID2},
		}
		if !reflect.DeepEqual(gotFIPs2, wantFIPs2) {
			t.Fatalf("additive merge pending_inline_fip_ids = %#v, want %#v", gotFIPs2, wantFIPs2)
		}
	})
}

func TestServerResource_Import_SeedsPendingInlineFIPs(t *testing.T) {
	api := newMockVPSAPI(t)
	api.mu.Lock()
	srvID := api.nextUUID('a')
	nicID := api.nextUUID('b')
	fip := &floatingipmodels.FloatingIP{
		ID:         testFIPID1,
		UUID:       testFIPID1,
		Address:    "203.0.113.11",
		DeviceType: "server",
		DeviceID:   srvID,
		PortID:     nicID,
		Status:     floatingipmodels.FloatingIPStatusActive,
	}
	api.floatingIPs[testFIPID1] = fip
	api.servers[srvID] = &servermodels.Server{
		ID:         srvID,
		Name:       "imported-vm",
		Status:     servermodels.ServerStatusActive,
		FlavorID:   testFlavorID,
		ImageID:    testImageID,
		ProjectID:  testProjectID,
		PrivateIPs: []string{"10.0.0.10"},
		PublicIPs:  []string{"203.0.113.11"},
		CreatedAt:  "2026-01-01T00:00:00Z",
	}
	fipCopy := *fip
	api.serverNICs[srvID] = []*servermodels.ServerNIC{
		{
			ID:         nicID,
			NetworkID:  testNetworkID,
			Addresses:  []string{"10.0.0.10"},
			SGIDs:      []string{testSGID},
			FloatingIP: &fipCopy,
		},
	}
	api.mu.Unlock()

	srv := newConfiguredProtoServer(t, api.server.URL)
	importResp := protoImportServer(t, srv, srvID)
	if hasErrorDiag(importResp.Diagnostics) {
		t.Fatalf("ImportResourceState error: %s", diagText(importResp.Diagnostics))
	}
	if len(importResp.ImportedResources) != 1 {
		t.Fatalf("ImportedResources len = %d, want 1", len(importResp.ImportedResources))
	}
	imported := importResp.ImportedResources[0]
	gotFIPs := decodeProtoPendingFIPs(t, imported.Private)
	if !reflect.DeepEqual(gotFIPs, map[string][]string{testNetworkID: {testFIPID1}}) {
		t.Fatalf("imported pending_inline_fip_ids = %#v, want %s:[%s]", gotFIPs, testNetworkID, testFIPID1)
	}

	// Simulate delayed visibility on subsequent Read: NIC FloatingIP becomes nil,
	// yet pending_inline_fip_ids seeded by ImportState must remain intact.
	api.mu.Lock()
	api.serverNICs[srvID][0].FloatingIP = nil
	api.mu.Unlock()

	readResp := protoReadServer(t, srv, imported.State, imported.Private)
	if hasErrorDiag(readResp.Diagnostics) {
		t.Fatalf("ReadResource after import error: %s", diagText(readResp.Diagnostics))
	}
	gotAfterRead := decodeProtoPendingFIPs(t, readResp.Private)
	if !reflect.DeepEqual(gotAfterRead, map[string][]string{testNetworkID: {testFIPID1}}) {
		t.Fatalf("after delayed Read pending_inline_fip_ids = %#v, want %s:[%s]", gotAfterRead, testNetworkID, testFIPID1)
	}
}

func TestServerResource_Update_FIPReconciliationAndFailurePersistence(t *testing.T) {
	setupTwoNICServer := func(api *mockVPSAPI) (srvID, nic1ID, nic2ID string) {
		api.mu.Lock()
		defer api.mu.Unlock()
		srvID = api.nextUUID('a')
		nic1ID = api.nextUUID('b')
		nic2ID = api.nextUUID('b')
		api.servers[srvID] = &servermodels.Server{
			ID:         srvID,
			Name:       "update-vm",
			Status:     servermodels.ServerStatusActive,
			FlavorID:   testFlavorID,
			ImageID:    testImageID,
			ProjectID:  testProjectID,
			PrivateIPs: []string{"10.0.0.10", "10.0.0.11"},
			CreatedAt:  "2026-01-01T00:00:00Z",
		}
		api.serverNICs[srvID] = []*servermodels.ServerNIC{
			{
				ID:        nic1ID,
				NetworkID: testNetworkID,
				Addresses: []string{"10.0.0.10"},
				SGIDs:     []string{testSGID},
			},
			{
				ID:        nic2ID,
				NetworkID: testNetworkID2,
				Addresses: []string{"10.0.0.11"},
				SGIDs:     []string{testSGID},
			},
		}
		return srvID, nic1ID, nic2ID
	}

	makeTwoNICPriorState := func(t *testing.T, srvID string, fip1, fip2 *string) *tfprotov6.DynamicValue {
		t.Helper()
		val := makeProtoServerValue(protoServerSpec{
			ID:             strPtr(srvID),
			Name:           "update-vm",
			Status:         strPtr("ACTIVE"),
			CreatedAt:      strPtr("2026-01-01T00:00:00Z"),
			IPAddresses:    []string{"10.0.0.10", "10.0.0.11"},
			WaitForActive:  true,
			WaitForDeleted: true,
			Attachments: []protoAttachmentSpec{
				{
					NetworkID:    testNetworkID,
					IPAddress:    strPtr("10.0.0.10"),
					Primary:      boolPtr(true),
					SGIDs:        []string{testSGID},
					FloatingIPID: fip1,
				},
				{
					NetworkID:    testNetworkID2,
					IPAddress:    strPtr("10.0.0.11"),
					Primary:      boolPtr(false),
					SGIDs:        []string{testSGID},
					FloatingIPID: fip2,
				},
			},
		})
		return makeDynamicValue(t, protoServerType, val)
	}

	makePendingPriv := func(t *testing.T, m map[string][]string) []byte {
		t.Helper()
		raw, err := json.Marshal(m)
		if err != nil {
			t.Fatalf("marshal pending FIPs: %v", err)
		}
		return encodeProtoPrivate(t, map[string][]byte{"pending_inline_fip_ids": raw})
	}

	t.Run("U4 unrelated name-only update under delayed FloatingIP==nil with matching fip.PortID skips redundant Associate", func(t *testing.T) {
		api := newMockVPSAPI(t)
		srvID, nic1ID, _ := setupTwoNICServer(api)
		api.mu.Lock()
		api.floatingIPs[testFIPID1] = &floatingipmodels.FloatingIP{
			ID:         testFIPID1,
			UUID:       testFIPID1,
			Address:    "203.0.113.21",
			DeviceType: "server",
			DeviceID:   srvID,
			PortID:     nic1ID,
			Status:     floatingipmodels.FloatingIPStatusActive,
		}
		api.mu.Unlock()

		var assocCalls atomic.Int32
		api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/floatingip") {
				assocCalls.Add(1)
				writeVPSError(w, http.StatusConflict, 15000009, "floating ip already associated")
				return true
			}
			return false
		})

		srv := newConfiguredProtoServer(t, api.server.URL)
		// Prior state had public floating_ip_id cleared to null by delayed Read.
		priorState := makeTwoNICPriorState(t, srvID, nil, nil)
		priorPriv := makePendingPriv(t, map[string][]string{testNetworkID: {testFIPID1}})

		planSpec := protoServerSpec{
			ID:             strPtr(srvID),
			Name:           "update-vm-renamed",
			Status:         strPtr("ACTIVE"),
			CreatedAt:      strPtr("2026-01-01T00:00:00Z"),
			IPAddresses:    []string{"10.0.0.10", "10.0.0.11"},
			WaitForActive:  true,
			WaitForDeleted: true,
			Attachments: []protoAttachmentSpec{
				{
					NetworkID:    testNetworkID,
					IPAddress:    strPtr("10.0.0.10"),
					Primary:      boolPtr(true),
					SGIDs:        []string{testSGID},
					FloatingIPID: strPtr(testFIPID1),
				},
				{
					NetworkID: testNetworkID2,
					IPAddress: strPtr("10.0.0.11"),
					Primary:   boolPtr(false),
					SGIDs:     []string{testSGID},
				},
			},
		}

		resp := protoUpdateServer(t, srv, priorState, planSpec, priorPriv)
		if hasErrorDiag(resp.Diagnostics) {
			t.Fatalf("unexpected Update error: %s", diagText(resp.Diagnostics))
		}
		if assocCalls.Load() != 0 {
			t.Fatalf("expected 0 redundant Associate calls, got %d", assocCalls.Load())
		}
		attrs, ok := decodeServerState(t, resp.NewState)
		if !ok {
			t.Fatal("expected NewState")
		}
		if name, _ := getAttrString(t, attrs, "name"); name != "update-vm-renamed" {
			t.Fatalf("name = %q, want update-vm-renamed", name)
		}
		atts := decodeAttachmentsFromAttrs(t, attrs)
		if fipID, _ := getAttrString(t, atts[0], "floating_ip_id"); fipID != testFIPID1 {
			t.Fatalf("expected confirmed floating_ip_id %q preserved in state, got %q", testFIPID1, fipID)
		}
		if fipAddr, _ := getAttrString(t, atts[0], "floating_ip"); fipAddr != "203.0.113.21" {
			t.Fatalf("expected confirmed floating_ip address 203.0.113.21 in state, got %q", fipAddr)
		}
		if gotPriv := decodeProtoPendingFIPs(t, resp.Private); !reflect.DeepEqual(gotPriv, map[string][]string{testNetworkID: {testFIPID1}}) {
			t.Fatalf("pending_inline_fip_ids = %#v", gotPriv)
		}
	})

	t.Run("U4 multi-NIC same-server different-NIC mismatch via PortID or other NIC rejects with Update Error", func(t *testing.T) {
		for _, tc := range []struct {
			name        string
			portIDMode  string // "nic2" or "empty"
			otherNICFIP bool
			targetFIP   bool // also set targetNIC.FloatingIP to test conflict precedence
		}{
			{
				name:       "different-NIC via PortID",
				portIDMode: "nic2",
			},
			{
				name:        "different-NIC via other NIC observation with empty PortID",
				portIDMode:  "empty",
				otherNICFIP: true,
			},
			{
				name:       "conflicting targetNIC.FloatingIP vs mismatched PortID (conflict takes precedence)",
				portIDMode: "nic2",
				targetFIP:  true,
			},
			{
				name:        "conflicting matching PortID vs other NIC observation (conflict takes precedence)",
				portIDMode:  "nic1",
				otherNICFIP: true,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				api := newMockVPSAPI(t)
				srvID, nic1ID, nic2ID := setupTwoNICServer(api)
				portID := ""
				switch tc.portIDMode {
				case "nic1":
					portID = nic1ID
				case "nic2":
					portID = nic2ID
				}
				fip := &floatingipmodels.FloatingIP{
					ID:         testFIPID1,
					UUID:       testFIPID1,
					Address:    "203.0.113.21",
					DeviceType: "server",
					DeviceID:   srvID,
					PortID:     portID,
					Status:     floatingipmodels.FloatingIPStatusActive,
				}
				api.mu.Lock()
				api.floatingIPs[testFIPID1] = fip
				if tc.targetFIP {
					cp := *fip
					api.serverNICs[srvID][0].FloatingIP = &cp
				}
				if tc.otherNICFIP {
					cp := *fip
					api.serverNICs[srvID][1].FloatingIP = &cp
				}
				api.mu.Unlock()

				var assocCalls atomic.Int32
				api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
					if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/floatingip") {
						assocCalls.Add(1)
					}
					return false
				})

				srv := newConfiguredProtoServer(t, api.server.URL)
				priorState := makeTwoNICPriorState(t, srvID, nil, nil)
				priorPriv := makePendingPriv(t, map[string][]string{testNetworkID2: {testFIPID1}})

				planSpec := protoServerSpec{
					ID:             strPtr(srvID),
					Name:           "update-vm",
					Status:         strPtr("ACTIVE"),
					CreatedAt:      strPtr("2026-01-01T00:00:00Z"),
					IPAddresses:    []string{"10.0.0.10", "10.0.0.11"},
					WaitForActive:  true,
					WaitForDeleted: true,
					Attachments: []protoAttachmentSpec{
						{
							NetworkID:    testNetworkID,
							IPAddress:    strPtr("10.0.0.10"),
							Primary:      boolPtr(true),
							SGIDs:        []string{testSGID},
							FloatingIPID: strPtr(testFIPID1),
						},
						{
							NetworkID: testNetworkID2,
							IPAddress: strPtr("10.0.0.11"),
							Primary:   boolPtr(false),
							SGIDs:     []string{testSGID},
						},
					},
				}

				// Note: put fip1 on net1 in priorPriv for conflict cases so disassociation doesn't detach it before association check.
				priorPriv = makePendingPriv(t, map[string][]string{testNetworkID: {testFIPID1}})
				resp := protoUpdateServer(t, srv, priorState, planSpec, priorPriv)
				if !hasErrorDiag(resp.Diagnostics) {
					t.Fatalf("expected Update Error for %s", tc.name)
				}
				if assocCalls.Load() != 0 {
					t.Fatalf("expected 0 Associate calls on conflict, got %d", assocCalls.Load())
				}
			})
		}
	})

	t.Run("U4 candidate-only pending_inline_fip_ids with empty PortID and targetNIC.FloatingIP==nil is ambiguous and NOT skipped", func(t *testing.T) {
		api := newMockVPSAPI(t)
		srvID, _, _ := setupTwoNICServer(api)
		api.mu.Lock()
		api.floatingIPs[testFIPID1] = &floatingipmodels.FloatingIP{
			ID:         testFIPID1,
			UUID:       testFIPID1,
			Address:    "203.0.113.21",
			DeviceType: "server",
			DeviceID:   srvID,
			PortID:     "", // ambiguous: no PortID and NIC.FloatingIP is nil
			Status:     floatingipmodels.FloatingIPStatusActive,
		}
		api.mu.Unlock()

		var assocCalls atomic.Int32
		api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/floatingip") {
				assocCalls.Add(1)
				writeVPSError(w, http.StatusConflict, 15000009, "floating ip already attached elsewhere")
				return true
			}
			return false
		})

		srv := newConfiguredProtoServer(t, api.server.URL)
		priorState := makeTwoNICPriorState(t, srvID, nil, nil)
		priorPriv := makePendingPriv(t, map[string][]string{testNetworkID: {testFIPID1}})
		planSpec := protoServerSpec{
			ID:             strPtr(srvID),
			Name:           "update-vm",
			Status:         strPtr("ACTIVE"),
			CreatedAt:      strPtr("2026-01-01T00:00:00Z"),
			IPAddresses:    []string{"10.0.0.10", "10.0.0.11"},
			WaitForActive:  true,
			WaitForDeleted: true,
			Attachments: []protoAttachmentSpec{
				{
					NetworkID:    testNetworkID,
					IPAddress:    strPtr("10.0.0.10"),
					Primary:      boolPtr(true),
					SGIDs:        []string{testSGID},
					FloatingIPID: strPtr(testFIPID1),
				},
				{
					NetworkID: testNetworkID2,
					IPAddress: strPtr("10.0.0.11"),
					Primary:   boolPtr(false),
					SGIDs:     []string{testSGID},
				},
			},
		}

		resp := protoUpdateServer(t, srv, priorState, planSpec, priorPriv)
		if !hasErrorDiag(resp.Diagnostics) {
			t.Fatal("expected Associate error because ambiguous candidate-only private state must NOT skip Associate")
		}
		if assocCalls.Load() != 1 {
			t.Fatalf("expected 1 Associate call for ambiguous candidate, got %d", assocCalls.Load())
		}
	})

	t.Run("U4 hidden-candidate removal clears only disassociated candidate and preserves other network", func(t *testing.T) {
		api := newMockVPSAPI(t)
		srvID, nic1ID, nic2ID := setupTwoNICServer(api)
		api.mu.Lock()
		api.floatingIPs[testFIPID1] = &floatingipmodels.FloatingIP{
			ID: testFIPID1, UUID: testFIPID1, Address: "203.0.113.21", DeviceType: "server", DeviceID: srvID, PortID: nic1ID, Status: floatingipmodels.FloatingIPStatusActive,
		}
		api.floatingIPs[testFIPID2] = &floatingipmodels.FloatingIP{
			ID: testFIPID2, UUID: testFIPID2, Address: "203.0.113.22", DeviceType: "server", DeviceID: srvID, PortID: nic2ID, Status: floatingipmodels.FloatingIPStatusActive,
		}
		fip2Copy := *api.floatingIPs[testFIPID2]
		api.serverNICs[srvID][1].FloatingIP = &fip2Copy
		api.mu.Unlock()

		srv := newConfiguredProtoServer(t, api.server.URL)
		// Public state on net1 is null (from delayed Read), while private holds both net1:fip1 and net2:fip2.
		priorState := makeTwoNICPriorState(t, srvID, nil, strPtr(testFIPID2))
		priorPriv := makePendingPriv(t, map[string][]string{
			testNetworkID:  {testFIPID1},
			testNetworkID2: {testFIPID2},
		})
		// Plan omits floating_ip_id on net1, keeps fip2 on net2, and changes no other field (tests defensive HasChanges).
		planSpec := protoServerSpec{
			ID:             strPtr(srvID),
			Name:           "update-vm",
			Status:         strPtr("ACTIVE"),
			CreatedAt:      strPtr("2026-01-01T00:00:00Z"),
			IPAddresses:    []string{"10.0.0.10", "10.0.0.11"},
			WaitForActive:  true,
			WaitForDeleted: true,
			Attachments: []protoAttachmentSpec{
				{
					NetworkID: testNetworkID,
					IPAddress: strPtr("10.0.0.10"),
					Primary:   boolPtr(true),
					SGIDs:     []string{testSGID},
				},
				{
					NetworkID:    testNetworkID2,
					IPAddress:    strPtr("10.0.0.11"),
					Primary:      boolPtr(false),
					SGIDs:        []string{testSGID},
					FloatingIPID: strPtr(testFIPID2),
				},
			},
		}

		resp := protoUpdateServer(t, srv, priorState, planSpec, priorPriv)
		if hasErrorDiag(resp.Diagnostics) {
			t.Fatalf("unexpected Update error: %s", diagText(resp.Diagnostics))
		}
		if got := api.countRequests(http.MethodPost, "/floatingips/"+testFIPID1+"/disassociate"); got != 1 {
			t.Fatalf("expected 1 disassociate call for hidden fip1, got %d", got)
		}
		if got := api.countRequests(http.MethodPost, "/floatingips/"+testFIPID2+"/disassociate"); got != 0 {
			t.Fatalf("expected 0 disassociate calls for kept fip2, got %d", got)
		}
		gotPriv := decodeProtoPendingFIPs(t, resp.Private)
		wantPriv := map[string][]string{testNetworkID2: {testFIPID2}}
		if !reflect.DeepEqual(gotPriv, wantPriv) {
			t.Fatalf("pending_inline_fip_ids = %#v, want %#v", gotPriv, wantPriv)
		}
	})

	t.Run("U4 hidden-candidate replacement FIP A -> FIP B disassociates hidden FIP A then associates FIP B", func(t *testing.T) {
		api := newMockVPSAPI(t)
		srvID, nic1ID, _ := setupTwoNICServer(api)
		api.mu.Lock()
		api.floatingIPs[testFIPID1] = &floatingipmodels.FloatingIP{
			ID: testFIPID1, UUID: testFIPID1, Address: "203.0.113.21", DeviceType: "server", DeviceID: srvID, PortID: nic1ID, Status: floatingipmodels.FloatingIPStatusActive,
		}
		api.floatingIPs[testFIPID2] = &floatingipmodels.FloatingIP{
			ID: testFIPID2, UUID: testFIPID2, Address: "203.0.113.22", Status: floatingipmodels.FloatingIPStatusDown,
		}
		api.mu.Unlock()

		srv := newConfiguredProtoServer(t, api.server.URL)
		priorState := makeTwoNICPriorState(t, srvID, nil, nil) // public floating_ip_id cleared by delayed Read
		priorPriv := makePendingPriv(t, map[string][]string{testNetworkID: {testFIPID1}})
		planSpec := protoServerSpec{
			ID:             strPtr(srvID),
			Name:           "update-vm",
			Status:         strPtr("ACTIVE"),
			CreatedAt:      strPtr("2026-01-01T00:00:00Z"),
			IPAddresses:    []string{"10.0.0.10", "10.0.0.11"},
			WaitForActive:  true,
			WaitForDeleted: true,
			Attachments: []protoAttachmentSpec{
				{
					NetworkID:    testNetworkID,
					IPAddress:    strPtr("10.0.0.10"),
					Primary:      boolPtr(true),
					SGIDs:        []string{testSGID},
					FloatingIPID: strPtr(testFIPID2),
				},
				{
					NetworkID: testNetworkID2,
					IPAddress: strPtr("10.0.0.11"),
					Primary:   boolPtr(false),
					SGIDs:     []string{testSGID},
				},
			},
		}

		resp := protoUpdateServer(t, srv, priorState, planSpec, priorPriv)
		if hasErrorDiag(resp.Diagnostics) {
			t.Fatalf("unexpected Update error: %s", diagText(resp.Diagnostics))
		}
		if got := api.countRequests(http.MethodPost, "/floatingips/"+testFIPID1+"/disassociate"); got != 1 {
			t.Fatalf("expected hidden fip1 disassociated once, got %d", got)
		}
		if got := api.countRequests(http.MethodPost, "/floatingip"); got != 1 {
			t.Fatalf("expected fip2 associated once, got %d", got)
		}
		gotPriv := decodeProtoPendingFIPs(t, resp.Private)
		wantPriv := map[string][]string{testNetworkID: {testFIPID2}}
		if !reflect.DeepEqual(gotPriv, wantPriv) {
			t.Fatalf("pending_inline_fip_ids = %#v, want %#v", gotPriv, wantPriv)
		}
	})

	t.Run("U4 pre-NIC-delete disassociation runs strictly before NIC delete and clears removed network candidate", func(t *testing.T) {
		api := newMockVPSAPI(t)
		srvID, nic1ID, _ := setupTwoNICServer(api)
		api.mu.Lock()
		api.floatingIPs[testFIPID1] = &floatingipmodels.FloatingIP{
			ID: testFIPID1, UUID: testFIPID1, Address: "203.0.113.21", DeviceType: "server", DeviceID: srvID, PortID: nic1ID, Status: floatingipmodels.FloatingIPStatusActive,
		}
		api.mu.Unlock()

		srv := newConfiguredProtoServer(t, api.server.URL)
		// net1 had hidden fip1 in private state (public state null); plan removes net1 and keeps net2.
		priorState := makeTwoNICPriorState(t, srvID, nil, nil)
		priorPriv := makePendingPriv(t, map[string][]string{testNetworkID: {testFIPID1}})
		planSpec := protoServerSpec{
			ID:             strPtr(srvID),
			Name:           "update-vm",
			Status:         strPtr("ACTIVE"),
			CreatedAt:      strPtr("2026-01-01T00:00:00Z"),
			IPAddresses:    []string{"10.0.0.11"},
			WaitForActive:  true,
			WaitForDeleted: true,
			Attachments: []protoAttachmentSpec{
				{
					NetworkID: testNetworkID2,
					IPAddress: strPtr("10.0.0.11"),
					Primary:   boolPtr(true),
					SGIDs:     []string{testSGID},
				},
			},
		}

		api.resetRequests()
		resp := protoUpdateServer(t, srv, priorState, planSpec, priorPriv)
		if hasErrorDiag(resp.Diagnostics) {
			t.Fatalf("unexpected Update error: %s", diagText(resp.Diagnostics))
		}

		// Verify strict ordering: Disassociate MUST occur before DELETE /nics/{nic1ID}.
		api.mu.Lock()
		disassocIdx, nicDeleteIdx := -1, -1
		for i, req := range api.requests {
			if req.Method == http.MethodPost && strings.HasSuffix(req.Path, "/floatingips/"+testFIPID1+"/disassociate") && disassocIdx == -1 {
				disassocIdx = i
			}
			if req.Method == http.MethodDelete && strings.HasSuffix(req.Path, "/nics/"+nic1ID) && nicDeleteIdx == -1 {
				nicDeleteIdx = i
			}
		}
		api.mu.Unlock()

		if disassocIdx == -1 || nicDeleteIdx == -1 {
			t.Fatalf("expected both disassociate (%d) and nic delete (%d) requests", disassocIdx, nicDeleteIdx)
		}
		if disassocIdx >= nicDeleteIdx {
			t.Fatalf("expected disassociate (%d) strictly BEFORE nic delete (%d)", disassocIdx, nicDeleteIdx)
		}
		if gotPriv := decodeProtoPendingFIPs(t, resp.Private); len(gotPriv) != 0 {
			t.Fatalf("expected removed network candidate cleared, got %#v", gotPriv)
		}
	})

	t.Run("U4 two-NIC moved FIP retains attachment on NIC B and prunes stale NIC A candidate without disassociating", func(t *testing.T) {
		t.Run("name-only update keeps moved FIP on NIC B", func(t *testing.T) {
			api := newMockVPSAPI(t)
			srvID, _, nic2ID := setupTwoNICServer(api)
			api.mu.Lock()
			fip := &floatingipmodels.FloatingIP{
				ID: testFIPID1, UUID: testFIPID1, Address: "203.0.113.21", DeviceType: "server", DeviceID: srvID, PortID: nic2ID, Status: floatingipmodels.FloatingIPStatusActive,
			}
			api.floatingIPs[testFIPID1] = fip
			fipCopy := *fip
			api.serverNICs[srvID][1].FloatingIP = &fipCopy
			api.mu.Unlock()

			srv := newConfiguredProtoServer(t, api.server.URL)
			// After external move from net1 to net2 and additive Read, public state has fip1 on net2
			// while private state still holds stale net1:fip1 alongside net2:fip1.
			priorState := makeTwoNICPriorState(t, srvID, nil, strPtr(testFIPID1))
			priorPriv := makePendingPriv(t, map[string][]string{
				testNetworkID:  {testFIPID1},
				testNetworkID2: {testFIPID1},
			})

			planSpec := protoServerSpec{
				ID:             strPtr(srvID),
				Name:           "update-vm-renamed",
				Status:         strPtr("ACTIVE"),
				CreatedAt:      strPtr("2026-01-01T00:00:00Z"),
				IPAddresses:    []string{"10.0.0.10", "10.0.0.11"},
				WaitForActive:  true,
				WaitForDeleted: true,
				Attachments: []protoAttachmentSpec{
					{
						NetworkID: testNetworkID,
						IPAddress: strPtr("10.0.0.10"),
						Primary:   boolPtr(true),
						SGIDs:     []string{testSGID},
					},
					{
						NetworkID:    testNetworkID2,
						IPAddress:    strPtr("10.0.0.11"),
						Primary:      boolPtr(false),
						SGIDs:        []string{testSGID},
						FloatingIPID: strPtr(testFIPID1),
					},
				},
			}

			resp := protoUpdateServer(t, srv, priorState, planSpec, priorPriv)
			if hasErrorDiag(resp.Diagnostics) {
				t.Fatalf("unexpected Update error: %s", diagText(resp.Diagnostics))
			}
			if got := api.countRequests(http.MethodPost, "/floatingips/"+testFIPID1+"/disassociate"); got != 0 {
				t.Fatalf("expected 0 disassociate calls for moved FIP already on NIC B, got %d", got)
			}
			api.mu.Lock()
			gotOwner := api.floatingIPs[testFIPID1].DeviceID
			gotPort := api.floatingIPs[testFIPID1].PortID
			api.mu.Unlock()
			if gotOwner != srvID || gotPort != nic2ID {
				t.Fatalf("expected fip1 to remain attached to NIC B (%s/%s), got %s/%s", srvID, nic2ID, gotOwner, gotPort)
			}
			gotPriv := decodeProtoPendingFIPs(t, resp.Private)
			wantPriv := map[string][]string{testNetworkID2: {testFIPID1}}
			if !reflect.DeepEqual(gotPriv, wantPriv) {
				t.Fatalf("expected stale net1 candidate pruned leaving %#v, got %#v", wantPriv, gotPriv)
			}
		})

		t.Run("deleting NIC A while moved FIP is already on NIC B skips pre-NIC-delete disassociation", func(t *testing.T) {
			api := newMockVPSAPI(t)
			srvID, nic1ID, nic2ID := setupTwoNICServer(api)
			api.mu.Lock()
			fip := &floatingipmodels.FloatingIP{
				ID: testFIPID1, UUID: testFIPID1, Address: "203.0.113.21", DeviceType: "server", DeviceID: srvID, PortID: nic2ID, Status: floatingipmodels.FloatingIPStatusActive,
			}
			api.floatingIPs[testFIPID1] = fip
			fipCopy := *fip
			api.serverNICs[srvID][1].FloatingIP = &fipCopy
			api.mu.Unlock()

			srv := newConfiguredProtoServer(t, api.server.URL)
			priorState := makeTwoNICPriorState(t, srvID, nil, strPtr(testFIPID1))
			priorPriv := makePendingPriv(t, map[string][]string{
				testNetworkID:  {testFIPID1},
				testNetworkID2: {testFIPID1},
			})

			planSpec := protoServerSpec{
				ID:             strPtr(srvID),
				Name:           "update-vm",
				Status:         strPtr("ACTIVE"),
				CreatedAt:      strPtr("2026-01-01T00:00:00Z"),
				IPAddresses:    []string{"10.0.0.11"},
				WaitForActive:  true,
				WaitForDeleted: true,
				Attachments: []protoAttachmentSpec{
					{
						NetworkID:    testNetworkID2,
						IPAddress:    strPtr("10.0.0.11"),
						Primary:      boolPtr(true),
						SGIDs:        []string{testSGID},
						FloatingIPID: strPtr(testFIPID1),
					},
				},
			}

			resp := protoUpdateServer(t, srv, priorState, planSpec, priorPriv)
			if hasErrorDiag(resp.Diagnostics) {
				t.Fatalf("unexpected Update error: %s", diagText(resp.Diagnostics))
			}
			if got := api.countRequests(http.MethodPost, "/floatingips/"+testFIPID1+"/disassociate"); got != 0 {
				t.Fatalf("expected 0 disassociate calls when moved FIP is on surviving NIC B, got %d", got)
			}
			if got := api.countRequests(http.MethodDelete, "/nics/"+nic1ID); got != 1 {
				t.Fatalf("expected deleted NIC A (%s) removed once, got %d", nic1ID, got)
			}
			api.mu.Lock()
			gotPort := api.floatingIPs[testFIPID1].PortID
			api.mu.Unlock()
			if gotPort != nic2ID {
				t.Fatalf("expected fip1 still attached to NIC B (%s), got %q", nic2ID, gotPort)
			}
			gotPriv := decodeProtoPendingFIPs(t, resp.Private)
			wantPriv := map[string][]string{testNetworkID2: {testFIPID1}}
			if !reflect.DeepEqual(gotPriv, wantPriv) {
				t.Fatalf("pending_inline_fip_ids = %#v, want %#v", gotPriv, wantPriv)
			}
		})

		t.Run("conflicting stale source-NIC observation aborts with Update Error and zero disassociates on name-only update", func(t *testing.T) {
			api := newMockVPSAPI(t)
			srvID, _, nic2ID := setupTwoNICServer(api)
			api.mu.Lock()
			fip := &floatingipmodels.FloatingIP{
				ID: testFIPID1, UUID: testFIPID1, Address: "203.0.113.21", DeviceType: "server", DeviceID: srvID, PortID: nic2ID, Status: floatingipmodels.FloatingIPStatusActive,
			}
			api.floatingIPs[testFIPID1] = fip
			// Stale NIC list still reports fip1 on source NIC A while FloatingIPs().Get reports PortID == nic2ID.
			fipCopy := *fip
			api.serverNICs[srvID][0].FloatingIP = &fipCopy
			api.mu.Unlock()

			srv := newConfiguredProtoServer(t, api.server.URL)
			priorState := makeTwoNICPriorState(t, srvID, nil, strPtr(testFIPID1))
			priorPriv := makePendingPriv(t, map[string][]string{
				testNetworkID:  {testFIPID1},
				testNetworkID2: {testFIPID1},
			})
			planSpec := protoServerSpec{
				ID:             strPtr(srvID),
				Name:           "update-vm-renamed",
				Status:         strPtr("ACTIVE"),
				CreatedAt:      strPtr("2026-01-01T00:00:00Z"),
				IPAddresses:    []string{"10.0.0.10", "10.0.0.11"},
				WaitForActive:  true,
				WaitForDeleted: true,
				Attachments: []protoAttachmentSpec{
					{NetworkID: testNetworkID, IPAddress: strPtr("10.0.0.10"), Primary: boolPtr(true), SGIDs: []string{testSGID}},
					{NetworkID: testNetworkID2, IPAddress: strPtr("10.0.0.11"), Primary: boolPtr(false), SGIDs: []string{testSGID}, FloatingIPID: strPtr(testFIPID1)},
				},
			}

			resp := protoUpdateServer(t, srv, priorState, planSpec, priorPriv)
			if !hasErrorDiag(resp.Diagnostics) {
				t.Fatal("expected Update Error on conflicting stale source-NIC observation")
			}
			if got := api.countRequests(http.MethodPost, "/floatingips/"+testFIPID1+"/disassociate"); got != 0 {
				t.Fatalf("expected 0 disassociate calls on conflicting observation, got %d", got)
			}
			api.mu.Lock()
			gotPort := api.floatingIPs[testFIPID1].PortID
			api.mu.Unlock()
			if gotPort != nic2ID {
				t.Fatalf("expected fip1 untouched on NIC B (%s), got %q", nic2ID, gotPort)
			}
		})

		t.Run("conflicting stale source-NIC observation aborts with Update Error and zero disassociates before NIC A delete", func(t *testing.T) {
			api := newMockVPSAPI(t)
			srvID, nic1ID, nic2ID := setupTwoNICServer(api)
			api.mu.Lock()
			fip := &floatingipmodels.FloatingIP{
				ID: testFIPID1, UUID: testFIPID1, Address: "203.0.113.21", DeviceType: "server", DeviceID: srvID, PortID: nic2ID, Status: floatingipmodels.FloatingIPStatusActive,
			}
			api.floatingIPs[testFIPID1] = fip
			fipCopy := *fip
			api.serverNICs[srvID][0].FloatingIP = &fipCopy
			api.mu.Unlock()

			srv := newConfiguredProtoServer(t, api.server.URL)
			priorState := makeTwoNICPriorState(t, srvID, nil, strPtr(testFIPID1))
			priorPriv := makePendingPriv(t, map[string][]string{
				testNetworkID:  {testFIPID1},
				testNetworkID2: {testFIPID1},
			})
			planSpec := protoServerSpec{
				ID:             strPtr(srvID),
				Name:           "update-vm",
				Status:         strPtr("ACTIVE"),
				CreatedAt:      strPtr("2026-01-01T00:00:00Z"),
				IPAddresses:    []string{"10.0.0.11"},
				WaitForActive:  true,
				WaitForDeleted: true,
				Attachments: []protoAttachmentSpec{
					{NetworkID: testNetworkID2, IPAddress: strPtr("10.0.0.11"), Primary: boolPtr(true), SGIDs: []string{testSGID}, FloatingIPID: strPtr(testFIPID1)},
				},
			}

			resp := protoUpdateServer(t, srv, priorState, planSpec, priorPriv)
			if !hasErrorDiag(resp.Diagnostics) {
				t.Fatal("expected Update Error on conflicting stale source-NIC observation before NIC delete")
			}
			if got := api.countRequests(http.MethodPost, "/floatingips/"+testFIPID1+"/disassociate"); got != 0 {
				t.Fatalf("expected 0 disassociate calls on conflicting observation, got %d", got)
			}
			if got := api.countRequests(http.MethodDelete, "/nics/"+nic1ID); got != 0 {
				t.Fatalf("expected 0 NIC delete calls when conflict aborts update, got %d", got)
			}
		})

		t.Run("source-only private state atomically migrates destination candidate before injected failure and subsequent delayed Delete", func(t *testing.T) {
			for _, pathMode := range []string{"pre_nic_delete_then_wait_fail", "remaining_network_then_nics_fail"} {
				t.Run(pathMode, func(t *testing.T) {
					api := newMockVPSAPI(t)
					srvID, _, nic2ID := setupTwoNICServer(api)
					api.mu.Lock()
					api.floatingIPs[testFIPID1] = &floatingipmodels.FloatingIP{
						ID: testFIPID1, UUID: testFIPID1, Address: "203.0.113.21", DeviceType: "server", DeviceID: srvID, PortID: nic2ID, Status: floatingipmodels.FloatingIPStatusActive,
					}
					// Delayed visibility: NIC FloatingIP == nil on both NICs, while PortID confirms NIC B.
					api.mu.Unlock()

					var nicDeleteSeen atomic.Bool
					var nicListCount atomic.Int32
					api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
						if pathMode == "pre_nic_delete_then_wait_fail" {
							if r.Method == http.MethodDelete && strings.Contains(r.URL.Path, "/nics/") {
								nicDeleteSeen.Store(true)
								return false
							}
							if nicDeleteSeen.Load() && r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/servers/"+srvID) {
								writeVPSError(w, http.StatusForbidden, 0, "waiter failed after NIC delete")
								return true
							}
						} else {
							if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/servers/"+srvID+"/nics") {
								// 1st NIC list is in remaining-network reconciliation (succeeds, migrates A->B);
								// 2nd NIC list (pre-association/final) fails!
								if nicListCount.Add(1) >= 2 {
									writeVPSError(w, http.StatusForbidden, 0, "nic list failed after prune")
									return true
								}
							}
						}
						return false
					})

					srv := newConfiguredProtoServer(t, api.server.URL)
					// Delayed Read left public state with null floating_ip_id on BOTH NICs, and private state has ONLY source A -> fip1.
					priorState := makeTwoNICPriorState(t, srvID, nil, nil)
					priorPriv := makePendingPriv(t, map[string][]string{testNetworkID: {testFIPID1}})

					var planSpec protoServerSpec
					if pathMode == "pre_nic_delete_then_wait_fail" {
						planSpec = protoServerSpec{
							ID:             strPtr(srvID),
							Name:           "update-vm",
							Status:         strPtr("ACTIVE"),
							CreatedAt:      strPtr("2026-01-01T00:00:00Z"),
							IPAddresses:    []string{"10.0.0.11"},
							WaitForActive:  true,
							WaitForDeleted: true,
							Attachments: []protoAttachmentSpec{
								{NetworkID: testNetworkID2, IPAddress: strPtr("10.0.0.11"), Primary: boolPtr(true), SGIDs: []string{testSGID}, FloatingIPID: strPtr(testFIPID1)},
							},
						}
					} else {
						planSpec = protoServerSpec{
							ID:             strPtr(srvID),
							Name:           "update-vm-renamed",
							Status:         strPtr("ACTIVE"),
							CreatedAt:      strPtr("2026-01-01T00:00:00Z"),
							IPAddresses:    []string{"10.0.0.10", "10.0.0.11"},
							WaitForActive:  true,
							WaitForDeleted: true,
							Attachments: []protoAttachmentSpec{
								{NetworkID: testNetworkID, IPAddress: strPtr("10.0.0.10"), Primary: boolPtr(true), SGIDs: []string{testSGID}},
								{NetworkID: testNetworkID2, IPAddress: strPtr("10.0.0.11"), Primary: boolPtr(false), SGIDs: []string{testSGID}, FloatingIPID: strPtr(testFIPID1)},
							},
						}
					}

					updResp := protoUpdateServer(t, srv, priorState, planSpec, priorPriv)
					if !hasErrorDiag(updResp.Diagnostics) {
						t.Fatalf("expected Update Error for injected failure (%s)", pathMode)
					}
					// Private state MUST hold destination net2 -> fip1 atomically even though Update failed right after pruning net1.
					gotPriv := decodeProtoPendingFIPs(t, updResp.Private)
					wantPriv := map[string][]string{testNetworkID2: {testFIPID1}}
					if !reflect.DeepEqual(gotPriv, wantPriv) {
						t.Fatalf("after injected failure (%s) pending_inline_fip_ids = %#v, want %#v", pathMode, gotPriv, wantPriv)
					}

					// Subsequent delayed-visibility Delete using updResp.NewState + updResp.Private MUST disassociate fip1!
					api.setOverride(nil)
					delResp := protoDeleteServer(t, srv, updResp.NewState, updResp.Private)
					if hasErrorDiag(delResp.Diagnostics) {
						t.Fatalf("Delete after failed Update error (%s): %s", pathMode, diagText(delResp.Diagnostics))
					}
					if got := api.countRequests(http.MethodPost, "/floatingips/"+testFIPID1+"/disassociate"); got != 1 {
						t.Fatalf("expected delayed-visibility Delete (%s) to disassociate migrated fip1 once, got %d", pathMode, got)
					}
				})
			}
		})

		t.Run("mismatched FloatingIPs.Get payload with matching PortID is rejected with Update Error", func(t *testing.T) {
			api := newMockVPSAPI(t)
			srvID, nic1ID, _ := setupTwoNICServer(api)

			var assocCalls atomic.Int32
			api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
				if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/floatingips/"+testFIPID1) {
					// Lookup for fip1 erroneously returns fip2 with matching PortID == nic1ID.
					writeJSON(w, http.StatusOK, &floatingipmodels.FloatingIP{
						ID:         testFIPID2,
						UUID:       testFIPID2,
						Address:    "203.0.113.99",
						DeviceType: "server",
						DeviceID:   srvID,
						PortID:     nic1ID,
						Status:     floatingipmodels.FloatingIPStatusActive,
					})
					return true
				}
				if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/floatingip") {
					assocCalls.Add(1)
					return true
				}
				return false
			})

			srv := newConfiguredProtoServer(t, api.server.URL)
			priorState := makeTwoNICPriorState(t, srvID, nil, nil)
			priorPriv := makePendingPriv(t, map[string][]string{testNetworkID: {testFIPID1}})
			planSpec := protoServerSpec{
				ID:             strPtr(srvID),
				Name:           "update-vm-renamed",
				Status:         strPtr("ACTIVE"),
				CreatedAt:      strPtr("2026-01-01T00:00:00Z"),
				IPAddresses:    []string{"10.0.0.10", "10.0.0.11"},
				WaitForActive:  true,
				WaitForDeleted: true,
				Attachments: []protoAttachmentSpec{
					{NetworkID: testNetworkID, IPAddress: strPtr("10.0.0.10"), Primary: boolPtr(true), SGIDs: []string{testSGID}, FloatingIPID: strPtr(testFIPID1)},
					{NetworkID: testNetworkID2, IPAddress: strPtr("10.0.0.11"), Primary: boolPtr(false), SGIDs: []string{testSGID}},
				},
			}

			resp := protoUpdateServer(t, srv, priorState, planSpec, priorPriv)
			if !hasErrorDiag(resp.Diagnostics) {
				t.Fatal("expected Update Error when FloatingIPs.Get returned mismatched FIP ID")
			}
			if !strings.Contains(diagText(resp.Diagnostics), "mismatched") {
				t.Fatalf("expected mismatched floating IP diagnostic, got: %s", diagText(resp.Diagnostics))
			}
			if assocCalls.Load() != 0 {
				t.Fatalf("expected 0 Associate calls on mismatched FIP payload, got %d", assocCalls.Load())
			}
		})

		t.Run("FIP moved to destination NIC between pre-check and final disassociate lookup makes zero disassociate calls", func(t *testing.T) {
			for _, pathMode := range []string{"pre_nic_delete", "remaining_network"} {
				t.Run(pathMode, func(t *testing.T) {
					api := newMockVPSAPI(t)
					srvID, nic1ID, nic2ID := setupTwoNICServer(api)
					api.mu.Lock()
					fip := &floatingipmodels.FloatingIP{
						ID: testFIPID1, UUID: testFIPID1, Address: "203.0.113.21", DeviceType: "server", DeviceID: srvID, PortID: nic1ID, Status: floatingipmodels.FloatingIPStatusActive,
					}
					api.floatingIPs[testFIPID1] = fip
					fipCopy := *fip
					api.serverNICs[srvID][0].FloatingIP = &fipCopy
					api.mu.Unlock()

					var fipGetCalls atomic.Int32
					api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
						if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/floatingips/"+testFIPID1) {
							call := fipGetCalls.Add(1)
							if call >= 2 {
								// Between lookup 1 (source confirmation on nic1) and lookup 2 (inside DisassociateFloatingIPsForServerPorts),
								// the FIP moves onto destination NIC B (nic2).
								api.mu.Lock()
								api.floatingIPs[testFIPID1].PortID = nic2ID
								api.mu.Unlock()
							}
						}
						return false
					})

					srv := newConfiguredProtoServer(t, api.server.URL)
					priorState := makeTwoNICPriorState(t, srvID, strPtr(testFIPID1), nil)
					priorPriv := makePendingPriv(t, map[string][]string{testNetworkID: {testFIPID1}})

					var planSpec protoServerSpec
					if pathMode == "pre_nic_delete" {
						planSpec = protoServerSpec{
							ID:             strPtr(srvID),
							Name:           "update-vm",
							Status:         strPtr("ACTIVE"),
							CreatedAt:      strPtr("2026-01-01T00:00:00Z"),
							IPAddresses:    []string{"10.0.0.11"},
							WaitForActive:  true,
							WaitForDeleted: true,
							Attachments: []protoAttachmentSpec{
								{NetworkID: testNetworkID2, IPAddress: strPtr("10.0.0.11"), Primary: boolPtr(true), SGIDs: []string{testSGID}, FloatingIPID: strPtr(testFIPID1)},
							},
						}
					} else {
						planSpec = protoServerSpec{
							ID:             strPtr(srvID),
							Name:           "update-vm",
							Status:         strPtr("ACTIVE"),
							CreatedAt:      strPtr("2026-01-01T00:00:00Z"),
							IPAddresses:    []string{"10.0.0.10", "10.0.0.11"},
							WaitForActive:  true,
							WaitForDeleted: true,
							Attachments: []protoAttachmentSpec{
								{NetworkID: testNetworkID, IPAddress: strPtr("10.0.0.10"), Primary: boolPtr(true), SGIDs: []string{testSGID}},
								{NetworkID: testNetworkID2, IPAddress: strPtr("10.0.0.11"), Primary: boolPtr(false), SGIDs: []string{testSGID}, FloatingIPID: strPtr(testFIPID1)},
							},
						}
					}

					resp := protoUpdateServer(t, srv, priorState, planSpec, priorPriv)
					if !hasErrorDiag(resp.Diagnostics) {
						t.Fatalf("expected Update Error when FIP moved between lookups (%s)", pathMode)
					}
					if fipGetCalls.Load() < 2 {
						t.Fatalf("expected at least 2 GET /floatingips/%s lookups (%s), got %d", testFIPID1, pathMode, fipGetCalls.Load())
					}
					if got := api.countRequests(http.MethodPost, "/floatingips/"+testFIPID1+"/disassociate"); got != 0 {
						t.Fatalf("expected 0 disassociate calls after FIP moved to NIC B (%s), got %d", pathMode, got)
					}
					api.mu.Lock()
					gotPort := api.floatingIPs[testFIPID1].PortID
					api.mu.Unlock()
					if gotPort != nic2ID {
						t.Fatalf("expected fip1 untouched on NIC B (%s), got %q", nic2ID, gotPort)
					}
				})
			}
		})

		t.Run("multiple retained candidates under A and B with live ownership on A allows valid move to C", func(t *testing.T) {
			api := newMockVPSAPI(t)
			srvID, nic1ID, _ := setupTwoNICServer(api)
			api.mu.Lock()
			nic3ID := api.nextUUID('b')
			api.serverNICs[srvID] = append(api.serverNICs[srvID], &servermodels.ServerNIC{
				ID:        nic3ID,
				NetworkID: testNetworkID3,
				Addresses: []string{"10.0.0.12"},
				SGIDs:     []string{testSGID},
			})
			api.servers[srvID].PrivateIPs = append(api.servers[srvID].PrivateIPs, "10.0.0.12")
			fip := &floatingipmodels.FloatingIP{
				ID: testFIPID1, UUID: testFIPID1, Address: "203.0.113.21", DeviceType: "server", DeviceID: srvID, PortID: nic1ID, Status: floatingipmodels.FloatingIPStatusActive,
			}
			api.floatingIPs[testFIPID1] = fip
			fipCopy := *fip
			api.serverNICs[srvID][0].FloatingIP = &fipCopy
			api.mu.Unlock()

			srv := newConfiguredProtoServer(t, api.server.URL)
			priorStateVal := makeProtoServerValue(protoServerSpec{
				ID:             strPtr(srvID),
				Name:           "update-vm",
				Status:         strPtr("ACTIVE"),
				CreatedAt:      strPtr("2026-01-01T00:00:00Z"),
				IPAddresses:    []string{"10.0.0.10", "10.0.0.11", "10.0.0.12"},
				WaitForActive:  true,
				WaitForDeleted: true,
				Attachments: []protoAttachmentSpec{
					{NetworkID: testNetworkID, IPAddress: strPtr("10.0.0.10"), Primary: boolPtr(true), SGIDs: []string{testSGID}, FloatingIPID: strPtr(testFIPID1), FloatingIP: strPtr("203.0.113.21")},
					{NetworkID: testNetworkID2, IPAddress: strPtr("10.0.0.11"), Primary: boolPtr(false), SGIDs: []string{testSGID}},
					{NetworkID: testNetworkID3, IPAddress: strPtr("10.0.0.12"), Primary: boolPtr(false), SGIDs: []string{testSGID}},
				},
			})
			priorState := makeDynamicValue(t, protoServerType, priorStateVal)
			// Private state retains fip1 under BOTH net1 (live) and net2 (stale failed attempt).
			priorPriv := makePendingPriv(t, map[string][]string{
				testNetworkID:  {testFIPID1},
				testNetworkID2: {testFIPID1},
			})
			// Plan moves fip1 onto net3 (C).
			planSpec := protoServerSpec{
				ID:             strPtr(srvID),
				Name:           "update-vm",
				Status:         strPtr("ACTIVE"),
				CreatedAt:      strPtr("2026-01-01T00:00:00Z"),
				IPAddresses:    []string{"10.0.0.10", "10.0.0.11", "10.0.0.12"},
				WaitForActive:  true,
				WaitForDeleted: true,
				Attachments: []protoAttachmentSpec{
					{NetworkID: testNetworkID, IPAddress: strPtr("10.0.0.10"), Primary: boolPtr(true), SGIDs: []string{testSGID}},
					{NetworkID: testNetworkID2, IPAddress: strPtr("10.0.0.11"), Primary: boolPtr(false), SGIDs: []string{testSGID}},
					{NetworkID: testNetworkID3, IPAddress: strPtr("10.0.0.12"), Primary: boolPtr(false), SGIDs: []string{testSGID}, FloatingIPID: strPtr(testFIPID1)},
				},
			}

			resp := protoUpdateServer(t, srv, priorState, planSpec, priorPriv)
			if hasErrorDiag(resp.Diagnostics) {
				t.Fatalf("unexpected Update error on A+B->C move: %s", diagText(resp.Diagnostics))
			}
			if got := api.countRequests(http.MethodPost, "/floatingips/"+testFIPID1+"/disassociate"); got != 1 {
				t.Fatalf("expected 1 disassociate from NIC A, got %d", got)
			}
			if got := api.countRequests(http.MethodPost, "/nics/"+nic3ID+"/floatingip"); got != 1 {
				t.Fatalf("expected 1 associate onto NIC C (%s), got %d", nic3ID, got)
			}
			gotPriv := decodeProtoPendingFIPs(t, resp.Private)
			wantPriv := map[string][]string{testNetworkID3: {testFIPID1}}
			if !reflect.DeepEqual(gotPriv, wantPriv) {
				t.Fatalf("pending_inline_fip_ids = %#v, want %#v", gotPriv, wantPriv)
			}
		})

		t.Run("deleting stale NIC A while FIP is live on retained NIC B moves FIP once from B to C", func(t *testing.T) {
			api := newMockVPSAPI(t)
			srvID, nic1ID, nic2ID := setupTwoNICServer(api)
			api.mu.Lock()
			nic3ID := api.nextUUID('b')
			api.serverNICs[srvID] = append(api.serverNICs[srvID], &servermodels.ServerNIC{
				ID:        nic3ID,
				NetworkID: testNetworkID3,
				Addresses: []string{"10.0.0.12"},
				SGIDs:     []string{testSGID},
			})
			api.servers[srvID].PrivateIPs = append(api.servers[srvID].PrivateIPs, "10.0.0.12")
			fip := &floatingipmodels.FloatingIP{
				ID: testFIPID1, UUID: testFIPID1, Address: "203.0.113.21", DeviceType: "server", DeviceID: srvID, PortID: nic2ID, Status: floatingipmodels.FloatingIPStatusActive,
			}
			api.floatingIPs[testFIPID1] = fip
			fipCopy := *fip
			api.serverNICs[srvID][1].FloatingIP = &fipCopy
			api.mu.Unlock()

			srv := newConfiguredProtoServer(t, api.server.URL)
			priorStateVal := makeProtoServerValue(protoServerSpec{
				ID:             strPtr(srvID),
				Name:           "update-vm",
				Status:         strPtr("ACTIVE"),
				CreatedAt:      strPtr("2026-01-01T00:00:00Z"),
				IPAddresses:    []string{"10.0.0.10", "10.0.0.11", "10.0.0.12"},
				WaitForActive:  true,
				WaitForDeleted: true,
				Attachments: []protoAttachmentSpec{
					{NetworkID: testNetworkID, IPAddress: strPtr("10.0.0.10"), Primary: boolPtr(true), SGIDs: []string{testSGID}},
					{NetworkID: testNetworkID2, IPAddress: strPtr("10.0.0.11"), Primary: boolPtr(false), SGIDs: []string{testSGID}, FloatingIPID: strPtr(testFIPID1), FloatingIP: strPtr("203.0.113.21")},
					{NetworkID: testNetworkID3, IPAddress: strPtr("10.0.0.12"), Primary: boolPtr(false), SGIDs: []string{testSGID}},
				},
			})
			priorState := makeDynamicValue(t, protoServerType, priorStateVal)
			// Private state retains stale A alongside B (or even stale A alone).
			priorPriv := makePendingPriv(t, map[string][]string{
				testNetworkID:  {testFIPID1},
				testNetworkID2: {testFIPID1},
			})
			// Plan deletes NIC A (net1), retains NIC B (net2) without FIP, and moves fip1 to NIC C (net3).
			planSpec := protoServerSpec{
				ID:             strPtr(srvID),
				Name:           "update-vm",
				Status:         strPtr("ACTIVE"),
				CreatedAt:      strPtr("2026-01-01T00:00:00Z"),
				IPAddresses:    []string{"10.0.0.11", "10.0.0.12"},
				WaitForActive:  true,
				WaitForDeleted: true,
				Attachments: []protoAttachmentSpec{
					{NetworkID: testNetworkID2, IPAddress: strPtr("10.0.0.11"), Primary: boolPtr(true), SGIDs: []string{testSGID}},
					{NetworkID: testNetworkID3, IPAddress: strPtr("10.0.0.12"), Primary: boolPtr(false), SGIDs: []string{testSGID}, FloatingIPID: strPtr(testFIPID1)},
				},
			}

			resp := protoUpdateServer(t, srv, priorState, planSpec, priorPriv)
			if hasErrorDiag(resp.Diagnostics) {
				t.Fatalf("unexpected Update error when deleting stale A and moving live B->C: %s", diagText(resp.Diagnostics))
			}
			if got := api.countRequests(http.MethodDelete, "/nics/"+nic1ID); got != 1 {
				t.Fatalf("expected stale NIC A (%s) deleted once, got %d", nic1ID, got)
			}
			if got := api.countRequests(http.MethodPost, "/floatingips/"+testFIPID1+"/disassociate"); got != 1 {
				t.Fatalf("expected exactly 1 disassociate (from B), got %d", got)
			}
			if got := api.countRequests(http.MethodPost, "/nics/"+nic3ID+"/floatingip"); got != 1 {
				t.Fatalf("expected 1 associate onto NIC C (%s), got %d", nic3ID, got)
			}
			gotPriv := decodeProtoPendingFIPs(t, resp.Private)
			wantPriv := map[string][]string{testNetworkID3: {testFIPID1}}
			if !reflect.DeepEqual(gotPriv, wantPriv) {
				t.Fatalf("pending_inline_fip_ids = %#v, want %#v", gotPriv, wantPriv)
			}
		})

		t.Run("candidate only under A while VPS confirms live ownership on B resolves live source across all NICs", func(t *testing.T) {
			t.Run("both A and B retained moves FIP from B to C", func(t *testing.T) {
				api := newMockVPSAPI(t)
				srvID, _, nic2ID := setupTwoNICServer(api)
				api.mu.Lock()
				nic3ID := api.nextUUID('b')
				api.serverNICs[srvID] = append(api.serverNICs[srvID], &servermodels.ServerNIC{
					ID:        nic3ID,
					NetworkID: testNetworkID3,
					Addresses: []string{"10.0.0.12"},
					SGIDs:     []string{testSGID},
				})
				api.servers[srvID].PrivateIPs = append(api.servers[srvID].PrivateIPs, "10.0.0.12")
				api.floatingIPs[testFIPID1] = &floatingipmodels.FloatingIP{
					ID: testFIPID1, UUID: testFIPID1, Address: "203.0.113.21", DeviceType: "server", DeviceID: srvID, PortID: nic2ID, Status: floatingipmodels.FloatingIPStatusActive,
				}
				api.mu.Unlock()

				srv := newConfiguredProtoServer(t, api.server.URL)
				priorStateVal := makeProtoServerValue(protoServerSpec{
					ID:             strPtr(srvID),
					Name:           "update-vm",
					Status:         strPtr("ACTIVE"),
					CreatedAt:      strPtr("2026-01-01T00:00:00Z"),
					IPAddresses:    []string{"10.0.0.10", "10.0.0.11", "10.0.0.12"},
					WaitForActive:  true,
					WaitForDeleted: true,
					Attachments: []protoAttachmentSpec{
						{NetworkID: testNetworkID, IPAddress: strPtr("10.0.0.10"), Primary: boolPtr(true), SGIDs: []string{testSGID}},
						{NetworkID: testNetworkID2, IPAddress: strPtr("10.0.0.11"), Primary: boolPtr(false), SGIDs: []string{testSGID}},
						{NetworkID: testNetworkID3, IPAddress: strPtr("10.0.0.12"), Primary: boolPtr(false), SGIDs: []string{testSGID}},
					},
				})
				priorState := makeDynamicValue(t, protoServerType, priorStateVal)
				// Private state records ONLY A -> fip1 while live VPS has fip1 on B.
				priorPriv := makePendingPriv(t, map[string][]string{testNetworkID: {testFIPID1}})
				planSpec := protoServerSpec{
					ID:             strPtr(srvID),
					Name:           "update-vm",
					Status:         strPtr("ACTIVE"),
					CreatedAt:      strPtr("2026-01-01T00:00:00Z"),
					IPAddresses:    []string{"10.0.0.10", "10.0.0.11", "10.0.0.12"},
					WaitForActive:  true,
					WaitForDeleted: true,
					Attachments: []protoAttachmentSpec{
						{NetworkID: testNetworkID, IPAddress: strPtr("10.0.0.10"), Primary: boolPtr(true), SGIDs: []string{testSGID}},
						{NetworkID: testNetworkID2, IPAddress: strPtr("10.0.0.11"), Primary: boolPtr(false), SGIDs: []string{testSGID}},
						{NetworkID: testNetworkID3, IPAddress: strPtr("10.0.0.12"), Primary: boolPtr(false), SGIDs: []string{testSGID}, FloatingIPID: strPtr(testFIPID1)},
					},
				}

				resp := protoUpdateServer(t, srv, priorState, planSpec, priorPriv)
				if hasErrorDiag(resp.Diagnostics) {
					t.Fatalf("unexpected Update error: %s", diagText(resp.Diagnostics))
				}
				if got := api.countRequests(http.MethodPost, "/floatingips/"+testFIPID1+"/disassociate"); got != 1 {
					t.Fatalf("expected 1 disassociate from B, got %d", got)
				}
				if got := api.countRequests(http.MethodPost, "/nics/"+nic3ID+"/floatingip"); got != 1 {
					t.Fatalf("expected 1 associate onto C (%s), got %d", nic3ID, got)
				}
				gotPriv := decodeProtoPendingFIPs(t, resp.Private)
				wantPriv := map[string][]string{testNetworkID3: {testFIPID1}}
				if !reflect.DeepEqual(gotPriv, wantPriv) {
					t.Fatalf("pending_inline_fip_ids = %#v, want %#v", gotPriv, wantPriv)
				}
			})

			t.Run("deleting B while candidate is only under retained A disassociates strictly before deleting B then associates to C", func(t *testing.T) {
				api := newMockVPSAPI(t)
				srvID, _, nic2ID := setupTwoNICServer(api)
				api.mu.Lock()
				nic3ID := api.nextUUID('b')
				api.serverNICs[srvID] = append(api.serverNICs[srvID], &servermodels.ServerNIC{
					ID:        nic3ID,
					NetworkID: testNetworkID3,
					Addresses: []string{"10.0.0.12"},
					SGIDs:     []string{testSGID},
				})
				api.servers[srvID].PrivateIPs = append(api.servers[srvID].PrivateIPs, "10.0.0.12")
				api.floatingIPs[testFIPID1] = &floatingipmodels.FloatingIP{
					ID: testFIPID1, UUID: testFIPID1, Address: "203.0.113.21", DeviceType: "server", DeviceID: srvID, PortID: nic2ID, Status: floatingipmodels.FloatingIPStatusActive,
				}
				api.mu.Unlock()

				srv := newConfiguredProtoServer(t, api.server.URL)
				priorStateVal := makeProtoServerValue(protoServerSpec{
					ID:             strPtr(srvID),
					Name:           "update-vm",
					Status:         strPtr("ACTIVE"),
					CreatedAt:      strPtr("2026-01-01T00:00:00Z"),
					IPAddresses:    []string{"10.0.0.10", "10.0.0.11", "10.0.0.12"},
					WaitForActive:  true,
					WaitForDeleted: true,
					Attachments: []protoAttachmentSpec{
						{NetworkID: testNetworkID, IPAddress: strPtr("10.0.0.10"), Primary: boolPtr(true), SGIDs: []string{testSGID}},
						{NetworkID: testNetworkID2, IPAddress: strPtr("10.0.0.11"), Primary: boolPtr(false), SGIDs: []string{testSGID}},
						{NetworkID: testNetworkID3, IPAddress: strPtr("10.0.0.12"), Primary: boolPtr(false), SGIDs: []string{testSGID}},
					},
				})
				priorState := makeDynamicValue(t, protoServerType, priorStateVal)
				// Private state records ONLY A -> fip1 while live VPS has fip1 on B (which is being deleted).
				priorPriv := makePendingPriv(t, map[string][]string{testNetworkID: {testFIPID1}})
				planSpec := protoServerSpec{
					ID:             strPtr(srvID),
					Name:           "update-vm",
					Status:         strPtr("ACTIVE"),
					CreatedAt:      strPtr("2026-01-01T00:00:00Z"),
					IPAddresses:    []string{"10.0.0.10", "10.0.0.12"},
					WaitForActive:  true,
					WaitForDeleted: true,
					Attachments: []protoAttachmentSpec{
						{NetworkID: testNetworkID, IPAddress: strPtr("10.0.0.10"), Primary: boolPtr(true), SGIDs: []string{testSGID}},
						{NetworkID: testNetworkID3, IPAddress: strPtr("10.0.0.12"), Primary: boolPtr(false), SGIDs: []string{testSGID}, FloatingIPID: strPtr(testFIPID1)},
					},
				}

				api.resetRequests()
				resp := protoUpdateServer(t, srv, priorState, planSpec, priorPriv)
				if hasErrorDiag(resp.Diagnostics) {
					t.Fatalf("unexpected Update error: %s", diagText(resp.Diagnostics))
				}

				api.mu.Lock()
				disassocIdx, nicDeleteIdx, assocIdx := -1, -1, -1
				for i, req := range api.requests {
					if req.Method == http.MethodPost && strings.HasSuffix(req.Path, "/floatingips/"+testFIPID1+"/disassociate") && disassocIdx == -1 {
						disassocIdx = i
					}
					if req.Method == http.MethodDelete && strings.HasSuffix(req.Path, "/nics/"+nic2ID) && nicDeleteIdx == -1 {
						nicDeleteIdx = i
					}
					if req.Method == http.MethodPost && strings.HasSuffix(req.Path, "/nics/"+nic3ID+"/floatingip") && assocIdx == -1 {
						assocIdx = i
					}
				}
				api.mu.Unlock()

				if disassocIdx == -1 || nicDeleteIdx == -1 || assocIdx == -1 {
					t.Fatalf("expected disassociate (%d), nicB delete (%d), and nicC associate (%d)", disassocIdx, nicDeleteIdx, assocIdx)
				}
				if !(disassocIdx < nicDeleteIdx && nicDeleteIdx < assocIdx) {
					t.Fatalf("expected strict ordering disassociate (%d) < nicB delete (%d) < nicC associate (%d)", disassocIdx, nicDeleteIdx, assocIdx)
				}
				if got := api.countRequests(http.MethodPost, "/floatingips/"+testFIPID1+"/disassociate"); got != 1 {
					t.Fatalf("expected exactly 1 disassociate call, got %d", got)
				}
				gotPriv := decodeProtoPendingFIPs(t, resp.Private)
				wantPriv := map[string][]string{testNetworkID3: {testFIPID1}}
				if !reflect.DeepEqual(gotPriv, wantPriv) {
					t.Fatalf("pending_inline_fip_ids = %#v, want %#v", gotPriv, wantPriv)
				}
			})
		})

		t.Run("pre-NIC-delete retains private candidate when disassociation succeeds but NIC delete fails", func(t *testing.T) {
			api := newMockVPSAPI(t)
			srvID, nic1ID, _ := setupTwoNICServer(api)
			api.mu.Lock()
			fip := &floatingipmodels.FloatingIP{
				ID: testFIPID1, UUID: testFIPID1, Address: "203.0.113.21", DeviceType: "server", DeviceID: srvID, PortID: nic1ID, Status: floatingipmodels.FloatingIPStatusActive,
			}
			api.floatingIPs[testFIPID1] = fip
			fipCopy := *fip
			api.serverNICs[srvID][0].FloatingIP = &fipCopy
			api.mu.Unlock()

			api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
				if r.Method == http.MethodDelete && strings.HasSuffix(r.URL.Path, "/nics/"+nic1ID) {
					writeVPSError(w, http.StatusForbidden, 0, "nic delete denied")
					return true
				}
				return false
			})

			srv := newConfiguredProtoServer(t, api.server.URL)
			priorState := makeTwoNICPriorState(t, srvID, strPtr(testFIPID1), nil)
			priorPriv := makePendingPriv(t, map[string][]string{testNetworkID: {testFIPID1}})
			planSpec := protoServerSpec{
				ID:             strPtr(srvID),
				Name:           "update-vm",
				Status:         strPtr("ACTIVE"),
				CreatedAt:      strPtr("2026-01-01T00:00:00Z"),
				IPAddresses:    []string{"10.0.0.11"},
				WaitForActive:  true,
				WaitForDeleted: true,
				Attachments: []protoAttachmentSpec{
					{NetworkID: testNetworkID2, IPAddress: strPtr("10.0.0.11"), Primary: boolPtr(true), SGIDs: []string{testSGID}},
				},
			}

			resp := protoUpdateServer(t, srv, priorState, planSpec, priorPriv)
			if !hasErrorDiag(resp.Diagnostics) {
				t.Fatal("expected Update Error when NIC delete fails after disassociation")
			}
			if got := api.countRequests(http.MethodPost, "/floatingips/"+testFIPID1+"/disassociate"); got != 1 {
				t.Fatalf("expected disassociate called once before NIC delete, got %d", got)
			}
			gotPriv := decodeProtoPendingFIPs(t, resp.Private)
			wantPriv := map[string][]string{testNetworkID: {testFIPID1}}
			if !reflect.DeepEqual(gotPriv, wantPriv) {
				t.Fatalf("expected candidate retained in private state when NIC delete fails: got %#v, want %#v", gotPriv, wantPriv)
			}
		})

		t.Run("deleting stale NIC A before live NIC B fails preserves B candidate in private state", func(t *testing.T) {
			for _, tc := range []struct {
				name           string
				seedBInPrivate bool
				showNICBFIP    bool
			}{
				{name: "both A and B candidates with visible NIC B FIP", seedBInPrivate: true, showNICBFIP: true},
				{name: "A-only candidate with PortID-only confirmation on hidden NIC B", seedBInPrivate: false, showNICBFIP: false},
			} {
				t.Run(tc.name, func(t *testing.T) {
					api := newMockVPSAPI(t)
					srvID, nic1ID, nic2ID := setupTwoNICServer(api)
					api.mu.Lock()
					nic3ID := api.nextUUID('b')
					api.serverNICs[srvID] = append(api.serverNICs[srvID], &servermodels.ServerNIC{
						ID:        nic3ID,
						NetworkID: testNetworkID3,
						Addresses: []string{"10.0.0.12"},
						SGIDs:     []string{testSGID},
					})
					api.servers[srvID].PrivateIPs = append(api.servers[srvID].PrivateIPs, "10.0.0.12")
					fip := &floatingipmodels.FloatingIP{
						ID: testFIPID1, UUID: testFIPID1, Address: "203.0.113.21", DeviceType: "server", DeviceID: srvID, PortID: nic2ID, Status: floatingipmodels.FloatingIPStatusActive,
					}
					api.floatingIPs[testFIPID1] = fip
					if tc.showNICBFIP {
						fipCopy := *fip
						api.serverNICs[srvID][1].FloatingIP = &fipCopy
					}
					api.mu.Unlock()

					api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
						if r.Method == http.MethodDelete && strings.HasSuffix(r.URL.Path, "/nics/"+nic2ID) {
							writeVPSError(w, http.StatusForbidden, 0, "nic B delete failed")
							return true
						}
						return false
					})

					srv := newConfiguredProtoServer(t, api.server.URL)
					var stateBFIPID, stateBFIPAddr *string
					if tc.showNICBFIP {
						stateBFIPID = strPtr(testFIPID1)
						stateBFIPAddr = strPtr("203.0.113.21")
					}
					priorStateVal := makeProtoServerValue(protoServerSpec{
						ID:             strPtr(srvID),
						Name:           "update-vm",
						Status:         strPtr("ACTIVE"),
						CreatedAt:      strPtr("2026-01-01T00:00:00Z"),
						IPAddresses:    []string{"10.0.0.10", "10.0.0.11", "10.0.0.12"},
						WaitForActive:  true,
						WaitForDeleted: true,
						Attachments: []protoAttachmentSpec{
							{NetworkID: testNetworkID, IPAddress: strPtr("10.0.0.10"), Primary: boolPtr(true), SGIDs: []string{testSGID}},
							{NetworkID: testNetworkID2, IPAddress: strPtr("10.0.0.11"), Primary: boolPtr(false), SGIDs: []string{testSGID}, FloatingIPID: stateBFIPID, FloatingIP: stateBFIPAddr},
							{NetworkID: testNetworkID3, IPAddress: strPtr("10.0.0.12"), Primary: boolPtr(false), SGIDs: []string{testSGID}},
						},
					})
					priorState := makeDynamicValue(t, protoServerType, priorStateVal)
					privMap := map[string][]string{testNetworkID: {testFIPID1}}
					if tc.seedBInPrivate {
						privMap[testNetworkID2] = []string{testFIPID1}
					}
					priorPriv := makePendingPriv(t, privMap)
					planSpec := protoServerSpec{
						ID:             strPtr(srvID),
						Name:           "update-vm",
						Status:         strPtr("ACTIVE"),
						CreatedAt:      strPtr("2026-01-01T00:00:00Z"),
						IPAddresses:    []string{"10.0.0.12"},
						WaitForActive:  true,
						WaitForDeleted: true,
						Attachments: []protoAttachmentSpec{
							{NetworkID: testNetworkID3, IPAddress: strPtr("10.0.0.12"), Primary: boolPtr(true), SGIDs: []string{testSGID}},
						},
					}

					resp := protoUpdateServer(t, srv, priorState, planSpec, priorPriv)
					if !hasErrorDiag(resp.Diagnostics) {
						t.Fatal("expected Update Error when NIC B delete fails")
					}
					if got := api.countRequests(http.MethodDelete, "/nics/"+nic1ID); got != 1 {
						t.Fatalf("expected NIC A (%s) deleted once, got %d", nic1ID, got)
					}
					if got := api.countRequests(http.MethodDelete, "/nics/"+nic2ID); got != 1 {
						t.Fatalf("expected NIC B (%s) delete attempted once, got %d", nic2ID, got)
					}
					// Stale A was removed after A's delete succeeded, while B's candidate MUST survive because B's delete failed!
					gotPriv := decodeProtoPendingFIPs(t, resp.Private)
					wantPriv := map[string][]string{testNetworkID2: {testFIPID1}}
					if !reflect.DeepEqual(gotPriv, wantPriv) {
						t.Fatalf("expected B candidate preserved after A deleted and B failed: got %#v, want %#v", gotPriv, wantPriv)
					}
				})
			}
		})

		t.Run("FIP discovered only via NIC list during pre-delete cleanup is persisted before failed disassociation and cleaned up on delayed Delete", func(t *testing.T) {
			api := newMockVPSAPI(t)
			srvID, nic1ID, _ := setupTwoNICServer(api)
			api.mu.Lock()
			fip := &floatingipmodels.FloatingIP{
				ID: testFIPID1, UUID: testFIPID1, Address: "203.0.113.21", DeviceType: "server", DeviceID: srvID, PortID: nic1ID, Status: floatingipmodels.FloatingIPStatusActive,
			}
			api.floatingIPs[testFIPID1] = fip
			fipCopy := *fip
			api.serverNICs[srvID][0].FloatingIP = &fipCopy
			api.mu.Unlock()

			api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
				if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/floatingips/"+testFIPID1+"/disassociate") {
					writeVPSError(w, http.StatusForbidden, 0, "disassociate failed")
					return true
				}
				return false
			})

			srv := newConfiguredProtoServer(t, api.server.URL)
			// Prior public state has null FIP and prior private state is empty: fip1 is ONLY discoverable via NICs().List().
			priorState := makeTwoNICPriorState(t, srvID, nil, nil)
			planSpec := protoServerSpec{
				ID:             strPtr(srvID),
				Name:           "update-vm",
				Status:         strPtr("ACTIVE"),
				CreatedAt:      strPtr("2026-01-01T00:00:00Z"),
				IPAddresses:    []string{"10.0.0.11"},
				WaitForActive:  true,
				WaitForDeleted: true,
				Attachments: []protoAttachmentSpec{
					{NetworkID: testNetworkID2, IPAddress: strPtr("10.0.0.11"), Primary: boolPtr(true), SGIDs: []string{testSGID}},
				},
			}

			updResp := protoUpdateServer(t, srv, priorState, planSpec, nil)
			if !hasErrorDiag(updResp.Diagnostics) {
				t.Fatal("expected Update Error on injected disassociate failure")
			}
			gotPriv := decodeProtoPendingFIPs(t, updResp.Private)
			wantPriv := map[string][]string{testNetworkID: {testFIPID1}}
			if !reflect.DeepEqual(gotPriv, wantPriv) {
				t.Fatalf("expected NIC-discovered FIP persisted in private state before disassociation failure: got %#v, want %#v", gotPriv, wantPriv)
			}

			// Clear failure override, simulate delayed visibility (NIC FloatingIP == nil), and verify Delete disassociates fip1.
			api.setOverride(nil)
			api.resetRequests()
			api.mu.Lock()
			api.serverNICs[srvID][0].FloatingIP = nil
			api.mu.Unlock()

			delResp := protoDeleteServer(t, srv, updResp.NewState, updResp.Private)
			if hasErrorDiag(delResp.Diagnostics) {
				t.Fatalf("Delete after NIC-discovered cleanup failure error: %s", diagText(delResp.Diagnostics))
			}
			if got := api.countRequests(http.MethodPost, "/floatingips/"+testFIPID1+"/disassociate"); got != 1 {
				t.Fatalf("expected delayed-visibility Delete to disassociate NIC-discovered fip1 once, got %d", got)
			}
		})

		t.Run("transiently missing NIC slated for deletion that reappears in final NIC list fails with Update Error and retains candidate", func(t *testing.T) {
			api := newMockVPSAPI(t)
			srvID, nic1ID, _ := setupTwoNICServer(api)
			api.mu.Lock()
			api.floatingIPs[testFIPID1] = &floatingipmodels.FloatingIP{
				ID: testFIPID1, UUID: testFIPID1, Address: "203.0.113.21", DeviceType: "server", DeviceID: srvID, PortID: nic1ID, Status: floatingipmodels.FloatingIPStatusActive,
			}
			api.mu.Unlock()

			var nicListCalls atomic.Int32
			api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
				if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/servers/"+srvID+"/nics") {
					if nicListCalls.Add(1) == 1 {
						// First NIC list transiently omits NIC A (testNetworkID), returning only NIC B.
						api.mu.Lock()
						onlyB := []*servermodels.ServerNIC{api.serverNICs[srvID][1]}
						api.mu.Unlock()
						writeJSON(w, http.StatusOK, servermodels.ServerNICsListResponse{NICs: onlyB})
						return true
					}
					// Final NIC list returns BOTH NIC A and NIC B (NIC A reappeared, still attached!).
				}
				return false
			})

			srv := newConfiguredProtoServer(t, api.server.URL)
			priorState := makeTwoNICPriorState(t, srvID, nil, nil)
			priorPriv := makePendingPriv(t, map[string][]string{testNetworkID: {testFIPID1}})
			planSpec := protoServerSpec{
				ID:             strPtr(srvID),
				Name:           "update-vm",
				Status:         strPtr("ACTIVE"),
				CreatedAt:      strPtr("2026-01-01T00:00:00Z"),
				IPAddresses:    []string{"10.0.0.11"},
				WaitForActive:  true,
				WaitForDeleted: true,
				Attachments: []protoAttachmentSpec{
					{NetworkID: testNetworkID2, IPAddress: strPtr("10.0.0.11"), Primary: boolPtr(true), SGIDs: []string{testSGID}},
				},
			}

			resp := protoUpdateServer(t, srv, priorState, planSpec, priorPriv)
			if !hasErrorDiag(resp.Diagnostics) {
				t.Fatal("expected Update Error when transiently missing deleted NIC reappears in final NIC list")
			}
			if !strings.Contains(diagText(resp.Diagnostics), "still attached") {
				t.Fatalf("expected still-attached diagnostic, got: %s", diagText(resp.Diagnostics))
			}
			// Candidate for net1 must NOT have been cleared before NIC removal was confirmed.
			gotPriv := decodeProtoPendingFIPs(t, resp.Private)
			wantPriv := map[string][]string{testNetworkID: {testFIPID1}}
			if !reflect.DeepEqual(gotPriv, wantPriv) {
				t.Fatalf("expected candidate preserved when deleted NIC reappeared: got %#v, want %#v", gotPriv, wantPriv)
			}
		})

		t.Run("missing deleted NIC A moving FIP to surviving NIC B preserves destination candidate across deferred cleanup and delayed Delete", func(t *testing.T) {
			api := newMockVPSAPI(t)
			srvID, _, nic2ID := setupTwoNICServer(api)
			api.mu.Lock()
			// NIC A is already absent from VPS NIC list and fip1 is detached, ready to move onto surviving NIC B.
			api.serverNICs[srvID] = api.serverNICs[srvID][1:]
			api.floatingIPs[testFIPID1] = &floatingipmodels.FloatingIP{
				ID: testFIPID1, UUID: testFIPID1, Address: "203.0.113.21", Status: floatingipmodels.FloatingIPStatusDown,
			}
			api.mu.Unlock()

			srv := newConfiguredProtoServer(t, api.server.URL)
			priorState := makeTwoNICPriorState(t, srvID, nil, nil)
			priorPriv := makePendingPriv(t, map[string][]string{testNetworkID: {testFIPID1}})
			planSpec := protoServerSpec{
				ID:             strPtr(srvID),
				Name:           "update-vm",
				Status:         strPtr("ACTIVE"),
				CreatedAt:      strPtr("2026-01-01T00:00:00Z"),
				IPAddresses:    []string{"10.0.0.11", "203.0.113.21"},
				WaitForActive:  true,
				WaitForDeleted: true,
				Attachments: []protoAttachmentSpec{
					{NetworkID: testNetworkID2, IPAddress: strPtr("10.0.0.11"), Primary: boolPtr(true), SGIDs: []string{testSGID}, FloatingIPID: strPtr(testFIPID1)},
				},
			}

			updResp := protoUpdateServer(t, srv, priorState, planSpec, priorPriv)
			if hasErrorDiag(updResp.Diagnostics) {
				t.Fatalf("unexpected Update error: %s", diagText(updResp.Diagnostics))
			}
			if got := api.countRequests(http.MethodPost, "/nics/"+nic2ID+"/floatingip"); got != 1 {
				t.Fatalf("expected 1 associate onto surviving NIC B (%s), got %d", nic2ID, got)
			}
			gotPriv := decodeProtoPendingFIPs(t, updResp.Private)
			wantPriv := map[string][]string{testNetworkID2: {testFIPID1}}
			if !reflect.DeepEqual(gotPriv, wantPriv) {
				t.Fatalf("expected destination candidate preserved after deferred cleanup of missing NIC A: got %#v, want %#v", gotPriv, wantPriv)
			}

			// Simulate delayed visibility on subsequent Read + Delete (NIC FloatingIP == nil):
			// Delete must still disassociate fip1 via the surviving private candidate.
			api.resetRequests()
			api.mu.Lock()
			for _, nic := range api.serverNICs[srvID] {
				nic.FloatingIP = nil
			}
			api.mu.Unlock()

			readResp := protoReadServer(t, srv, updResp.NewState, updResp.Private)
			if hasErrorDiag(readResp.Diagnostics) {
				t.Fatalf("ReadResource error: %s", diagText(readResp.Diagnostics))
			}
			delResp := protoDeleteServer(t, srv, readResp.NewState, readResp.Private)
			if hasErrorDiag(delResp.Diagnostics) {
				t.Fatalf("Delete error: %s", diagText(delResp.Diagnostics))
			}
			if got := api.countRequests(http.MethodPost, "/floatingips/"+testFIPID1+"/disassociate"); got != 1 {
				t.Fatalf("expected delayed-visibility Delete to disassociate fip1 once, got %d", got)
			}
		})

		t.Run("missing deleted NIC A holding only private candidate while live on hidden NIC B moves cleanly from B to C", func(t *testing.T) {
			for _, aReappears := range []bool{false, true} {
				subName := "A stays absent"
				if aReappears {
					subName = "A reappears in final NIC list and retains A candidate on error"
				}
				t.Run(subName, func(t *testing.T) {
					api := newMockVPSAPI(t)
					srvID, _, nic2ID := setupTwoNICServer(api)
					api.mu.Lock()
					nic3ID := api.nextUUID('b')
					api.serverNICs[srvID] = append(api.serverNICs[srvID], &servermodels.ServerNIC{
						ID:        nic3ID,
						NetworkID: testNetworkID3,
						Addresses: []string{"10.0.0.12"},
						SGIDs:     []string{testSGID},
					})
					nicA := api.serverNICs[srvID][0]
					// NIC A is absent from initial VPS NIC list; NIC B hides FloatingIP (nil) while PortID confirms NIC B.
					api.serverNICs[srvID] = api.serverNICs[srvID][1:]
					api.servers[srvID].PrivateIPs = []string{"10.0.0.11", "10.0.0.12"}
					api.floatingIPs[testFIPID1] = &floatingipmodels.FloatingIP{
						ID: testFIPID1, UUID: testFIPID1, Address: "203.0.113.21", DeviceType: "server", DeviceID: srvID, PortID: nic2ID, Status: floatingipmodels.FloatingIPStatusActive,
					}
					api.mu.Unlock()

					if aReappears {
						var assocDone atomic.Bool
						api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
							if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/nics/"+nic3ID+"/floatingip") {
								assocDone.Store(true)
								return false
							}
							if assocDone.Load() && r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/servers/"+srvID+"/nics") {
								api.mu.Lock()
								withA := append([]*servermodels.ServerNIC{nicA}, api.serverNICs[srvID]...)
								api.mu.Unlock()
								writeJSON(w, http.StatusOK, servermodels.ServerNICsListResponse{NICs: withA})
								return true
							}
							return false
						})
					}

					srv := newConfiguredProtoServer(t, api.server.URL)
					priorStateVal := makeProtoServerValue(protoServerSpec{
						ID:             strPtr(srvID),
						Name:           "update-vm",
						Status:         strPtr("ACTIVE"),
						CreatedAt:      strPtr("2026-01-01T00:00:00Z"),
						IPAddresses:    []string{"10.0.0.10", "10.0.0.11", "10.0.0.12"},
						WaitForActive:  true,
						WaitForDeleted: true,
						Attachments: []protoAttachmentSpec{
							{NetworkID: testNetworkID, IPAddress: strPtr("10.0.0.10"), Primary: boolPtr(true), SGIDs: []string{testSGID}},
							{NetworkID: testNetworkID2, IPAddress: strPtr("10.0.0.11"), Primary: boolPtr(false), SGIDs: []string{testSGID}},
							{NetworkID: testNetworkID3, IPAddress: strPtr("10.0.0.12"), Primary: boolPtr(false), SGIDs: []string{testSGID}},
						},
					})
					priorState := makeDynamicValue(t, protoServerType, priorStateVal)
					// Private state holds ONLY missing deleted A -> fip1; public state on B is null.
					priorPriv := makePendingPriv(t, map[string][]string{testNetworkID: {testFIPID1}})
					planSpec := protoServerSpec{
						ID:             strPtr(srvID),
						Name:           "update-vm",
						Status:         strPtr("ACTIVE"),
						CreatedAt:      strPtr("2026-01-01T00:00:00Z"),
						IPAddresses:    []string{"10.0.0.11", "10.0.0.12", "203.0.113.21"},
						WaitForActive:  true,
						WaitForDeleted: true,
						Attachments: []protoAttachmentSpec{
							{NetworkID: testNetworkID2, IPAddress: strPtr("10.0.0.11"), Primary: boolPtr(true), SGIDs: []string{testSGID}},
							{NetworkID: testNetworkID3, IPAddress: strPtr("10.0.0.12"), Primary: boolPtr(false), SGIDs: []string{testSGID}, FloatingIPID: strPtr(testFIPID1)},
						},
					}

					resp := protoUpdateServer(t, srv, priorState, planSpec, priorPriv)
					if got := api.countRequests(http.MethodPost, "/floatingips/"+testFIPID1+"/disassociate"); got != 1 {
						t.Fatalf("expected 1 disassociate (from B), got %d", got)
					}
					if got := api.countRequests(http.MethodPost, "/nics/"+nic3ID+"/floatingip"); got != 1 {
						t.Fatalf("expected 1 associate onto C (%s), got %d", nic3ID, got)
					}

					gotPriv := decodeProtoPendingFIPs(t, resp.Private)
					if aReappears {
						if !hasErrorDiag(resp.Diagnostics) {
							t.Fatal("expected Update Error when missing deleted NIC A reappears in final NIC list")
						}
						wantPriv := map[string][]string{
							testNetworkID:  {testFIPID1},
							testNetworkID3: {testFIPID1},
						}
						if !reflect.DeepEqual(gotPriv, wantPriv) {
							t.Fatalf("expected A and C candidates retained when A reappeared: got %#v, want %#v", gotPriv, wantPriv)
						}
					} else {
						if hasErrorDiag(resp.Diagnostics) {
							t.Fatalf("unexpected Update error when A stays absent and live B moves to C: %s", diagText(resp.Diagnostics))
						}
						wantPriv := map[string][]string{testNetworkID3: {testFIPID1}}
						if !reflect.DeepEqual(gotPriv, wantPriv) {
							t.Fatalf("pending_inline_fip_ids = %#v, want %#v", gotPriv, wantPriv)
						}
					}
				})
			}
		})

		t.Run("deleting visible NIC A sorting before missing NIC B preserves B candidate when B reappears", func(t *testing.T) {
			api := newMockVPSAPI(t)
			srvID, nic1ID, _ := setupTwoNICServer(api)
			api.mu.Lock()
			nic3ID := api.nextUUID('b')
			api.serverNICs[srvID] = append(api.serverNICs[srvID], &servermodels.ServerNIC{
				ID:        nic3ID,
				NetworkID: testNetworkID3,
				Addresses: []string{"10.0.0.12"},
				SGIDs:     []string{testSGID},
			})
			api.servers[srvID].PrivateIPs = append(api.servers[srvID].PrivateIPs, "10.0.0.12")
			fip := &floatingipmodels.FloatingIP{
				ID: testFIPID1, UUID: testFIPID1, Address: "203.0.113.21", DeviceType: "server", DeviceID: srvID, PortID: nic1ID, Status: floatingipmodels.FloatingIPStatusActive,
			}
			api.floatingIPs[testFIPID1] = fip
			fipCopy := *fip
			api.serverNICs[srvID][0].FloatingIP = &fipCopy
			api.mu.Unlock()

			var nicListCalls atomic.Int32
			api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
				if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/servers/"+srvID+"/nics") {
					if nicListCalls.Add(1) == 1 {
						// Initial NIC list returns visible NIC A (sorts first) and surviving NIC C, transiently omitting NIC B (sorts second).
						api.mu.Lock()
						withoutB := []*servermodels.ServerNIC{api.serverNICs[srvID][0], api.serverNICs[srvID][2]}
						api.mu.Unlock()
						writeJSON(w, http.StatusOK, servermodels.ServerNICsListResponse{NICs: withoutB})
						return true
					}
					// Final NIC list returns NIC B (reappeared!) and NIC C (NIC A was deleted).
				}
				return false
			})

			srv := newConfiguredProtoServer(t, api.server.URL)
			priorStateVal := makeProtoServerValue(protoServerSpec{
				ID:             strPtr(srvID),
				Name:           "update-vm",
				Status:         strPtr("ACTIVE"),
				CreatedAt:      strPtr("2026-01-01T00:00:00Z"),
				IPAddresses:    []string{"10.0.0.10", "10.0.0.11", "10.0.0.12"},
				WaitForActive:  true,
				WaitForDeleted: true,
				Attachments: []protoAttachmentSpec{
					{NetworkID: testNetworkID, IPAddress: strPtr("10.0.0.10"), Primary: boolPtr(true), SGIDs: []string{testSGID}, FloatingIPID: strPtr(testFIPID1), FloatingIP: strPtr("203.0.113.21")},
					{NetworkID: testNetworkID2, IPAddress: strPtr("10.0.0.11"), Primary: boolPtr(false), SGIDs: []string{testSGID}},
					{NetworkID: testNetworkID3, IPAddress: strPtr("10.0.0.12"), Primary: boolPtr(false), SGIDs: []string{testSGID}},
				},
			})
			priorState := makeDynamicValue(t, protoServerType, priorStateVal)
			// Both NIC A (visible, sorts first) and NIC B (missing, sorts second) hold candidates for fip1; plan deletes BOTH A and B.
			priorPriv := makePendingPriv(t, map[string][]string{
				testNetworkID:  {testFIPID1},
				testNetworkID2: {testFIPID1},
			})
			planSpec := protoServerSpec{
				ID:             strPtr(srvID),
				Name:           "update-vm",
				Status:         strPtr("ACTIVE"),
				CreatedAt:      strPtr("2026-01-01T00:00:00Z"),
				IPAddresses:    []string{"10.0.0.12"},
				WaitForActive:  true,
				WaitForDeleted: true,
				Attachments: []protoAttachmentSpec{
					{NetworkID: testNetworkID3, IPAddress: strPtr("10.0.0.12"), Primary: boolPtr(true), SGIDs: []string{testSGID}},
				},
			}

			resp := protoUpdateServer(t, srv, priorState, planSpec, priorPriv)
			if !hasErrorDiag(resp.Diagnostics) {
				t.Fatal("expected Update Error when missing NIC B reappears in final NIC list")
			}
			if got := api.countRequests(http.MethodDelete, "/nics/"+nic1ID); got != 1 {
				t.Fatalf("expected visible NIC A (%s) deleted once, got %d", nic1ID, got)
			}
			// Deleting NIC A (which sorted first) must NOT have cleared missing NIC B's candidate!
			gotPriv := decodeProtoPendingFIPs(t, resp.Private)
			wantPriv := map[string][]string{testNetworkID2: {testFIPID1}}
			if !reflect.DeepEqual(gotPriv, wantPriv) {
				t.Fatalf("expected missing NIC B candidate preserved when B reappears: got %#v, want %#v", gotPriv, wantPriv)
			}
		})

		t.Run("stable NIC-only confirmation with empty PortID succeeds on valid move and rejects when NIC state becomes ambiguous", func(t *testing.T) {
			t.Run("stable NIC-only confirmation moves A->B", func(t *testing.T) {
				api := newMockVPSAPI(t)
				srvID, _, nic2ID := setupTwoNICServer(api)
				api.mu.Lock()
				fip := &floatingipmodels.FloatingIP{
					ID: testFIPID1, UUID: testFIPID1, Address: "203.0.113.21", DeviceType: "server", DeviceID: srvID, PortID: "", Status: floatingipmodels.FloatingIPStatusActive,
				}
				api.floatingIPs[testFIPID1] = fip
				fipCopy := *fip
				api.serverNICs[srvID][0].FloatingIP = &fipCopy
				api.mu.Unlock()

				srv := newConfiguredProtoServer(t, api.server.URL)
				priorState := makeTwoNICPriorState(t, srvID, strPtr(testFIPID1), nil)
				priorPriv := makePendingPriv(t, map[string][]string{testNetworkID: {testFIPID1}})
				planSpec := protoServerSpec{
					ID:             strPtr(srvID),
					Name:           "update-vm",
					Status:         strPtr("ACTIVE"),
					CreatedAt:      strPtr("2026-01-01T00:00:00Z"),
					IPAddresses:    []string{"10.0.0.10", "10.0.0.11"},
					WaitForActive:  true,
					WaitForDeleted: true,
					Attachments: []protoAttachmentSpec{
						{NetworkID: testNetworkID, IPAddress: strPtr("10.0.0.10"), Primary: boolPtr(true), SGIDs: []string{testSGID}},
						{NetworkID: testNetworkID2, IPAddress: strPtr("10.0.0.11"), Primary: boolPtr(false), SGIDs: []string{testSGID}, FloatingIPID: strPtr(testFIPID1)},
					},
				}

				resp := protoUpdateServer(t, srv, priorState, planSpec, priorPriv)
				if hasErrorDiag(resp.Diagnostics) {
					t.Fatalf("expected stable NIC-only confirmation with empty PortID to succeed, got: %s", diagText(resp.Diagnostics))
				}
				if got := api.countRequests(http.MethodPost, "/floatingips/"+testFIPID1+"/disassociate"); got != 1 {
					t.Fatalf("expected 1 disassociate call, got %d", got)
				}
				if got := api.countRequests(http.MethodPost, "/nics/"+nic2ID+"/floatingip"); got != 1 {
					t.Fatalf("expected 1 associate onto NIC B (%s), got %d", nic2ID, got)
				}
				gotPriv := decodeProtoPendingFIPs(t, resp.Private)
				wantPriv := map[string][]string{testNetworkID2: {testFIPID1}}
				if !reflect.DeepEqual(gotPriv, wantPriv) {
					t.Fatalf("pending_inline_fip_ids = %#v, want %#v", gotPriv, wantPriv)
				}
			})

			t.Run("empty PortID with NIC moved to destination before final check refuses disassociation", func(t *testing.T) {
				api := newMockVPSAPI(t)
				srvID, _, _ := setupTwoNICServer(api)
				api.mu.Lock()
				fip := &floatingipmodels.FloatingIP{
					ID: testFIPID1, UUID: testFIPID1, Address: "203.0.113.21", DeviceType: "server", DeviceID: srvID, PortID: "", Status: floatingipmodels.FloatingIPStatusActive,
				}
				api.floatingIPs[testFIPID1] = fip
				fipCopy := *fip
				api.serverNICs[srvID][0].FloatingIP = &fipCopy
				api.mu.Unlock()

				var nicListCalls atomic.Int32
				api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
					if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/servers/"+srvID+"/nics") {
						if nicListCalls.Add(1) >= 2 {
							// On the fresh NIC check immediately before disassociation, FIP moved to NIC B.
							api.mu.Lock()
							api.serverNICs[srvID][0].FloatingIP = nil
							moved := *api.floatingIPs[testFIPID1]
							api.serverNICs[srvID][1].FloatingIP = &moved
							api.mu.Unlock()
						}
					}
					return false
				})

				srv := newConfiguredProtoServer(t, api.server.URL)
				priorState := makeTwoNICPriorState(t, srvID, strPtr(testFIPID1), nil)
				priorPriv := makePendingPriv(t, map[string][]string{testNetworkID: {testFIPID1}})
				planSpec := protoServerSpec{
					ID:             strPtr(srvID),
					Name:           "update-vm",
					Status:         strPtr("ACTIVE"),
					CreatedAt:      strPtr("2026-01-01T00:00:00Z"),
					IPAddresses:    []string{"10.0.0.10", "10.0.0.11"},
					WaitForActive:  true,
					WaitForDeleted: true,
					Attachments: []protoAttachmentSpec{
						{NetworkID: testNetworkID, IPAddress: strPtr("10.0.0.10"), Primary: boolPtr(true), SGIDs: []string{testSGID}},
						{NetworkID: testNetworkID2, IPAddress: strPtr("10.0.0.11"), Primary: boolPtr(false), SGIDs: []string{testSGID}, FloatingIPID: strPtr(testFIPID1)},
					},
				}

				resp := protoUpdateServer(t, srv, priorState, planSpec, priorPriv)
				if !hasErrorDiag(resp.Diagnostics) {
					t.Fatal("expected refusal error when empty-PortID FIP moved on fresh NIC check")
				}
				if got := api.countRequests(http.MethodPost, "/floatingips/"+testFIPID1+"/disassociate"); got != 0 {
					t.Fatalf("expected 0 disassociate calls, got %d", got)
				}
			})
		})

		t.Run("cleanup disassociation lookup returning empty {} or mismatched ID returns error without clearing candidate or disassociating", func(t *testing.T) {
			for _, tc := range []struct {
				name    string
				payload func(srvID string) any
			}{
				{
					name: "empty JSON {}",
					payload: func(_ string) any {
						return map[string]any{}
					},
				},
				{
					name: "mismatched FIP ID claiming target server ownership",
					payload: func(srvID string) any {
						return &floatingipmodels.FloatingIP{
							ID:         testFIPID2,
							UUID:       testFIPID2,
							Address:    "203.0.113.99",
							DeviceType: "server",
							DeviceID:   srvID,
							Status:     floatingipmodels.FloatingIPStatusActive,
						}
					},
				},
			} {
				t.Run(tc.name, func(t *testing.T) {
					api := newMockVPSAPI(t)
					srvID, _, _ := setupTwoNICServer(api)
					api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
						if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/floatingips/"+testFIPID1) {
							writeJSON(w, http.StatusOK, tc.payload(srvID))
							return true
						}
						return false
					})

					srv := newConfiguredProtoServer(t, api.server.URL)
					priorState := makeTwoNICPriorState(t, srvID, nil, nil)
					priorPriv := makePendingPriv(t, map[string][]string{testNetworkID: {testFIPID1}})
					planSpec := protoServerSpec{
						ID:             strPtr(srvID),
						Name:           "update-vm-renamed",
						Status:         strPtr("ACTIVE"),
						CreatedAt:      strPtr("2026-01-01T00:00:00Z"),
						IPAddresses:    []string{"10.0.0.10", "10.0.0.11"},
						WaitForActive:  true,
						WaitForDeleted: true,
						Attachments: []protoAttachmentSpec{
							{NetworkID: testNetworkID, IPAddress: strPtr("10.0.0.10"), Primary: boolPtr(true), SGIDs: []string{testSGID}},
							{NetworkID: testNetworkID2, IPAddress: strPtr("10.0.0.11"), Primary: boolPtr(false), SGIDs: []string{testSGID}},
						},
					}

					resp := protoUpdateServer(t, srv, priorState, planSpec, priorPriv)
					if !hasErrorDiag(resp.Diagnostics) {
						t.Fatalf("expected Update Error for cleanup %s", tc.name)
					}
					if got := api.countRequests(http.MethodPost, "/floatingips/"+testFIPID1+"/disassociate"); got != 0 {
						t.Fatalf("expected 0 disassociate calls on %s, got %d", tc.name, got)
					}
					// Candidate MUST NOT be cleared from private state on malformed lookup response.
					gotPriv := decodeProtoPendingFIPs(t, resp.Private)
					wantPriv := map[string][]string{testNetworkID: {testFIPID1}}
					if !reflect.DeepEqual(gotPriv, wantPriv) {
						t.Fatalf("expected candidate preserved on %s: got %#v, want %#v", tc.name, gotPriv, wantPriv)
					}
				})
			}
		})
	})

	t.Run("U4 partial association, post-association refresh, and NIC-list failures retain prior public state, default SGs, unrelated FIPs, and newly attempted FIPs", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			mode string // "partial_assoc", "post_assoc_get_503", "post_assoc_get_empty", "post_assoc_nics_503"
		}{
			{name: "partial multi-NIC association failure", mode: "partial_assoc"},
			{name: "post-association Servers.Get 503 failure", mode: "post_assoc_get_503"},
			{name: "post-association Servers.Get empty {} failure", mode: "post_assoc_get_empty"},
			{name: "post-association NICs.List 503 failure", mode: "post_assoc_nics_503"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				api := newMockVPSAPI(t)
				srvID, _, _ := setupTwoNICServer(api)
				api.mu.Lock()
				nic3ID := api.nextUUID('b')
				fip3 := &floatingipmodels.FloatingIP{
					ID: testFIPID3, UUID: testFIPID3, Address: "203.0.113.23", DeviceType: "server", DeviceID: srvID, PortID: nic3ID, Status: floatingipmodels.FloatingIPStatusActive,
				}
				fip3Copy := *fip3
				api.serverNICs[srvID] = append(api.serverNICs[srvID], &servermodels.ServerNIC{
					ID:         nic3ID,
					NetworkID:  testNetworkID3,
					Addresses:  []string{"10.0.0.12"},
					SGIDs:      []string{testSGID},
					FloatingIP: &fip3Copy,
				})
				api.servers[srvID].PrivateIPs = append(api.servers[srvID].PrivateIPs, "10.0.0.12")
				api.floatingIPs[testFIPID1] = &floatingipmodels.FloatingIP{
					ID: testFIPID1, UUID: testFIPID1, Address: "203.0.113.21", Status: floatingipmodels.FloatingIPStatusDown,
				}
				api.floatingIPs[testFIPID2] = &floatingipmodels.FloatingIP{
					ID: testFIPID2, UUID: testFIPID2, Address: "203.0.113.22", Status: floatingipmodels.FloatingIPStatusDown,
				}
				api.floatingIPs[testFIPID3] = fip3
				api.mu.Unlock()

				var assocCount atomic.Int32
				var postAssoc atomic.Bool
				api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
					if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/floatingip") {
						c := assocCount.Add(1)
						if tc.mode == "partial_assoc" && c == 2 {
							writeVPSError(w, http.StatusConflict, 15000009, "second fip failed")
							return true
						}
						postAssoc.Store(true)
						return false
					}
					if postAssoc.Load() && r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/servers/"+srvID) {
						switch tc.mode {
						case "post_assoc_get_503":
							writeVPSError(w, http.StatusServiceUnavailable, 0, "refresh 503")
							return true
						case "post_assoc_get_empty":
							writeJSON(w, http.StatusOK, map[string]any{})
							return true
						}
					}
					if postAssoc.Load() && tc.mode == "post_assoc_nics_503" && r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/nics") {
						writeVPSError(w, http.StatusServiceUnavailable, 0, "nics 503")
						return true
					}
					return false
				})

				srv := newConfiguredProtoServer(t, api.server.URL)
				priorStateVal := makeProtoServerValue(protoServerSpec{
					ID:             strPtr(srvID),
					Name:           "update-vm",
					Status:         strPtr("ACTIVE"),
					CreatedAt:      strPtr("2026-01-01T00:00:00Z"),
					IPAddresses:    []string{"10.0.0.10", "10.0.0.11", "10.0.0.12"},
					WaitForActive:  true,
					WaitForDeleted: true,
					Attachments: []protoAttachmentSpec{
						{NetworkID: testNetworkID, IPAddress: strPtr("10.0.0.10"), Primary: boolPtr(true), SGIDs: []string{}},
						{NetworkID: testNetworkID2, IPAddress: strPtr("10.0.0.11"), Primary: boolPtr(false), SGIDs: []string{testSGID}},
						{NetworkID: testNetworkID3, IPAddress: strPtr("10.0.0.12"), Primary: boolPtr(false), SGIDs: []string{testSGID}, FloatingIPID: strPtr(testFIPID3), FloatingIP: strPtr("203.0.113.23")},
					},
				})
				priorState := makeDynamicValue(t, protoServerType, priorStateVal)

				priorDefaultSGsJSON := []byte(`{"` + testNetworkID + `":{"ids":["sg-default-1"]}}`)
				priorPendingJSON, _ := json.Marshal(map[string][]string{testNetworkID3: {testFIPID3}})
				priorPriv := encodeProtoPrivate(t, map[string][]byte{
					"default_security_group_ids": priorDefaultSGsJSON,
					"pending_inline_fip_ids":     priorPendingJSON,
				})

				attachments := []protoAttachmentSpec{
					{
						NetworkID:    testNetworkID,
						IPAddress:    strPtr("10.0.0.10"),
						Primary:      boolPtr(true),
						SGIDs:        []string{},
						FloatingIPID: strPtr(testFIPID1),
					},
					{
						NetworkID: testNetworkID2,
						IPAddress: strPtr("10.0.0.11"),
						Primary:   boolPtr(false),
						SGIDs:     []string{testSGID},
					},
					{
						NetworkID:    testNetworkID3,
						IPAddress:    strPtr("10.0.0.12"),
						Primary:      boolPtr(false),
						SGIDs:        []string{testSGID},
						FloatingIPID: strPtr(testFIPID3),
						FloatingIP:   strPtr("203.0.113.23"),
					},
				}
				if tc.mode == "partial_assoc" {
					attachments[1].FloatingIPID = strPtr(testFIPID2)
				}

				planSpec := protoServerSpec{
					ID:             strPtr(srvID),
					Name:           "update-vm-renamed",
					Status:         strPtr("ACTIVE"),
					CreatedAt:      strPtr("2026-01-01T00:00:00Z"),
					IPAddresses:    []string{"10.0.0.10", "10.0.0.11", "10.0.0.12"},
					WaitForActive:  true,
					WaitForDeleted: true,
					Attachments:    attachments,
				}

				updResp := protoUpdateServer(t, srv, priorState, planSpec, priorPriv)
				if !hasErrorDiag(updResp.Diagnostics) {
					t.Fatalf("expected Update Error for %s", tc.name)
				}

				// Assert prior public state is preserved intact (unchanged from priorState).
				newAttrs, ok := decodeServerState(t, updResp.NewState)
				if !ok {
					t.Fatalf("expected prior public state preserved on %s", tc.name)
				}
				if gotName, _ := getAttrString(t, newAttrs, "name"); gotName != "update-vm" {
					t.Fatalf("expected prior public name %q preserved on %s, got %q", "update-vm", tc.name, gotName)
				}
				newAtts := decodeAttachmentsFromAttrs(t, newAttrs)
				if len(newAtts) != 3 {
					t.Fatalf("expected 3 prior attachments preserved, got %d", len(newAtts))
				}
				if _, has := getAttrString(t, newAtts[0], "floating_ip_id"); has {
					t.Fatalf("expected prior net1 floating_ip_id to remain null on failed update (%s)", tc.name)
				}
				if _, has := getAttrString(t, newAtts[1], "floating_ip_id"); has {
					t.Fatalf("expected prior net2 floating_ip_id to remain null on failed update (%s)", tc.name)
				}
				if fip3Got, _ := getAttrString(t, newAtts[2], "floating_ip_id"); fip3Got != testFIPID3 {
					t.Fatalf("expected prior net3 floating_ip_id %q preserved on failed update (%s), got %q", testFIPID3, tc.name, fip3Got)
				}

				// Assert existing default_security_group_ids survived intact alongside pending_inline_fip_ids.
				privMap := decodeProtoPrivate(t, updResp.Private)
				if string(privMap["default_security_group_ids"]) != string(priorDefaultSGsJSON) {
					t.Fatalf("default_security_group_ids changed on %s: got %q, want %q", tc.name, string(privMap["default_security_group_ids"]), string(priorDefaultSGsJSON))
				}
				gotPriv := decodeProtoPendingFIPs(t, updResp.Private)
				wantPriv := map[string][]string{
					testNetworkID:  {testFIPID1},
					testNetworkID3: {testFIPID3},
				}
				if tc.mode == "partial_assoc" {
					wantPriv[testNetworkID2] = []string{testFIPID2}
				}
				if !reflect.DeepEqual(gotPriv, wantPriv) {
					t.Fatalf("pending_inline_fip_ids on %s = %#v, want %#v", tc.name, gotPriv, wantPriv)
				}

				// Clear override, simulate delayed visibility (NIC FloatingIP == nil), then run Delete using updResp.NewState + updResp.Private.
				api.setOverride(nil)
				api.mu.Lock()
				for _, nic := range api.serverNICs[srvID] {
					nic.FloatingIP = nil
				}
				api.mu.Unlock()

				delResp := protoDeleteServer(t, srv, updResp.NewState, updResp.Private)
				if hasErrorDiag(delResp.Diagnostics) {
					t.Fatalf("Delete after failed Update error: %s", diagText(delResp.Diagnostics))
				}
				if got := api.countRequests(http.MethodPost, "/floatingips/"+testFIPID1+"/disassociate"); got != 1 {
					t.Fatalf("expected Delete to disassociate newly attached fip1 via private state, got %d calls", got)
				}
				if got := api.countRequests(http.MethodPost, "/floatingips/"+testFIPID3+"/disassociate"); got != 1 {
					t.Fatalf("expected Delete to disassociate pre-existing fip3, got %d calls", got)
				}
				if tc.mode == "partial_assoc" {
					if got := api.countRequests(http.MethodPost, "/floatingips/"+testFIPID2+"/disassociate"); got != 0 {
						t.Fatalf("expected detached fip2 to be skipped by ownership check during Delete, got %d calls", got)
					}
				}
			})
		}
	})
}

func TestServerResource_Delete_UnionDisassociation(t *testing.T) {
	const (
		fip404      = "66666666-6666-4666-8666-666666666664"
		fipDetached = "66666666-6666-4666-8666-666666666665"
		fipOtherSrv = "66666666-6666-4666-8666-666666666666"
	)

	api := newMockVPSAPI(t)
	api.mu.Lock()
	srvID := api.nextUUID('a')
	otherSrvID := api.nextUUID('a')
	nic1ID := api.nextUUID('b')
	nic2ID := api.nextUUID('b')

	api.servers[srvID] = &servermodels.Server{
		ID: srvID, Name: "del-vm", Status: servermodels.ServerStatusActive, FlavorID: testFlavorID, ImageID: testImageID, ProjectID: testProjectID,
	}
	api.serverNICs[srvID] = []*servermodels.ServerNIC{
		{ID: nic1ID, NetworkID: testNetworkID, Addresses: []string{"10.0.0.10"}},
		{ID: nic2ID, NetworkID: testNetworkID2, Addresses: []string{"10.0.0.11"}},
	}
	api.floatingIPs[testFIPID1] = &floatingipmodels.FloatingIP{
		ID: testFIPID1, UUID: testFIPID1, Address: "203.0.113.11", DeviceType: "server", DeviceID: srvID, PortID: nic1ID, Status: floatingipmodels.FloatingIPStatusActive,
	}
	api.floatingIPs[testFIPID2] = &floatingipmodels.FloatingIP{
		ID: testFIPID2, UUID: testFIPID2, Address: "203.0.113.12", DeviceType: "server", DeviceID: srvID, PortID: nic2ID, Status: floatingipmodels.FloatingIPStatusActive,
	}
	// fip404 intentionally absent from api.floatingIPs
	api.floatingIPs[fipDetached] = &floatingipmodels.FloatingIP{
		ID: fipDetached, UUID: fipDetached, Address: "203.0.113.15", DeviceType: "", DeviceID: "", Status: floatingipmodels.FloatingIPStatusDown,
	}
	api.floatingIPs[fipOtherSrv] = &floatingipmodels.FloatingIP{
		ID: fipOtherSrv, UUID: fipOtherSrv, Address: "203.0.113.16", DeviceType: "server", DeviceID: otherSrvID, Status: floatingipmodels.FloatingIPStatusActive,
	}
	api.mu.Unlock()

	srv := newConfiguredProtoServer(t, api.server.URL)
	priorStateVal := makeProtoServerValue(protoServerSpec{
		ID:             strPtr(srvID),
		Name:           "del-vm",
		Status:         strPtr("ACTIVE"),
		CreatedAt:      strPtr("2026-01-01T00:00:00Z"),
		IPAddresses:    []string{"10.0.0.10", "10.0.0.11"},
		WaitForActive:  true,
		WaitForDeleted: true,
		Attachments: []protoAttachmentSpec{
			{NetworkID: testNetworkID, IPAddress: strPtr("10.0.0.10"), Primary: boolPtr(true), SGIDs: []string{testSGID}, FloatingIPID: strPtr(testFIPID1)},
			{NetworkID: testNetworkID2, IPAddress: strPtr("10.0.0.11"), Primary: boolPtr(false), SGIDs: []string{testSGID}}, // fip2 missing from public state
		},
	})
	privRaw, _ := json.Marshal(map[string][]string{
		testNetworkID:  {testFIPID1, fip404}, // duplicate fip1 + 404
		testNetworkID2: {testFIPID2, fipDetached, fipOtherSrv},
	})
	priorPriv := encodeProtoPrivate(t, map[string][]byte{"pending_inline_fip_ids": privRaw})

	resp := protoDeleteServer(t, srv, makeDynamicValue(t, protoServerType, priorStateVal), priorPriv)
	if hasErrorDiag(resp.Diagnostics) {
		t.Fatalf("unexpected Delete error: %s", diagText(resp.Diagnostics))
	}

	// Verify deduplication: fip1 was in both public state and private state, must be inspected and disassociated only ONCE.
	if got := api.countRequests(http.MethodGet, "/floatingips/"+testFIPID1); got != 1 {
		t.Fatalf("expected 1 GET for deduplicated fip1, got %d", got)
	}
	if got := api.countRequests(http.MethodPost, "/floatingips/"+testFIPID1+"/disassociate"); got != 1 {
		t.Fatalf("expected 1 disassociate for owned fip1, got %d", got)
	}
	if got := api.countRequests(http.MethodPost, "/floatingips/"+testFIPID2+"/disassociate"); got != 1 {
		t.Fatalf("expected 1 disassociate for hidden owned fip2, got %d", got)
	}
	if got := api.countRequests(http.MethodPost, "/floatingips/"+fip404+"/disassociate"); got != 0 {
		t.Fatalf("expected 0 disassociates for 404 fip, got %d", got)
	}
	if got := api.countRequests(http.MethodPost, "/floatingips/"+fipDetached+"/disassociate"); got != 0 {
		t.Fatalf("expected 0 disassociates for detached fip, got %d", got)
	}
	if got := api.countRequests(http.MethodPost, "/floatingips/"+fipOtherSrv+"/disassociate"); got != 0 {
		t.Fatalf("expected 0 disassociates for other-server fip, got %d", got)
	}
	// Verify other server's FIP remained attached undisturbed.
	api.mu.Lock()
	if api.floatingIPs[fipOtherSrv].DeviceID != otherSrvID {
		t.Fatalf("other server's FIP was disturbed: %+v", api.floatingIPs[fipOtherSrv])
	}
	if _, exists := api.servers[srvID]; exists {
		t.Fatal("expected server to be deleted in mock VPS")
	}
	api.mu.Unlock()
}
