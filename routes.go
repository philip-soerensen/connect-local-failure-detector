package main

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/prusa3d/prusa-connect/sdk/accessapi"
	"github.com/prusa3d/prusa-connect/sdk/routesapi"
	"github.com/prusa3d/prusa-connect/sdk/wirerpc"
)

// mayOperate answers whether the caller of r may operate the named object, and
// writes 403 when not. The caller is the principal the host passed; deny on
// any error. action is "operate" for devices and "operate_resource" for the
// module's own resource kind. Writes return false.
func (a *app) mayOperate(w http.ResponseWriter, r *http.Request, action, objectType, objectID string) bool {
	if a.access == nil {
		http.Error(w, `{"error":"no access check available"}`, http.StatusForbidden)
		return false
	}
	// An empty subject is this instance itself to access.check, which may
	// hold the very grant asked about: a request with no principal is never
	// asked about, it is refused.
	if routesapi.PrincipalOf(r) == "" || objectID == "" {
		http.Error(w, `{"error":"the caller may not operate this object"}`, http.StatusForbidden)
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
		// The model lock is held through a download (minutes): answer
		// "loading" rather than wait for it.
		model := "loading"
		if a.detMu.TryLock() {
			model = "not loaded"
			if a.detector != nil {
				model = cfg.Model + " loaded"
			} else if a.modelErr != "" {
				model = a.modelErr
			}
			a.detMu.Unlock()
		}
		a.mu.Lock()
		printers := map[string]any{}
		// The cameras each printer's statistics are made of: a camera is a
		// device of its own, so the statistics are shown only to a caller
		// who may observe every one of them.
		cameras := map[string][]string{}
		for id, s := range a.states {
			for cam := range s.cameras {
				cameras[id] = append(cameras[id], cam)
			}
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
				continue
			}
			for _, cam := range cameras[id] {
				if !caller.maySee(r.Context(), cam) {
					// The printer is the caller's, a camera of its frames
					// is not: say whether it prints, nothing of the frames.
					printers[id] = map[string]any{"printing": printers[id].(map[string]any)["printing"], "frames_hidden": true}
					break
				}
			}
		}
		// A printer the retired 0.3.x feeder fed: the tab says how to move it
		// to a Connect camera. The camera is a device of its own, so its name
		// is shown only to a caller who may observe it.
		if a.getStore() != nil {
			for id, legacy := range a.getStore().allFeeders() {
				if m, ok := printers[id].(map[string]any); ok && legacy.Camera != "" && caller.maySee(r.Context(), legacy.Camera) {
					m["legacy_feeder_camera"] = legacy.Camera
				}
			}
		}

		// Ask the host whether this module itself may operate each printer
		// (pause on failure needs it); the Spaghetti tab shows an error when
		// it may not. This is the one question asked with an empty subject,
		// on purpose: to access.check that is this instance, and the answer
		// is about the module's own grant. It is asked only about printers
		// the caller may observe (filtered above), and the caller's own
		// rights are never asked about this way: a request without a
		// principal never gets here (callerRequired).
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
			// This printer's own detection switch, under the server-wide one.
			m["enabled"] = a.cfgFor(id).Enabled
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model":          model,
			"detect_enabled": cfg.Enabled,
			"printers":       printers,
			"asked_by":       routesapi.PrincipalOf(r),
		})
	})

	// GET /settings is the server-wide settings plus the persisted
	// server-wide overrides. With ?printer=<id> it answers the settings that
	// apply to that printer (its own enabled, pause_on_failure and thresholds
	// over the server-wide ones), to a caller who may observe it.
	mux.HandleFunc("GET /settings", func(w http.ResponseWriter, r *http.Request) {
		cfg := a.settings.load()
		out := map[string]any{}
		if id := r.URL.Query().Get("printer"); id != "" {
			if !a.callerAccessFor(r).maySeeOr403(w, r, id) {
				return
			}
			cfg = a.cfgFor(id)
			own, _ := a.getStore().printerOverrideOf(id)
			out["printer"] = id
			out["printer_overrides"] = own
		}
		out["enabled"] = cfg.Enabled
		out["pause_on_failure"] = cfg.PauseOnFailure
		out["min_interval_seconds"] = cfg.MinIntervalSeconds
		out["detect_only_printing"] = cfg.DetectOnlyPrinting
		out["alert_threshold"] = cfg.AlertThreshold
		out["pause_threshold"] = cfg.PauseThreshold
		out["threshold"] = cfg.Threshold
		out["smoothing"] = cfg.Smoothing
		out["model"] = cfg.Model
		out["tile_size_px"] = cfg.TileSizePx
		out["tile_overlap"] = cfg.TileOverlap
		out["asked_by"] = routesapi.PrincipalOf(r)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	})

	// POST /settings changes one printer's own settings at run time:
	// enabled, pause_on_failure, alert_threshold and pause_threshold. The body
	// must name the printer, and the caller must operate it; nothing here
	// changes another printer. Server-wide settings (model, default check
	// interval, tiling, and the server-wide defaults of the fields above) are
	// the extension's options, set on its settings page by whoever may
	// configure the extension; a body that names one is refused.
	mux.HandleFunc("POST /settings", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Printer string `json:"printer,omitempty"`
			overridePatch
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body); err != nil {
			http.Error(w, `{"error":"bad json"}`, http.StatusBadRequest)
			return
		}
		p := body.overridePatch
		if p.Model != nil || p.MinIntervalSeconds != nil || p.TileSizePx != nil || p.TileOverlap != nil {
			http.Error(w, `{"error":"model, min_interval_seconds and tiling apply to every printer: set them on the extension's settings page"}`, http.StatusBadRequest)
			return
		}
		if body.Printer == "" {
			http.Error(w, `{"error":"name the printer: these settings are per printer"}`, http.StatusBadRequest)
			return
		}
		own := printerOverride{Enabled: p.Enabled, PauseOnFailure: p.PauseOnFailure,
			AlertThreshold: p.AlertThreshold, PauseThreshold: p.PauseThreshold}
		if err := own.validate(); err != nil {
			http.Error(w, fmt.Sprintf(`{"error":%q}`, err.Error()), http.StatusBadRequest)
			return
		}
		if !a.mayOperate(w, r, "operate", "device", body.Printer) {
			return
		}
		if !own.empty() {
			if err := a.getStore().setPrinterOverride(body.Printer, own); err != nil {
				slog.WarnContext(r.Context(), "a printer's settings could not be saved", "printer", body.Printer, "error", err)
				http.Error(w, `{"error":"the settings could not be saved"}`, http.StatusInternalServerError)
				return
			}
		}
		cfg := a.cfgFor(body.Printer)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":               true,
			"printer":          body.Printer,
			"enabled":          cfg.Enabled,
			"pause_on_failure": cfg.PauseOnFailure,
			"alert_threshold":  cfg.AlertThreshold,
			"pause_threshold":  cfg.PauseThreshold,
		})
	})

	// GET/POST /printer-settings?printer=<id> are one printer's own settings
	// from the Spaghetti tab: the check interval, enabled, pause_on_failure
	// and the thresholds. Reads need observe on the printer, writes operate.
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
		if a.getStore() != nil {
			out, _ = a.getStore().printerOverrideOf(id)
		}
		cfg := a.cfgFor(id)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"printer":                  id,
			"interval_seconds":         out.IntervalSeconds,
			"default_interval_seconds": a.settings.load().MinIntervalSeconds,
			"overrides":                out,
			"enabled":                  cfg.Enabled,
			"pause_on_failure":         cfg.PauseOnFailure,
			"alert_threshold":          cfg.AlertThreshold,
			"pause_threshold":          cfg.PauseThreshold,
			"asked_by":                 routesapi.PrincipalOf(r),
		})
	})
	mux.HandleFunc("POST /printer-settings", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Printer string `json:"printer"`
			printerOverride
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body); err != nil {
			http.Error(w, `{"error":"bad json"}`, http.StatusBadRequest)
			return
		}
		if body.Printer == "" {
			http.Error(w, `{"error":"need printer"}`, http.StatusBadRequest)
			return
		}
		if err := body.printerOverride.validate(); err != nil {
			http.Error(w, fmt.Sprintf(`{"error":%q}`, err.Error()), http.StatusBadRequest)
			return
		}
		// A printer may be checked less often than the server-wide default,
		// never more often: the detector is shared, and a printer checked
		// faster than the operator chose would delay every other one.
		if iv := body.IntervalSeconds; iv != nil && *iv != 0 && *iv < a.settings.load().MinIntervalSeconds {
			http.Error(w, fmt.Sprintf(`{"error":"interval_seconds must be 0 (the default) or at least the server-wide %d"}`, a.settings.load().MinIntervalSeconds), http.StatusBadRequest)
			return
		}
		if !a.mayOperate(w, r, "operate", "device", body.Printer) {
			return
		}
		if err := a.getStore().setPrinterOverride(body.Printer, body.printerOverride); err != nil {
			slog.WarnContext(r.Context(), "a printer's settings could not be saved", "printer", body.Printer, "error", err)
			http.Error(w, `{"error":"the settings could not be saved"}`, http.StatusInternalServerError)
			return
		}
		ov, _ := a.getStore().printerOverrideOf(body.Printer)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "printer": body.Printer, "interval_seconds": ov.IntervalSeconds, "overrides": ov})
	})

	// GET /history?printer=<id> lists scored frames, newest first, that the
	// caller may see: of the printers it may observe, and taken by cameras
	// it may observe (maySeeFrame). Naming a printer the caller may not
	// observe answers 403. Where Connect stored a snapshot is not shown.
	mux.HandleFunc("GET /history", func(w http.ResponseWriter, r *http.Request) {
		caller := a.callerAccessFor(r)
		printer := r.URL.Query().Get("printer")
		if printer != "" && !caller.maySeeOr403(w, r, printer) {
			return
		}
		entries := []historyEntry{}
		if a.getStore() != nil {
			for _, e := range a.getStore().listHistory(printer) {
				if caller.maySeeFrame(r.Context(), e.Printer, e.Camera) {
					e.SnapshotPath = ""
					entries = append(entries, e)
				}
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"items": entries})
	})

	// GET /frames/{name} serves one saved frame JPEG to a caller that may
	// observe the printer it was taken of and the camera that took it. Any
	// other frame answers as one this module does not hold.
	mux.HandleFunc("GET /frames/{name}", func(w http.ResponseWriter, r *http.Request) {
		if a.getStore() == nil {
			http.Error(w, "no data directory", http.StatusServiceUnavailable)
			return
		}
		owner, camera, ok := a.getStore().frameOwner(r.PathValue("name"))
		if !ok {
			// Ask the access check all the same, so a frame that does not
			// exist answers no faster than one the caller may not see.
			owner, camera = "-", "-"
		}
		if !a.callerAccessFor(r).maySeeFrame(r.Context(), owner, camera) || !ok {
			http.Error(w, "no such frame", http.StatusNotFound)
			return
		}
		// Always answer the image itself: a 304 to the browser's cache check
		// has no body, which the host's relay logs as a failed answer.
		r.Header.Del("If-Modified-Since")
		r.Header.Del("If-None-Match")
		p, err := a.getStore().framePath(r.PathValue("name"))
		if err != nil {
			http.Error(w, "bad frame name", http.StatusBadRequest)
			return
		}
		// The bytes came from a camera: never let a browser read them as
		// anything but the JPEG they are said to be.
		w.Header().Set("Content-Type", "image/jpeg")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		http.ServeFile(w, r, p)
	})

	mux.HandleFunc("GET /config", func(w http.ResponseWriter, r *http.Request) {
		cfg := a.settings.load()
		// No credential an operator may have put in an address is shown.
		cfg.ModelURL, cfg.PrototypesURL = safeURL(cfg.ModelURL), safeURL(cfg.PrototypesURL)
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

	return callerRequired(mux)
}
