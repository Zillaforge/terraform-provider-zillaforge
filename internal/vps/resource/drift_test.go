// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package resource_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	vpscommon "github.com/Zillaforge/cloud-sdk/models/vps/common"
	floatingipmodels "github.com/Zillaforge/cloud-sdk/models/vps/floatingips"
	keypairsmodels "github.com/Zillaforge/cloud-sdk/models/vps/keypairs"
	networksmodels "github.com/Zillaforge/cloud-sdk/models/vps/networks"
	sgmodels "github.com/Zillaforge/cloud-sdk/models/vps/securitygroups"
	servermodels "github.com/Zillaforge/cloud-sdk/models/vps/servers"
	volumesmodels "github.com/Zillaforge/cloud-sdk/models/vps/volumes"
	"github.com/Zillaforge/terraform-provider-zillaforge/internal/provider"
	"github.com/Zillaforge/terraform-provider-zillaforge/internal/vps/helper"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

const (
	testProjectID = "11111111-1111-4111-8111-111111111111"
	testFlavorID  = "22222222-2222-4222-8222-222222222222"
	testImageID   = "33333333-3333-4333-8333-333333333333"
	testNetworkID = "44444444-4444-4444-8444-444444444444"
	testSGID      = "55555555-5555-4555-8555-555555555555"
	testJWT       = "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ0ZXN0In0.c2lnbmF0dXJl"
)

var (
	providerBuildOnce sync.Once
	providerBinDir    string
	providerBuildErr  error
)

func TestMain(m *testing.M) {
	code := m.Run()
	if providerBinDir != "" {
		_ = os.RemoveAll(providerBinDir)
	}
	os.Exit(code)
}

func ensureProviderBinary() (string, error) {
	providerBuildOnce.Do(func() {
		dir, err := os.MkdirTemp("", "tf-provider-zillaforge-bin-*")
		if err != nil {
			providerBuildErr = err
			return
		}
		providerBinDir = dir

		repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
		if err != nil {
			providerBuildErr = err
			return
		}

		binPath := filepath.Join(dir, "terraform-provider-zillaforge")
		cmd := exec.Command("go", "build", "-o", binPath, ".")
		cmd.Dir = repoRoot
		out, err := cmd.CombinedOutput()
		if err != nil {
			providerBuildErr = fmt.Errorf("failed to build provider binary: %w\n%s", err, string(out))
			return
		}
	})
	return providerBinDir, providerBuildErr
}

type recordedRequest struct {
	Method string
	Path   string
	Body   string
}

type mockVolumeTransition struct {
	createPending         bool
	createRemaining       int
	extendPending         bool
	extendStatusRemaining int
	extendSizeRemaining   int
	extendTargetSize      int
	extendFinalStatus     volumesmodels.VolumeStatus
	attachPending         bool
	attachServerID        string
	attachServerName      string
	attachVisRemaining    int
	attachStatusRemaining int
	detachPending         bool
	detachServerID        string
	detachRemaining       int
	deletePending         bool
	deleteRemaining       int
}

type mockVPSAPI struct {
	t      *testing.T
	server *httptest.Server

	mu                               sync.Mutex
	seq                              int
	servers                          map[string]*servermodels.Server
	serverNICs                       map[string][]*servermodels.ServerNIC
	floatingIPs                      map[string]*floatingipmodels.FloatingIP
	keypairs                         map[string]*keypairsmodels.Keypair
	securityGroups                   map[string]*sgmodels.SecurityGroup
	volumes                          map[string]*volumesmodels.Volume
	volumeOps                        map[string]*mockVolumeTransition
	volumeHasSnapshots               map[string]bool
	volumeCreateDelayPolls           int
	volumeExtendStatusDelayPolls     int
	volumeExtendSizeDelayPolls       int
	volumeAttachVisibilityDelayPolls int
	volumeAttachStatusDelayPolls     int
	volumeDetachDelayPolls           int
	volumeDeleteDelayPolls           int
	volumeRejectInUseExtend          bool
	requests                         []recordedRequest
	override                         func(w http.ResponseWriter, r *http.Request) bool
	createStatus                     servermodels.ServerStatus
	createEmptyNICs                  bool
	networks                         map[string]*networksmodels.Network
	networkAssignRouter              bool
}

func newMockVPSAPI(t *testing.T) *mockVPSAPI {
	t.Helper()
	m := &mockVPSAPI{
		t:                   t,
		servers:             make(map[string]*servermodels.Server),
		serverNICs:          make(map[string][]*servermodels.ServerNIC),
		floatingIPs:         make(map[string]*floatingipmodels.FloatingIP),
		keypairs:            make(map[string]*keypairsmodels.Keypair),
		securityGroups:      make(map[string]*sgmodels.SecurityGroup),
		volumes:             make(map[string]*volumesmodels.Volume),
		volumeOps:           make(map[string]*mockVolumeTransition),
		volumeHasSnapshots:  make(map[string]bool),
		createStatus:        servermodels.ServerStatusActive,
		networks:            make(map[string]*networksmodels.Network),
		networkAssignRouter: true,
	}
	m.server = httptest.NewServer(http.HandlerFunc(m.handle))
	t.Cleanup(m.server.Close)
	return m
}

func (m *mockVPSAPI) nextUUID(prefix byte) string {
	m.seq++
	return fmt.Sprintf("%c0000000-0000-4000-8000-%012d", prefix, m.seq)
}

func (m *mockVPSAPI) setOverride(fn func(w http.ResponseWriter, r *http.Request) bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.override = fn
}

func (m *mockVPSAPI) countRequests(method, pathSuffix string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, req := range m.requests {
		if req.Method == method && strings.HasSuffix(req.Path, pathSuffix) {
			n++
		}
	}
	return n
}

func (m *mockVPSAPI) lastRequestBody(method, pathSuffix string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := len(m.requests) - 1; i >= 0; i-- {
		if m.requests[i].Method == method && strings.HasSuffix(m.requests[i].Path, pathSuffix) {
			return m.requests[i].Body
		}
	}
	return ""
}

func (m *mockVPSAPI) resetRequests() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.requests = nil
}

func (m *mockVPSAPI) snapshotRequests() []recordedRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]recordedRequest, len(m.requests))
	copy(out, m.requests)
	return out
}

func (m *mockVPSAPI) countRequestsContaining(method, pathSubstr string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, req := range m.requests {
		if req.Method == method && strings.Contains(req.Path, pathSubstr) {
			n++
		}
	}
	return n
}

func writeJSON(w http.ResponseWriter, status int, payload interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if payload != nil {
		_ = json.NewEncoder(w).Encode(payload)
	}
}

func writeVPSNotFound(w http.ResponseWriter, msg string) {
	writeJSON(w, http.StatusNotFound, map[string]interface{}{
		"errorCode": 15000001,
		"message":   msg,
	})
}

func writeVPSError(w http.ResponseWriter, status, code int, msg string) {
	writeJSON(w, status, map[string]interface{}{
		"errorCode": code,
		"message":   msg,
	})
}

func (m *mockVPSAPI) handle(w http.ResponseWriter, r *http.Request) {
	bodyBytes, _ := io.ReadAll(r.Body)
	r.Body = io.NopCloser(bytes.NewReader(bodyBytes))

	m.mu.Lock()
	m.requests = append(m.requests, recordedRequest{
		Method: r.Method,
		Path:   r.URL.Path,
		Body:   string(bodyBytes),
	})
	override := m.override
	m.mu.Unlock()

	if override != nil && override(w, r) {
		return
	}

	// IAM project verification endpoint.
	if r.Method == http.MethodGet && r.URL.Path == "/iam/api/v1/project/"+testProjectID {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"projectId":   testProjectID,
			"displayName": "test-project",
		})
		return
	}

	prefix := "/vps/api/v1/project/" + testProjectID + "/"
	if !strings.HasPrefix(r.URL.Path, prefix) {
		writeVPSNotFound(w, "unknown endpoint: "+r.URL.Path)
		return
	}
	rel := strings.TrimPrefix(r.URL.Path, prefix)
	parts := strings.Split(rel, "/")

	m.mu.Lock()
	defer m.mu.Unlock()

	switch parts[0] {
	case "servers":
		m.handleServersLocked(w, r, parts, bodyBytes)
	case "floatingips":
		m.handleFloatingIPsLocked(w, r, parts, bodyBytes)
	case "keypairs":
		m.handleKeypairsLocked(w, r, parts, bodyBytes)
	case "security_groups":
		m.handleSecurityGroupsLocked(w, r, parts, bodyBytes)
	case "volumes":
		m.handleVolumesLocked(w, r, parts, bodyBytes)
	case "networks":
		m.handleNetworksLocked(w, r, parts, bodyBytes)
	default:
		writeVPSNotFound(w, "unknown resource: "+parts[0])
	}
}

func (m *mockVPSAPI) handleServersLocked(w http.ResponseWriter, r *http.Request, parts []string, body []byte) {
	// POST /servers
	if len(parts) == 1 && r.Method == http.MethodPost {
		var req servermodels.ServerCreateRequest
		if err := json.Unmarshal(body, &req); err != nil {
			writeVPSError(w, http.StatusBadRequest, 15000002, err.Error())
			return
		}
		id := m.nextUUID('a')
		privIPs := make([]string, 0, len(req.NICs))
		nics := make([]*servermodels.ServerNIC, 0, len(req.NICs))
		for i, n := range req.NICs {
			ip := n.FixedIP
			if ip == "" {
				ip = fmt.Sprintf("10.0.0.%d", 10+i)
			}
			privIPs = append(privIPs, ip)
			nics = append(nics, &servermodels.ServerNIC{
				ID:        m.nextUUID('b'),
				MAC:       "fa:16:3e:00:00:01",
				NetworkID: n.NetworkID,
				Addresses: []string{ip},
				SGIDs:     append([]string(nil), n.SGIDs...),
			})
		}
		srv := &servermodels.Server{
			ID:          id,
			Name:        req.Name,
			Description: req.Description,
			Status:      m.createStatus,
			FlavorID:    req.FlavorID,
			ImageID:     req.ImageID,
			ProjectID:   testProjectID,
			KeypairID:   req.KeypairID,
			PrivateIPs:  privIPs,
			CreatedAt:   "2026-01-01T00:00:00Z",
			UpdatedAt:   "2026-01-01T00:00:00Z",
		}
		m.servers[id] = srv
		if m.createEmptyNICs {
			m.serverNICs[id] = []*servermodels.ServerNIC{}
		} else {
			m.serverNICs[id] = nics
		}
		writeJSON(w, http.StatusCreated, srv)
		return
	}

	if len(parts) == 2 {
		id := parts[1]
		switch r.Method {
		case http.MethodGet:
			srv, ok := m.servers[id]
			if !ok {
				writeVPSNotFound(w, "server not found")
				return
			}
			writeJSON(w, http.StatusOK, srv)
			return
		case http.MethodPut:
			srv, ok := m.servers[id]
			if !ok {
				writeVPSNotFound(w, "server not found")
				return
			}
			var req servermodels.ServerUpdateRequest
			if err := json.Unmarshal(body, &req); err != nil {
				writeVPSError(w, http.StatusBadRequest, 15000002, err.Error())
				return
			}
			if req.Name != "" {
				srv.Name = req.Name
			}
			srv.Description = req.Description
			writeJSON(w, http.StatusOK, srv)
			return
		case http.MethodDelete:
			if _, ok := m.servers[id]; !ok {
				writeVPSNotFound(w, "server not found")
				return
			}
			delete(m.servers, id)
			delete(m.serverNICs, id)
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}

	// GET /servers/{id}/nics and POST /servers/{id}/nics
	if len(parts) == 3 && parts[2] == "nics" {
		id := parts[1]
		if _, ok := m.servers[id]; !ok {
			writeVPSNotFound(w, "server not found")
			return
		}
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, http.StatusOK, servermodels.ServerNICsListResponse{NICs: m.serverNICs[id]})
			return
		case http.MethodPost:
			var req servermodels.ServerNICCreateRequest
			if err := json.Unmarshal(body, &req); err != nil {
				writeVPSError(w, http.StatusBadRequest, 15000002, err.Error())
				return
			}
			ip := req.FixedIP
			if ip == "" {
				ip = fmt.Sprintf("10.0.1.%d", 10+len(m.serverNICs[id]))
			}
			nic := &servermodels.ServerNIC{
				ID:        m.nextUUID('b'),
				MAC:       "fa:16:3e:00:00:02",
				NetworkID: req.NetworkID,
				Addresses: []string{ip},
				SGIDs:     append([]string(nil), req.SGIDs...),
			}
			m.serverNICs[id] = append(m.serverNICs[id], nic)
			if srv, ok := m.servers[id]; ok {
				srv.PrivateIPs = append(srv.PrivateIPs, ip)
			}
			writeJSON(w, http.StatusCreated, nic)
			return
		}
	}

	// DELETE /servers/{id}/nics/{nicID}
	if len(parts) == 4 && parts[2] == "nics" && r.Method == http.MethodDelete {
		srvID := parts[1]
		nicID := parts[3]
		if _, ok := m.servers[srvID]; !ok {
			writeVPSNotFound(w, "server not found")
			return
		}
		kept := make([]*servermodels.ServerNIC, 0, len(m.serverNICs[srvID]))
		found := false
		for _, nic := range m.serverNICs[srvID] {
			if nic.ID == nicID {
				found = true
				continue
			}
			kept = append(kept, nic)
		}
		if !found {
			writeVPSNotFound(w, "nic not found")
			return
		}
		m.serverNICs[srvID] = kept
		w.WriteHeader(http.StatusNoContent)
		return
	}

	// POST /servers/{id}/nics/{nicID}/floatingip
	if len(parts) == 5 && parts[2] == "nics" && parts[4] == "floatingip" && r.Method == http.MethodPost {
		srvID := parts[1]
		nicID := parts[3]
		var req servermodels.ServerNICAssociateFloatingIPRequest
		if err := json.Unmarshal(body, &req); err != nil {
			writeVPSError(w, http.StatusBadRequest, 15000002, err.Error())
			return
		}
		fip, ok := m.floatingIPs[req.FIPID]
		if !ok {
			writeVPSNotFound(w, "floating ip not found")
			return
		}
		fip.DeviceType = "server"
		fip.DeviceID = srvID
		fip.PortID = nicID
		fip.Status = floatingipmodels.FloatingIPStatusActive
		for _, nic := range m.serverNICs[srvID] {
			if nic.ID == nicID {
				fipCopy := *fip
				nic.FloatingIP = &fipCopy
			}
		}
		if srv, ok := m.servers[srvID]; ok {
			srv.PublicIPs = []string{fip.Address}
		}
		writeJSON(w, http.StatusOK, fip)
		return
	}

	// GET /servers/{id}/volumes
	if len(parts) == 3 && parts[2] == "volumes" && r.Method == http.MethodGet {
		srvID := parts[1]
		disks := make([]*servermodels.ServerVolume, 0)
		if _, ok := m.servers[srvID]; ok {
			ids := make([]string, 0, len(m.volumes))
			for id := range m.volumes {
				ids = append(ids, id)
			}
			sort.Strings(ids)
			for _, id := range ids {
				v := m.volumes[id]
				for _, att := range v.Attachments {
					if att.ID == srvID {
						cp := cloneMockVolume(v)
						disks = append(disks, &servermodels.ServerVolume{
							System:   false,
							VolumeID: v.ID,
							Device:   "/dev/vdb",
							Volume:   cp,
						})
						break
					}
				}
			}
		}
		writeJSON(w, http.StatusOK, servermodels.ServerVolumesResponse{Disks: disks})
		return
	}

	// POST /servers/{id}/volumes/{volID} and DELETE /servers/{id}/volumes/{volID}
	if len(parts) == 4 && parts[2] == "volumes" {
		srvID := parts[1]
		volID := parts[3]
		srv, srvOK := m.servers[srvID]
		if !srvOK {
			writeVPSNotFound(w, "server not found")
			return
		}
		vol, volOK := m.volumes[volID]
		if !volOK {
			writeVPSNotFound(w, "volume not found")
			return
		}
		switch r.Method {
		case http.MethodPost:
			if !strings.EqualFold(string(vol.Status), string(volumesmodels.VolumeStatusAvailable)) || len(vol.Attachments) > 0 {
				writeVPSError(w, http.StatusConflict, 15000009, "volume must be available to attach")
				return
			}
			if m.volumeAttachVisibilityDelayPolls == 0 && m.volumeAttachStatusDelayPolls == 0 {
				vol.Attachments = append(vol.Attachments, vpscommon.IDName{ID: srvID, Name: srv.Name})
				vol.Status = volumesmodels.VolumeStatusInUse
			} else {
				op := m.ensureVolumeOpLocked(volID)
				op.attachPending = true
				op.attachServerID = srvID
				op.attachServerName = srv.Name
				op.attachVisRemaining = m.volumeAttachVisibilityDelayPolls
				op.attachStatusRemaining = m.volumeAttachStatusDelayPolls
				if op.attachVisRemaining == 0 {
					vol.Attachments = append(vol.Attachments, vpscommon.IDName{ID: srvID, Name: srv.Name})
					vol.Status = "attaching"
				}
			}
			w.WriteHeader(http.StatusAccepted)
			return
		case http.MethodDelete:
			attached := false
			for _, att := range vol.Attachments {
				if att.ID == srvID {
					attached = true
					break
				}
			}
			if !attached {
				writeVPSNotFound(w, "volume not attached to server")
				return
			}
			if m.volumeDetachDelayPolls == 0 {
				removeVolumeAttachmentLocked(vol, srvID)
				if len(vol.Attachments) == 0 {
					vol.Status = volumesmodels.VolumeStatusAvailable
				}
			} else {
				vol.Status = volumesmodels.VolumeStatusDetaching
				op := m.ensureVolumeOpLocked(volID)
				op.detachPending = true
				op.detachServerID = srvID
				op.detachRemaining = m.volumeDetachDelayPolls
			}
			w.WriteHeader(http.StatusAccepted)
			return
		}
	}

	writeVPSNotFound(w, "unsupported server route")
}

func cloneMockVolume(v *volumesmodels.Volume) *volumesmodels.Volume {
	cp := *v
	if v.CreatedAt != nil {
		t := *v.CreatedAt
		cp.CreatedAt = &t
	}
	if v.UpdatedAt != nil {
		t := *v.UpdatedAt
		cp.UpdatedAt = &t
	}
	if v.Attachments != nil {
		cp.Attachments = append([]vpscommon.IDName(nil), v.Attachments...)
	}
	return &cp
}

func removeVolumeAttachmentLocked(vol *volumesmodels.Volume, serverID string) {
	kept := make([]vpscommon.IDName, 0, len(vol.Attachments))
	for _, att := range vol.Attachments {
		if att.ID == serverID {
			continue
		}
		kept = append(kept, att)
	}
	vol.Attachments = kept
}

func (m *mockVPSAPI) ensureVolumeOpLocked(volID string) *mockVolumeTransition {
	op, ok := m.volumeOps[volID]
	if !ok {
		op = &mockVolumeTransition{}
		m.volumeOps[volID] = op
	}
	return op
}

// advanceVolumeLocked applies one poll step of pending transitions for volID.
// Returns false if the volume was deleted on this poll.
func (m *mockVPSAPI) advanceVolumeLocked(volID string) bool {
	vol, ok := m.volumes[volID]
	if !ok {
		return false
	}
	op, ok := m.volumeOps[volID]
	if !ok {
		return true
	}

	if op.createPending {
		if op.createRemaining > 0 {
			op.createRemaining--
		} else {
			vol.Status = volumesmodels.VolumeStatusAvailable
			op.createPending = false
		}
	}

	if op.extendPending {
		if op.extendStatusRemaining > 0 {
			op.extendStatusRemaining--
		} else {
			vol.Status = op.extendFinalStatus
		}
		if op.extendSizeRemaining > 0 {
			op.extendSizeRemaining--
		} else {
			vol.Size = op.extendTargetSize
		}
		if op.extendStatusRemaining == 0 && op.extendSizeRemaining == 0 && vol.Status == op.extendFinalStatus && vol.Size == op.extendTargetSize {
			op.extendPending = false
		}
	}

	if op.attachPending {
		attached := false
		if op.attachVisRemaining > 0 {
			op.attachVisRemaining--
		} else {
			for _, att := range vol.Attachments {
				if att.ID == op.attachServerID {
					attached = true
					break
				}
			}
			if !attached {
				vol.Attachments = append(vol.Attachments, vpscommon.IDName{
					ID:   op.attachServerID,
					Name: op.attachServerName,
				})
				attached = true
			}
		}
		if op.attachStatusRemaining > 0 {
			op.attachStatusRemaining--
			if len(vol.Attachments) > 0 && vol.Status == volumesmodels.VolumeStatusAvailable {
				vol.Status = "attaching"
			}
		} else {
			vol.Status = volumesmodels.VolumeStatusInUse
		}
		if attached && op.attachVisRemaining == 0 && op.attachStatusRemaining == 0 && vol.Status == volumesmodels.VolumeStatusInUse {
			op.attachPending = false
		}
	}

	if op.detachPending {
		if op.detachRemaining > 0 {
			op.detachRemaining--
		} else {
			removeVolumeAttachmentLocked(vol, op.detachServerID)
			if len(vol.Attachments) == 0 {
				vol.Status = volumesmodels.VolumeStatusAvailable
			}
			op.detachPending = false
		}
	}

	if op.deletePending {
		if op.deleteRemaining > 0 {
			op.deleteRemaining--
		} else {
			delete(m.volumes, volID)
			delete(m.volumeOps, volID)
			return false
		}
	}

	return true
}

