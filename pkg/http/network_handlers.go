package http

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/gorilla/mux"
	"github.com/st-lzh/kubelet-wuhrai/pkg/journal"
	"github.com/st-lzh/kubelet-wuhrai/pkg/network"
)

func (s *Server) setupNetworkRoutes(api *mux.Router) {
	api.HandleFunc("/network/overview", s.networkOverviewHandler).Methods("GET")
	api.HandleFunc("/network/overview", s.optionsHandler).Methods("OPTIONS")
	api.HandleFunc("/network/devices", s.networkDevicesHandler).Methods("GET", "POST")
	api.HandleFunc("/network/devices", s.optionsHandler).Methods("OPTIONS")
	api.HandleFunc("/network/devices/{id}/test", s.networkDeviceTestHandler).Methods("POST")
	api.HandleFunc("/network/devices/{id}/test", s.optionsHandler).Methods("OPTIONS")
	api.HandleFunc("/network/devices/{id}/capture-config", s.networkCaptureConfigHandler).Methods("POST")
	api.HandleFunc("/network/devices/{id}/capture-config", s.optionsHandler).Methods("OPTIONS")
	api.HandleFunc("/network/devices/{id}", s.networkDeviceHandler).Methods("GET", "PUT", "DELETE")
	api.HandleFunc("/network/devices/{id}", s.optionsHandler).Methods("OPTIONS")
	api.HandleFunc("/network/groups", s.networkGroupsHandler).Methods("GET", "POST")
	api.HandleFunc("/network/groups", s.optionsHandler).Methods("OPTIONS")
	api.HandleFunc("/network/groups/{id}", s.networkGroupHandler).Methods("PUT", "DELETE")
	api.HandleFunc("/network/groups/{id}", s.optionsHandler).Methods("OPTIONS")
	api.HandleFunc("/network/snapshots", s.networkSnapshotsHandler).Methods("GET")
	api.HandleFunc("/network/snapshots", s.optionsHandler).Methods("OPTIONS")
	api.HandleFunc("/network/changes", s.networkChangesHandler).Methods("GET", "POST")
	api.HandleFunc("/network/changes", s.optionsHandler).Methods("OPTIONS")
	api.HandleFunc("/network/changes/{id}/approve", s.networkChangeDecisionHandler(true)).Methods("POST")
	api.HandleFunc("/network/changes/{id}/approve", s.optionsHandler).Methods("OPTIONS")
	api.HandleFunc("/network/changes/{id}/reject", s.networkChangeDecisionHandler(false)).Methods("POST")
	api.HandleFunc("/network/changes/{id}/reject", s.optionsHandler).Methods("OPTIONS")
	api.HandleFunc("/network/changes/{id}/execute", s.networkChangeExecuteHandler).Methods("POST")
	api.HandleFunc("/network/changes/{id}/execute", s.optionsHandler).Methods("OPTIONS")
	api.HandleFunc("/network/inspections", s.networkInspectionsHandler).Methods("GET", "POST")
	api.HandleFunc("/network/inspections", s.optionsHandler).Methods("OPTIONS")
	api.HandleFunc("/network/alerts", s.networkAlertsHandler).Methods("GET")
	api.HandleFunc("/network/alerts", s.optionsHandler).Methods("OPTIONS")
	api.HandleFunc("/network/alerts/{id}/resolve", s.networkAlertResolveHandler).Methods("POST")
	api.HandleFunc("/network/alerts/{id}/resolve", s.optionsHandler).Methods("OPTIONS")
	api.HandleFunc("/network/topology", s.networkTopologyHandler).Methods("GET", "POST")
	api.HandleFunc("/network/topology", s.optionsHandler).Methods("OPTIONS")
	api.HandleFunc("/network/topology/{id}", s.networkTopologyDeleteHandler).Methods("DELETE")
	api.HandleFunc("/network/topology/{id}", s.optionsHandler).Methods("OPTIONS")
	api.HandleFunc("/network/audit", s.networkAuditHandler).Methods("GET")
	api.HandleFunc("/network/audit", s.optionsHandler).Methods("OPTIONS")
}

func (s *Server) requireNetwork(w http.ResponseWriter) bool {
	if s.networkService == nil {
		writeErr(w, http.StatusServiceUnavailable, "network_disabled", "网络服务初始化失败，请检查 --network-dir 目录和后端日志")
		return false
	}
	return true
}

func networkActor(r *http.Request) string { return journal.ActorFromContext(r.Context()).Subject }

func decodeNetworkJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	if err := json.NewDecoder(r.Body).Decode(dst); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_request", "请求格式无效: "+err.Error())
		return false
	}
	return true
}

