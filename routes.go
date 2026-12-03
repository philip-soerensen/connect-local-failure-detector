package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/prusa3d/prusa-connect/sdk/accessapi"
	"github.com/prusa3d/prusa-connect/sdk/routesapi"
	"github.com/prusa3d/prusa-connect/sdk/wirerpc"
)

// storePatch is the persisted run-time override, or an empty patch.
func (a *app) storePatch() overridePatch {
	if a.store == nil {
		return overridePatch{}
	}
	return a.store.getPatch()
}

// mayOperate answers whether the caller of r may operate the named object, and
// writes 403 when not. The caller is the principal the host passed; deny on
// any error. action is "operate" for devices and "operate_resource" for the
// module's own resource kind. Writes return false.
func (a *app) mayOperate(w http.ResponseWriter, r *http.Request, action, objectType, objectID string) bool {
	if a.access == nil {
		http.Error(w, `{"error":"no access check available"}`, http.StatusForbidden)
		return false
	}
	decision, err := a.access.Check(r.Context(), accessapi.CheckParams{
		Subject:    routesapi.PrincipalOf(r),
		Action:     action,
		ObjectType: objectType,
		ObjectID:   objectID,
	})
	if err != nil || !decision.Allowed {
		http.Error(w, `{"error":"the caller may not operate this object"}`, http.StatusForbidden)
		return false
	}
	return true
}

// moduleKindID is the module's own resource kind id, "<namespace>/<name>",
// read off the mount path (/api/v1/modules/<namespace>/...).
func moduleKindID(r *http.Request) string {
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) >= 4 && parts[0] == "api" && parts[2] == "modules" {
		return parts[3] + "/" + name
	}
	return name
}