func (m *mockVPSAPI) handleVolumesLocked(w http.ResponseWriter, r *http.Request, parts []string, body []byte) {
	// GET /volumes
	if len(parts) == 1 && r.Method == http.MethodGet {
		ids := make([]string, 0, len(m.volumes))
		for id := range m.volumes {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		list := make([]*volumesmodels.Volume, 0, len(ids))
		for _, id := range ids {
			list = append(list, cloneMockVolume(m.volumes[id]))
		}
		writeJSON(w, http.StatusOK, volumesmodels.VolumeListResponse{Volumes: list})
		return
	}

	// POST /volumes
	if len(parts) == 1 && r.Method == http.MethodPost {
		var req volumesmodels.CreateVolumeRequest
		if err := json.Unmarshal(body, &req); err != nil {
			writeVPSError(w, http.StatusBadRequest, 15000002, err.Error())
			return
		}
		id := m.nextUUID('7')
		now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		status := volumesmodels.VolumeStatusAvailable
		if m.volumeCreateDelayPolls > 0 {
			status = volumesmodels.VolumeStatusCreating
			op := m.ensureVolumeOpLocked(id)
			op.createPending = true
			op.createRemaining = m.volumeCreateDelayPolls
		}
		vol := &volumesmodels.Volume{
			ID:          id,
			Name:        req.Name,
			Description: req.Description,
			Type:        req.Type,
			Size:        req.Size,
			Status:      status,
			ProjectID:   testProjectID,
			CreatedAt:   &now,
			UpdatedAt:   &now,
		}
		m.volumes[id] = vol
		writeJSON(w, http.StatusCreated, cloneMockVolume(vol))
		return
	}

	if len(parts) == 2 {
		id := parts[1]
		switch r.Method {
		case http.MethodGet:
			if !m.advanceVolumeLocked(id) {
				writeVPSNotFound(w, "volume not found")
				return
			}
			writeJSON(w, http.StatusOK, cloneMockVolume(m.volumes[id]))
			return
		case http.MethodPut:
			vol, ok := m.volumes[id]
			if !ok {
				writeVPSNotFound(w, "volume not found")
				return
			}
			var req volumesmodels.UpdateVolumeRequest
			if err := json.Unmarshal(body, &req); err != nil {
				writeVPSError(w, http.StatusBadRequest, 15000002, err.Error())
				return
			}
			if req.Name != "" {
				vol.Name = req.Name
			}
			if req.Description != "" {
				vol.Description = req.Description
			}
			writeJSON(w, http.StatusOK, cloneMockVolume(vol))
			return
		case http.MethodDelete:
			vol, ok := m.volumes[id]
			if !ok {
				writeVPSNotFound(w, "volume not found")
				return
			}
			if m.volumeHasSnapshots[id] {
				writeVPSError(w, http.StatusConflict, 15000009, "volume has dependent snapshots")
				return
			}
			if len(vol.Attachments) > 0 {
				writeVPSError(w, http.StatusConflict, 15000009, "volume is currently attached")
				return
			}
			if m.volumeDeleteDelayPolls == 0 {
				delete(m.volumes, id)
				delete(m.volumeOps, id)
				w.WriteHeader(http.StatusNoContent)
				return
			}
			vol.Status = "DELETING"
			op := m.ensureVolumeOpLocked(id)
			op.deletePending = true
			op.deleteRemaining = m.volumeDeleteDelayPolls
			w.WriteHeader(http.StatusAccepted)
			return
		}
	}

	// POST /volumes/{id}/action
	if len(parts) == 3 && parts[2] == "action" && r.Method == http.MethodPost {
		id := parts[1]
		vol, ok := m.volumes[id]
		if !ok {
			writeVPSNotFound(w, "volume not found")
			return
		}
		var req volumesmodels.VolumeActionRequest
		if err := json.Unmarshal(body, &req); err != nil {
			writeVPSError(w, http.StatusBadRequest, 15000002, err.Error())
			return
		}
		switch req.Action {
		case volumesmodels.VolumeActionExtend:
			if m.volumeRejectInUseExtend && (strings.EqualFold(string(vol.Status), string(volumesmodels.VolumeStatusInUse)) || len(vol.Attachments) > 0) {
				writeVPSError(w, http.StatusConflict, 15000009, "extending an in-use volume is not supported")
				return
			}
			if req.NewSize <= vol.Size {
				writeVPSError(w, http.StatusBadRequest, 15000002, "new_size must be greater than current size")
				return
			}
			finalStatus := volumesmodels.VolumeStatusAvailable
			if len(vol.Attachments) > 0 {
				finalStatus = volumesmodels.VolumeStatusInUse
			}
			if m.volumeExtendStatusDelayPolls == 0 && m.volumeExtendSizeDelayPolls == 0 {
				vol.Size = req.NewSize
				vol.Status = finalStatus
			} else {
				op := m.ensureVolumeOpLocked(id)
				op.extendPending = true
				op.extendStatusRemaining = m.volumeExtendStatusDelayPolls
				op.extendSizeRemaining = m.volumeExtendSizeDelayPolls
				op.extendTargetSize = req.NewSize
				op.extendFinalStatus = finalStatus
				if op.extendStatusRemaining > 0 {
					vol.Status = volumesmodels.VolumeStatusExtending
				}
			}
			w.WriteHeader(http.StatusAccepted)
			return
		default:
			writeVPSError(w, http.StatusBadRequest, 15000002, "unsupported volume action")
			return
		}
	}

	writeVPSNotFound(w, "unsupported volume route")
}

func (m *mockVPSAPI) handleFloatingIPsLocked(w http.ResponseWriter, r *http.Request, parts []string, body []byte) {
	// POST /floatingips
	if len(parts) == 1 && r.Method == http.MethodPost {
		var req floatingipmodels.FloatingIPCreateRequest
		if err := json.Unmarshal(body, &req); err != nil {
			writeVPSError(w, http.StatusBadRequest, 15000002, err.Error())
			return
		}
		id := m.nextUUID('c')
		fip := &floatingipmodels.FloatingIP{
			ID:          id,
			UUID:        id,
			Name:        req.Name,
			Description: req.Description,
			Address:     fmt.Sprintf("203.0.113.%d", m.seq),
			ProjectID:   testProjectID,
			Status:      floatingipmodels.FloatingIPStatusDown,
			CreatedAt:   "2026-01-01T00:00:00Z",
		}
		m.floatingIPs[id] = fip
		writeJSON(w, http.StatusCreated, fip)
		return
	}

	if len(parts) == 2 {
		id := parts[1]
		switch r.Method {
		case http.MethodGet:
			fip, ok := m.floatingIPs[id]
			if !ok {
				writeVPSNotFound(w, "floating ip not found")
				return
			}
			writeJSON(w, http.StatusOK, fip)
			return
		case http.MethodPut:
			fip, ok := m.floatingIPs[id]
			if !ok {
				writeVPSNotFound(w, "floating ip not found")
				return
			}
			var req floatingipmodels.FloatingIPUpdateRequest
			if err := json.Unmarshal(body, &req); err != nil {
				writeVPSError(w, http.StatusBadRequest, 15000002, err.Error())
				return
			}
			fip.Name = req.Name
			fip.Description = req.Description
			writeJSON(w, http.StatusOK, fip)
			return
		case http.MethodDelete:
			if _, ok := m.floatingIPs[id]; !ok {
				writeVPSNotFound(w, "floating ip not found")
				return
			}
			delete(m.floatingIPs, id)
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}

	// POST /floatingips/{id}/disassociate
	if len(parts) == 3 && parts[2] == "disassociate" && r.Method == http.MethodPost {
		id := parts[1]
		fip, ok := m.floatingIPs[id]
		if !ok {
			writeVPSNotFound(w, "floating ip not found")
			return
		}
		oldServerID := fip.DeviceID
		fip.DeviceID = ""
		fip.DeviceType = ""
		fip.PortID = ""
		fip.Status = floatingipmodels.FloatingIPStatusDown
		if oldServerID != "" {
			for _, nic := range m.serverNICs[oldServerID] {
				if nic.FloatingIP != nil && nic.FloatingIP.ID == id {
					nic.FloatingIP = nil
				}
			}
			if srv, exists := m.servers[oldServerID]; exists {
				srv.PublicIPs = nil
			}
		}
		writeJSON(w, http.StatusOK, fip)
		return
	}

	writeVPSNotFound(w, "unsupported floatingip route")
}

func (m *mockVPSAPI) handleKeypairsLocked(w http.ResponseWriter, r *http.Request, parts []string, body []byte) {
	if len(parts) == 1 && r.Method == http.MethodPost {
		var req keypairsmodels.KeypairCreateRequest
		if err := json.Unmarshal(body, &req); err != nil {
			writeVPSError(w, http.StatusBadRequest, 15000002, err.Error())
			return
		}
		id := m.nextUUID('d')
		pub := req.PublicKey
		if pub == "" {
			pub = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAITestGeneratedKey test@example"
		}
		kp := &keypairsmodels.Keypair{
			ID:          id,
			Name:        req.Name,
			Description: req.Description,
			PublicKey:   pub,
			Fingerprint: "SHA256:testfingerprint",
			CreatedAt:   "2026-01-01T00:00:00Z",
		}
		m.keypairs[id] = kp
		writeJSON(w, http.StatusCreated, kp)
		return
	}

	if len(parts) == 2 {
		id := parts[1]
		switch r.Method {
		case http.MethodGet:
			kp, ok := m.keypairs[id]
			if !ok {
				writeVPSNotFound(w, "keypair not found")
				return
			}
			writeJSON(w, http.StatusOK, kp)
			return
		case http.MethodPut:
			kp, ok := m.keypairs[id]
			if !ok {
				writeVPSNotFound(w, "keypair not found")
				return
			}
			var req keypairsmodels.KeypairUpdateRequest
			if err := json.Unmarshal(body, &req); err != nil {
				writeVPSError(w, http.StatusBadRequest, 15000002, err.Error())
				return
			}
			kp.Description = req.Description
			writeJSON(w, http.StatusOK, kp)
			return
		case http.MethodDelete:
			if _, ok := m.keypairs[id]; !ok {
				writeVPSNotFound(w, "keypair not found")
				return
			}
			delete(m.keypairs, id)
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}

	writeVPSNotFound(w, "unsupported keypair route")
}

// Independent hardcoded VPS system-rule tuples for mockVPSAPI (must not call provider helpers).
func mockIsVPSSystemRule(r sgmodels.SecurityGroupRule) bool {
	if r.Direction != sgmodels.DirectionEgress {
		return false
	}
	proto := strings.ToLower(string(r.Protocol))
	if proto == "tcp" && r.PortMin == 80 && r.PortMax == 80 && r.RemoteCIDR == "169.254.169.254/32" {
		return true
	}
	if proto == "udp" && r.PortMin == 67 && r.PortMax == 68 && r.RemoteCIDR == "0.0.0.0/0" {
		return true
	}
	return false
}

func mockSameRuleTuple(a, b sgmodels.SecurityGroupRule) bool {
	return a.Direction == b.Direction &&
		strings.EqualFold(string(a.Protocol), string(b.Protocol)) &&
		a.PortMin == b.PortMin &&
		a.PortMax == b.PortMax &&
		a.RemoteCIDR == b.RemoteCIDR
}

func (m *mockVPSAPI) newMockVPSSystemRulesLocked() []sgmodels.SecurityGroupRule {
	return []sgmodels.SecurityGroupRule{
		{
			ID:         m.nextUUID('f'),
			Direction:  sgmodels.DirectionEgress,
			Protocol:   sgmodels.ProtocolTCP,
			PortMin:    80,
			PortMax:    80,
			RemoteCIDR: "169.254.169.254/32",
		},
		{
			ID:         m.nextUUID('f'),
			Direction:  sgmodels.DirectionEgress,
			Protocol:   sgmodels.ProtocolUDP,
			PortMin:    67,
			PortMax:    68,
			RemoteCIDR: "0.0.0.0/0",
		},
	}
}

func (m *mockVPSAPI) handleSecurityGroupsLocked(w http.ResponseWriter, r *http.Request, parts []string, body []byte) {
	// GET /security_groups
	if len(parts) == 1 && r.Method == http.MethodGet {
		detail := r.URL.Query().Get("detail") == "true"
		ids := make([]string, 0, len(m.securityGroups))
		for id := range m.securityGroups {
			ids = append(ids, id)
		}
		sort.Strings(ids)

		list := make([]sgmodels.SecurityGroup, 0, len(ids))
		for _, id := range ids {
			sg := *m.securityGroups[id]
			if detail {
				// Return rules in deliberately unsorted (descending) order to verify deterministic data source sorting.
				unsorted := make([]sgmodels.SecurityGroupRule, len(sg.Rules))
				copy(unsorted, sg.Rules)
				sort.SliceStable(unsorted, func(i, j int) bool {
					if unsorted[i].PortMin != unsorted[j].PortMin {
						return unsorted[i].PortMin > unsorted[j].PortMin
					}
					if unsorted[i].PortMax != unsorted[j].PortMax {
						return unsorted[i].PortMax > unsorted[j].PortMax
					}
					if unsorted[i].Protocol != unsorted[j].Protocol {
						return unsorted[i].Protocol > unsorted[j].Protocol
					}
					return unsorted[i].RemoteCIDR > unsorted[j].RemoteCIDR
				})
				sg.Rules = unsorted
			} else {
				sg.Rules = nil
			}
			list = append(list, sg)
		}

		writeJSON(w, http.StatusOK, sgmodels.SecurityGroupListResponse{
			SecurityGroups: list,
		})
		return
	}

	// POST /security_groups
	if len(parts) == 1 && r.Method == http.MethodPost {
		var req sgmodels.SecurityGroupCreateRequest
		if err := json.Unmarshal(body, &req); err != nil {
			writeVPSError(w, http.StatusBadRequest, 15000002, err.Error())
			return
		}
		id := m.nextUUID('e')
		rules := make([]sgmodels.SecurityGroupRule, 0, len(req.Rules)+2)
		for _, rr := range req.Rules {
			portMin := 0
			if rr.PortMin != nil {
				portMin = *rr.PortMin
			}
			portMax := 0
			if rr.PortMax != nil {
				portMax = *rr.PortMax
			}
			rules = append(rules, sgmodels.SecurityGroupRule{
				ID:         m.nextUUID('f'),
				Direction:  rr.Direction,
				Protocol:   rr.Protocol,
				PortMin:    portMin,
				PortMax:    portMax,
				RemoteCIDR: rr.RemoteCIDR,
			})
		}

		// Auto-insert mandatory VPS system rules (cloud-init and DHCP) if absent, prepended in unsorted order.
		var missingSys []sgmodels.SecurityGroupRule
		for _, sysRule := range m.newMockVPSSystemRulesLocked() {
			present := false
			for _, existing := range rules {
				if mockSameRuleTuple(existing, sysRule) {
					present = true
					break
				}
			}
			if !present {
				missingSys = append(missingSys, sysRule)
			}
		}
		rules = append(missingSys, rules...)

		sg := &sgmodels.SecurityGroup{
			ID:          id,
			Name:        req.Name,
			Description: req.Description,
			ProjectID:   testProjectID,
			Rules:       rules,
			CreatedAt:   "2026-01-01T00:00:00Z",
		}
		m.securityGroups[id] = sg
		writeJSON(w, http.StatusCreated, sg)
		return
	}

	if len(parts) == 2 {
		id := parts[1]
		switch r.Method {
		case http.MethodGet:
			sg, ok := m.securityGroups[id]
			if !ok {
				writeVPSNotFound(w, "security group not found")
				return
			}
			writeJSON(w, http.StatusOK, sg)
			return
		case http.MethodPut:
			sg, ok := m.securityGroups[id]
			if !ok {
				writeVPSNotFound(w, "security group not found")
				return
			}
			var req sgmodels.SecurityGroupUpdateRequest
			if err := json.Unmarshal(body, &req); err != nil {
				writeVPSError(w, http.StatusBadRequest, 15000002, err.Error())
				return
			}
			if req.Name != nil {
				sg.Name = *req.Name
			}
			if req.Description != nil {
				sg.Description = *req.Description
			}
			writeJSON(w, http.StatusOK, sg)
			return
		case http.MethodDelete:
			if _, ok := m.securityGroups[id]; !ok {
				writeVPSNotFound(w, "security group not found")
				return
			}
			delete(m.securityGroups, id)
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}

	// POST /security_groups/{id}/rules
	if len(parts) == 3 && parts[2] == "rules" && r.Method == http.MethodPost {
		sgID := parts[1]
		sg, ok := m.securityGroups[sgID]
		if !ok {
			writeVPSNotFound(w, "security group not found")
			return
		}
		var req sgmodels.SecurityGroupRuleCreateRequest
		if err := json.Unmarshal(body, &req); err != nil {
			writeVPSError(w, http.StatusBadRequest, 15000002, err.Error())
			return
		}
		portMin := 0
		if req.PortMin != nil {
			portMin = *req.PortMin
		}
		portMax := 0
		if req.PortMax != nil {
			portMax = *req.PortMax
		}
		candidate := sgmodels.SecurityGroupRule{
			ID:         m.nextUUID('f'),
			Direction:  req.Direction,
			Protocol:   req.Protocol,
			PortMin:    portMin,
			PortMax:    portMax,
			RemoteCIDR: req.RemoteCIDR,
		}
		for _, existing := range sg.Rules {
			if mockSameRuleTuple(existing, candidate) {
				writeVPSError(w, http.StatusConflict, 15000009, "security group rule already exists")
				return
			}
		}
		sg.Rules = append(sg.Rules, candidate)
		writeJSON(w, http.StatusCreated, candidate)
		return
	}

	// DELETE /security_groups/{id}/rules/{ruleID}
	if len(parts) == 4 && parts[2] == "rules" && r.Method == http.MethodDelete {
		sgID := parts[1]
		ruleID := parts[3]
		sg, ok := m.securityGroups[sgID]
		if !ok {
			writeVPSNotFound(w, "security group not found")
			return
		}
		for i, existing := range sg.Rules {
			if existing.ID == ruleID {
				if mockIsVPSSystemRule(existing) {
					writeVPSError(w, http.StatusConflict, 15000009, "cannot delete mandatory VPS system security group rule")
					return
				}
				sg.Rules = append(sg.Rules[:i], sg.Rules[i+1:]...)
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		writeVPSNotFound(w, "security group rule not found")
		return
	}

	writeVPSNotFound(w, "unsupported security group route")
}

func (m *mockVPSAPI) handleNetworksLocked(w http.ResponseWriter, r *http.Request, parts []string, body []byte) {
	// GET /networks
	if len(parts) == 1 && r.Method == http.MethodGet {
		nameFilter := r.URL.Query().Get("name")
		statusFilter := r.URL.Query().Get("status")
		ids := make([]string, 0, len(m.networks))
		for id := range m.networks {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		list := make([]*networksmodels.Network, 0, len(ids))
		for _, id := range ids {
			net := *m.networks[id]
			if nameFilter != "" && net.Name != nameFilter {
				continue
			}
			if statusFilter != "" && net.Status != statusFilter {
				continue
			}
			list = append(list, &net)
		}
		writeJSON(w, http.StatusOK, networksmodels.NetworkListResponse{Networks: list})
		return
	}

	// POST /networks
	if len(parts) == 1 && r.Method == http.MethodPost {
		var req networksmodels.NetworkCreateRequest
		if err := json.Unmarshal(body, &req); err != nil {
			writeVPSError(w, http.StatusBadRequest, 15000002, err.Error())
			return
		}
		if req.RouterID != "" && m.networkAssignRouter {
			writeVPSError(w, http.StatusConflict, 15000009, "router_id cannot be specified when network_bonding_mode is enabled")
			return
		}
		id := m.nextUUID('7')
		gateway := req.Gateway
		if gateway == "" && req.CIDR != "" {
			if p, err := netip.ParsePrefix(req.CIDR); err == nil && p.Addr().Is4() {
				gateway = p.Masked().Addr().Next().String()
			}
		}
		routerID := ""
		if m.networkAssignRouter {
			routerID = m.nextUUID('6')
		}
		net := &networksmodels.Network{
			ID:          id,
			Name:        req.Name,
			Description: req.Description,
			CIDR:        req.CIDR,
			Gateway:     gateway,
			RouterID:    routerID,
			Bonding:     routerID != "",
			ProjectID:   testProjectID,
			Status:      "ACTIVE",
			CreatedAt:   "2026-01-01T00:00:00Z",
			UpdatedAt:   "2026-01-01T00:00:00Z",
		}
		m.networks[id] = net
		writeJSON(w, http.StatusCreated, net)
		return
	}

	if len(parts) == 2 {
		id := parts[1]
		switch r.Method {
		case http.MethodGet:
			net, ok := m.networks[id]
			if !ok {
				writeVPSNotFound(w, "network not found")
				return
			}
			writeJSON(w, http.StatusOK, net)
			return
		case http.MethodPut:
			net, ok := m.networks[id]
			if !ok {
				writeVPSNotFound(w, "network not found")
				return
			}
			if net.IsDefault {
				writeVPSError(w, http.StatusForbidden, 15000003, "cannot modify default network")
				return
			}
			var req struct {
				Name        *string `json:"name"`
				Description *string `json:"description"`
			}
			if err := json.Unmarshal(body, &req); err != nil {
				writeVPSError(w, http.StatusBadRequest, 15000002, err.Error())
				return
			}
			if req.Name != nil {
				net.Name = *req.Name
			}
			if req.Description != nil {
				net.Description = *req.Description
			}
			writeJSON(w, http.StatusOK, net)
			return
		case http.MethodDelete:
			net, ok := m.networks[id]
			if !ok {
				writeVPSNotFound(w, "network not found")
				return
			}
			if net.IsDefault {
				writeVPSError(w, http.StatusForbidden, 15000003, "cannot delete default network")
				return
			}
			for srvID, nics := range m.serverNICs {
				for _, nic := range nics {
					if nic.NetworkID == id {
						writeVPSError(w, http.StatusConflict, 15000009, fmt.Sprintf("network %s is in use by server %s", id, srvID))
						return
					}
				}
			}
			delete(m.networks, id)
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}

	writeVPSNotFound(w, "unsupported network route")
}

type tfStateInstance struct {
	IndexKey   interface{}            `json:"index_key,omitempty"`
	Status     string                 `json:"status,omitempty"`
	Attributes map[string]interface{} `json:"attributes"`
	Private    string                 `json:"private,omitempty"`
}

func (inst tfStateInstance) decodePrivate(t *testing.T) map[string][]byte {
	t.Helper()
	out := make(map[string][]byte)
	if inst.Private == "" {
		return out
	}
	raw, err := base64.StdEncoding.DecodeString(inst.Private)
	if err != nil {
		t.Fatalf("base64 decode instance private: %v", err)
	}
	if len(raw) == 0 {
		return out
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal instance private JSON %q: %v", string(raw), err)
	}
	return out
}

func (inst tfStateInstance) pendingInlineFIPs(t *testing.T) map[string][]string {
	t.Helper()
	priv := inst.decodePrivate(t)
	raw, ok := priv["pending_inline_fip_ids"]
	if !ok || len(raw) == 0 {
		return nil
	}
	var m map[string][]string
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("unmarshal pending_inline_fip_ids %q: %v", string(raw), err)
	}
	return m
}

func (inst tfStateInstance) hasDefaultSecurityGroupIDs(t *testing.T) bool {
	t.Helper()
	priv := inst.decodePrivate(t)
	raw, ok := priv["default_security_group_ids"]
	return ok && len(raw) > 0 && string(raw) != "null"
}

type tfStateFile struct {
	Resources []struct {
		Mode      string            `json:"mode,omitempty"`
		Type      string            `json:"type"`
		Name      string            `json:"name"`
		Instances []tfStateInstance `json:"instances"`
	} `json:"resources"`
}

type terraformCLI struct {
	t          *testing.T
	workDir    string
	cliCfgPath string
	apiURL     string
}

func newTerraformCLI(t *testing.T, apiURL string) *terraformCLI {
	t.Helper()
	binDir, err := ensureProviderBinary()
	if err != nil {
		t.Fatalf("ensureProviderBinary: %v", err)
	}
	workDir := t.TempDir()
	cliCfgPath := filepath.Join(workDir, "dev.tfrc")
	tfrc := fmt.Sprintf(`provider_installation {
  dev_overrides {
    "registry.terraform.io/zillaforge/zillaforge" = %q
  }
  direct {}
}
`, binDir)
	if err := os.WriteFile(cliCfgPath, []byte(tfrc), 0o600); err != nil {
		t.Fatalf("write dev.tfrc: %v", err)
	}
	return &terraformCLI{
		t:          t,
		workDir:    workDir,
		cliCfgPath: cliCfgPath,
		apiURL:     apiURL,
	}
}

func (c *terraformCLI) writeMainTF(hcl string) {
	c.t.Helper()
	full := fmt.Sprintf(`terraform {
  required_providers {
    zillaforge = {
      source = "zillaforge/zillaforge"
    }
  }
}

provider "zillaforge" {
  api_endpoint      = %q
  identity_endpoint = %q
  api_key           = %q
  project_id        = %q
}

%s
`, c.apiURL, c.apiURL, testJWT, testProjectID, hcl)
	if err := os.WriteFile(filepath.Join(c.workDir, "main.tf"), []byte(full), 0o600); err != nil {
		c.t.Fatalf("write main.tf: %v", err)
	}
}

func (c *terraformCLI) run(args ...string) (int, string) {
	c.t.Helper()
	cmd := exec.Command("terraform", args...)
	cmd.Dir = c.workDir
	cmd.Env = append(os.Environ(),
		"TF_CLI_CONFIG_FILE="+c.cliCfgPath,
		"TF_IN_AUTOMATION=1",
	)
	out, err := cmd.CombinedOutput()
	exitCode := 0
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			exitCode = exitErr.ExitCode()
		} else {
			c.t.Fatalf("exec terraform %v failed: %v", args, err)
		}
	}
	return exitCode, string(out)
}

func (c *terraformCLI) mustRun(args ...string) string {
	c.t.Helper()
	code, out := c.run(args...)
	if code != 0 {
		c.t.Fatalf("terraform %v exited %d:\n%s", args, code, out)
	}
	return out
}

func (c *terraformCLI) readState() tfStateFile {
	c.t.Helper()
	data, err := os.ReadFile(filepath.Join(c.workDir, "terraform.tfstate"))
	if err != nil {
		if os.IsNotExist(err) {
			return tfStateFile{}
		}
		c.t.Fatalf("read terraform.tfstate: %v", err)
	}
	var st tfStateFile
	if err := json.Unmarshal(data, &st); err != nil {
		c.t.Fatalf("unmarshal terraform.tfstate: %v", err)
	}
	return st
}

func (st tfStateFile) resourceCount() int {
	total := 0
	for _, r := range st.Resources {
		total += len(r.Instances)
	}
	return total
}

func (st tfStateFile) findAttrs(resType, resName string) map[string]interface{} {
	for _, r := range st.Resources {
		if (r.Mode == "" || r.Mode == "managed") && r.Type == resType && r.Name == resName && len(r.Instances) > 0 {
			return r.Instances[0].Attributes
		}
	}
	return nil
}

func (st tfStateFile) findDataAttrs(resType, resName string) map[string]interface{} {
	for _, r := range st.Resources {
		if r.Mode == "data" && r.Type == resType && r.Name == resName && len(r.Instances) > 0 {
			return r.Instances[0].Attributes
		}
	}
	return nil
}

func (st tfStateFile) findServerInstance(resName string) *tfStateInstance {
	for i := range st.Resources {
		r := &st.Resources[i]
		if r.Type == "zillaforge_server" && r.Name == resName && len(r.Instances) > 0 {
			inst := r.Instances[0]
			return &inst
		}
	}
	return nil
}

func (st tfStateFile) findInstances(resType, resName string) []tfStateInstance {
	for _, r := range st.Resources {
		if r.Type == resType && r.Name == resName {
			return r.Instances
		}
	}
	return nil
}

func (st tfStateFile) findInstanceByIndex(resType, resName string, idx int) *tfStateInstance {
	for _, inst := range st.findInstances(resType, resName) {
		switch k := inst.IndexKey.(type) {
		case float64:
			if int(k) == idx {
				cp := inst
				return &cp
			}
		case int:
			if k == idx {
				cp := inst
				return &cp
			}
		}
	}
	return nil
}

func providerBlockHCL(apiURL string) string {
	return fmt.Sprintf(`provider "zillaforge" {
  api_endpoint      = %q
  identity_endpoint = %q
  api_key           = %q
  project_id        = %q
}
`, apiURL, apiURL, testJWT, testProjectID)
}

// ---------------------------------------------------------------------------
// P1: Partial external deletion before terraform destroy
// ---------------------------------------------------------------------------

func TestDriftLoopback_P1_PartialExternalDeletionBeforeDestroy(t *testing.T) {
	t.Run("server externally deleted while floating IP survives", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		tf.writeMainTF(fmt.Sprintf(`
resource "zillaforge_floating_ip" "fip" {
  name = "p1-fip"
}

resource "zillaforge_server" "srv" {
  name      = "p1-srv"
  flavor_id = %q
  image_id  = %q
  network_attachment {
    network_id         = %q
    primary            = true
    security_group_ids = [%q]
  }
}
`, testFlavorID, testImageID, testNetworkID, testSGID))

		tf.mustRun("apply", "-auto-approve")
		st := tf.readState()
		srvID, _ := st.findAttrs("zillaforge_server", "srv")["id"].(string)
		fipID, _ := st.findAttrs("zillaforge_floating_ip", "fip")["id"].(string)
		if srvID == "" || fipID == "" {
			t.Fatalf("expected created server and fip IDs, got srv=%q fip=%q", srvID, fipID)
		}

		// Externally delete server out-of-band.
		api.mu.Lock()
		delete(api.servers, srvID)
		delete(api.serverNICs, srvID)
		api.mu.Unlock()
		api.resetRequests()

		tf.mustRun("destroy", "-auto-approve")

		if got := api.countRequests(http.MethodDelete, "/floatingips/"+fipID); got != 1 {
			t.Fatalf("expected surviving floating IP DELETE count=1, got %d", got)
		}
		if got := api.countRequests(http.MethodDelete, "/servers/"+srvID); got != 0 {
			t.Fatalf("expected externally deleted server DELETE count=0 after refresh removal, got %d", got)
		}
		if got := tf.readState().resourceCount(); got != 0 {
			t.Fatalf("expected empty state after destroy, got %d resources", got)
		}
	})

	t.Run("one of two servers externally deleted before destroy", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		tf.writeMainTF(fmt.Sprintf(`
resource "zillaforge_server" "srv1" {
  name      = "p1-srv-1"
  flavor_id = %q
  image_id  = %q
  network_attachment {
    network_id         = %q
    primary            = true
    security_group_ids = [%q]
  }
}

resource "zillaforge_server" "srv2" {
  name      = "p1-srv-2"
  flavor_id = %q
  image_id  = %q
  network_attachment {
    network_id         = %q
    primary            = true
    security_group_ids = [%q]
  }
}
`, testFlavorID, testImageID, testNetworkID, testSGID, testFlavorID, testImageID, testNetworkID, testSGID))

		tf.mustRun("apply", "-auto-approve")
		st := tf.readState()
		srv1ID, _ := st.findAttrs("zillaforge_server", "srv1")["id"].(string)
		srv2ID, _ := st.findAttrs("zillaforge_server", "srv2")["id"].(string)

		api.mu.Lock()
		delete(api.servers, srv1ID)
		delete(api.serverNICs, srv1ID)
		api.mu.Unlock()
		api.resetRequests()

		tf.mustRun("destroy", "-auto-approve")

		if got := api.countRequests(http.MethodDelete, "/servers/"+srv2ID); got != 1 {
			t.Fatalf("expected surviving server DELETE count=1, got %d", got)
		}
		if got := tf.readState().resourceCount(); got != 0 {
			t.Fatalf("expected empty state after destroy, got %d resources", got)
		}
	})
}

// ---------------------------------------------------------------------------
// P2: terraform apply -refresh-only plus DELETING/DELETED and NIC 404
// ---------------------------------------------------------------------------

func TestDriftLoopback_P2_RefreshOnlyAndServerStatuses(t *testing.T) {
	t.Run("refresh-only removes 404 resources and keeps active resource", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		tf.writeMainTF(fmt.Sprintf(`
resource "zillaforge_floating_ip" "fip" {
  name = "p2-fip"
}

resource "zillaforge_keypair" "kp" {
  name       = "p2-kp"
  public_key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAITestKeypair p2@example"
}

resource "zillaforge_security_group" "sg" {
  name        = "p2-sg"
  description = "p2 security group"
}

resource "zillaforge_network" "net" {
  name = "p2-net"
  cidr = "10.60.0.0/24"
}

resource "zillaforge_server" "srv" {
  name      = "p2-srv"
  flavor_id = %q
  image_id  = %q
  network_attachment {
    network_id         = %q
    primary            = true
    security_group_ids = [%q]
  }
}
`, testFlavorID, testImageID, testNetworkID, testSGID))

		tf.mustRun("apply", "-auto-approve")
		st := tf.readState()
		fipID, _ := st.findAttrs("zillaforge_floating_ip", "fip")["id"].(string)
		kpID, _ := st.findAttrs("zillaforge_keypair", "kp")["id"].(string)
		sgID, _ := st.findAttrs("zillaforge_security_group", "sg")["id"].(string)
		netID, _ := st.findAttrs("zillaforge_network", "net")["id"].(string)

		// Externally delete floating IP, keypair, security group, and network while server remains ACTIVE.
		api.mu.Lock()
		delete(api.floatingIPs, fipID)
		delete(api.keypairs, kpID)
		delete(api.securityGroups, sgID)
		delete(api.networks, netID)
		api.mu.Unlock()

		tf.mustRun("apply", "-refresh-only", "-auto-approve")
		after := tf.readState()
		if after.findAttrs("zillaforge_floating_ip", "fip") != nil {
			t.Fatal("expected deleted floating IP to be removed from state")
		}
		if after.findAttrs("zillaforge_keypair", "kp") != nil {
			t.Fatal("expected deleted keypair to be removed from state")
		}
		if after.findAttrs("zillaforge_security_group", "sg") != nil {
			t.Fatal("expected deleted security group to be removed from state")
		}
		if after.findAttrs("zillaforge_network", "net") != nil {
			t.Fatal("expected deleted network to be removed from state")
		}
		if after.findAttrs("zillaforge_server", "srv") == nil {
			t.Fatal("expected active server to remain in state")
		}
	})

	t.Run("DELETING server retained in state and DELETED server removed on refresh-only", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		tf.writeMainTF(fmt.Sprintf(`
resource "zillaforge_server" "srv" {
  name      = "p2-status-srv"
  flavor_id = %q
  image_id  = %q
  network_attachment {
    network_id         = %q
    primary            = true
    security_group_ids = [%q]
  }
}
`, testFlavorID, testImageID, testNetworkID, testSGID))

		tf.mustRun("apply", "-auto-approve")
		srvID, _ := tf.readState().findAttrs("zillaforge_server", "srv")["id"].(string)

		// Transition to DELETING: refresh-only must retain server and network_attachment.
		api.mu.Lock()
		api.servers[srvID].Status = servermodels.ServerStatusDeleting
		api.mu.Unlock()

		tf.mustRun("apply", "-refresh-only", "-auto-approve")
		attrs := tf.readState().findAttrs("zillaforge_server", "srv")
		if attrs == nil {
			t.Fatal("expected DELETING server to remain in state")
		}
		if status, _ := attrs["status"].(string); status != string(servermodels.ServerStatusDeleting) {
			t.Fatalf("expected status %s, got %q", servermodels.ServerStatusDeleting, status)
		}
		if nics, ok := attrs["network_attachment"].([]interface{}); !ok || len(nics) != 1 {
			t.Fatalf("expected network_attachment to be preserved during DELETING, got %#v", attrs["network_attachment"])
		}

		// Transition to DELETED: refresh-only must remove server from state without error.
		api.mu.Lock()
		api.servers[srvID].Status = servermodels.ServerStatusDeleted
		api.mu.Unlock()

		tf.mustRun("apply", "-refresh-only", "-auto-approve")
		if got := tf.readState().resourceCount(); got != 0 {
			t.Fatalf("expected DELETED server to be removed from state, got %d resources", got)
		}
	})

	t.Run("L4 NICs().List 404 follow-up Servers().Get outcomes across normal and tainted fixtures", func(t *testing.T) {
		fixtures := []struct {
			name    string
			tainted bool
		}{
			{name: "normal_active_server", tainted: false},
			{name: "failed_create_tainted_server", tainted: true},
		}

		setupServerFixture := func(t *testing.T, tainted bool) (*mockVPSAPI, *terraformCLI, string) {
			t.Helper()
			api := newMockVPSAPI(t)
			tf := newTerraformCLI(t, api.server.URL)
			tf.writeMainTF(fmt.Sprintf(`
resource "zillaforge_server" "srv" {
  name      = "p2-nic404-srv"
  flavor_id = %q
  image_id  = %q
  network_attachment {
    network_id         = %q
    primary            = true
    security_group_ids = [%q]
  }
}
`, testFlavorID, testImageID, testNetworkID, testSGID))

			if !tainted {
				tf.mustRun("apply", "-auto-approve")
			} else {
				api.mu.Lock()
				api.createStatus = servermodels.ServerStatusBuild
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
				code, out := tf.run("apply", "-auto-approve")
				if code == 0 {
					t.Fatalf("expected tainted apply failure, succeeded:\n%s", out)
				}
				api.setOverride(nil)
			}

			inst := tf.readState().findServerInstance("srv")
			if inst == nil {
				t.Fatal("expected server instance in state")
			}
			if tainted && inst.Status != "tainted" {
				t.Fatalf("expected tainted instance status, got %q", inst.Status)
			}
			if !tainted && inst.Status == "tainted" {
				t.Fatal("expected normal (non-tainted) instance")
			}
			srvID, _ := inst.Attributes["id"].(string)
			if srvID == "" {
				t.Fatal("expected non-empty server id in state")
			}
			return api, tf, srvID
		}

		for _, fx := range fixtures {
			t.Run(fx.name, func(t *testing.T) {
				t.Run("follow-up 404 removes server from state", func(t *testing.T) {
					api, tf, srvID := setupServerFixture(t, fx.tainted)
					var getCalls atomic.Int32
					api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
						if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/servers/"+srvID) {
							if getCalls.Add(1) >= 2 {
								writeVPSNotFound(w, "server vanished before follow-up get")
								return true
							}
						}
						if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/servers/"+srvID+"/nics") {
							writeVPSNotFound(w, "nics 404")
							return true
						}
						return false
					})

					tf.mustRun("apply", "-refresh-only", "-auto-approve")
					if got := tf.readState().resourceCount(); got != 0 {
						t.Fatalf("expected server removed after follow-up 404, got %d resources", got)
					}
				})

				t.Run("follow-up 200 DELETED removes server from state", func(t *testing.T) {
					api, tf, srvID := setupServerFixture(t, fx.tainted)
					var getCalls atomic.Int32
					api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
						if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/servers/"+srvID) {
							if getCalls.Add(1) >= 2 {
								api.mu.Lock()
								if s, ok := api.servers[srvID]; ok {
									s.Status = servermodels.ServerStatusDeleted
								}
								api.mu.Unlock()
							}
						}
						if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/servers/"+srvID+"/nics") {
							writeVPSNotFound(w, "nics 404")
							return true
						}
						return false
					})

					tf.mustRun("apply", "-refresh-only", "-auto-approve")
					if got := tf.readState().resourceCount(); got != 0 {
						t.Fatalf("expected server removed after follow-up DELETED, got %d resources", got)
					}
				})

				t.Run("follow-up 200 alive retains server and allows clean destroy to VPS 404", func(t *testing.T) {
					api, tf, srvID := setupServerFixture(t, fx.tainted)
					api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
						if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/servers/"+srvID+"/nics") {
							writeVPSNotFound(w, "nics 404 while server alive")
							return true
						}
						return false
					})

					tf.mustRun("apply", "-refresh-only", "-auto-approve")
					afterRefresh := tf.readState()
					attrs := afterRefresh.findAttrs("zillaforge_server", "srv")
					if attrs == nil {
						t.Fatal("expected alive server to remain in state on NICs 404")
					}
					if nics, ok := attrs["network_attachment"].([]interface{}); !ok || len(nics) != 1 {
						t.Fatalf("expected prior network_attachment preserved, got %#v", attrs["network_attachment"])
					}

					// Destroy while NICs().List still returns 404 must invoke Delete and reach VPS 404.
					tf.mustRun("destroy", "-auto-approve")
					if got := tf.readState().resourceCount(); got != 0 {
						t.Fatalf("expected empty state after destroy, got %d resources", got)
					}
					if got := api.countRequests(http.MethodDelete, "/servers/"+srvID); got != 1 {
						t.Fatalf("expected 1 DELETE /servers/%s call, got %d", srvID, got)
					}
					api.mu.Lock()
					_, stillExists := api.servers[srvID]
					api.mu.Unlock()
					if stillExists {
						t.Fatal("expected server to be deleted from VPS (404)")
					}
				})

				for _, statusCase := range []struct {
					name   string
					status int
				}{
					{name: "persistent_401", status: http.StatusUnauthorized},
					{name: "persistent_503", status: http.StatusServiceUnavailable},
				} {
					t.Run("follow-up "+statusCase.name+" returns Read Error without removing state on refresh-only and destroy", func(t *testing.T) {
						api, tf, srvID := setupServerFixture(t, fx.tainted)
						var sawNIC404 atomic.Bool
						api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
							if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/servers/"+srvID+"/nics") {
								sawNIC404.Store(true)
								writeVPSNotFound(w, "nics 404")
								return true
							}
							if sawNIC404.Load() && r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/servers/"+srvID) {
								writeVPSError(w, statusCase.status, 0, "follow-up get failed")
								return true
							}
							return false
						})

						code, out := tf.run("apply", "-refresh-only", "-auto-approve")
						if code == 0 || !strings.Contains(out, "Read Error") {
							t.Fatalf("expected Read Error on refresh-only (code=%d):\n%s", code, out)
						}
						if tf.readState().findAttrs("zillaforge_server", "srv") == nil {
							t.Fatal("expected server state preserved after refresh-only Read Error")
						}

						sawNIC404.Store(false)
						code, out = tf.run("destroy", "-auto-approve")
						if code == 0 || !strings.Contains(out, "Read Error") {
							t.Fatalf("expected Read Error on destroy (code=%d):\n%s", code, out)
						}
						if tf.readState().findAttrs("zillaforge_server", "srv") == nil {
							t.Fatal("expected server state preserved after destroy Read Error")
						}
					})
				}
			})
		}
	})
}