func (s *Server) networkOverviewHandler(w http.ResponseWriter, r *http.Request) {
	if !s.requireNetwork(w) {
		return
	}
	devices := s.networkService.ListDevices(nil)
	groups := s.networkService.ListGroups()
	changes := s.networkService.ListChanges()
	alerts := s.networkService.ListAlerts()
	snapshots := s.networkService.ListSnapshots("")
	pending, online, unresolved := 0, 0, 0
	for _, d := range devices {
		if d.Status == "online" {
			online++
		}
	}
	for _, c := range changes {
		if c.Status == "pending" {
			pending++
		}
	}
	for _, a := range alerts {
		if !a.Resolved {
			unresolved++
		}
	}
	writeOK(w, map[string]any{"devices": len(devices), "online": online, "groups": len(groups), "pendingChanges": pending, "unresolvedAlerts": unresolved, "snapshots": len(snapshots)})
}

func (s *Server) networkDevicesHandler(w http.ResponseWriter, r *http.Request) {
	if !s.requireNetwork(w) {
		return
	}
	if r.Method == http.MethodGet {
		q := r.URL.Query()
		writeOK(w, s.networkService.ListDevices(map[string]string{"q": q.Get("q"), "groupId": q.Get("groupId"), "type": q.Get("type"), "vendor": q.Get("vendor"), "status": q.Get("status")}))
		return
	}
	if !s.requireWriteActor(w, r) {
		return
	}
	var input network.DeviceInput
	if !decodeNetworkJSON(w, r, &input) {
		return
	}
	device, err := s.networkService.CreateDevice(r.Context(), input, networkActor(r))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "device_create_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, improveResponse{Success: true, Data: device})
}

func (s *Server) networkDeviceHandler(w http.ResponseWriter, r *http.Request) {
	if !s.requireNetwork(w) {
		return
	}
	id := mux.Vars(r)["id"]
	if r.Method == http.MethodGet {
		d, err := s.networkService.GetDevice(id)
		if err != nil {
			writeErr(w, http.StatusNotFound, "device_not_found", err.Error())
			return
		}
		writeOK(w, d)
		return
	}
	if !s.requireWriteActor(w, r) {
		return
	}
	if r.Method == http.MethodDelete {
		if err := s.networkService.DeleteDevice(id, networkActor(r)); err != nil {
			writeErr(w, http.StatusConflict, "device_delete_failed", err.Error())
			return
		}
		writeOK(w, map[string]any{"deleted": true})
		return
	}
	var input network.DeviceInput
	if !decodeNetworkJSON(w, r, &input) {
		return
	}
	d, err := s.networkService.UpdateDevice(r.Context(), id, input, networkActor(r))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "device_update_failed", err.Error())
		return
	}
	writeOK(w, d)
}

func (s *Server) networkDeviceTestHandler(w http.ResponseWriter, r *http.Request) {
	if !s.requireNetwork(w) || !s.requireWriteActor(w, r) {
		return
	}
	result, err := s.networkService.TestDeviceConnection(r.Context(), mux.Vars(r)["id"], networkActor(r))
	if err != nil {
		writeErr(w, http.StatusNotFound, "device_test_failed", err.Error())
		return
	}
	if result.Error != "" {
		writeJSON(w, http.StatusBadGateway, improveResponse{Success: false, Error: result.Error, Code: "connection_failed", Data: result})
		return
	}
	writeOK(w, result)
}