// routes is the module's HTTP surface, mounted by the host at
// /api/v1/modules/<namespace>/.
func (a *app) routes(conn *wirerpc.Conn) http.Handler {
	if conn != nil {
		a.access = accessapi.NewClient(conn)
	}
	mux := http.NewServeMux()

	// GET /status is the model state and the per-printer scoring state of the
	// printers the caller may observe. ?printer=<id> asks about one printer,
	// and answers 403 when the caller may not observe it.
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, r *http.Request) {
		cfg := a.settings.load()
		caller := a.callerAccessFor(r)
		one := r.URL.Query().Get("printer")
		if one != "" && !caller.maySeeOr403(w, r, one) {
			return
		}
		a.detMu.Lock()
		model := "not loaded"
		if a.detector != nil {
			model = cfg.Model + " loaded"
		} else if a.modelErr != "" {
			model = a.modelErr
		}
		a.detMu.Unlock()
		a.mu.Lock()
		printers := map[string]any{}
		for id, s := range a.states {
			var lastFrame string
			if !s.lastFrame.IsZero() {
				lastFrame = s.lastFrame.UTC().Format(time.RFC3339)
			}
			printers[id] = map[string]any{
				"printing":         s.printing,
				"frames":           s.frames,
				"detections":       s.detections,
				"max_confidence":   s.maxConf,
				"smoothed":         s.smoothed,
				"alerting":         s.alerting,
				"paused_by_module": s.paused,
				"duplicate_frames": s.dups,
				"last_frame_at":    lastFrame,
			}
		}
		// ?printer=<id> asks about one printer even before any frame arrived.
		if one != "" {
			if _, ok := printers[one]; !ok {
				printers[one] = map[string]any{}
			}
		}
		a.mu.Unlock()
		for id := range printers {
			if (one != "" && id != one) || !caller.maySee(r.Context(), id) {
				delete(printers, id)
			}
		}
		// A printer the retired 0.3.x feeder fed: the tab says how to move it
		// to this module's camera type.
		if a.store != nil {
			for id, legacy := range a.store.allFeeders() {
				if m, ok := printers[id].(map[string]any); ok && legacy.Camera != "" {
					m["legacy_feeder_camera"] = legacy.Camera
				}
			}
		}

		// Ask the host whether this module may operate each printer (pause on
		// failure needs it); the Spaghetti tab shows an error when it may not.
		for id, entry := range printers {
			m := entry.(map[string]any)
			allowed := false
			if a.access != nil {
				decision, err := a.access.Check(r.Context(), accessapi.CheckParams{
					Action:     "operate",
					ObjectType: "device",
					ObjectID:   id,
				})
				if err == nil {
					allowed = decision.Allowed
				}
			}
			m["can_operate"] = allowed
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model":          model,
			"detect_enabled": cfg.Enabled,
			"printers":       printers,
			"asked_by":       routesapi.PrincipalOf(r),
		})
	})

	// GET /settings is what the Spaghetti tab reads: the effective
	// run-time-relevant settings plus the persisted overrides.
	mux.HandleFunc("GET /settings", func(w http.ResponseWriter, r *http.Request) {
		cfg := a.settings.load()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"enabled":              cfg.Enabled,
			"pause_on_failure":     cfg.PauseOnFailure,
			"min_interval_seconds": cfg.MinIntervalSeconds,
			"detect_only_printing": cfg.DetectOnlyPrinting,
			"alert_threshold":      cfg.AlertThreshold,
			"pause_threshold":      cfg.PauseThreshold,
			"threshold":            cfg.Threshold,
			"smoothing":            cfg.Smoothing,
			"model":                cfg.Model,
			"tile_size_px":         cfg.TileSizePx,
			"tile_overlap":         cfg.TileOverlap,
			"overrides":            a.storePatch(),
			"asked_by":             routesapi.PrincipalOf(r),
		})
	})

	// POST /settings flips run-time settings from the tab and persists them in
	// the module's data directory. Only a caller that may operate this module
	// may change anything.
	mux.HandleFunc("POST /settings", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Printer string `json:"printer,omitempty"`
			overridePatch
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, `{"error":"bad json"}`, http.StatusBadRequest)
			return
		}
		// A caller on a printer's page must be able to operate that printer;
		// a caller without one (direct API use) must be able to operate this
		// module itself.
		if body.Printer != "" {
			if !a.mayOperate(w, r, "operate", "device", body.Printer) {
				return
			}
		} else if !a.mayOperate(w, r, "operate_resource", "resource_kind", moduleKindID(r)) {
			return
		}
		p := body.overridePatch
		merged, err := a.setOverride(p)
		if err != nil {
			http.Error(w, fmt.Sprintf(`{"error":%q}`, err.Error()), http.StatusBadRequest)
			return
		}
		cfg := a.settings.load()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":                   true,
			"enabled":              cfg.Enabled,
			"pause_on_failure":     cfg.PauseOnFailure,
			"min_interval_seconds": cfg.MinIntervalSeconds,
			"alert_threshold":      cfg.AlertThreshold,
			"pause_threshold":      cfg.PauseThreshold,
			"model":                cfg.Model,
			"tile_size_px":         cfg.TileSizePx,
			"tile_overlap":         cfg.TileOverlap,
			"overrides":            merged,
		})
	})

	// The printers' RTSP picture sources (feed.go).
	a.rtsp.rtspRoutes(mux, func() *accessapi.Client { return a.access })

	// GET/POST /printer-settings?printer=<id> are the per-printer run-time
	// settings from the Spaghetti tab. Each supersedes the global option of
	// the same name when set. Writes need operate on the printer.
	mux.HandleFunc("GET /printer-settings", func(w http.ResponseWriter, r *http.Request) {
		id := r.URL.Query().Get("printer")
		if id == "" {
			http.Error(w, `{"error":"need printer"}`, http.StatusBadRequest)
			return
		}
		if !a.callerAccessFor(r).maySeeOr403(w, r, id) {
			return
		}
		out := printerOverride{}
		if a.store != nil {
			out, _ = a.store.printerOverrideOf(id)
		}
		cfg := a.settings.load()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"printer":                  id,
			"interval_seconds":         out.IntervalSeconds,
			"default_interval_seconds": cfg.MinIntervalSeconds,
			"asked_by":                 routesapi.PrincipalOf(r),
		})
	})
	mux.HandleFunc("POST /printer-settings", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Printer         string `json:"printer"`
			IntervalSeconds *int   `json:"interval_seconds"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, `{"error":"bad json"}`, http.StatusBadRequest)
			return
		}
		if body.Printer == "" {
			http.Error(w, `{"error":"need printer"}`, http.StatusBadRequest)
			return
		}
		if body.IntervalSeconds != nil && *body.IntervalSeconds < 0 {
			http.Error(w, `{"error":"interval_seconds must be >= 0"}`, http.StatusBadRequest)
			return
		}
		if !a.mayOperate(w, r, "operate", "device", body.Printer) {
			return
		}
		if err := a.store.setPrinterOverride(body.Printer, printerOverride{IntervalSeconds: body.IntervalSeconds}); err != nil {
			http.Error(w, fmt.Sprintf(`{"error":%q}`, err.Error()), http.StatusBadRequest)
			return
		}
		ov, _ := a.store.printerOverrideOf(body.Printer)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "printer": body.Printer, "interval_seconds": ov.IntervalSeconds})
	})

	// GET /history?printer=<id> lists scored frames, newest first, of the
	// printers the caller may observe. Naming a printer the caller may not
	// observe answers 403.
	mux.HandleFunc("GET /history", func(w http.ResponseWriter, r *http.Request) {
		caller := a.callerAccessFor(r)
		printer := r.URL.Query().Get("printer")
		if printer != "" && !caller.maySeeOr403(w, r, printer) {
			return
		}
		entries := []historyEntry{}
		if a.store != nil {
			for _, e := range a.store.listHistory(printer) {
				if caller.maySee(r.Context(), e.Printer) {
					entries = append(entries, e)
				}
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"items": entries})
	})

	// GET /frames/{name} serves one saved frame JPEG to a caller that may
	// observe the printer it was taken of. A frame of another printer answers
	// as one this module does not hold.
	mux.HandleFunc("GET /frames/{name}", func(w http.ResponseWriter, r *http.Request) {
		if a.store == nil {
			http.Error(w, "no data directory", http.StatusServiceUnavailable)
			return
		}
		owner, ok := a.store.frameOwner(r.PathValue("name"))
		if !ok || !a.callerAccessFor(r).maySee(r.Context(), owner) {
			http.Error(w, "no such frame", http.StatusNotFound)
			return
		}
		// Always answer the image itself: a 304 to the browser's cache check
		// has no body, which the host's relay logs as a failed answer.
		r.Header.Del("If-Modified-Since")
		r.Header.Del("If-None-Match")
		p, err := a.store.framePath(r.PathValue("name"))
		if err != nil {
			http.Error(w, "bad frame name", http.StatusBadRequest)
			return
		}
		http.ServeFile(w, r, p)
	})

	mux.HandleFunc("GET /config", func(w http.ResponseWriter, r *http.Request) {
		cfg := a.settings.load()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"config":   cfg,
			"asked_by": routesapi.PrincipalOf(r),
		})
	})

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok\n"))
	})

	return mux
}