// ---------------------------------------------------------------------------
// P3: Delete 404 idempotency for all 5 managed resources
// ---------------------------------------------------------------------------

func TestDriftLoopback_P3_Delete404IdempotencyAllResources(t *testing.T) {
	api := newMockVPSAPI(t)
	tf := newTerraformCLI(t, api.server.URL)

	tf.writeMainTF(fmt.Sprintf(`
resource "zillaforge_floating_ip" "fip" {
  name = "p3-fip"
}

resource "zillaforge_keypair" "kp" {
  name       = "p3-kp"
  public_key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAITestKeypair p3@example"
}

resource "zillaforge_security_group" "sg" {
  name        = "p3-sg"
  description = "p3 security group"
}

resource "zillaforge_network" "net" {
  name = "p3-net"
  cidr = "10.61.0.0/24"
}

resource "zillaforge_server" "srv" {
  name      = "p3-srv"
  flavor_id = %q
  image_id  = %q
  network_attachment {
    network_id         = %q
    primary            = true
    security_group_ids = [%q]
  }
}
`, testFlavorID, testImageID, testNetworkID, testSGID))

	tf.mustRun("apply", "-auto-approve")
	st := tf.readState()
	srvID, _ := st.findAttrs("zillaforge_server", "srv")["id"].(string)
	api.resetRequests()

	// All Read GETs still return 200, while every DELETE returns HTTP 404 (VPS 15000001).
	api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method == http.MethodDelete {
			writeVPSNotFound(w, "resource already deleted")
			return true
		}
		return false
	})

	tf.mustRun("destroy", "-auto-approve")

	if got := tf.readState().resourceCount(); got != 0 {
		t.Fatalf("expected empty state after idempotent 404 destroys, got %d resources", got)
	}
	// Verify server DELETE 404 did not trigger extra delete-wait GET polling (only 1 GET from Read refresh).
	if got := api.countRequests(http.MethodGet, "/servers/"+srvID); got != 1 {
		t.Fatalf("expected exactly 1 server GET (during refresh) and no delete polling after DELETE 404, got %d", got)
	}
}