func (s *Server) networkCaptureConfigHandler(w http.ResponseWriter, r *http.Request) {
	if !s.requireNetwork(w) || !s.requireWriteActor(w, r) {
		return
	}
	var body struct {
		Reason string `json:"reason"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	snap, err := s.networkService.CaptureConfig(r.Context(), mux.Vars(r)["id"], body.Reason, networkActor(r))
	if err != nil {
		writeErr(w, http.StatusBadGateway, "capture_failed", err.Error())
		return
	}
	writeOK(w, snap)
}

func (s *Server) networkGroupsHandler(w http.ResponseWriter, r *http.Request) {
	if !s.requireNetwork(w) {
		return
	}
	if r.Method == http.MethodGet {
		writeOK(w, s.networkService.ListGroups())
		return
	}
	if !s.requireWriteActor(w, r) {
		return
	}
	var g network.Group
	if !decodeNetworkJSON(w, r, &g) {
		return
	}
	out, err := s.networkService.CreateGroup(g, networkActor(r))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "group_create_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, improveResponse{Success: true, Data: out})
}
func (s *Server) networkGroupHandler(w http.ResponseWriter, r *http.Request) {
	if !s.requireNetwork(w) || !s.requireWriteActor(w, r) {
		return
	}
	id := mux.Vars(r)["id"]
	if r.Method == http.MethodDelete {
		if err := s.networkService.DeleteGroup(id, networkActor(r)); err != nil {
			writeErr(w, http.StatusNotFound, "group_delete_failed", err.Error())
			return
		}
		writeOK(w, map[string]any{"deleted": true})
		return
	}
	var g network.Group
	if !decodeNetworkJSON(w, r, &g) {
		return
	}
	out, err := s.networkService.UpdateGroup(id, g, networkActor(r))
	if err != nil {
		writeErr(w, http.StatusNotFound, "group_update_failed", err.Error())
		return
	}
	writeOK(w, out)
}
func (s *Server) networkSnapshotsHandler(w http.ResponseWriter, r *http.Request) {
	if !s.requireNetwork(w) {
		return
	}
	writeOK(w, s.networkService.ListSnapshots(r.URL.Query().Get("deviceId")))
}

func (s *Server) networkChangesHandler(w http.ResponseWriter, r *http.Request) {
	if !s.requireNetwork(w) {
		return
	}
	if r.Method == http.MethodGet {
		writeOK(w, s.networkService.ListChanges())
		return
	}
	if !s.requireWriteActor(w, r) {
		return
	}
	var input network.PlanInput
	if !decodeNetworkJSON(w, r, &input) {
		return
	}
	out, err := s.networkService.CreatePlan(input, networkActor(r))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "plan_create_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, improveResponse{Success: true, Data: out})
}
func (s *Server) networkChangeDecisionHandler(approve bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.requireNetwork(w) || !s.requireWriteActor(w, r) {
			return
		}
		var body struct {
			Reason string `json:"reason"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		out, err := s.networkService.DecideChange(mux.Vars(r)["id"], networkActor(r), body.Reason, approve)
		if err != nil {
			writeErr(w, http.StatusConflict, "change_decision_failed", err.Error())
			return
		}
		writeOK(w, out)
	}
}
func (s *Server) networkChangeExecuteHandler(w http.ResponseWriter, r *http.Request) {
	if !s.requireNetwork(w) || !s.requireWriteActor(w, r) {
		return
	}
	out, err := s.networkService.ExecuteChange(r.Context(), mux.Vars(r)["id"], networkActor(r))
	if err != nil {
		writeErr(w, http.StatusConflict, "change_execute_failed", err.Error())
		return
	}
	writeOK(w, out)
}

func (s *Server) networkInspectionsHandler(w http.ResponseWriter, r *http.Request) {
	if !s.requireNetwork(w) {
		return
	}
	if r.Method == http.MethodGet {
		writeOK(w, s.networkService.ListInspections())
		return
	}
	if !s.requireWriteActor(w, r) {
		return
	}
	var body struct {
		Name      string   `json:"name"`
		Profile   string   `json:"profile"`
		DeviceIDs []string `json:"deviceIds"`
		GroupID   string   `json:"groupId"`
	}
	if !decodeNetworkJSON(w, r, &body) {
		return
	}
	out, err := s.networkService.RunInspection(r.Context(), body.Name, body.Profile, body.DeviceIDs, body.GroupID, networkActor(r))
	if err != nil {
		writeErr(w, http.StatusBadGateway, "inspection_failed", err.Error())
		return
	}
	writeOK(w, out)
}
func (s *Server) networkAlertsHandler(w http.ResponseWriter, r *http.Request) {
	if !s.requireNetwork(w) {
		return
	}
	writeOK(w, s.networkService.ListAlerts())
}
func (s *Server) networkAlertResolveHandler(w http.ResponseWriter, r *http.Request) {
	if !s.requireNetwork(w) || !s.requireWriteActor(w, r) {
		return
	}
	var body struct {
		Resolution string `json:"resolution"`
	}
	if !decodeNetworkJSON(w, r, &body) {
		return
	}
	out, err := s.networkService.ResolveAlert(mux.Vars(r)["id"], networkActor(r), body.Resolution)
	if err != nil {
		writeErr(w, http.StatusNotFound, "alert_resolve_failed", err.Error())
		return
	}
	writeOK(w, out)
}
func (s *Server) networkTopologyHandler(w http.ResponseWriter, r *http.Request) {
	if !s.requireNetwork(w) {
		return
	}
	if r.Method == http.MethodGet {
		writeOK(w, s.networkService.ListTopology())
		return
	}
	if !s.requireWriteActor(w, r) {
		return
	}
	var link network.TopologyLink
	if !decodeNetworkJSON(w, r, &link) {
		return
	}
	out, err := s.networkService.CreateTopology(link, networkActor(r))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "topology_create_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, improveResponse{Success: true, Data: out})
}
func (s *Server) networkTopologyDeleteHandler(w http.ResponseWriter, r *http.Request) {
	if !s.requireNetwork(w) || !s.requireWriteActor(w, r) {
		return
	}
	if err := s.networkService.DeleteTopology(mux.Vars(r)["id"], networkActor(r)); err != nil {
		writeErr(w, http.StatusNotFound, "topology_delete_failed", err.Error())
		return
	}
	writeOK(w, map[string]any{"deleted": true})
}
func (s *Server) networkAuditHandler(w http.ResponseWriter, r *http.Request) {
	if !s.requireNetwork(w) {
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	writeOK(w, s.networkService.ListAudit(limit))
}
