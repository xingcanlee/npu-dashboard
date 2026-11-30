package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"npu-dashboard/internal/console"
	"npu-dashboard/internal/draft"
	"npu-dashboard/internal/model"
)

func (s *Server) registerRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, s.health())
	})

	mux.HandleFunc("POST /api/activity/ping", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, s.health())
	})

	mux.HandleFunc("POST /api/shutdown", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"stopping": true})
		go func() {
			time.Sleep(80 * time.Millisecond)
			s.TriggerShutdown()
		}()
	})

	mux.Handle("GET /api/events", s.sse)

	mux.HandleFunc("GET /api/bootstrap", func(w http.ResponseWriter, _ *http.Request) {
		boot, err := s.console.Bootstrap()
		if err != nil {
			writeAPIError(w, http.StatusInternalServerError, "internal", err.Error(), "")
			return
		}
		drafts, _ := s.drafts.List()
		if drafts == nil {
			drafts = []model.ImportDraftSummary{}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"bootstrap": boot,
			"health":    s.health(),
			"drafts":    drafts,
			"update":    s.UpdateStatus(),
		})
	})

	mux.HandleFunc("GET /api/update", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, s.UpdateStatus())
	})

	mux.HandleFunc("POST /api/update/check", func(w http.ResponseWriter, r *http.Request) {
		st, err := s.CheckUpdate(r.Context())
		if err != nil {
			writeAPIError(w, http.StatusBadGateway, "network", err.Error(), "可确认当前网络可访问 GitHub Releases，或稍后重试")
			return
		}
		writeJSON(w, http.StatusOK, st)
	})

	mux.HandleFunc("POST /api/update/apply", func(w http.ResponseWriter, r *http.Request) {
		st, err := s.ApplyUpdate(r.Context())
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, "update", err.Error(), "")
			return
		}
		writeJSON(w, http.StatusOK, st)
	})

	mux.HandleFunc("POST /api/update/ignore", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Version string `json:"version"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeAPIError(w, http.StatusBadRequest, "validation", "请求 JSON 格式无效", "")
			return
		}
		st, err := s.IgnoreUpdateVersion(body.Version)
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, "validation", err.Error(), "")
			return
		}
		writeJSON(w, http.StatusOK, st)
	})

	mux.HandleFunc("GET /api/devices", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("refresh") == "1" || r.URL.Query().Get("refresh") == "true" {
			if err := s.TriggerRefreshContext(r.Context(), true); err != nil {
				writeAPIError(w, http.StatusRequestTimeout, "timeout", "等待巡检结果超时", "")
				return
			}
		}
		boot, err := s.console.Bootstrap()
		if err != nil {
			writeAPIError(w, http.StatusInternalServerError, "internal", err.Error(), "")
			return
		}
		writeJSON(w, http.StatusOK, boot.Devices)
	})

	mux.HandleFunc("POST /api/devices", func(w http.ResponseWriter, r *http.Request) {
		var in model.DeviceInput
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, "validation", "请求 JSON 格式无效", "")
			return
		}
		view, err := s.console.SaveDevice(in)
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, "validation", err.Error(), "")
			return
		}
		s.sse.Broadcast("device_updated", map[string]any{"id": view.Device.ID})
		writeJSON(w, http.StatusOK, view)
	})

	mux.HandleFunc("GET /api/devices/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		dev, err := s.console.FindDevice(id)
		if err != nil {
			writeAPIError(w, http.StatusNotFound, "not_found", err.Error(), "")
			return
		}
		if r.URL.Query().Get("refresh") == "1" || r.URL.Query().Get("refresh") == "true" {
			_, _ = s.console.RefreshDevice(dev.ID)
		}
		boot, err := s.console.Bootstrap()
		if err != nil {
			writeAPIError(w, http.StatusInternalServerError, "internal", err.Error(), "")
			return
		}
		for _, dv := range boot.Devices {
			if dv.Device.ID == dev.ID {
				writeJSON(w, http.StatusOK, dv)
				return
			}
		}
		writeAPIError(w, http.StatusNotFound, "not_found", "设备不存在", "")
	})

	mux.HandleFunc("PUT /api/devices/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		var in model.DeviceInput
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, "validation", "请求 JSON 格式无效", "")
			return
		}
		in.ID = id
		view, err := s.console.SaveDevice(in)
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, "validation", err.Error(), "")
			return
		}
		s.sse.Broadcast("device_updated", map[string]any{"id": view.Device.ID})
		writeJSON(w, http.StatusOK, view)
	})

	mux.HandleFunc("DELETE /api/devices/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		dev, err := s.console.FindDevice(id)
		if err != nil {
			writeAPIError(w, http.StatusNotFound, "not_found", err.Error(), "")
			return
		}
		if err := s.console.DeleteDevice(dev.ID); err != nil {
			writeAPIError(w, http.StatusBadRequest, "validation", err.Error(), "")
			return
		}
		s.sse.Broadcast("device_updated", map[string]any{"id": dev.ID, "deleted": true})
		writeJSON(w, http.StatusOK, map[string]any{"deleted": dev.ID})
	})

	mux.HandleFunc("POST /api/devices/{id}/enabled", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		var body struct {
			Enabled bool `json:"enabled"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeAPIError(w, http.StatusBadRequest, "validation", "请求 JSON 格式无效", "")
			return
		}
		view, err := s.console.SetDeviceEnabled(id, body.Enabled)
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, "validation", err.Error(), "")
			return
		}
		s.sse.Broadcast("device_updated", map[string]any{"id": view.Device.ID})
		writeJSON(w, http.StatusOK, view)
	})

	mux.HandleFunc("POST /api/devices/{id}/refresh", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		dev, err := s.console.FindDevice(id)
		if err != nil {
			writeAPIError(w, http.StatusNotFound, "not_found", err.Error(), "")
			return
		}
		st, err := s.console.RefreshDevice(dev.ID)
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, "remote", err.Error(), "")
			return
		}
		s.sse.Broadcast("device_updated", map[string]any{"id": dev.ID})
		writeJSON(w, http.StatusOK, st)
	})

	mux.HandleFunc("POST /api/devices/{id}/verify", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		dev, err := s.console.FindDevice(id)
		if err != nil {
			writeAPIError(w, http.StatusNotFound, "not_found", err.Error(), "")
			return
		}
		res, err := s.console.VerifyDevice(dev.ID)
		if err != nil {
			kind := console.ErrorKind(err)
			writeAPIError(w, http.StatusUnprocessableEntity, kind, err.Error(), "")
			return
		}
		s.sse.Broadcast("device_updated", map[string]any{"id": dev.ID})
		writeJSON(w, http.StatusOK, res)
	})

	mux.HandleFunc("POST /api/devices/{id}/install-key", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		dev, err := s.console.FindDevice(id)
		if err != nil {
			writeAPIError(w, http.StatusNotFound, "not_found", err.Error(), "")
			return
		}
		var body struct {
			KeyPath  string `json:"keyPath"`
			Password string `json:"password"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeAPIError(w, http.StatusBadRequest, "validation", "请求 JSON 格式无效", "")
			return
		}
		keyPath, err := s.console.EnsureUsableKey(body.KeyPath)
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, "key", err.Error(), "")
			return
		}
		res, err := s.console.InstallKey(dev.ID, keyPath, body.Password)
		if err != nil {
			writeAPIError(w, http.StatusUnprocessableEntity, console.ErrorKind(err), err.Error(), "")
			return
		}
		s.sse.Broadcast("device_updated", map[string]any{"id": dev.ID})
		writeJSON(w, http.StatusOK, res)
	})

	mux.HandleFunc("POST /api/devices/{id}/reset-hostkey", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		dev, err := s.console.FindDevice(id)
		if err != nil {
			writeAPIError(w, http.StatusNotFound, "not_found", err.Error(), "")
			return
		}
		view, err := s.console.ResetHostFingerprint(dev.ID)
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, "internal", err.Error(), "")
			return
		}
		s.sse.Broadcast("device_updated", map[string]any{"id": dev.ID})
		writeJSON(w, http.StatusOK, view)
	})

	mux.HandleFunc("POST /api/refresh", func(w http.ResponseWriter, r *http.Request) {
		wait := r.URL.Query().Get("wait") == "1" || r.URL.Query().Get("wait") == "true"
		if wait {
			if err := s.TriggerRefreshContext(r.Context(), true); err != nil {
				writeAPIError(w, http.StatusRequestTimeout, "timeout", "等待巡检结果超时", "")
				return
			}
			boot, err := s.console.Bootstrap()
			if err != nil {
				writeAPIError(w, http.StatusInternalServerError, "internal", err.Error(), "")
				return
			}
			writeJSON(w, http.StatusOK, boot.Devices)
			return
		}
		s.TriggerRefresh(false)
		writeJSON(w, http.StatusAccepted, map[string]any{"refreshing": true})
	})

	mux.HandleFunc("GET /api/idle", func(w http.ResponseWriter, r *http.Request) {
		hours := 168
		if raw := r.URL.Query().Get("hours"); raw != "" {
			if v, err := strconv.Atoi(raw); err == nil && v > 0 {
				hours = v
			}
		}
		writeJSON(w, http.StatusOK, s.console.IdleReport(hours))
	})

	mux.HandleFunc("GET /api/keys", func(w http.ResponseWriter, _ *http.Request) {
		keys, err := s.console.ScanKeys()
		if err != nil {
			writeAPIError(w, http.StatusInternalServerError, "key", err.Error(), "")
			return
		}
		writeJSON(w, http.StatusOK, keys)
	})

	mux.HandleFunc("POST /api/keys", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Name    string `json:"name"`
			Comment string `json:"comment"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeAPIError(w, http.StatusBadRequest, "validation", "请求 JSON 格式无效", "")
			return
		}
		key, err := s.console.CreateKey(body.Name, body.Comment)
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, "key", err.Error(), "")
			return
		}
		writeJSON(w, http.StatusOK, key)
	})

	mux.HandleFunc("POST /api/ssh/discover", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ConfigPath string `json:"configPath"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		hosts, err := s.console.DiscoverSSHHosts(body.ConfigPath)
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, "validation", err.Error(), "")
			return
		}
		writeJSON(w, http.StatusOK, hosts)
	})

	mux.HandleFunc("POST /api/ssh/import", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ConfigPath string   `json:"configPath"`
			Aliases    []string `json:"aliases"`
			Verify     bool     `json:"verify"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeAPIError(w, http.StatusBadRequest, "validation", "请求 JSON 格式无效", "")
			return
		}
		hosts, err := s.console.DiscoverSSHHosts(body.ConfigPath)
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, "validation", err.Error(), "")
			return
		}
		wanted := map[string]bool{}
		for _, a := range body.Aliases {
			wanted[strings.ToLower(strings.TrimSpace(a))] = true
		}
		type itemResult struct {
			Alias   string `json:"alias"`
			Host    string `json:"host"`
			Skipped bool   `json:"skipped,omitempty"`
			OK      bool   `json:"ok"`
			Error   string `json:"error,omitempty"`
			DeviceID string `json:"deviceId,omitempty"`
		}
		results := []itemResult{}
		for _, h := range hosts {
			if len(wanted) > 0 && !wanted[strings.ToLower(h.Profile.Alias)] {
				continue
			}
			if h.Existing {
				results = append(results, itemResult{Alias: h.Profile.Alias, Host: h.Host, Skipped: true, OK: true})
				continue
			}
			if h.Error != "" {
				results = append(results, itemResult{Alias: h.Profile.Alias, Host: h.Host, Error: h.Error})
				continue
			}
			view, err := s.console.SaveDevice(model.DeviceInput{
				Name:       h.Profile.Alias,
				SSHProfile: h.Profile,
				Enabled:    true,
			})
			if err != nil {
				results = append(results, itemResult{Alias: h.Profile.Alias, Host: h.Host, Error: err.Error()})
				continue
			}
			if body.Verify {
				if _, vErr := s.console.VerifyDevice(view.Device.ID); vErr != nil {
					results = append(results, itemResult{Alias: h.Profile.Alias, Host: h.Host, DeviceID: view.Device.ID, Error: vErr.Error()})
					continue
				}
			}
			results = append(results, itemResult{Alias: h.Profile.Alias, Host: h.Host, DeviceID: view.Device.ID, OK: true})
		}
		s.sse.Broadcast("device_updated", map[string]any{"imported": len(results)})
		writeJSON(w, http.StatusOK, results)
	})

	mux.HandleFunc("GET /api/settings", func(w http.ResponseWriter, _ *http.Request) {
		boot, err := s.console.Bootstrap()
		if err != nil {
			writeAPIError(w, http.StatusInternalServerError, "internal", err.Error(), "")
			return
		}
		writeJSON(w, http.StatusOK, boot.Settings)
	})

	mux.HandleFunc("PUT /api/settings", func(w http.ResponseWriter, r *http.Request) {
		var in model.Settings
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeAPIError(w, http.StatusBadRequest, "validation", "请求 JSON 格式无效", "")
			return
		}
		saved, err := s.console.SaveSettings(in)
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, "validation", err.Error(), "")
			return
		}
		s.syncSchedulerState()
		s.notifyScheduler()
		s.syncUpdateSettings(true)
		s.notifyUpdateScheduler()
		s.sse.Broadcast("settings_updated", saved)
		writeJSON(w, http.StatusOK, saved)
	})

	mux.HandleFunc("GET /api/activity", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, s.console.GetActivity())
	})

	mux.HandleFunc("POST /api/devices/batch", s.handleBatchDevices)

	// Drafts CRUD & Apply (all GET responses are strictly password-free!).
	mux.HandleFunc("GET /api/drafts", func(w http.ResponseWriter, _ *http.Request) {
		list, err := s.drafts.List()
		if err != nil {
			writeAPIError(w, http.StatusInternalServerError, "internal", err.Error(), "")
			return
		}
		writeJSON(w, http.StatusOK, list)
	})

	mux.HandleFunc("POST /api/drafts", func(w http.ResponseWriter, r *http.Request) {
		var req draft.SaveRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeAPIError(w, http.StatusBadRequest, "validation", "请求 JSON 格式无效", "")
			return
		}
		saved, err := s.drafts.Save(req)
		if err != nil {
			if errors.Is(err, draft.ErrDraftApplying) {
				writeAPIError(w, http.StatusConflict, "conflict", err.Error(), "")
				return
			}
			writeAPIError(w, http.StatusBadRequest, "validation", err.Error(), "")
			return
		}
		s.sse.Broadcast("draft_updated", map[string]any{"id": saved.ID})
		writeJSON(w, http.StatusOK, saved)
	})

	mux.HandleFunc("GET /api/drafts/{id}", func(w http.ResponseWriter, r *http.Request) {
		detail, err := s.drafts.Get(r.PathValue("id"))
		if err != nil {
			writeAPIError(w, http.StatusNotFound, "not_found", err.Error(), "")
			return
		}
		writeJSON(w, http.StatusOK, detail)
	})

	mux.HandleFunc("PUT /api/drafts/{id}", func(w http.ResponseWriter, r *http.Request) {
		var req draft.SaveRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeAPIError(w, http.StatusBadRequest, "validation", "请求 JSON 格式无效", "")
			return
		}
		req.ID = r.PathValue("id")
		saved, err := s.drafts.Save(req)
		if err != nil {
			if errors.Is(err, draft.ErrDraftApplying) {
				writeAPIError(w, http.StatusConflict, "conflict", err.Error(), "")
				return
			}
			writeAPIError(w, http.StatusBadRequest, "validation", err.Error(), "")
			return
		}
		s.sse.Broadcast("draft_updated", map[string]any{"id": saved.ID})
		writeJSON(w, http.StatusOK, saved)
	})

	mux.HandleFunc("DELETE /api/drafts/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if err := s.drafts.Delete(id); err != nil {
			if errors.Is(err, draft.ErrDraftApplying) {
				writeAPIError(w, http.StatusConflict, "conflict", err.Error(), "")
				return
			}
			writeAPIError(w, http.StatusNotFound, "not_found", err.Error(), "")
			return
		}
		s.sse.Broadcast("draft_updated", map[string]any{"id": id, "deleted": true})
		writeJSON(w, http.StatusOK, map[string]any{"deleted": id})
	})

	mux.HandleFunc("POST /api/drafts/{id}/apply", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		var body struct {
			SetupAuth   *bool `json:"setupAuth"`
			DryRun      bool  `json:"dryRun"`
			DeleteAfter bool  `json:"deleteAfter"`
			Concurrency int   `json:"concurrency"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		setupAuth := true
		if body.SetupAuth != nil {
			setupAuth = *body.SetupAuth
		}
		s.activeTasks.Add(1)
		defer s.activeTasks.Done()
		applyCtx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 30*time.Minute)
		defer cancel()
		detail, res, err := s.drafts.Apply(applyCtx, id, s.console, draft.ApplyOptions{
			SetupAuth:   setupAuth,
			DryRun:      body.DryRun,
			DeleteAfter: body.DeleteAfter,
			Concurrency: body.Concurrency,
		})
		if err != nil {
			if errors.Is(err, draft.ErrDraftApplying) {
				writeAPIError(w, http.StatusConflict, "conflict", err.Error(), "")
				return
			}
			writeAPIError(w, http.StatusBadRequest, "validation", err.Error(), "")
			return
		}
		s.sse.Broadcast("draft_updated", map[string]any{"id": id})
		s.sse.Broadcast("device_updated", map[string]any{"draft": id})
		writeJSON(w, http.StatusOK, map[string]any{
			"draft":  detail,
			"result": res,
		})
	})
}

type batchDeviceRequest struct {
	Action string   `json:"action"` // delete | update | enable | disable | refresh | verify
	IDs    []string `json:"ids"`
	Patch  *struct {
		Group    *string `json:"group"`
		Username *string `json:"username"`
		Port     *int    `json:"port"`
		KeyPath  *string `json:"keyPath"`
		Notes    *string `json:"notes"`
	} `json:"patch,omitempty"`
}

type batchDeviceRowResult struct {
	ID    string `json:"id"`
	Name  string `json:"name,omitempty"`
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

func (s *Server) handleBatchDevices(w http.ResponseWriter, r *http.Request) {
	var body batchDeviceRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeAPIError(w, http.StatusBadRequest, "validation", "请求 JSON 格式无效", "")
		return
	}
	if len(body.IDs) == 0 {
		writeAPIError(w, http.StatusBadRequest, "validation", "请选择至少一台设备", "")
		return
	}

	switch body.Action {
	case "delete", "update", "enable", "disable", "refresh", "verify":
	default:
		writeAPIError(w, http.StatusBadRequest, "validation", "不支持的批量操作: "+body.Action, "")
		return
	}
	if body.Action == "update" && body.Patch == nil {
		writeAPIError(w, http.StatusBadRequest, "validation", "批量编辑需要提供 patch 字段", "")
		return
	}

	seen := make(map[string]bool, len(body.IDs))
	ids := make([]string, 0, len(body.IDs))
	for _, id := range body.IDs {
		id = strings.TrimSpace(id)
		if id != "" && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		writeAPIError(w, http.StatusBadRequest, "validation", "请选择至少一台设备", "")
		return
	}

	results := make([]batchDeviceRowResult, len(ids))

	runSeq := func(idx int, id string) batchDeviceRowResult {
		dev, err := s.console.FindDevice(id)
		if err != nil {
			return batchDeviceRowResult{ID: id, Error: err.Error()}
		}
		out := batchDeviceRowResult{ID: dev.ID, Name: dev.Name}
		switch body.Action {
		case "delete":
			if err := s.console.DeleteDevice(dev.ID); err != nil {
				out.Error = err.Error()
				return out
			}
			out.OK = true
		case "enable", "disable":
			if _, err := s.console.SetDeviceEnabled(dev.ID, body.Action == "enable"); err != nil {
				out.Error = err.Error()
				return out
			}
			out.OK = true
		case "update":
			in := model.DeviceInput{
				ID:         dev.ID,
				SSHProfile: dev.SSHProfile,
				Name:       dev.Name,
				Host:       dev.Host,
				Port:       dev.Port,
				Username:   dev.Username,
				KeyPath:    dev.KeyPath,
				Group:      dev.Group,
				Notes:      dev.Notes,
				Enabled:    dev.Enabled,
			}
			if body.Patch.Group != nil {
				in.Group = *body.Patch.Group
			}
			if body.Patch.Username != nil {
				in.Username = *body.Patch.Username
			}
			if body.Patch.Port != nil {
				in.Port = *body.Patch.Port
			}
			if body.Patch.KeyPath != nil {
				in.KeyPath = *body.Patch.KeyPath
			}
			if body.Patch.Notes != nil {
				in.Notes = *body.Patch.Notes
			}
			saved, err := s.console.SaveDevice(in)
			if err != nil {
				out.Error = err.Error()
				return out
			}
			out.Name = saved.Device.Name
			out.OK = true
		}
		return out
	}

	if body.Action == "refresh" || body.Action == "verify" {
		workers := 4
		if len(ids) < workers {
			workers = len(ids)
		}
		sem := make(chan struct{}, workers)
		var wg sync.WaitGroup
		for i, id := range ids {
			wg.Add(1)
			go func(idx int, devID string) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				dev, err := s.console.FindDevice(devID)
				if err != nil {
					results[idx] = batchDeviceRowResult{ID: devID, Error: err.Error()}
					return
				}
				out := batchDeviceRowResult{ID: dev.ID, Name: dev.Name}
				if body.Action == "refresh" {
					if _, err := s.console.RefreshDevice(dev.ID); err != nil {
						out.Error = err.Error()
					} else {
						out.OK = true
					}
				} else {
					if _, err := s.console.VerifyDevice(dev.ID); err != nil {
						out.Error = err.Error()
					} else {
						out.OK = true
					}
				}
				results[idx] = out
			}(i, id)
		}
		wg.Wait()
	} else {
		for i, id := range ids {
			results[i] = runSeq(i, id)
		}
	}

	succeeded := 0
	failed := 0
	for _, res := range results {
		if res.OK {
			succeeded++
		} else {
			failed++
		}
	}

	s.sse.Broadcast("device_updated", map[string]any{
		"batch":  true,
		"action": body.Action,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"total":     len(results),
		"succeeded": succeeded,
		"failed":    failed,
		"results":   results,
	})
}