// ---------------------------------------------------------------------------
// P4: Ownership-verified floating IP disassociation on Delete and Update
// ---------------------------------------------------------------------------

func TestDriftLoopback_P4_OwnershipCheckedDisassociation(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(api *mockVPSAPI, fipID string)
	}{
		{
			name: "FIP returns 404",
			mutate: func(api *mockVPSAPI, fipID string) {
				api.mu.Lock()
				delete(api.floatingIPs, fipID)
				api.mu.Unlock()
			},
		},
		{
			name: "FIP already detached",
			mutate: func(api *mockVPSAPI, fipID string) {
				api.mu.Lock()
				api.floatingIPs[fipID].DeviceType = ""
				api.floatingIPs[fipID].DeviceID = ""
				api.floatingIPs[fipID].Status = floatingipmodels.FloatingIPStatusDown
				api.mu.Unlock()
			},
		},
		{
			name: "FIP reassigned to another server",
			mutate: func(api *mockVPSAPI, fipID string) {
				api.mu.Lock()
				api.floatingIPs[fipID].DeviceType = "server"
				api.floatingIPs[fipID].DeviceID = "99999999-9999-4999-8999-999999999999"
				api.mu.Unlock()
			},
		},
	}

	for _, tc := range cases {
		t.Run("Delete_"+tc.name, func(t *testing.T) {
			api := newMockVPSAPI(t)
			tf := newTerraformCLI(t, api.server.URL)

			// Seed a floating IP directly in mock API so Terraform only manages the server with inline floating_ip_id.
			api.mu.Lock()
			fipID := api.nextUUID('c')
			api.floatingIPs[fipID] = &floatingipmodels.FloatingIP{
				ID:        fipID,
				UUID:      fipID,
				Name:      "preexisting-fip",
				Address:   "203.0.113.55",
				ProjectID: testProjectID,
				Status:    floatingipmodels.FloatingIPStatusDown,
				CreatedAt: "2026-01-01T00:00:00Z",
			}
			api.mu.Unlock()

			tf.writeMainTF(fmt.Sprintf(`
resource "zillaforge_server" "srv" {
  name      = "p4-srv"
  flavor_id = %q
  image_id  = %q
  network_attachment {
    network_id         = %q
    primary            = true
    security_group_ids = [%q]
    floating_ip_id     = %q
  }
}
`, testFlavorID, testImageID, testNetworkID, testSGID, fipID))

			tf.mustRun("apply", "-auto-approve")
			srvID, _ := tf.readState().findAttrs("zillaforge_server", "srv")["id"].(string)

			// Mutate FIP state externally, then run destroy -refresh=false so state still carries floating_ip_id
			// into ServerResource.Delete -> DisassociateFloatingIPsForServer.
			tc.mutate(api, fipID)
			api.resetRequests()

			tf.mustRun("destroy", "-refresh=false", "-auto-approve")

			if got := api.countRequests(http.MethodGet, "/floatingips/"+fipID); got < 1 {
				t.Fatalf("expected GET /floatingips/%s to be called >= 1 time, got %d", fipID, got)
			}
			if got := api.countRequests(http.MethodPost, "/floatingips/"+fipID+"/disassociate"); got != 0 {
				t.Fatalf("expected POST /floatingips/%s/disassociate count=0, got %d", fipID, got)
			}
			if got := api.countRequests(http.MethodDelete, "/servers/"+srvID); got != 1 {
				t.Fatalf("expected server DELETE count=1, got %d", got)
			}
			if got := tf.readState().resourceCount(); got != 0 {
				t.Fatalf("expected empty state after destroy, got %d resources", got)
			}
		})
	}

	t.Run("Update_reassigned_FIP_after_Read_before_Update", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		api.mu.Lock()
		fipID := api.nextUUID('c')
		api.floatingIPs[fipID] = &floatingipmodels.FloatingIP{
			ID:        fipID,
			UUID:      fipID,
			Name:      "preexisting-fip-upd",
			Address:   "203.0.113.56",
			ProjectID: testProjectID,
			Status:    floatingipmodels.FloatingIPStatusDown,
			CreatedAt: "2026-01-01T00:00:00Z",
		}
		api.mu.Unlock()

		tf.writeMainTF(fmt.Sprintf(`
resource "zillaforge_server" "srv" {
  name      = "p4-upd-srv"
  flavor_id = %q
  image_id  = %q
  network_attachment {
    network_id         = %q
    primary            = true
    security_group_ids = [%q]
    floating_ip_id     = %q
  }
}
`, testFlavorID, testImageID, testNetworkID, testSGID, fipID))

		tf.mustRun("apply", "-auto-approve")
		srvID, _ := tf.readState().findAttrs("zillaforge_server", "srv")["id"].(string)

		// Remove floating_ip_id from config to trigger Update disassociation path.
		tf.writeMainTF(fmt.Sprintf(`
resource "zillaforge_server" "srv" {
  name      = "p4-upd-srv"
  flavor_id = %q
  image_id  = %q
  network_attachment {
    network_id         = %q
    primary            = true
    security_group_ids = [%q]
  }
}
`, testFlavorID, testImageID, testNetworkID, testSGID))

		// Reassign the FIP to another server AFTER Read finishes (simulated via -refresh=false,
		// and also clearing the server's NIC floating IP once the ownership Get fires so the
		// post-Update NIC list reflects no floating IP attached to srvID).
		api.mu.Lock()
		api.floatingIPs[fipID].DeviceType = "server"
		api.floatingIPs[fipID].DeviceID = "99999999-9999-4999-8999-999999999999"
		for _, nic := range api.serverNICs[srvID] {
			nic.FloatingIP = nil
		}
		api.mu.Unlock()
		api.resetRequests()

		tf.mustRun("apply", "-refresh=false", "-auto-approve")

		if got := api.countRequests(http.MethodGet, "/floatingips/"+fipID); got < 1 {
			t.Fatalf("expected GET /floatingips/%s during Update >= 1, got %d", fipID, got)
		}
		if got := api.countRequests(http.MethodPost, "/floatingips/"+fipID+"/disassociate"); got != 0 {
			t.Fatalf("expected POST /floatingips/%s/disassociate count=0, got %d", fipID, got)
		}
	})
}

// ---------------------------------------------------------------------------
// P5: Non-404 errors preserve state and never auto-disassociate FIPs
// ---------------------------------------------------------------------------

func TestDriftLoopback_P5_Non404ErrorsPreserveState(t *testing.T) {
	t.Run("401 and 403 on Read and Delete preserve state across resources", func(t *testing.T) {
		for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
			t.Run(fmt.Sprintf("HTTP_%d", status), func(t *testing.T) {
				api := newMockVPSAPI(t)
				tf := newTerraformCLI(t, api.server.URL)

				tf.writeMainTF(fmt.Sprintf(`
resource "zillaforge_floating_ip" "fip" {
  name = "p5-fip"
}

resource "zillaforge_keypair" "kp" {
  name       = "p5-kp"
  public_key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAITestKeypair p5@example"
}

resource "zillaforge_security_group" "sg" {
  name        = "p5-sg"
  description = "p5 sg"
}

resource "zillaforge_network" "net" {
  name = "p5-net"
  cidr = "10.62.0.0/24"
}

resource "zillaforge_server" "srv" {
  name      = "p5-srv"
  flavor_id = %q
  image_id  = %q
  network_attachment {
    network_id         = %q
    primary            = true
    security_group_ids = [%q]
  }
}
`, testFlavorID, testImageID, testNetworkID, testSGID))

				tf.mustRun("apply", "-auto-approve")
				if got := tf.readState().resourceCount(); got != 5 {
					t.Fatalf("expected 5 resources in state, got %d", got)
				}

				// Inject auth error on VPS GETs (Read).
				api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
					if strings.HasPrefix(r.URL.Path, "/vps/") && r.Method == http.MethodGet {
						writeVPSError(w, status, 0, "auth error")
						return true
					}
					return false
				})
				code, _ := tf.run("apply", "-refresh-only", "-auto-approve")
				if code == 0 {
					t.Fatalf("expected non-zero exit on Read HTTP %d", status)
				}
				if got := tf.readState().resourceCount(); got != 5 {
					t.Fatalf("expected all 5 resources preserved after Read HTTP %d, got %d", status, got)
				}

				// Inject auth error on VPS DELETEs while Read returns 200.
				api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
					if strings.HasPrefix(r.URL.Path, "/vps/") && r.Method == http.MethodDelete {
						writeVPSError(w, status, 0, "auth error on delete")
						return true
					}
					return false
				})
				code, _ = tf.run("destroy", "-auto-approve")
				if code == 0 {
					t.Fatalf("expected non-zero exit on Delete HTTP %d", status)
				}
				if got := tf.readState().resourceCount(); got != 5 {
					t.Fatalf("expected all 5 resources preserved after Delete HTTP %d, got %d", status, got)
				}
			})
		}
	})

	t.Run("FloatingIP Delete 400 and 409 preserve state with zero auto-Disassociate calls", func(t *testing.T) {
		for _, status := range []int{http.StatusBadRequest, http.StatusConflict} {
			t.Run(fmt.Sprintf("HTTP_%d", status), func(t *testing.T) {
				api := newMockVPSAPI(t)
				tf := newTerraformCLI(t, api.server.URL)

				tf.writeMainTF(`
resource "zillaforge_floating_ip" "fip" {
  name = "p5-inuse-fip"
}
`)
				tf.mustRun("apply", "-auto-approve")
				fipID, _ := tf.readState().findAttrs("zillaforge_floating_ip", "fip")["id"].(string)
				api.resetRequests()

				api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
					if r.Method == http.MethodDelete && strings.HasSuffix(r.URL.Path, "/floatingips/"+fipID) {
						writeVPSError(w, status, 15000009, "floating ip is currently associated with another VM")
						return true
					}
					return false
				})

				code, _ := tf.run("destroy", "-auto-approve")
				if code == 0 {
					t.Fatalf("expected non-zero exit on FloatingIP Delete HTTP %d", status)
				}
				if got := api.countRequests(http.MethodPost, "/floatingips/"+fipID+"/disassociate"); got != 0 {
					t.Fatalf("expected 0 auto-Disassociate calls on FloatingIP Delete HTTP %d, got %d", status, got)
				}
				if tf.readState().findAttrs("zillaforge_floating_ip", "fip") == nil {
					t.Fatalf("expected floating IP to remain in state after Delete HTTP %d", status)
				}
			})
		}
	})

	t.Run("SecurityGroup 409 in-use diagnostic and non-404 with 404 text preserve state", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		tf.writeMainTF(`
resource "zillaforge_security_group" "sg" {
  name        = "p5-sg-inuse"
  description = "in use sg"
}
`)
		tf.mustRun("apply", "-auto-approve")
		sgID, _ := tf.readState().findAttrs("zillaforge_security_group", "sg")["id"].(string)

		// 400 with "404 not found" in body during Read MUST NOT remove SG from state.
		api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/security_groups/"+sgID) {
				writeVPSError(w, http.StatusBadRequest, 0, "downstream returned 404 not found")
				return true
			}
			return false
		})
		code, _ := tf.run("apply", "-refresh-only", "-auto-approve")
		if code == 0 {
			t.Fatal("expected non-zero exit on SecurityGroup Read HTTP 400 containing '404 not found'")
		}
		if tf.readState().findAttrs("zillaforge_security_group", "sg") == nil {
			t.Fatal("expected security group preserved after HTTP 400 containing '404 not found'")
		}

		// 500 with "404 not found" in body during Delete MUST NOT treat as idempotent 404.
		api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method == http.MethodDelete && strings.HasSuffix(r.URL.Path, "/security_groups/"+sgID) {
				writeVPSError(w, http.StatusInternalServerError, 0, "error 404: security group not found in cache")
				return true
			}
			return false
		})
		code, _ = tf.run("destroy", "-auto-approve")
		if code == 0 {
			t.Fatal("expected non-zero exit on SecurityGroup Delete HTTP 500 containing '404'")
		}
		if tf.readState().findAttrs("zillaforge_security_group", "sg") == nil {
			t.Fatal("expected security group preserved after Delete HTTP 500 containing '404'")
		}

		// 409 Conflict during Delete MUST return "Security Group In Use" diagnostic and preserve state.
		api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method == http.MethodDelete && strings.HasSuffix(r.URL.Path, "/security_groups/"+sgID) {
				writeVPSError(w, http.StatusConflict, 0, fmt.Sprintf("(neutron)Security Group %s in use.", sgID))
				return true
			}
			return false
		})
		code, out := tf.run("destroy", "-auto-approve")
		if code == 0 {
			t.Fatal("expected non-zero exit on SecurityGroup Delete HTTP 409")
		}
		if !strings.Contains(out, "Security Group In Use") {
			t.Fatalf("expected 'Security Group In Use' diagnostic, got:\n%s", out)
		}
		if tf.readState().findAttrs("zillaforge_security_group", "sg") == nil {
			t.Fatal("expected security group preserved after Delete HTTP 409")
		}
	})

	t.Run("503 retries (1 initial + 3 SDK retries), disconnect, and NICs().List failure preserve state", func(t *testing.T) {
		api := newMockVPSAPI(t)
		tf := newTerraformCLI(t, api.server.URL)

		tf.writeMainTF(fmt.Sprintf(`
resource "zillaforge_server" "srv" {
  name      = "p5-503-srv"
  flavor_id = %q
  image_id  = %q
  network_attachment {
    network_id         = %q
    primary            = true
    security_group_ids = [%q]
  }
}
`, testFlavorID, testImageID, testNetworkID, testSGID))

		tf.mustRun("apply", "-auto-approve")
		srvID, _ := tf.readState().findAttrs("zillaforge_server", "srv")["id"].(string)

		// 503 on server GET (persistent across all 1 + 3 SDK retries = 4 attempts).
		api.resetRequests()
		api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/servers/"+srvID) {
				writeVPSError(w, http.StatusServiceUnavailable, 0, "service unavailable")
				return true
			}
			return false
		})
		code, _ := tf.run("apply", "-refresh-only", "-auto-approve")
		if code == 0 {
			t.Fatal("expected non-zero exit on persistent 503 during Read")
		}
		if got := api.countRequests(http.MethodGet, "/servers/"+srvID); got < 4 {
			t.Fatalf("expected >= 4 GET attempts (1 initial + 3 SDK retries), got %d", got)
		}
		if tf.readState().findAttrs("zillaforge_server", "srv") == nil {
			t.Fatal("expected server preserved in state after 503")
		}

		// Abrupt TCP disconnect during Read.
		api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/servers/"+srvID) {
				if hj, ok := w.(http.Hijacker); ok {
					conn, _, err := hj.Hijack()
					if err == nil {
						_ = conn.Close()
						return true
					}
				}
			}
			return false
		})
		code, _ = tf.run("apply", "-refresh-only", "-auto-approve")
		if code == 0 {
			t.Fatal("expected non-zero exit on connection close during Read")
		}
		if tf.readState().findAttrs("zillaforge_server", "srv") == nil {
			t.Fatal("expected server preserved in state after connection close")
		}

		// NICs().List returns 401 and 503 -> must fail and preserve prior network_attachment.
		for _, nicStatus := range []int{http.StatusUnauthorized, http.StatusServiceUnavailable} {
			api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
				if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/servers/"+srvID+"/nics") {
					writeVPSError(w, nicStatus, 0, "nic list failed")
					return true
				}
				return false
			})
			code, _ = tf.run("apply", "-refresh-only", "-auto-approve")
			if code == 0 {
				t.Fatalf("expected non-zero exit on NICs().List HTTP %d", nicStatus)
			}
			attrs := tf.readState().findAttrs("zillaforge_server", "srv")
			if attrs == nil {
				t.Fatalf("expected server preserved in state after NICs().List HTTP %d", nicStatus)
			}
			if nics, ok := attrs["network_attachment"].([]interface{}); !ok || len(nics) != 1 {
				t.Fatalf("expected network_attachment preserved after NICs().List HTTP %d, got %#v", nicStatus, attrs["network_attachment"])
			}
		}
	})
}

// ---------------------------------------------------------------------------
// P6: WaitForServerDeleted via resource.UnitTest (fast configurable poll interval)
// ---------------------------------------------------------------------------

func TestDriftLoopback_P6_WaitForServerDeleted(t *testing.T) {
	origInterval := helper.ServerDeletePollInterval
	helper.ServerDeletePollInterval = 20 * time.Millisecond
	t.Cleanup(func() {
		helper.ServerDeletePollInterval = origInterval
	})

	t.Run("202 then 200 DELETED then 503 then 404 completes only on 404", func(t *testing.T) {
		api := newMockVPSAPI(t)

		var mu sync.Mutex
		deleted := false
		pollStep := 0
		var observedStatuses []string

		api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method == http.MethodDelete && strings.Contains(r.URL.Path, "/servers/") {
				mu.Lock()
				deleted = true
				mu.Unlock()
				w.WriteHeader(http.StatusAccepted)
				return true
			}
			mu.Lock()
			isDeleted := deleted
			mu.Unlock()
			if isDeleted && r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/servers/") && !strings.HasSuffix(r.URL.Path, "/nics") {
				mu.Lock()
				pollStep++
				step := pollStep
				mu.Unlock()

				switch {
				case step <= 2:
					mu.Lock()
					observedStatuses = append(observedStatuses, "200-DELETED")
					mu.Unlock()
					id := filepath.Base(r.URL.Path)
					writeJSON(w, http.StatusOK, &servermodels.Server{
						ID:        id,
						Name:      "p6-srv",
						Status:    servermodels.ServerStatusDeleted,
						FlavorID:  testFlavorID,
						ImageID:   testImageID,
						ProjectID: testProjectID,
						CreatedAt: "2026-01-01T00:00:00Z",
					})
					return true
				case step <= 6:
					// 4 consecutive 503s to exhaust 1 initial + 3 SDK retries on one WaitForServerDeleted poll.
					mu.Lock()
					observedStatuses = append(observedStatuses, "503")
					mu.Unlock()
					writeVPSError(w, http.StatusServiceUnavailable, 0, "transient unavailable")
					return true
				default:
					mu.Lock()
					observedStatuses = append(observedStatuses, "404")
					mu.Unlock()
					writeVPSNotFound(w, "gone")
					return true
				}
			}
			return false
		})

		cfg := providerBlockHCL(api.server.URL) + fmt.Sprintf(`
resource "zillaforge_server" "srv" {
  name             = "p6-srv"
  flavor_id        = %q
  image_id         = %q
  wait_for_deleted = true
  network_attachment {
    network_id         = %q
    primary            = true
    security_group_ids = [%q]
  }
}
`, testFlavorID, testImageID, testNetworkID, testSGID)

		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{
				{
					Config: cfg,
					Check:  resource.TestCheckResourceAttr("zillaforge_server.srv", "name", "p6-srv"),
				},
			},
		})

		mu.Lock()
		got := append([]string(nil), observedStatuses...)
		mu.Unlock()
		if len(got) < 7 || got[0] != "200-DELETED" || got[len(got)-1] != "404" {
			t.Fatalf("expected polling through 200-DELETED and 503 until 404, got sequence: %v", got)
		}
	})

	t.Run("202 then 401 fails delete immediately and preserves state", func(t *testing.T) {
		api := newMockVPSAPI(t)

		var mu sync.Mutex
		deleteTriggered := false
		api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method == http.MethodDelete && strings.Contains(r.URL.Path, "/servers/") {
				mu.Lock()
				deleteTriggered = true
				mu.Unlock()
				w.WriteHeader(http.StatusAccepted)
				return true
			}
			mu.Lock()
			isDeleted := deleteTriggered
			mu.Unlock()
			if isDeleted && r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/servers/") && !strings.HasSuffix(r.URL.Path, "/nics") {
				writeVPSError(w, http.StatusUnauthorized, 0, "token expired during delete polling")
				return true
			}
			return false
		})

		cfg := providerBlockHCL(api.server.URL) + fmt.Sprintf(`
resource "zillaforge_server" "srv" {
  name             = "p6-401-srv"
  flavor_id        = %q
  image_id         = %q
  wait_for_deleted = true
  network_attachment {
    network_id         = %q
    primary            = true
    security_group_ids = [%q]
  }
}
`, testFlavorID, testImageID, testNetworkID, testSGID)

		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{
				{
					Config: cfg,
				},
				{
					Config:      cfg,
					Destroy:     true,
					ExpectError: regexp.MustCompile(`(?s)failed to confirm deletion.*HTTP 401`),
				},
				{
					// Clear fault injection so final test cleanup destroys cleanly.
					PreConfig: func() {
						api.setOverride(nil)
					},
					Config:  cfg,
					Destroy: true,
				},
			},
		})
	})

	t.Run("202 then continuous 200 DELETED times out instead of completing early", func(t *testing.T) {
		api := newMockVPSAPI(t)

		var mu sync.Mutex
		deleteTriggered := false
		api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method == http.MethodDelete && strings.Contains(r.URL.Path, "/servers/") {
				mu.Lock()
				deleteTriggered = true
				mu.Unlock()
				w.WriteHeader(http.StatusAccepted)
				return true
			}
			mu.Lock()
			isDeleted := deleteTriggered
			mu.Unlock()
			if isDeleted && r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/servers/") && !strings.HasSuffix(r.URL.Path, "/nics") {
				id := filepath.Base(r.URL.Path)
				writeJSON(w, http.StatusOK, &servermodels.Server{
					ID:        id,
					Name:      "p6-timeout-srv",
					Status:    servermodels.ServerStatusDeleted,
					FlavorID:  testFlavorID,
					ImageID:   testImageID,
					ProjectID: testProjectID,
					CreatedAt: "2026-01-01T00:00:00Z",
				})
				return true
			}
			return false
		})

		cfg := providerBlockHCL(api.server.URL) + fmt.Sprintf(`
resource "zillaforge_server" "srv" {
  name             = "p6-timeout-srv"
  flavor_id        = %q
  image_id         = %q
  wait_for_deleted = true
  timeouts {
    delete = "120ms"
  }
  network_attachment {
    network_id         = %q
    primary            = true
    security_group_ids = [%q]
  }
}
`, testFlavorID, testImageID, testNetworkID, testSGID)

		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{
				{
					Config: cfg,
				},
				{
					Config:      cfg,
					Destroy:     true,
					ExpectError: regexp.MustCompile(`(?s)timeout waiting for\s+server`),
				},
				{
					PreConfig: func() {
						api.setOverride(nil)
					},
					Config:  cfg,
					Destroy: true,
				},
			},
		})
	})
}

// ---------------------------------------------------------------------------
// ImportState 404 rejection for all 5 managed resources
// ---------------------------------------------------------------------------

func TestDriftLoopback_Import404RejectionAllResources(t *testing.T) {
	missingID := "88888888-8888-4888-8888-888888888888"

	cases := []struct {
		name string
		addr string
		hcl  string
	}{
		{
			name: "server",
			addr: "zillaforge_server.imported",
			hcl: fmt.Sprintf(`
resource "zillaforge_server" "imported" {
  name      = "imp-srv"
  flavor_id = %q
  image_id  = %q
  network_attachment {
    network_id         = %q
    primary            = true
    security_group_ids = [%q]
  }
}
`, testFlavorID, testImageID, testNetworkID, testSGID),
		},
		{
			name: "floating_ip",
			addr: "zillaforge_floating_ip.imported",
			hcl: `
resource "zillaforge_floating_ip" "imported" {
  name = "imp-fip"
}
`,
		},
		{
			name: "keypair",
			addr: "zillaforge_keypair.imported",
			hcl: `
resource "zillaforge_keypair" "imported" {
  name = "imp-kp"
}
`,
		},
		{
			name: "security_group",
			addr: "zillaforge_security_group.imported",
			hcl: `
resource "zillaforge_security_group" "imported" {
  name = "imp-sg"
}
`,
		},
		{
			name: "network",
			addr: "zillaforge_network.imported",
			hcl: `
resource "zillaforge_network" "imported" {
  name = "imp-net"
  cidr = "10.63.0.0/24"
}
`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			api := newMockVPSAPI(t)
			tf := newTerraformCLI(t, api.server.URL)
			tf.writeMainTF(tc.hcl)

			code, out := tf.run("import", tc.addr, missingID)
			if code == 0 {
				t.Fatalf("expected terraform import %s %s to fail on 404, succeeded:\n%s", tc.addr, missingID, out)
			}
			if got := tf.readState().resourceCount(); got != 0 {
				t.Fatalf("expected 0 resources in state after failed 404 import, got %d", got)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// Async Create (wait_for_active = false)
// ---------------------------------------------------------------------------

func TestDriftLoopback_AsyncServerCreate(t *testing.T) {
	t.Run("rejects wait_for_active=false combined with floating_ip_id before POST /servers", func(t *testing.T) {
		api := newMockVPSAPI(t)
		fipID := "77777777-7777-4777-8777-777777777777"

		cfg := providerBlockHCL(api.server.URL) + fmt.Sprintf(`
resource "zillaforge_server" "async_invalid" {
  name            = "async-invalid"
  flavor_id       = %q
  image_id        = %q
  wait_for_active = false
  network_attachment {
    network_id         = %q
    primary            = true
    security_group_ids = [%q]
    floating_ip_id     = %q
  }
}
`, testFlavorID, testImageID, testNetworkID, testSGID, fipID)

		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{
				{
					Config:      cfg,
					ExpectError: regexp.MustCompile(`Invalid Configuration Combination`),
				},
			},
		})

		if got := api.countRequests(http.MethodPost, "/servers"); got != 0 {
			t.Fatalf("expected 0 POST /servers calls when validation rejects wait_for_active=false + floating_ip_id, got %d", got)
		}
	})

	t.Run("valid wait_for_active=false BUILD empty NIC -> refresh BUILD -> ACTIVE with zero inconsistency", func(t *testing.T) {
		api := newMockVPSAPI(t)
		api.createStatus = servermodels.ServerStatusBuild
		api.createEmptyNICs = true

		tf := newTerraformCLI(t, api.server.URL)
		tf.writeMainTF(fmt.Sprintf(`
resource "zillaforge_server" "async" {
  name            = "async-valid"
  flavor_id       = %q
  image_id        = %q
  wait_for_active = false
  network_attachment {
    network_id         = %q
    primary            = true
    security_group_ids = [%q]
  }
}
`, testFlavorID, testImageID, testNetworkID, testSGID))

		// Step 1: Create while BUILD + empty NICs -> succeeds with planned attachment & ID.
		tf.mustRun("apply", "-auto-approve")
		attrs := tf.readState().findAttrs("zillaforge_server", "async")
		if attrs == nil {
			t.Fatal("expected server in state after async create")
		}
		srvID, _ := attrs["id"].(string)
		if status, _ := attrs["status"].(string); status != "BUILD" {
			t.Fatalf("expected status BUILD, got %q", status)
		}
		if nics, ok := attrs["network_attachment"].([]interface{}); !ok || len(nics) != 1 {
			t.Fatalf("expected 1 planned network_attachment during BUILD, got %#v", attrs["network_attachment"])
		}

		// Step 2: Refresh while still BUILD + empty NICs -> retains planned attachment.
		tf.mustRun("apply", "-refresh-only", "-auto-approve")
		attrs = tf.readState().findAttrs("zillaforge_server", "async")
		if nics, ok := attrs["network_attachment"].([]interface{}); !ok || len(nics) != 1 {
			t.Fatalf("expected 1 retained network_attachment on BUILD refresh, got %#v", attrs["network_attachment"])
		}

		// Step 3: Transition server to ACTIVE and populate NIC -> refresh succeeds & plan has zero diff.
		api.mu.Lock()
		api.servers[srvID].Status = servermodels.ServerStatusActive
		api.serverNICs[srvID] = []*servermodels.ServerNIC{
			{
				ID:        api.nextUUID('b'),
				MAC:       "fa:16:3e:00:00:02",
				NetworkID: testNetworkID,
				Addresses: []string{"10.0.0.10"},
				SGIDs:     []string{testSGID},
			},
		}
		api.mu.Unlock()

		tf.mustRun("apply", "-refresh-only", "-auto-approve")
		attrs = tf.readState().findAttrs("zillaforge_server", "async")
		if status, _ := attrs["status"].(string); status != "ACTIVE" {
			t.Fatalf("expected status ACTIVE after transition, got %q", status)
		}

		// terraform plan -detailed-exitcode returns 0 when no diff exists.
		code, out := tf.run("plan", "-detailed-exitcode")
		if code != 0 {
			t.Fatalf("expected zero diff after BUILD -> ACTIVE transition (exit 0), got %d:\n%s", code, out)
		}
	})

	t.Run("rejects wait_for_active=false with unknown-until-apply non-null floating_ip_id before POST /servers", func(t *testing.T) {
		api := newMockVPSAPI(t)

		cfg := providerBlockHCL(api.server.URL) + fmt.Sprintf(`
resource "zillaforge_floating_ip" "fip" {
  name = "async-unknown-fip"
}

resource "zillaforge_server" "async_invalid_ref" {
  name            = "async-invalid-ref"
  flavor_id       = %q
  image_id        = %q
  wait_for_active = false
  network_attachment {
    network_id         = %q
    primary            = true
    security_group_ids = [%q]
    floating_ip_id     = zillaforge_floating_ip.fip.id
  }
}
`, testFlavorID, testImageID, testNetworkID, testSGID)

		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{
				{
					Config:      cfg,
					ExpectError: regexp.MustCompile(`Invalid Configuration Combination`),
				},
			},
		})

		if got := api.countRequests(http.MethodPost, "/servers"); got != 0 {
			t.Fatalf("expected 0 POST /servers calls when unknown floating_ip_id resolves non-null, got %d", got)
		}
	})

	t.Run("allows wait_for_active=false when unknown floating_ip_id resolves to null", func(t *testing.T) {
		api := newMockVPSAPI(t)

		cfg := providerBlockHCL(api.server.URL) + fmt.Sprintf(`
resource "zillaforge_floating_ip" "unused" {
  name = "async-null-ref-fip"
}

resource "zillaforge_server" "async_null_ref" {
  name            = "async-null-ref"
  flavor_id       = %q
  image_id        = %q
  wait_for_active = false
  network_attachment {
    network_id         = %q
    primary            = true
    security_group_ids = [%q]
    floating_ip_id     = zillaforge_floating_ip.unused.device_id
  }
}
`, testFlavorID, testImageID, testNetworkID, testSGID)

		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{
				{
					Config: cfg,
					Check:  resource.TestCheckResourceAttr("zillaforge_server.async_null_ref", "name", "async-null-ref"),
				},
			},
		})
	})

	t.Run("preserves partially provisioned NICs and incomplete NIC fields during BUILD create and refresh", func(t *testing.T) {
		secondNetworkID := "44444444-4444-4444-8444-444444444445"
		api := newMockVPSAPI(t)
		api.createStatus = servermodels.ServerStatusBuild

		// Mode 1: return only NIC 0 (with incomplete empty Addresses and SGIDs) while NIC 1 is missing.
		// Mode 2: return both NICs, with NIC 1 having empty Addresses and SGIDs while still BUILD.
		// Mode 0: return complete NICs from mock store.
		var modeMu sync.Mutex
		mode := 1
		api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/nics") {
				modeMu.Lock()
				curMode := mode
				modeMu.Unlock()
				if curMode == 0 {
					return false
				}
				parts := strings.Split(r.URL.Path, "/")
				srvID := parts[len(parts)-2]
				api.mu.Lock()
				nics := api.serverNICs[srvID]
				var respNICs []*servermodels.ServerNIC
				switch curMode {
				case 1:
					if len(nics) > 0 {
						// NIC 0 exists, but its address and security groups have not materialized yet.
						respNICs = []*servermodels.ServerNIC{
							{
								ID:        nics[0].ID,
								MAC:       nics[0].MAC,
								NetworkID: nics[0].NetworkID,
								Addresses: nil,
								SGIDs:     nil,
							},
						}
					}
				case 2:
					if len(nics) >= 2 {
						// Both NICs exist, but NIC 1 has empty Addresses and SGIDs during BUILD.
						respNICs = []*servermodels.ServerNIC{
							nics[0],
							{
								ID:        nics[1].ID,
								MAC:       nics[1].MAC,
								NetworkID: nics[1].NetworkID,
								Addresses: nil,
								SGIDs:     nil,
							},
						}
					}
				}
				api.mu.Unlock()
				writeJSON(w, http.StatusOK, servermodels.ServerNICsListResponse{NICs: respNICs})
				return true
			}
			return false
		})

		tf := newTerraformCLI(t, api.server.URL)
		tf.writeMainTF(fmt.Sprintf(`
resource "zillaforge_server" "partial_build" {
  name            = "partial-build"
  flavor_id       = %q
  image_id        = %q
  wait_for_active = false

  network_attachment {
    network_id         = %q
    primary            = true
    security_group_ids = [%q]
  }

  network_attachment {
    network_id         = %q
    ip_address         = "10.0.2.99"
    primary            = false
    security_group_ids = [%q]
  }
}
`, testFlavorID, testImageID, testNetworkID, testSGID, secondNetworkID, testSGID))

		// Step 1: Create while BUILD returns only incomplete NIC 0; NIC 1 preserves planned ip_address & SGs.
		tf.mustRun("apply", "-auto-approve")
		attrs := tf.readState().findAttrs("zillaforge_server", "partial_build")
		srvID, _ := attrs["id"].(string)
		nics, ok := attrs["network_attachment"].([]interface{})
		if !ok || len(nics) != 2 {
			t.Fatalf("expected 2 network_attachments after partial BUILD create, got %#v", attrs["network_attachment"])
		}
		firstAtt, _ := nics[0].(map[string]interface{})
		if sgs, ok := firstAtt["security_group_ids"].([]interface{}); !ok || len(sgs) != 1 || sgs[0] != testSGID {
			t.Fatalf("expected first attachment to retain security_group_ids [%s], got %#v", testSGID, firstAtt["security_group_ids"])
		}
		secondAtt, _ := nics[1].(map[string]interface{})
		if gotIP, _ := secondAtt["ip_address"].(string); gotIP != "10.0.2.99" {
			t.Fatalf("expected second attachment to preserve planned ip_address 10.0.2.99, got %q", gotIP)
		}

		// Step 2: Refresh while still BUILD with incomplete NIC 0 and missing NIC 1 -> retains both attachments and SGs.
		tf.mustRun("apply", "-refresh-only", "-auto-approve")
		attrs = tf.readState().findAttrs("zillaforge_server", "partial_build")
		nics, ok = attrs["network_attachment"].([]interface{})
		if !ok || len(nics) != 2 {
			t.Fatalf("expected 2 network_attachments retained during partial BUILD refresh, got %#v", attrs["network_attachment"])
		}
		firstAtt, _ = nics[0].(map[string]interface{})
		if sgs, ok := firstAtt["security_group_ids"].([]interface{}); !ok || len(sgs) != 1 || sgs[0] != testSGID {
			t.Fatalf("expected first attachment SGs retained on BUILD refresh, got %#v", firstAtt["security_group_ids"])
		}
		secondAtt, _ = nics[1].(map[string]interface{})
		if gotIP, _ := secondAtt["ip_address"].(string); gotIP != "10.0.2.99" {
			t.Fatalf("expected second attachment ip_address 10.0.2.99 retained on BUILD refresh, got %q", gotIP)
		}

		// Step 3: Refresh while still BUILD where NIC 1 now exists but its Addresses & SGIDs are still empty ->
		// must retain planned fixed IP and SGs with zero spurious diff on plan.
		modeMu.Lock()
		mode = 2
		modeMu.Unlock()

		tf.mustRun("apply", "-refresh-only", "-auto-approve")
		attrs = tf.readState().findAttrs("zillaforge_server", "partial_build")
		nics, _ = attrs["network_attachment"].([]interface{})
		secondAtt, _ = nics[1].(map[string]interface{})
		if gotIP, _ := secondAtt["ip_address"].(string); gotIP != "10.0.2.99" {
			t.Fatalf("expected second attachment to retain ip_address 10.0.2.99 when NIC exists with empty Addresses during BUILD, got %q", gotIP)
		}
		if sgs, ok := secondAtt["security_group_ids"].([]interface{}); !ok || len(sgs) != 1 || sgs[0] != testSGID {
			t.Fatalf("expected second attachment to retain SGs [%s] when NIC exists with empty SGIDs during BUILD, got %#v", testSGID, secondAtt["security_group_ids"])
		}
		code, out := tf.run("plan", "-detailed-exitcode")
		if code != 0 {
			t.Fatalf("expected zero spurious diff while NIC 1 has incomplete fields during BUILD, got %d:\n%s", code, out)
		}

		// Step 4: Both NICs complete and server transitions to ACTIVE -> clean refresh and zero-diff plan.
		modeMu.Lock()
		mode = 0
		modeMu.Unlock()
		api.mu.Lock()
		api.servers[srvID].Status = servermodels.ServerStatusActive
		api.mu.Unlock()

		tf.mustRun("apply", "-refresh-only", "-auto-approve")
		code, out = tf.run("plan", "-detailed-exitcode")
		if code != 0 {
			t.Fatalf("expected zero diff after partial BUILD -> ACTIVE transition, got %d:\n%s", code, out)
		}
	})

	t.Run("preserves omitted or empty security_group_ids when VPS returns default security group on create", func(t *testing.T) {
		defaultSGID := "55555555-5555-4555-8555-555555555559"

		cases := []struct {
			name      string
			sgLine    string
			wantNull  bool
			wantCount int
		}{
			{
				name:     "omitted security_group_ids",
				sgLine:   "",
				wantNull: true,
			},
			{
				name:      "empty security_group_ids",
				sgLine:    "security_group_ids = []",
				wantNull:  false,
				wantCount: 0,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				api := newMockVPSAPI(t)
				// Simulate VPS attaching a default security group when NIC create has no explicit SGIDs.
				api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
					if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/nics") {
						parts := strings.Split(r.URL.Path, "/")
						srvID := parts[len(parts)-2]
						api.mu.Lock()
						nics := api.serverNICs[srvID]
						out := make([]*servermodels.ServerNIC, len(nics))
						for i, nic := range nics {
							cp := *nic
							if len(cp.SGIDs) == 0 {
								cp.SGIDs = []string{defaultSGID}
								cp.SecurityGroups = []*vpscommon.IDName{
									{ID: defaultSGID, Name: "default"},
								}
							}
							out[i] = &cp
						}
						api.mu.Unlock()
						writeJSON(w, http.StatusOK, servermodels.ServerNICsListResponse{NICs: out})
						return true
					}
					return false
				})

				tf := newTerraformCLI(t, api.server.URL)
				tf.writeMainTF(fmt.Sprintf(`
resource "zillaforge_server" "default_sg" {
  name      = "default-sg-srv"
  flavor_id = %q
  image_id  = %q
  network_attachment {
    network_id = %q
    primary    = true
    %s
  }
}
`, testFlavorID, testImageID, testNetworkID, tc.sgLine))

				tf.mustRun("apply", "-auto-approve")
				checkSGState := func(phase string) {
					attrs := tf.readState().findAttrs("zillaforge_server", "default_sg")
					if attrs == nil {
						t.Fatalf("expected server in state after %s", phase)
					}
					nics, ok := attrs["network_attachment"].([]interface{})
					if !ok || len(nics) != 1 {
						t.Fatalf("expected 1 network_attachment after %s, got %#v", phase, attrs["network_attachment"])
					}
					att, _ := nics[0].(map[string]interface{})
					if tc.wantNull {
						if att["security_group_ids"] != nil {
							t.Fatalf("expected security_group_ids to be null after %s, got %#v", phase, att["security_group_ids"])
						}
					} else {
						sgs, ok := att["security_group_ids"].([]interface{})
						if !ok || len(sgs) != tc.wantCount {
							t.Fatalf("expected security_group_ids len %d after %s, got %#v", tc.wantCount, phase, att["security_group_ids"])
						}
					}
				}
				checkSGState("apply")

				tf.mustRun("apply", "-refresh-only", "-auto-approve")
				checkSGState("refresh-only")

				code, out := tf.run("plan", "-detailed-exitcode")
				if code != 0 {
					t.Fatalf("expected zero-diff plan with default VPS security group, got exit %d:\n%s", code, out)
				}

				if !tc.wantNull {
					// Unrelated Update (description change) when an external SG appears before Update
					// MUST NOT bless the external SG as a platform default.
					externalSGID := "55555555-5555-4555-8555-555555555558"
					srvID, _ := tf.readState().findAttrs("zillaforge_server", "default_sg")["id"].(string)
					api.mu.Lock()
					for _, nic := range api.serverNICs[srvID] {
						nic.SGIDs = []string{defaultSGID, externalSGID}
						nic.SecurityGroups = []*vpscommon.IDName{
							{ID: defaultSGID, Name: "default"},
							{ID: externalSGID, Name: "external-sg"},
						}
					}
					api.mu.Unlock()

					tf.writeMainTF(fmt.Sprintf(`
resource "zillaforge_server" "default_sg" {
  name        = "default-sg-srv"
  description = "updated description"
  flavor_id   = %q
  image_id    = %q
  network_attachment {
    network_id = %q
    primary    = true
    %s
  }
}
`, testFlavorID, testImageID, testNetworkID, tc.sgLine))
					tf.mustRun("apply", "-refresh=false", "-auto-approve")

					// Next plan MUST still detect the externally attached security group as drift.
					code, out = tf.run("plan", "-detailed-exitcode")
					if code != 2 {
						t.Fatalf("expected drift exit code 2 when external security group is attached to [] (even after unrelated update), got %d:\n%s", code, out)
					}
					if !strings.Contains(out, externalSGID) {
						t.Fatalf("expected plan output to surface externally attached SG %s, got:\n%s", externalSGID, out)
					}
				}
			})
		}
	})

	t.Run("records authoritative default SG and surfaces external SGs when async BUILD transitions to ACTIVE for security_group_ids = []", func(t *testing.T) {
		defaultSGID := "55555555-5555-4555-8555-555555555559"
		externalSGID := "55555555-5555-4555-8555-555555555558"

		t.Run("authoritative default SG captured cleanly", func(t *testing.T) {
			api := newMockVPSAPI(t)
			api.createStatus = servermodels.ServerStatusBuild
			api.createEmptyNICs = true

			tf := newTerraformCLI(t, api.server.URL)
			tf.writeMainTF(fmt.Sprintf(`
resource "zillaforge_server" "async_empty_sg" {
  name            = "async-empty-sg"
  flavor_id       = %q
  image_id        = %q
  wait_for_active = false
  network_attachment {
    network_id         = %q
    primary            = true
    security_group_ids = []
  }
}
`, testFlavorID, testImageID, testNetworkID))

			// Step 1: Create while BUILD with empty NICs -> succeeds with [] and marks defaults pending.
			tf.mustRun("apply", "-auto-approve")
			srvID, _ := tf.readState().findAttrs("zillaforge_server", "async_empty_sg")["id"].(string)

			// Step 2: Server transitions to ACTIVE and VPS materializes the NIC with its authoritative "default" SG.
			api.mu.Lock()
			api.servers[srvID].Status = servermodels.ServerStatusActive
			api.serverNICs[srvID] = []*servermodels.ServerNIC{
				{
					ID:        api.nextUUID('b'),
					MAC:       "fa:16:3e:00:00:09",
					NetworkID: testNetworkID,
					Addresses: []string{"10.0.0.19"},
					SGIDs:     []string{defaultSGID},
					SecurityGroups: []*vpscommon.IDName{
						{ID: defaultSGID, Name: "default"},
					},
				},
			}
			api.mu.Unlock()

			// Step 3: Refresh finalizes the authoritative platform default SG baseline -> zero-diff plan.
			tf.mustRun("apply", "-refresh-only", "-auto-approve")
			code, out := tf.run("plan", "-detailed-exitcode")
			if code != 0 {
				t.Fatalf("expected zero-diff plan after BUILD->ACTIVE authoritative default SG capture, got %d:\n%s", code, out)
			}

			// Step 4: Subsequent external SG attachment IS detected as drift.
			api.mu.Lock()
			api.serverNICs[srvID][0].SGIDs = []string{defaultSGID, externalSGID}
			api.serverNICs[srvID][0].SecurityGroups = []*vpscommon.IDName{
				{ID: defaultSGID, Name: "default"},
				{ID: externalSGID, Name: "external-sg"},
			}
			api.mu.Unlock()

			code, out = tf.run("plan", "-detailed-exitcode")
			if code != 2 || !strings.Contains(out, externalSGID) {
				t.Fatalf("expected drift exit code 2 surfacing %s, got code=%d:\n%s", externalSGID, code, out)
			}
		})

		t.Run("external SG attached before first refresh while pending is surfaced as drift", func(t *testing.T) {
			api := newMockVPSAPI(t)
			api.createStatus = servermodels.ServerStatusBuild
			api.createEmptyNICs = true

			tf := newTerraformCLI(t, api.server.URL)
			tf.writeMainTF(fmt.Sprintf(`
resource "zillaforge_server" "async_pending_drift" {
  name            = "async-pending-drift"
  flavor_id       = %q
  image_id        = %q
  wait_for_active = false
  network_attachment {
    network_id         = %q
    primary            = true
    security_group_ids = []
  }
}
`, testFlavorID, testImageID, testNetworkID))

			tf.mustRun("apply", "-auto-approve")
			srvID, _ := tf.readState().findAttrs("zillaforge_server", "async_pending_drift")["id"].(string)

			// Before the first refresh sees the NIC, an external non-default SG is already attached.
			api.mu.Lock()
			api.servers[srvID].Status = servermodels.ServerStatusActive
			api.serverNICs[srvID] = []*servermodels.ServerNIC{
				{
					ID:        api.nextUUID('b'),
					MAC:       "fa:16:3e:00:00:0a",
					NetworkID: testNetworkID,
					Addresses: []string{"10.0.0.20"},
					SGIDs:     []string{defaultSGID, externalSGID},
					SecurityGroups: []*vpscommon.IDName{
						{ID: defaultSGID, Name: "default"},
						{ID: externalSGID, Name: "external-sg"},
					},
				},
			}
			api.mu.Unlock()

			code, out := tf.run("plan", "-detailed-exitcode")
			if code != 2 || !strings.Contains(out, externalSGID) {
				t.Fatalf("expected drift exit code 2 surfacing external SG %s attached while pending, got code=%d:\n%s", externalSGID, code, out)
			}
		})

		t.Run("unnamed SGs without SecurityGroups metadata on create are treated as ambiguous and surfaced on refresh", func(t *testing.T) {
			api := newMockVPSAPI(t)
			api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
				if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/nics") {
					parts := strings.Split(r.URL.Path, "/")
					srvID := parts[len(parts)-2]
					api.mu.Lock()
					nics := api.serverNICs[srvID]
					out := make([]*servermodels.ServerNIC, len(nics))
					for i, nic := range nics {
						cp := *nic
						cp.SGIDs = []string{externalSGID}
						cp.SecurityGroups = nil
						out[i] = &cp
					}
					api.mu.Unlock()
					writeJSON(w, http.StatusOK, servermodels.ServerNICsListResponse{NICs: out})
					return true
				}
				return false
			})

			tf := newTerraformCLI(t, api.server.URL)
			tf.writeMainTF(fmt.Sprintf(`
resource "zillaforge_server" "unnamed_sg" {
  name      = "unnamed-sg-srv"
  flavor_id = %q
  image_id  = %q
  network_attachment {
    network_id         = %q
    primary            = true
    security_group_ids = []
  }
}
`, testFlavorID, testImageID, testNetworkID))

			// Create succeeds preserving planned [] (no inconsistent apply error).
			tf.mustRun("apply", "-auto-approve")

			// Next plan surfaces the unnamed SG as drift rather than silently trusting it as a default.
			code, out := tf.run("plan", "-detailed-exitcode")
			if code != 2 || !strings.Contains(out, externalSGID) {
				t.Fatalf("expected drift exit code 2 surfacing unnamed SG %s, got code=%d:\n%s", externalSGID, code, out)
			}
		})
	})

	t.Run("post-create 401 and 503 on NICs().List persist server ID in state before erroring", func(t *testing.T) {
		for _, nicStatus := range []int{http.StatusUnauthorized, http.StatusServiceUnavailable} {
			t.Run(fmt.Sprintf("HTTP_%d", nicStatus), func(t *testing.T) {
				api := newMockVPSAPI(t)
				api.createStatus = servermodels.ServerStatusBuild
				api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
					if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/nics") {
						writeVPSError(w, nicStatus, 0, "nic retrieval failed after create")
						return true
					}
					return false
				})

				tf := newTerraformCLI(t, api.server.URL)
				tf.writeMainTF(fmt.Sprintf(`
resource "zillaforge_server" "async_err" {
  name            = "async-err"
  flavor_id       = %q
  image_id        = %q
  wait_for_active = false
  network_attachment {
    network_id         = %q
    primary            = true
    security_group_ids = []
  }
}
`, testFlavorID, testImageID, testNetworkID))

				code, out := tf.run("apply", "-auto-approve")
				if code == 0 {
					t.Fatalf("expected non-zero exit when post-create NICs().List returns %d", nicStatus)
				}
				inst := tf.readState().findServerInstance("async_err")
				if inst == nil {
					t.Fatalf("expected server ID persisted in state after post-create NIC HTTP %d", nicStatus)
				}
				if inst.Status != "tainted" {
					t.Fatalf("expected tainted status in state, got %q", inst.Status)
				}
				srvID, _ := inst.Attributes["id"].(string)
				if srvID == "" {
					t.Fatal("expected non-empty server id in persisted partial state")
				}
				if !strings.Contains(out, srvID) {
					t.Fatalf("expected apply error output to contain server ID %q:\n%s", srvID, out)
				}
				if nics, ok := inst.Attributes["network_attachment"].([]interface{}); !ok || len(nics) != 1 {
					t.Fatalf("expected planned network_attachment persisted in partial state, got %#v", inst.Attributes["network_attachment"])
				}
				if !inst.hasDefaultSecurityGroupIDs(t) {
					t.Fatalf("expected default_security_group_ids persisted in private state for security_group_ids = []")
				}

				// Recover mock API and verify clean terraform destroy reaches VPS 404.
				api.setOverride(nil)
				tf.mustRun("destroy", "-auto-approve")
				if got := tf.readState().resourceCount(); got != 0 {
					t.Fatalf("expected empty state after destroy, got %d resources", got)
				}
				api.mu.Lock()
				_, stillExists := api.servers[srvID]
				api.mu.Unlock()
				if stillExists {
					t.Fatalf("expected server %s deleted to VPS 404 after destroy", srvID)
				}
			})
		}
	})

	t.Run("L7 synchronous wait_for_active=true NICs().List failure persists default SGs and pending inline FIPs and cleans up on destroy", func(t *testing.T) {
		api := newMockVPSAPI(t)
		api.mu.Lock()
		fipID := api.nextUUID('c')
		api.floatingIPs[fipID] = &floatingipmodels.FloatingIP{
			ID:        fipID,
			UUID:      fipID,
			Name:      "l7-sync-fip",
			Address:   "203.0.113.77",
			ProjectID: testProjectID,
			Status:    floatingipmodels.FloatingIPStatusDown,
		}
		api.mu.Unlock()

		var nicListCalls atomic.Int32
		api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/nics") {
				// 1st call is inside AssociateFloatingIPsForServer; fail post-association NIC fetch.
				if nicListCalls.Add(1) >= 2 {
					writeVPSError(w, http.StatusServiceUnavailable, 0, "post-association nic list failed")
					return true
				}
			}
			return false
		})

		tf := newTerraformCLI(t, api.server.URL)
		tf.writeMainTF(fmt.Sprintf(`
resource "zillaforge_server" "sync_nic_err" {
  name            = "sync-nic-err"
  flavor_id       = %q
  image_id        = %q
  wait_for_active = true
  network_attachment {
    network_id         = %q
    primary            = true
    security_group_ids = []
    floating_ip_id     = %q
  }
}
`, testFlavorID, testImageID, testNetworkID, fipID))

		code, out := tf.run("apply", "-auto-approve")
		if code == 0 {
			t.Fatalf("expected non-zero exit on synchronous NICs().List failure:\n%s", out)
		}
		inst := tf.readState().findServerInstance("sync_nic_err")
		if inst == nil {
			t.Fatal("expected server persisted in state on synchronous NICs().List failure")
		}
		if inst.Status != "tainted" {
			t.Fatalf("expected tainted status, got %q", inst.Status)
		}
		srvID, _ := inst.Attributes["id"].(string)
		if srvID == "" {
			t.Fatal("expected non-empty server ID")
		}
		if !strings.Contains(out, srvID) {
			t.Fatalf("expected error output to contain server ID %q:\n%s", srvID, out)
		}
		if !inst.hasDefaultSecurityGroupIDs(t) {
			t.Fatal("expected default_security_group_ids in private state")
		}
		if gotFIPs := inst.pendingInlineFIPs(t); !reflect.DeepEqual(gotFIPs, map[string][]string{testNetworkID: {fipID}}) {
			t.Fatalf("pending_inline_fip_ids = %#v, want %s:[%s]", gotFIPs, testNetworkID, fipID)
		}

		// Recover mock API (even with delayed FloatingIP == nil on NICs) and verify destroy disassociates FIP and deletes server to VPS 404.
		api.setOverride(nil)
		api.mu.Lock()
		for _, nic := range api.serverNICs[srvID] {
			nic.FloatingIP = nil
		}
		api.mu.Unlock()

		tf.mustRun("destroy", "-auto-approve")
		if got := tf.readState().resourceCount(); got != 0 {
			t.Fatalf("expected empty state after destroy, got %d resources", got)
		}
		if got := api.countRequests(http.MethodPost, "/floatingips/"+fipID+"/disassociate"); got != 1 {
			t.Fatalf("expected inline FIP %s disassociated once during destroy, got %d", fipID, got)
		}
		api.mu.Lock()
		_, stillExists := api.servers[srvID]
		fipOwner := api.floatingIPs[fipID].DeviceID
		api.mu.Unlock()
		if stillExists {
			t.Fatalf("expected server %s deleted to VPS 404", srvID)
		}
		if fipOwner != "" {
			t.Fatalf("expected inline FIP detached after destroy, got DeviceID=%q", fipOwner)
		}
	})
}

// ---------------------------------------------------------------------------
// Wire contract capture: keypair_id, single-Base64 password & boot_script
// ---------------------------------------------------------------------------

func TestDriftLoopback_ServerCreateWireContract(t *testing.T) {
	api := newMockVPSAPI(t)
	keypairID := "66666666-6666-4666-8666-666666666666"
	rawPassword := "MyRawP@ss123!"
	rawUserData := "#cloud-config\npackage_update: true\n"

	cfg := providerBlockHCL(api.server.URL) + fmt.Sprintf(`
resource "zillaforge_server" "wire" {
  name      = "wire-contract-srv"
  flavor_id = %q
  image_id  = %q
  keypair   = %q
  password  = %q
  user_data = %q
  network_attachment {
    network_id         = %q
    primary            = true
    security_group_ids = [%q]
  }
}
`, testFlavorID, testImageID, keypairID, rawPassword, rawUserData, testNetworkID, testSGID)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: provider.TestAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: cfg,
				Check:  resource.TestCheckResourceAttr("zillaforge_server.wire", "keypair", keypairID),
			},
		},
	})

	body := api.lastRequestBody(http.MethodPost, "/servers")
	if body == "" {
		t.Fatal("expected captured POST /servers body")
	}

	var captured map[string]interface{}
	if err := json.Unmarshal([]byte(body), &captured); err != nil {
		t.Fatalf("unmarshal captured POST /servers body: %v", err)
	}

	if got, _ := captured["keypair_id"].(string); got != keypairID {
		t.Fatalf("captured keypair_id = %q, want %q", got, keypairID)
	}
	wantPass := base64.StdEncoding.EncodeToString([]byte(rawPassword))
	if got, _ := captured["password"].(string); got != wantPass {
		t.Fatalf("captured password = %q, want single-Base64 %q", got, wantPass)
	}
	wantBoot := base64.StdEncoding.EncodeToString([]byte(rawUserData))
	if got, _ := captured["boot_script"].(string); got != wantBoot {
		t.Fatalf("captured boot_script = %q, want single-Base64 %q", got, wantBoot)
	}
}

// ---------------------------------------------------------------------------
// Failed server create state persistence & destroy-refresh cleanup (L1-L3, L5-L6, L8)
// ---------------------------------------------------------------------------

func TestDriftLoopback_FailedServerCreatePersistence(t *testing.T) {
	t.Run("L1 single-server ERROR persists tainted state and destroys cleanly to VPS 404", func(t *testing.T) {
		api := newMockVPSAPI(t)
		api.createStatus = servermodels.ServerStatusBuild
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

		tf := newTerraformCLI(t, api.server.URL)
		tf.writeMainTF(fmt.Sprintf(`
resource "zillaforge_server" "srv" {
  name      = "l1-error-srv"
  flavor_id = %q
  image_id  = %q
  network_attachment {
    network_id         = %q
    primary            = true
    security_group_ids = [%q]
  }
}
`, testFlavorID, testImageID, testNetworkID, testSGID))

		code, out := tf.run("apply", "-auto-approve")
		if code == 0 {
			t.Fatalf("expected apply to fail on server ERROR:\n%s", out)
		}

		inst := tf.readState().findServerInstance("srv")
		if inst == nil {
			t.Fatal("expected failed server persisted in terraform.tfstate")
		}
		if inst.Status != "tainted" {
			t.Fatalf("expected tainted instance status, got %q", inst.Status)
		}
		srvID, _ := inst.Attributes["id"].(string)
		status, _ := inst.Attributes["status"].(string)
		if srvID == "" || status != "ERROR" {
			t.Fatalf("unexpected persisted state: id=%q status=%q", srvID, status)
		}
		if !strings.Contains(out, srvID) {
			t.Fatalf("expected error output to include server ID %q:\n%s", srvID, out)
		}

		api.setOverride(nil)
		tf.mustRun("destroy", "-auto-approve")
		if got := tf.readState().resourceCount(); got != 0 {
			t.Fatalf("expected empty state after destroy, got %d resources", got)
		}
		if got := api.countRequests(http.MethodDelete, "/servers/"+srvID); got != 1 {
			t.Fatalf("expected 1 DELETE /servers/%s call, got %d", srvID, got)
		}
		api.mu.Lock()
		_, stillExists := api.servers[srvID]
		api.mu.Unlock()
		if stillExists {
			t.Fatalf("expected server %s deleted to VPS 404", srvID)
		}
	})

	t.Run("L2 waiter timeout retains BUILD, stalled final Get respects timeouts.create, and polling error persists tainted state", func(t *testing.T) {
		t.Run("waiter timeout retains BUILD without fabricating ERROR", func(t *testing.T) {
			api := newMockVPSAPI(t)
			api.createStatus = servermodels.ServerStatusBuild

			tf := newTerraformCLI(t, api.server.URL)
			tf.writeMainTF(fmt.Sprintf(`
resource "zillaforge_server" "srv" {
  name      = "l2-timeout-srv"
  flavor_id = %q
  image_id  = %q
  timeouts {
    create = "300ms"
  }
  network_attachment {
    network_id         = %q
    primary            = true
    security_group_ids = [%q]
  }
}
`, testFlavorID, testImageID, testNetworkID, testSGID))

			code, out := tf.run("apply", "-auto-approve")
			if code == 0 {
				t.Fatalf("expected apply to fail on create timeout:\n%s", out)
			}
			inst := tf.readState().findServerInstance("srv")
			if inst == nil || inst.Status != "tainted" {
				t.Fatalf("expected tainted instance persisted, got %+v", inst)
			}
			srvID, _ := inst.Attributes["id"].(string)
			status, _ := inst.Attributes["status"].(string)
			if srvID == "" || status != "BUILD" {
				t.Fatalf("expected persisted id and BUILD status (never fabricated ERROR), got id=%q status=%q", srvID, status)
			}

			tf.mustRun("destroy", "-auto-approve")
			if got := tf.readState().resourceCount(); got != 0 {
				t.Fatalf("expected empty state after destroy, got %d", got)
			}
			api.mu.Lock()
			_, stillExists := api.servers[srvID]
			api.mu.Unlock()
			if stillExists {
				t.Fatalf("expected server %s deleted to VPS 404", srvID)
			}
		})

		t.Run("stalled final Get after ACTIVE exceeds timeouts.create and persists tainted state", func(t *testing.T) {
			api := newMockVPSAPI(t)
			api.createStatus = servermodels.ServerStatusActive

			var getCalls atomic.Int32
			releaseStall := make(chan struct{})
			defer close(releaseStall)

			api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
				if r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/servers/") && !strings.Contains(r.URL.Path, "/nics") {
					call := getCalls.Add(1)
					if call == 2 {
						// Stall the post-wait final Get until waitCtx cancels it.
						select {
						case <-r.Context().Done():
						case <-releaseStall:
						}
						return true
					}
				}
				return false
			})

			tf := newTerraformCLI(t, api.server.URL)
			tf.writeMainTF(fmt.Sprintf(`
resource "zillaforge_server" "srv" {
  name      = "l2-stalled-final-get"
  flavor_id = %q
  image_id  = %q
  timeouts {
    create = "300ms"
  }
  network_attachment {
    network_id         = %q
    primary            = true
    security_group_ids = [%q]
  }
}
`, testFlavorID, testImageID, testNetworkID, testSGID))

			start := time.Now()
			code, out := tf.run("apply", "-auto-approve")
			elapsed := time.Since(start)
			if code == 0 {
				t.Fatalf("expected apply to fail when final Get stalls past timeouts.create:\n%s", out)
			}
			if elapsed > 10*time.Second {
				t.Fatalf("stalled final Get took %v; expected bounded timeouts.create", elapsed)
			}
			inst := tf.readState().findServerInstance("srv")
			if inst == nil || inst.Status != "tainted" {
				t.Fatalf("expected tainted instance persisted after stalled final Get, got %+v", inst)
			}
			srvID, _ := inst.Attributes["id"].(string)
			if srvID == "" {
				t.Fatal("expected non-empty server id")
			}

			api.setOverride(nil)
			tf.mustRun("destroy", "-auto-approve")
			if got := tf.readState().resourceCount(); got != 0 {
				t.Fatalf("expected empty state after destroy, got %d", got)
			}
		})

		t.Run("polling error persists tainted state and destroys cleanly", func(t *testing.T) {
			api := newMockVPSAPI(t)
			api.createStatus = servermodels.ServerStatusBuild

			var getCalls atomic.Int32
			api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
				if r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/servers/") && !strings.Contains(r.URL.Path, "/nics") {
					if getCalls.Add(1) == 1 {
						writeVPSError(w, http.StatusForbidden, 0, "polling forbidden")
						return true
					}
				}
				return false
			})

			tf := newTerraformCLI(t, api.server.URL)
			tf.writeMainTF(fmt.Sprintf(`
resource "zillaforge_server" "srv" {
  name      = "l2-poll-err"
  flavor_id = %q
  image_id  = %q
  network_attachment {
    network_id         = %q
    primary            = true
    security_group_ids = [%q]
  }
}
`, testFlavorID, testImageID, testNetworkID, testSGID))

			code, out := tf.run("apply", "-auto-approve")
			if code == 0 {
				t.Fatalf("expected apply failure on polling 403:\n%s", out)
			}
			inst := tf.readState().findServerInstance("srv")
			if inst == nil || inst.Status != "tainted" {
				t.Fatalf("expected tainted instance on polling error, got %+v", inst)
			}
			srvID, _ := inst.Attributes["id"].(string)
			if srvID == "" {
				t.Fatal("expected non-empty server id")
			}

			api.setOverride(nil)
			tf.mustRun("destroy", "-auto-approve")
			if got := tf.readState().resourceCount(); got != 0 {
				t.Fatalf("expected empty state after destroy, got %d", got)
			}
			api.mu.Lock()
			_, stillExists := api.servers[srvID]
			api.mu.Unlock()
			if stillExists {
				t.Fatalf("expected server %s deleted to VPS 404", srvID)
			}
		})
	})

	t.Run("L3 post-wait probe 404 omits persistence vs 503 falls back to createdServerRes", func(t *testing.T) {
		t.Run("post-wait 404 omits state persistence", func(t *testing.T) {
			api := newMockVPSAPI(t)
			api.createStatus = servermodels.ServerStatusBuild

			var getCalls atomic.Int32
			api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
				if r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/servers/") && !strings.Contains(r.URL.Path, "/nics") {
					call := getCalls.Add(1)
					if call == 1 {
						api.mu.Lock()
						for _, s := range api.servers {
							s.Status = servermodels.ServerStatusError
						}
						api.mu.Unlock()
						return false
					}
					writeVPSNotFound(w, "vanished server")
					return true
				}
				return false
			})

			tf := newTerraformCLI(t, api.server.URL)
			tf.writeMainTF(fmt.Sprintf(`
resource "zillaforge_server" "srv" {
  name      = "l3-404-srv"
  flavor_id = %q
  image_id  = %q
  network_attachment {
    network_id         = %q
    primary            = true
    security_group_ids = [%q]
  }
}
`, testFlavorID, testImageID, testNetworkID, testSGID))

			code, out := tf.run("apply", "-auto-approve")
			if code == 0 {
				t.Fatalf("expected apply error:\n%s", out)
			}
			if got := tf.readState().resourceCount(); got != 0 {
				t.Fatalf("expected state persistence omitted on post-wait 404, got %d resources", got)
			}
			var createdID string
			api.mu.Lock()
			for id := range api.servers {
				createdID = id
			}
			api.mu.Unlock()
			if !strings.Contains(out, createdID) {
				t.Fatalf("expected apply error output to contain created server ID %q:\n%s", createdID, out)
			}
		})

		t.Run("post-wait 503 falls back to createdServerRes and destroys cleanly", func(t *testing.T) {
			api := newMockVPSAPI(t)
			api.createStatus = servermodels.ServerStatusBuild

			var getCalls atomic.Int32
			api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
				if r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/servers/") && !strings.Contains(r.URL.Path, "/nics") {
					call := getCalls.Add(1)
					if call == 1 {
						api.mu.Lock()
						for _, s := range api.servers {
							s.Status = servermodels.ServerStatusError
						}
						api.mu.Unlock()
						return false
					}
					writeVPSError(w, http.StatusServiceUnavailable, 0, "probe unavailable")
					return true
				}
				return false
			})

			tf := newTerraformCLI(t, api.server.URL)
			tf.writeMainTF(fmt.Sprintf(`
resource "zillaforge_server" "srv" {
  name      = "l3-503-srv"
  flavor_id = %q
  image_id  = %q
  network_attachment {
    network_id         = %q
    primary            = true
    security_group_ids = [%q]
  }
}
`, testFlavorID, testImageID, testNetworkID, testSGID))

			code, out := tf.run("apply", "-auto-approve")
			if code == 0 {
				t.Fatalf("expected apply error:\n%s", out)
			}
			inst := tf.readState().findServerInstance("srv")
			if inst == nil || inst.Status != "tainted" {
				t.Fatalf("expected tainted fallback instance on probe 503, got %+v", inst)
			}
			srvID, _ := inst.Attributes["id"].(string)
			status, _ := inst.Attributes["status"].(string)
			if srvID == "" || status != "BUILD" {
				t.Fatalf("expected fallback to createdServerRes (BUILD), got id=%q status=%q", srvID, status)
			}

			api.setOverride(nil)
			tf.mustRun("destroy", "-auto-approve")
			if got := tf.readState().resourceCount(); got != 0 {
				t.Fatalf("expected empty state after destroy, got %d", got)
			}
			api.mu.Lock()
			_, stillExists := api.servers[srvID]
			api.mu.Unlock()
			if stillExists {
				t.Fatalf("expected server %s deleted to VPS 404", srvID)
			}
		})
	})

	t.Run("L5 inline FIP partial failure, delayed-visibility normal Update, and hidden-candidate removal", func(t *testing.T) {
		for _, mode := range []string{"missing_incomplete_nics", "active_delayed_fip_nil"} {
			t.Run("tainted multi-NIC partial FIP failure cleans up under "+mode, func(t *testing.T) {
				api := newMockVPSAPI(t)
				api.mu.Lock()
				fip1 := api.nextUUID('c')
				fip2 := api.nextUUID('c')
				api.floatingIPs[fip1] = &floatingipmodels.FloatingIP{
					ID: fip1, UUID: fip1, Address: "203.0.113.51", ProjectID: testProjectID, Status: floatingipmodels.FloatingIPStatusDown,
				}
				api.floatingIPs[fip2] = &floatingipmodels.FloatingIP{
					ID: fip2, UUID: fip2, Address: "203.0.113.52", ProjectID: testProjectID, Status: floatingipmodels.FloatingIPStatusDown,
				}
				api.mu.Unlock()

				var assocCount atomic.Int32
				api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
					if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/floatingip") {
						if assocCount.Add(1) == 2 {
							writeVPSError(w, http.StatusConflict, 15000009, "second FIP failed")
							return true
						}
					}
					return false
				})

				tf := newTerraformCLI(t, api.server.URL)
				tf.writeMainTF(fmt.Sprintf(`
resource "zillaforge_server" "srv" {
  name      = "l5-partial-fip"
  flavor_id = %q
  image_id  = %q
  network_attachment {
    network_id         = %q
    primary            = true
    security_group_ids = [%q]
    floating_ip_id     = %q
  }
  network_attachment {
    network_id         = %q
    primary            = false
    security_group_ids = [%q]
    floating_ip_id     = %q
  }
}
`, testFlavorID, testImageID, testNetworkID, testSGID, fip1, testNetworkID2, testSGID, fip2))

				code, out := tf.run("apply", "-auto-approve")
				if code == 0 {
					t.Fatalf("expected apply error on partial FIP association:\n%s", out)
				}
				inst := tf.readState().findServerInstance("srv")
				if inst == nil || inst.Status != "tainted" {
					t.Fatalf("expected tainted instance, got %+v", inst)
				}
				srvID, _ := inst.Attributes["id"].(string)
				wantPending := map[string][]string{
					testNetworkID:  {fip1},
					testNetworkID2: {fip2},
				}
				if got := inst.pendingInlineFIPs(t); !reflect.DeepEqual(got, wantPending) {
					t.Fatalf("pending_inline_fip_ids = %#v, want %#v", got, wantPending)
				}

				api.setOverride(nil)
				api.mu.Lock()
				if mode == "missing_incomplete_nics" {
					// Simulate incomplete NIC list (only 2nd NIC visible, 1st NIC with fip1 missing).
					api.serverNICs[srvID] = api.serverNICs[srvID][1:]
				} else {
					// Simulate ACTIVE NICs with delayed FloatingIP == nil.
					for _, nic := range api.serverNICs[srvID] {
						nic.FloatingIP = nil
					}
				}
				api.mu.Unlock()

				tf.mustRun("destroy", "-auto-approve")
				if got := tf.readState().resourceCount(); got != 0 {
					t.Fatalf("expected empty state after destroy, got %d", got)
				}
				if got := api.countRequests(http.MethodPost, "/floatingips/"+fip1+"/disassociate"); got != 1 {
					t.Fatalf("expected owned fip1 disassociated once during destroy, got %d", got)
				}
				if got := api.countRequests(http.MethodPost, "/floatingips/"+fip2+"/disassociate"); got != 0 {
					t.Fatalf("expected detached fip2 skipped during destroy, got %d", got)
				}
				api.mu.Lock()
				_, stillExists := api.servers[srvID]
				fip1Owner := api.floatingIPs[fip1].DeviceID
				api.mu.Unlock()
				if stillExists {
					t.Fatalf("expected server %s deleted to VPS 404", srvID)
				}
				if fip1Owner != "" {
					t.Fatalf("expected fip1 detached after destroy, got owner=%q", fip1Owner)
				}
			})
		}

		t.Run("normal non-tainted instance name-only Update under delayed FloatingIP==nil skips redundant Associate and protects external-server FIP on destroy", func(t *testing.T) {
			api := newMockVPSAPI(t)
			api.mu.Lock()
			fip1 := api.nextUUID('c')
			fip2 := api.nextUUID('c')
			otherSrvID := api.nextUUID('a')
			api.floatingIPs[fip1] = &floatingipmodels.FloatingIP{
				ID: fip1, UUID: fip1, Address: "203.0.113.61", ProjectID: testProjectID, Status: floatingipmodels.FloatingIPStatusDown,
			}
			api.floatingIPs[fip2] = &floatingipmodels.FloatingIP{
				ID: fip2, UUID: fip2, Address: "203.0.113.62", ProjectID: testProjectID, Status: floatingipmodels.FloatingIPStatusDown,
			}
			api.mu.Unlock()

			tf := newTerraformCLI(t, api.server.URL)
			renderHCL := func(name string) string {
				return fmt.Sprintf(`
resource "zillaforge_server" "srv" {
  name      = %q
  flavor_id = %q
  image_id  = %q
  network_attachment {
    network_id         = %q
    primary            = true
    security_group_ids = [%q]
    floating_ip_id     = %q
  }
  network_attachment {
    network_id         = %q
    primary            = false
    security_group_ids = [%q]
    floating_ip_id     = %q
  }
}
`, name, testFlavorID, testImageID, testNetworkID, testSGID, fip1, testNetworkID2, testSGID, fip2)
			}

			tf.writeMainTF(renderHCL("l5-normal-srv"))
			tf.mustRun("apply", "-auto-approve")

			inst := tf.readState().findServerInstance("srv")
			if inst == nil || inst.Status == "tainted" {
				t.Fatalf("expected normal non-tainted instance, got %+v", inst)
			}
			srvID, _ := inst.Attributes["id"].(string)

			// Enable delayed NIC visibility (FloatingIP == nil) while GET /floatingips/{id} retains
			// matching non-empty PortID == targetNIC.ID, and reject any redundant Associate calls with 409.
			api.mu.Lock()
			for _, nic := range api.serverNICs[srvID] {
				nic.FloatingIP = nil
			}
			api.mu.Unlock()

			var redundantAssoc atomic.Int32
			api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
				if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/floatingip") {
					redundantAssoc.Add(1)
					writeVPSError(w, http.StatusConflict, 15000009, "floating ip already associated")
					return true
				}
				return false
			})

			tf.writeMainTF(renderHCL("l5-normal-srv-renamed"))
			tf.mustRun("apply", "-auto-approve")

			if redundantAssoc.Load() != 0 {
				t.Fatalf("expected 0 redundant Associate calls during name-only Update, got %d", redundantAssoc.Load())
			}
			afterUpdate := tf.readState().findServerInstance("srv")
			if afterUpdate == nil {
				t.Fatal("expected instance after update")
			}
			if gotID, _ := afterUpdate.Attributes["id"].(string); gotID != srvID {
				t.Fatalf("expected in-place update keeping server ID %q, got %q", srvID, gotID)
			}
			if gotName, _ := afterUpdate.Attributes["name"].(string); gotName != "l5-normal-srv-renamed" {
				t.Fatalf("name = %q, want l5-normal-srv-renamed", gotName)
			}
			wantPending := map[string][]string{
				testNetworkID:  {fip1},
				testNetworkID2: {fip2},
			}
			if got := afterUpdate.pendingInlineFIPs(t); !reflect.DeepEqual(got, wantPending) {
				t.Fatalf("pending_inline_fip_ids = %#v, want %#v", got, wantPending)
			}

			// Reassign fip2 externally to another server before destroy; fip1 stays owned by srvID.
			api.setOverride(nil)
			api.mu.Lock()
			api.floatingIPs[fip2].DeviceType = "server"
			api.floatingIPs[fip2].DeviceID = otherSrvID
			api.floatingIPs[fip2].PortID = api.nextUUID('b')
			api.mu.Unlock()

			tf.mustRun("destroy", "-auto-approve")
			if got := tf.readState().resourceCount(); got != 0 {
				t.Fatalf("expected empty state after destroy, got %d", got)
			}
			if got := api.countRequests(http.MethodPost, "/floatingips/"+fip1+"/disassociate"); got != 1 {
				t.Fatalf("expected fip1 disassociated once, got %d", got)
			}
			if got := api.countRequests(http.MethodPost, "/floatingips/"+fip2+"/disassociate"); got != 0 {
				t.Fatalf("expected externally reassigned fip2 NOT disassociated, got %d", got)
			}
			api.mu.Lock()
			if api.floatingIPs[fip2].DeviceID != otherSrvID {
				t.Fatalf("expected fip2 still owned by %s, got %q", otherSrvID, api.floatingIPs[fip2].DeviceID)
			}
			_, stillExists := api.servers[srvID]
			api.mu.Unlock()
			if stillExists {
				t.Fatalf("expected server %s deleted to VPS 404", srvID)
			}
		})

		t.Run("real CLI hidden-candidate removal no-op preservation vs actionable reconciliation", func(t *testing.T) {
			t.Run("no-op preservation then mutable edit triggers Update reconciliation", func(t *testing.T) {
				api := newMockVPSAPI(t)
				api.mu.Lock()
				fip1 := api.nextUUID('c')
				api.floatingIPs[fip1] = &floatingipmodels.FloatingIP{
					ID: fip1, UUID: fip1, Address: "203.0.113.81", ProjectID: testProjectID, Status: floatingipmodels.FloatingIPStatusDown,
				}
				api.mu.Unlock()

				tf := newTerraformCLI(t, api.server.URL)
				tf.writeMainTF(fmt.Sprintf(`
resource "zillaforge_server" "srv" {
  name      = "l5-hidden-rm"
  flavor_id = %q
  image_id  = %q
  timeouts {
    create = "10m"
  }
  network_attachment {
    network_id         = %q
    primary            = true
    security_group_ids = [%q]
    floating_ip_id     = %q
  }
}
`, testFlavorID, testImageID, testNetworkID, testSGID, fip1))
				tf.mustRun("apply", "-auto-approve")
				srvID, _ := tf.readState().findAttrs("zillaforge_server", "srv")["id"].(string)

				// Simulate delayed visibility: NIC FloatingIP == nil while fip1 stays attached to srvID.
				api.mu.Lock()
				for _, nic := range api.serverNICs[srvID] {
					nic.FloatingIP = nil
				}
				api.mu.Unlock()

				// Removing floating_ip_id alone (and changing ignored runtime-only wait_for_active + non-null timeouts)
				// during delayed visibility produces a plan no-op and preserves pending_inline_fip_ids.
				tf.writeMainTF(fmt.Sprintf(`
resource "zillaforge_server" "srv" {
  name            = "l5-hidden-rm"
  flavor_id       = %q
  image_id        = %q
  wait_for_active = false
  timeouts {
    create = "15m"
  }
  network_attachment {
    network_id         = %q
    primary            = true
    security_group_ids = [%q]
  }
}
`, testFlavorID, testImageID, testNetworkID, testSGID))
				tf.mustRun("apply", "-auto-approve")

				if got := api.countRequests(http.MethodPost, "/floatingips/"+fip1+"/disassociate"); got != 0 {
					t.Fatalf("expected no-op plan (0 disassociates) when only floating_ip_id + runtime-only fields changed under delayed visibility, got %d", got)
				}
				inst := tf.readState().findServerInstance("srv")
				if got := inst.pendingInlineFIPs(t); !reflect.DeepEqual(got, map[string][]string{testNetworkID: {fip1}}) {
					t.Fatalf("expected candidate preserved across no-op apply, got %#v", got)
				}

				// Now make a supported mutable edit (description) while still under delayed visibility:
				// Terraform invokes Update, which reconciles and clears hidden fip1.
				tf.writeMainTF(fmt.Sprintf(`
resource "zillaforge_server" "srv" {
  name        = "l5-hidden-rm"
  description = "reconcile-hidden-fip"
  flavor_id   = %q
  image_id    = %q
  timeouts {
    create = "15m"
  }
  network_attachment {
    network_id         = %q
    primary            = true
    security_group_ids = [%q]
  }
}
`, testFlavorID, testImageID, testNetworkID, testSGID))
				tf.mustRun("apply", "-auto-approve")

				if got := api.countRequests(http.MethodPost, "/floatingips/"+fip1+"/disassociate"); got != 1 {
					t.Fatalf("expected mutable edit Update to disassociate hidden fip1 once, got %d", got)
				}
				afterReconcile := tf.readState().findServerInstance("srv")
				if got := afterReconcile.pendingInlineFIPs(t); len(got) != 0 {
					t.Fatalf("expected hidden candidate cleared after reconciliation, got %#v", got)
				}
			})

			t.Run("no-op preservation then visibility recovery triggers Update reconciliation", func(t *testing.T) {
				api := newMockVPSAPI(t)
				api.mu.Lock()
				fip1 := api.nextUUID('c')
				api.floatingIPs[fip1] = &floatingipmodels.FloatingIP{
					ID: fip1, UUID: fip1, Address: "203.0.113.82", ProjectID: testProjectID, Status: floatingipmodels.FloatingIPStatusDown,
				}
				api.mu.Unlock()

				tf := newTerraformCLI(t, api.server.URL)
				tf.writeMainTF(fmt.Sprintf(`
resource "zillaforge_server" "srv" {
  name      = "l5-hidden-vis"
  flavor_id = %q
  image_id  = %q
  network_attachment {
    network_id         = %q
    primary            = true
    security_group_ids = [%q]
    floating_ip_id     = %q
  }
}
`, testFlavorID, testImageID, testNetworkID, testSGID, fip1))
				tf.mustRun("apply", "-auto-approve")
				srvID, _ := tf.readState().findAttrs("zillaforge_server", "srv")["id"].(string)

				// Hide NIC FloatingIP, remove floating_ip_id -> no-op preserves candidate.
				api.mu.Lock()
				api.serverNICs[srvID][0].FloatingIP = nil
				api.mu.Unlock()

				hclNoFIP := fmt.Sprintf(`
resource "zillaforge_server" "srv" {
  name      = "l5-hidden-vis"
  flavor_id = %q
  image_id  = %q
  network_attachment {
    network_id         = %q
    primary            = true
    security_group_ids = [%q]
  }
}
`, testFlavorID, testImageID, testNetworkID, testSGID)
				tf.writeMainTF(hclNoFIP)
				tf.mustRun("apply", "-auto-approve")
				if got := api.countRequests(http.MethodPost, "/floatingips/"+fip1+"/disassociate"); got != 0 {
					t.Fatalf("expected 0 disassociates during delayed visibility no-op, got %d", got)
				}

				// Visibility recovers on VPS NIC -> next apply exposes diff and reconciles fip1!
				api.mu.Lock()
				fipCopy := *api.floatingIPs[fip1]
				api.serverNICs[srvID][0].FloatingIP = &fipCopy
				api.mu.Unlock()

				tf.mustRun("apply", "-auto-approve")
				if got := api.countRequests(http.MethodPost, "/floatingips/"+fip1+"/disassociate"); got != 1 {
					t.Fatalf("expected visibility recovery apply to disassociate fip1 once, got %d", got)
				}
				afterReconcile := tf.readState().findServerInstance("srv")
				if got := afterReconcile.pendingInlineFIPs(t); len(got) != 0 {
					t.Fatalf("expected candidate cleared after visibility recovery, got %#v", got)
				}
			})
		})

		t.Run("post-update stale non-nil and transient nil NIC observations reconcile without Terraform consistency errors", func(t *testing.T) {
			t.Run("stale non-nil observation after A->B swap and B->null removal", func(t *testing.T) {
				api := newMockVPSAPI(t)
				api.mu.Lock()
				fipA := api.nextUUID('c')
				fipB := api.nextUUID('c')
				api.floatingIPs[fipA] = &floatingipmodels.FloatingIP{
					ID: fipA, UUID: fipA, Address: "203.0.113.101", ProjectID: testProjectID, Status: floatingipmodels.FloatingIPStatusDown,
				}
				api.floatingIPs[fipB] = &floatingipmodels.FloatingIP{
					ID: fipB, UUID: fipB, Address: "203.0.113.102", ProjectID: testProjectID, Status: floatingipmodels.FloatingIPStatusDown,
				}
				api.mu.Unlock()

				tf := newTerraformCLI(t, api.server.URL)
				render := func(fipID string) string {
					fipLine := ""
					if fipID != "" {
						fipLine = fmt.Sprintf("    floating_ip_id     = %q\n", fipID)
					}
					return fmt.Sprintf(`
resource "zillaforge_server" "srv" {
  name      = "l5-stale-nic"
  flavor_id = %q
  image_id  = %q
  network_attachment {
    network_id         = %q
    primary            = true
    security_group_ids = [%q]
%s  }
}
`, testFlavorID, testImageID, testNetworkID, testSGID, fipLine)
				}

				tf.writeMainTF(render(fipA))
				tf.mustRun("apply", "-auto-approve")
				srvID, _ := tf.readState().findAttrs("zillaforge_server", "srv")["id"].(string)

				// Swap A -> B, while final NIC read still returns stale non-nil fipA.
				var swapped atomic.Bool
				api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
					if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/floatingip") {
						swapped.Store(true)
						return false
					}
					if swapped.Load() && r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/servers/"+srvID+"/nics") {
						api.mu.Lock()
						nicCopy := *api.serverNICs[srvID][0]
						staleA := *api.floatingIPs[fipA]
						nicCopy.FloatingIP = &staleA
						api.mu.Unlock()
						writeJSON(w, http.StatusOK, servermodels.ServerNICsListResponse{NICs: []*servermodels.ServerNIC{&nicCopy}})
						return true
					}
					return false
				})

				tf.writeMainTF(render(fipB))
				tf.mustRun("apply", "-auto-approve")

				afterSwap := tf.readState().findAttrs("zillaforge_server", "srv")
				atts, _ := afterSwap["network_attachment"].([]interface{})
				att0, _ := atts[0].(map[string]interface{})
				if gotID, _ := att0["floating_ip_id"].(string); gotID != fipB {
					t.Fatalf("after swap floating_ip_id = %q, want %q", gotID, fipB)
				}
				if gotAddr, _ := att0["floating_ip"].(string); gotAddr != "203.0.113.102" {
					t.Fatalf("after swap floating_ip = %q, want 203.0.113.102", gotAddr)
				}

				// Remove B -> null, while final NIC read still returns stale non-nil fipB.
				var removedB atomic.Bool
				api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
					if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/floatingips/"+fipB+"/disassociate") {
						removedB.Store(true)
						return false
					}
					if removedB.Load() && r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/servers/"+srvID+"/nics") {
						api.mu.Lock()
						nicCopy := *api.serverNICs[srvID][0]
						staleB := *api.floatingIPs[fipB]
						nicCopy.FloatingIP = &staleB
						api.mu.Unlock()
						writeJSON(w, http.StatusOK, servermodels.ServerNICsListResponse{NICs: []*servermodels.ServerNIC{&nicCopy}})
						return true
					}
					return false
				})

				tf.writeMainTF(render(""))
				tf.mustRun("apply", "-auto-approve")

				afterRemove := tf.readState().findAttrs("zillaforge_server", "srv")
				atts2, _ := afterRemove["network_attachment"].([]interface{})
				att0After, _ := atts2[0].(map[string]interface{})
				if att0After["floating_ip_id"] != nil {
					t.Fatalf("after removal expected nil floating_ip_id, got %#v", att0After["floating_ip_id"])
				}
			})

			t.Run("transient nil observation on final NIC read for unchanged FIP verifies via FloatingIPs.Get", func(t *testing.T) {
				api := newMockVPSAPI(t)
				api.mu.Lock()
				fipA := api.nextUUID('c')
				api.floatingIPs[fipA] = &floatingipmodels.FloatingIP{
					ID: fipA, UUID: fipA, Address: "203.0.113.103", ProjectID: testProjectID, Status: floatingipmodels.FloatingIPStatusDown,
				}
				api.mu.Unlock()

				tf := newTerraformCLI(t, api.server.URL)
				render := func(name string) string {
					return fmt.Sprintf(`
resource "zillaforge_server" "srv" {
  name      = %q
  flavor_id = %q
  image_id  = %q
  network_attachment {
    network_id         = %q
    primary            = true
    security_group_ids = [%q]
    floating_ip_id     = %q
  }
}
`, name, testFlavorID, testImageID, testNetworkID, testSGID, fipA)
				}

				tf.writeMainTF(render("l5-transient-nil"))
				tf.mustRun("apply", "-auto-approve")
				srvID, _ := tf.readState().findAttrs("zillaforge_server", "srv")["id"].(string)

				// During refresh Read, NIC still reports fipA (so fipA is unchanged in plan vs state).
				// After PUT /servers/{id} runs in Update, the final GET /nics transiently returns FloatingIP == nil.
				var updated atomic.Bool
				api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
					if r.Method == http.MethodPut && strings.HasSuffix(r.URL.Path, "/servers/"+srvID) {
						updated.Store(true)
						return false
					}
					if updated.Load() && r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/servers/"+srvID+"/nics") {
						api.mu.Lock()
						nicCopy := *api.serverNICs[srvID][0]
						nicCopy.FloatingIP = nil
						api.mu.Unlock()
						writeJSON(w, http.StatusOK, servermodels.ServerNICsListResponse{NICs: []*servermodels.ServerNIC{&nicCopy}})
						return true
					}
					return false
				})

				tf.writeMainTF(render("l5-transient-nil-renamed"))
				tf.mustRun("apply", "-auto-approve")

				after := tf.readState().findAttrs("zillaforge_server", "srv")
				if gotName, _ := after["name"].(string); gotName != "l5-transient-nil-renamed" {
					t.Fatalf("name = %q, want l5-transient-nil-renamed", gotName)
				}
				atts, _ := after["network_attachment"].([]interface{})
				att0, _ := atts[0].(map[string]interface{})
				if gotID, _ := att0["floating_ip_id"].(string); gotID != fipA {
					t.Fatalf("expected unchanged floating_ip_id %q preserved across transient nil NIC read, got %q", fipA, gotID)
				}
				if gotAddr, _ := att0["floating_ip"].(string); gotAddr != "203.0.113.103" {
					t.Fatalf("expected unchanged floating_ip 203.0.113.103 preserved, got %q", gotAddr)
				}
			})
		})
	})

	t.Run("L6 post-association Servers().Get failure persists tainted state and destroys cleanly to VPS 404", func(t *testing.T) {
		api := newMockVPSAPI(t)
		api.mu.Lock()
		fip1 := api.nextUUID('c')
		api.floatingIPs[fip1] = &floatingipmodels.FloatingIP{
			ID: fip1, UUID: fip1, Address: "203.0.113.91", ProjectID: testProjectID, Status: floatingipmodels.FloatingIPStatusDown,
		}
		api.mu.Unlock()

		var postAssoc atomic.Bool
		api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/floatingip") {
				postAssoc.Store(true)
				return false
			}
			if postAssoc.Load() && r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/servers/") && !strings.Contains(r.URL.Path, "/nics") {
				writeVPSError(w, http.StatusServiceUnavailable, 0, "post-association get failed")
				return true
			}
			return false
		})

		tf := newTerraformCLI(t, api.server.URL)
		tf.writeMainTF(fmt.Sprintf(`
resource "zillaforge_server" "srv" {
  name      = "l6-refresh-err"
  flavor_id = %q
  image_id  = %q
  network_attachment {
    network_id         = %q
    primary            = true
    security_group_ids = [%q]
    floating_ip_id     = %q
  }
}
`, testFlavorID, testImageID, testNetworkID, testSGID, fip1))

		code, out := tf.run("apply", "-auto-approve")
		if code == 0 {
			t.Fatalf("expected apply error on post-association Servers().Get 503:\n%s", out)
		}
		inst := tf.readState().findServerInstance("srv")
		if inst == nil || inst.Status != "tainted" {
			t.Fatalf("expected tainted instance, got %+v", inst)
		}
		srvID, _ := inst.Attributes["id"].(string)
		if srvID == "" || !strings.Contains(out, srvID) {
			t.Fatalf("expected server ID %q in state and error output:\n%s", srvID, out)
		}
		if got := inst.pendingInlineFIPs(t); !reflect.DeepEqual(got, map[string][]string{testNetworkID: {fip1}}) {
			t.Fatalf("pending_inline_fip_ids = %#v", got)
		}

		api.setOverride(nil)
		tf.mustRun("destroy", "-auto-approve")
		if got := tf.readState().resourceCount(); got != 0 {
			t.Fatalf("expected empty state after destroy, got %d", got)
		}
		if got := api.countRequests(http.MethodPost, "/floatingips/"+fip1+"/disassociate"); got != 1 {
			t.Fatalf("expected fip1 disassociated once during destroy, got %d", got)
		}
		api.mu.Lock()
		_, stillExists := api.servers[srvID]
		api.mu.Unlock()
		if stillExists {
			t.Fatalf("expected server %s deleted to VPS 404", srvID)
		}
	})

	t.Run("L8 count=2 keeps instance 0 ACTIVE non-tainted and instance 1 ERROR tainted before both destroy cleanly", func(t *testing.T) {
		api := newMockVPSAPI(t)
		api.createStatus = servermodels.ServerStatusBuild
		api.setOverride(func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/servers/") && !strings.Contains(r.URL.Path, "/nics") {
				api.mu.Lock()
				for _, s := range api.servers {
					if s.Name == "l8-srv-0" {
						s.Status = servermodels.ServerStatusActive
					} else if s.Name == "l8-srv-1" {
						s.Status = servermodels.ServerStatusError
					}
				}
				api.mu.Unlock()
			}
			return false
		})

		tf := newTerraformCLI(t, api.server.URL)
		tf.writeMainTF(fmt.Sprintf(`
resource "zillaforge_server" "srv" {
  count     = 2
  name      = "l8-srv-${count.index}"
  flavor_id = %q
  image_id  = %q
  network_attachment {
    network_id         = %q
    primary            = true
    security_group_ids = [%q]
  }
}
`, testFlavorID, testImageID, testNetworkID, testSGID))

		code, out := tf.run("apply", "-auto-approve")
		if code == 0 {
			t.Fatalf("expected count=2 apply to fail when instance 1 enters ERROR:\n%s", out)
		}

		st := tf.readState()
		inst0 := st.findInstanceByIndex("zillaforge_server", "srv", 0)
		inst1 := st.findInstanceByIndex("zillaforge_server", "srv", 1)
		if inst0 == nil || inst1 == nil {
			t.Fatalf("expected both count instances persisted in state, got inst0=%v inst1=%v", inst0, inst1)
		}
		if inst0.Status == "tainted" {
			t.Fatalf("expected instance [0] normal non-tainted, got status=%q", inst0.Status)
		}
		if got, _ := inst0.Attributes["status"].(string); got != "ACTIVE" {
			t.Fatalf("instance [0] status = %q, want ACTIVE", got)
		}
		if inst1.Status != "tainted" {
			t.Fatalf("expected instance [1] tainted, got status=%q", inst1.Status)
		}
		if got, _ := inst1.Attributes["status"].(string); got != "ERROR" {
			t.Fatalf("instance [1] status = %q, want ERROR", got)
		}
		srv0ID, _ := inst0.Attributes["id"].(string)
		srv1ID, _ := inst1.Attributes["id"].(string)

		api.setOverride(nil)
		tf.mustRun("destroy", "-auto-approve")
		if got := tf.readState().resourceCount(); got != 0 {
			t.Fatalf("expected empty state after destroy, got %d", got)
		}
		api.mu.Lock()
		_, exists0 := api.servers[srv0ID]
		_, exists1 := api.servers[srv1ID]
		api.mu.Unlock()
		if exists0 || exists1 {
			t.Fatalf("expected both servers deleted to VPS 404 (exists0=%v exists1=%v)", exists0, exists1)
		}
	})
}
