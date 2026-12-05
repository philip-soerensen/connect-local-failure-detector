package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	_ "image/jpeg"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/prusa3d/prusa-connect/sdk/accessapi"
	"github.com/prusa3d/prusa-connect/sdk/busapi"
	"github.com/prusa3d/prusa-connect/sdk/deviceapi"
	"github.com/prusa3d/prusa-connect/sdk/event"
	"github.com/prusa3d/prusa-connect/sdk/storageapi"
	"github.com/prusa3d/prusa-connect/sdk/wirerpc"
)

// app is the module's state: settings, the detector, per-printer prediction
// state, and the clients the host's wire gives.
type app struct {
	settings settingsStore
	dataDir  string
	base     atomic.Value // config, as the host delivered it
	store    *store

	mu      sync.Mutex
	states  map[string]*printerState
	scoring map[string]bool // printers whose frame is being scored
	access  *accessapi.Client

	// detMu guards the model/detector cache separately from mu: loading the
	// model downloads it over the network and must not block /status.
	detMu       sync.Mutex
	model       *onnxModel
	modelErr    string
	modelBroken bool // the model file itself failed to parse; only a new download can fix it
	modelOn     bool
	detector    *detector
	// detKey names the model settings the cached detector was made from: a
	// reconfigure that changes them drops it.
	detKey string
	// detFailed is when loading the model last failed: a failed download is
	// not tried again for modelRetry, so a mismatched checksum or a slow
	// link does not download hundreds of megabytes per frame.
	detFailed time.Time

	// storeMu guards the store pointer while plugin.configure sets it.
	storeMu sync.Mutex

	// inflight bounds concurrent detections; a camera snapshot cadence is
	// slow, so two slots are plenty.
	inflight chan struct{}
}

func newApp() *app {
	return &app{
		states:   map[string]*printerState{},
		scoring:  map[string]bool{},
		inflight: make(chan struct{}, 2),
	}
}

// configure answers plugin.configure. The host sends the manifest's defaults
// with the operator's config block merged over them; zero numeric fields fall
// back to the defaults here so an empty block still yields a working config.
func (a *app) configure(ctx context.Context, held config, dataDir string) error {
	cfg := defaultConfig()
	if held.Model != "" {
		cfg.Model = held.Model
	}
	// The global-page switch wins over the text field when it is ON.
	if held.UsePrintguard {
		cfg.Model = "printguard"
	}
	if held.ModelURL != "" {
		cfg.ModelURL = held.ModelURL
	}
	if held.ModelSHA256 != "" {
		cfg.ModelSHA256 = normDigest(held.ModelSHA256)
	}
	if held.PrototypesURL != "" {
		cfg.PrototypesURL = held.PrototypesURL
	}
	if held.PrototypesSHA256 != "" {
		cfg.PrototypesSHA256 = normDigest(held.PrototypesSHA256)
	}
	cfg.resolve()
	if held.Threshold != 0 {
		cfg.Threshold = held.Threshold
	}
	if held.NMS != 0 {
		cfg.NMS = held.NMS
	}
	if held.AlertThreshold != 0 {
		cfg.AlertThreshold = held.AlertThreshold
	}
	if held.PauseThreshold != 0 {
		cfg.PauseThreshold = held.PauseThreshold
	}
	if held.Smoothing != 0 {
		cfg.Smoothing = held.Smoothing
	}
	if held.MinIntervalSeconds != 0 {
		cfg.MinIntervalSeconds = held.MinIntervalSeconds
	}
	if held.MaxFrameBytes != 0 {
		cfg.MaxFrameBytes = held.MaxFrameBytes
	}
	if held.TileSizePx != 0 {
		cfg.TileSizePx = held.TileSizePx
	}
	if held.TileOverlap != 0 {
		cfg.TileOverlap = held.TileOverlap
	}
	cfg.PauseOnFailure = held.PauseOnFailure
	cfg.DetectOnlyPrinting = held.DetectOnlyPrinting
	cfg.Enabled = held.Enabled
	if cfg.Threshold <= 0 || cfg.Threshold > 1 {
		return fmt.Errorf("failure-detector: threshold %v is outside (0, 1]", cfg.Threshold)
	}
	for key, v := range map[string]float64{"nms": cfg.NMS, "alert_threshold": cfg.AlertThreshold, "pause_threshold": cfg.PauseThreshold} {
		if v <= 0 || v > 1 {
			return fmt.Errorf("failure-detector: %s %v is outside (0, 1]", key, v)
		}
	}
	if cfg.MinIntervalSeconds < minPrinterInterval || cfg.MinIntervalSeconds > 86400 {
		return fmt.Errorf("failure-detector: min_interval_seconds %v is outside [%d, 86400]", cfg.MinIntervalSeconds, minPrinterInterval)
	}
	if cfg.MaxFrameBytes <= 0 || cfg.MaxFrameBytes > 8<<20 {
		return fmt.Errorf("failure-detector: max_frame_bytes %v is outside (0, 8388608]", cfg.MaxFrameBytes)
	}
	if cfg.Smoothing <= 0 || cfg.Smoothing > 1 {
		return fmt.Errorf("failure-detector: smoothing %v is outside (0, 1]", cfg.Smoothing)
	}
	if cfg.TileSizePx < 0 || cfg.TileSizePx > 8192 {
		return fmt.Errorf("failure-detector: tile_size_px %v is outside [0, 8192]", cfg.TileSizePx)
	}
	if cfg.TileOverlap < 0 || cfg.TileOverlap >= 0.95 {
		return fmt.Errorf("failure-detector: tile_overlap %v is outside [0, 0.95)", cfg.TileOverlap)
	}
	// The model files come over HTTPS only: their hosts are what the
	// manifest declares, and a pinned sha256 is no reason to fetch in clear.
	for key, u := range map[string]string{"model_url": cfg.ModelURL, "prototypes_url": cfg.PrototypesURL} {
		if u != "" && !isHTTPS(u) {
			return fmt.Errorf("failure-detector: %s %q is not an https:// address", key, u)
		}
	}
	a.base.Store(cfg)
	// A reconfigure keeps the store of the same data directory, so a write
	// in flight on it is not lost.
	a.storeMu.Lock()
	st := a.store
	if st == nil || a.dataDir != dataDir {
		st = newStore(dataDir)
	}
	a.dataDir = dataDir
	a.store = st
	a.storeMu.Unlock()
	// The RTSP picture source of 0.4.x kept each printer's camera login in
	// plain text here (and in a .tmp beside it while it wrote). Nothing reads
	// them any more, so they are deleted.
	if dataDir != "" {
		for _, name := range []string{"rtsp-sources.json", "rtsp-sources.json.tmp"} {
			if err := os.Remove(filepath.Join(dataDir, name)); err == nil {
				slog.InfoContext(ctx, "deleted the camera logins the RTSP picture source of 0.4.x kept", "file", name)
			}
		}
	}
	if legacy := st.allFeeders(); len(legacy) > 0 {
		slog.WarnContext(ctx, "the built-in feeder of 0.3.x is retired: give each printer it fed a Connect camera whose settings carry snapshot_every", "printers", len(legacy))
	}
	// The server-wide settings are the extension's options alone, which only
	// whoever may configure the extension changes (its settings page). What
	// earlier releases stored from a printer's tab in runtime.json is no
	// longer applied: run-time changes are per printer (printer-overrides).
	a.settings.held.Store(overridePatch{}.effective(cfg))
	slog.InfoContext(ctx, "configured", "data_dir", dataDir, "threshold", cfg.Threshold,
		"alert_threshold", cfg.AlertThreshold, "pause_on_failure", cfg.PauseOnFailure)
	return nil
}

// watch subscribes to the event stream and dispatches events. It retries a
// refused or broken subscription after a second, like the guide's example.
func (a *app) watch(ctx context.Context, conn *wirerpc.Conn) {
	bus := busapi.NewClient(conn)
	files := storageapi.NewClient(conn)
	devices := deviceapi.NewClient(conn)

	// Preload the model so the Spaghetti tab shows it as loaded and a bad
	// download surfaces at startup instead of on the first frame. The store
	// is set by plugin.configure, which the host sends first; wait for it.
	go func() {
		for ctx.Err() == nil {
			a.storeMu.Lock()
			ready := a.store != nil
			a.storeMu.Unlock()
			if ready {
				break
			}
			time.Sleep(500 * time.Millisecond)
		}
		if _, err := a.getDetector(ctx, a.settings.load()); err != nil && ctx.Err() == nil {
			slog.WarnContext(ctx, "the model could not be preloaded", "error", err)
		}
	}()

	params := busapi.SubscribeParams{Types: []string{
		event.TypeCameraSnapshotCaptured,
		event.TypeDeviceJobStarted,
		event.TypeDeviceJobSettled,
	}}

	for ctx.Err() == nil {
		err := busapi.Subscribe(ctx, conn, params, func(window busapi.Window) error {
			for _, raw := range window.Events {
				a.handleEvent(ctx, bus, files, devices, raw)
			}
			return nil
		})
		if err != nil && ctx.Err() == nil {
			slog.WarnContext(ctx, "subscribe ended", "error", err)
		}

		select {
		case <-time.After(time.Second):
		case <-ctx.Done():
		}
	}
}

// snapshotEvent is the data member of com.prusa.connect.camera.snapshot.captured.
type snapshotEvent struct {
	Camera  string    `json:"camera"`
	Printer string    `json:"printer,omitempty"`
	Storage string    `json:"storage"`
	Path    string    `json:"path"`
	Bytes   int64     `json:"bytes"`
	Taken   time.Time `json:"taken"`
}

func (a *app) handleEvent(ctx context.Context, bus *busapi.Client, files *storageapi.Client, devices *deviceapi.Client, raw json.RawMessage) {
	var env event.Envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		slog.WarnContext(ctx, "an event could not be parsed", "error", err)
		return
	}

	switch env.Type {
	case event.TypeCameraSnapshotCaptured:
		var snap snapshotEvent
		if err := json.Unmarshal(env.Data, &snap); err != nil {
			slog.WarnContext(ctx, "a snapshot event could not be parsed", "error", err)
			return
		}
		// The event names the printer the camera watches. A camera bound
		// to no printer cannot be attributed: its subject is the camera's
		// own id, never a printer's.
		if snap.Printer == "" {
			return
		}
		go a.onSnapshot(ctx, bus, files, devices, snap.Printer, snap)

	case event.TypeDeviceJobStarted, event.TypeDeviceJobSettled:
		device := strings.TrimPrefix(env.Subject, "device:")
		a.setPrinting(device, env.Type == event.TypeDeviceJobStarted)
		if env.Type == event.TypeDeviceJobSettled {
			// The job ended (finished, cancelled, failed): the next print
			// starts with clean statistics, not the previous job's.
			a.resetStats(device)
		}
	}
}

// frameIn is one frame to score, read from a Connect snapshot (Path names it
// in the storage).
type frameIn struct {
	Printer string
	Camera  string
	Taken   time.Time
	Path    string
	Bytes   []byte
}

// onSnapshot reads one of Connect's stored camera snapshots and scores it.
func (a *app) onSnapshot(ctx context.Context, bus *busapi.Client, files *storageapi.Client, devices *deviceapi.Client, printer string, snap snapshotEvent) {
	defer func() {
		if r := recover(); r != nil {
			slog.ErrorContext(ctx, "snapshot processing panicked", "printer", printer, "panic", r)
		}
	}()
	cfg := a.cfgFor(printer)
	if !cfg.Enabled {
		return
	}
	if snap.Bytes <= 0 || snap.Bytes > cfg.MaxFrameBytes {
		return
	}
	// Cheap checks first, and a bound on the reads in flight: each read
	// holds up to max_frame_bytes, and snapshots of many cameras arrive at
	// once. A frame that finds no slot is dropped; the next one comes.
	if cfg.DetectOnlyPrinting && !a.printingNow(ctx, devices, printer) {
		return
	}
	if !a.throttleDue(printer, cfg) {
		return
	}
	select {
	case snapReads <- struct{}{}:
		defer func() { <-snapReads }()
	default:
		return
	}
	f, err := files.Open(ctx, storageapi.Target{Storage: snap.Storage, Path: snap.Path})
	if err != nil {
		slog.WarnContext(ctx, "a snapshot could not be opened", "storage", snap.Storage, "path", snap.Path, "error", err)
		return
	}
	if f.Size() > cfg.MaxFrameBytes {
		return
	}
	buf := make([]byte, f.Size())
	if _, err := f.ReadAt(buf, 0); err != nil && err != io.EOF {
		slog.WarnContext(ctx, "a snapshot could not be read", "path", snap.Path, "error", err)
		return
	}
	a.scoreFrame(ctx, bus, devices, frameIn{Printer: printer, Camera: snap.Camera, Taken: snap.Taken, Path: snap.Path, Bytes: buf})
}

// scoreFrame runs detection over one frame and updates the printer's state:
// history, alert, and pause when allowed.
func (a *app) scoreFrame(ctx context.Context, bus *busapi.Client, devices *deviceapi.Client, in frameIn) {
	// A single bad frame or mismatched model must never take the module
	// down: the host restarts us, losing all state, on a panic.
	printer, buf := in.Printer, in.Bytes
	defer func() {
		if r := recover(); r != nil {
			slog.ErrorContext(ctx, "frame scoring panicked", "printer", printer, "panic", r)
		}
	}()
	cfg := a.cfgFor(printer)
	if !cfg.Enabled {
		return
	}
	// The device read also keeps the pause bookkeeping current (a print the
	// module paused and a person resumed), so it is made whenever pausing
	// is on, even when detection runs outside prints too.
	if cfg.DetectOnlyPrinting || cfg.PauseOnFailure {
		if printing := a.printingNow(ctx, devices, printer); cfg.DetectOnlyPrinting && !printing {
			return
		}
	}
	if len(buf) == 0 || int64(len(buf)) > cfg.MaxFrameBytes {
		return
	}

	// One detection per printer at a time, so one printer cannot hold
	// every detection slot.
	a.mu.Lock()
	if a.scoring[printer] {
		a.mu.Unlock()
		return
	}
	a.scoring[printer] = true
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		delete(a.scoring, printer)
		a.mu.Unlock()
	}()
	select {
	case a.inflight <- struct{}{}:
		defer func() { <-a.inflight }()
	case <-ctx.Done():
		return
	}

	det, err := a.getDetector(ctx, cfg)
	if err != nil {
		slog.WarnContext(ctx, "no detector available", "error", err)
		return
	}

	// Skip a frame byte-identical to the previous one: some cameras
	// re-publish the same stored still, and re-scoring it would skew the
	// smoothed confidence and flood the history.
	sum := sha256.Sum256(buf)
	h := hex.EncodeToString(sum[:])
	a.mu.Lock()
	st := a.states[printer]
	if st == nil {
		st = &printerState{}
		a.states[printer] = st
	}
	if st.lastHash == h {
		st.dups++
		a.mu.Unlock()
		slog.InfoContext(ctx, "the same camera frame arrived again; skipping", "printer", printer, "path", in.Path)
		return
	}
	st.lastHash = h
	a.mu.Unlock()

	if !a.throttle(printer, cfg) {
		slog.DebugContext(ctx, "frame throttled", "printer", printer, "camera", in.Camera,
			"interval_s", a.intervalFor(printer, cfg))
		return
	}

	// A small file may declare a huge image: check the size it declares
	// before decoding, so one frame cannot take the module's memory.
	if conf, _, err := image.DecodeConfig(bytesReader(buf)); err != nil || conf.Width <= 0 || conf.Height <= 0 ||
		conf.Width > maxFrameSide || conf.Height > maxFrameSide || conf.Width*conf.Height > maxFramePixels {
		slog.WarnContext(ctx, "a frame is not an image of a size this module decodes", "printer", printer)
		return
	}
	img, _, err := image.Decode(bytesReader(buf))
	if err != nil {
		slog.WarnContext(ctx, "a snapshot is not a decodable image", "path", in.Path, "error", err)
		return
	}

	start := time.Now()
	dets, maxConf, err := det.detect(img, cfg.Threshold, cfg.NMS)
	took := time.Since(start)
	if err != nil {
		slog.WarnContext(ctx, "detection failed", "printer", printer, "camera", in.Camera, "took", took, "error", err)
		return
	}

	alerting, paused := a.update(printer, in.Camera, maxConf, len(dets))
	slog.InfoContext(ctx, "frame scored", "printer", printer, "camera", in.Camera,
		"took", took.String(), "max_confidence", maxConf, "detections", len(dets),
		"smoothed", a.smoothedOf(printer))

	if st := a.getStore(); st != nil {
		st.record(historyEntry{
			Taken:        in.Taken,
			Printer:      printer,
			Camera:       in.Camera,
			MaxConf:      maxConf,
			Smoothed:     a.smoothedOf(printer),
			Detections:   len(dets),
			Alerting:     alerting,
			SnapshotPath: in.Path,
		}, buf)
	}

	if alerting {
		// The host delivers a module's events to every viewer of the
		// module, whatever printers they may see, so the event names no
		// printer, camera, score or time: it only says that a printer this
		// module watches alerts. Which one, and how sure, is read from the
		// routes, which check the caller.
		payload := map[string]any{"alert": "failure_suspected"}
		if err := bus.Emit(ctx, "alert", "", payload); err != nil {
			slog.WarnContext(ctx, "an alert could not be published", "error", err)
		}
		slog.InfoContext(ctx, "failure detected", "printer", printer,
			"smoothed", a.smoothedOf(printer), "max_confidence", maxConf, "detections", len(dets))
	}

	if paused && cfg.PauseOnFailure {
		// update noted the attempt, so a refused pause is not sent again at
		// every frame of this print; only one the printer took is shown as
		// paused by the module.
		res, err := devices.Command(ctx, deviceapi.CommandParams{ID: printer, Verb: "core.command.pause_print"})
		switch {
		case err != nil:
			slog.WarnContext(ctx, "the pause command failed", "printer", printer, "error", err)
		case !res.OK:
			slog.WarnContext(ctx, "the printer did not take the pause", "printer", printer, "reason", res.MachineReason)
		default:
			slog.InfoContext(ctx, "print paused by failure-detector", "printer", printer)
			a.setPaused(printer, true)
		}
	}
}

// modelRetry is how long a failed model download or load waits before the
// next try.
const modelRetry = 10 * time.Minute

// detectorKey names the settings a detector is made from.
func detectorKey(cfg config) string {
	return strings.Join([]string{cfg.Model, cfg.ModelURL, cfg.ModelSHA256, cfg.PrototypesURL, cfg.PrototypesSHA256,
		strconv.Itoa(cfg.TileSizePx), strconv.FormatFloat(cfg.TileOverlap, 'g', -1, 64)}, "|")
}

// getDetector loads the model once and caches it, until the model settings
// change.
func (a *app) getDetector(ctx context.Context, cfg config) (*detector, error) {
	a.detMu.Lock()
	defer a.detMu.Unlock()
	if key := detectorKey(cfg); key != a.detKey {
		// Other model settings: whatever was loaded or failed before is
		// for the old ones.
		a.detKey = key
		a.detector, a.model, a.modelOn = nil, nil, false
		a.modelBroken, a.modelErr, a.detFailed = false, "", time.Time{}
	}
	if a.detector != nil {
		return a.detector, nil
	}
	if a.modelBroken {
		return nil, fmt.Errorf("%s", a.modelErr)
	}
	if !a.detFailed.IsZero() && time.Since(a.detFailed) < modelRetry {
		return nil, fmt.Errorf("%s (tried again after %s)", a.modelErr, a.detFailed.Add(modelRetry).UTC().Format(time.RFC3339))
	}
	path, err := a.ensureModel(ctx, cfg)
	if err != nil {
		// A failed download is transient: report it in /status and try
		// again after modelRetry, instead of disabling detection until a
		// restart or downloading again for every frame.
		a.modelErr = a.publicError(err)
		a.detFailed = time.Now()
		return nil, err
	}
	m, err := loadONNX(path)
	if err != nil {
		a.modelBroken = true
		a.modelErr = a.publicError(err)
		return nil, err
	}
	a.model = m
	a.modelOn = true
	det := &detector{model: m, pg: cfg.Model == "printguard", tileSize: cfg.TileSizePx, overlap: cfg.TileOverlap}
	if det.pg {
		protoPath, err := a.ensurePrototypes(ctx, cfg)
		if err != nil {
			a.modelErr = a.publicError(err)
			a.detFailed = time.Now()
			return nil, err
		}
		protos, err := loadPrototypes(protoPath)
		if err != nil {
			a.modelBroken = true
			a.modelErr = a.publicError(err)
			return nil, err
		}
		det.prototypes = protos
	}
	a.detector = det
	a.modelErr, a.detFailed = "", time.Time{}
	slog.InfoContext(ctx, "model loaded", "model", cfg.Model, "path", path, "nodes", len(m.nodes), "inputs", m.inputShape())
	return a.detector, nil
}

// ensurePrototypes downloads the PrintGuard prototype file next to the model.
func (a *app) ensurePrototypes(ctx context.Context, cfg config) (string, error) {
	// Files go only into the data directory the operator granted.
	dir := a.getDataDir()
	if dir == "" {
		return "", fmt.Errorf("failure-detector: the extension was granted no data directory")
	}
	path := filepath.Join(dir, "prototypes.json")
	if cfg.PrototypesSHA256 == "" {
		return "", fmt.Errorf("failure-detector: prototypes_sha256 is not set: set it together with a third-party prototypes_url")
	}
	if _, err := os.Stat(path); err == nil {
		if err := verifySHA256(path, cfg.PrototypesSHA256); err != nil {
			slog.WarnContext(ctx, "the cached prototypes do not match the configured sha256; downloading them again", "error", err)
			if rmErr := os.Remove(path); rmErr != nil {
				return "", rmErr
			}
		} else {
			return path, nil
		}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if err := downloadVerified(ctx, cfg.PrototypesURL, path, cfg.PrototypesSHA256); err != nil {
		return "", err
	}
	return path, nil
}

// ensureModel returns the local path of the model, downloading and verifying
// it into the module's data directory when needed.
func (a *app) ensureModel(ctx context.Context, cfg config) (string, error) {
	if cfg.ModelURL == "" {
		return "", fmt.Errorf("model_url is not set; configure it in the instance's config block (see GUIDE.md)")
	}
	// Files go only into the data directory the operator granted.
	dir := a.getDataDir()
	if dir == "" {
		return "", fmt.Errorf("failure-detector: the extension was granted no data directory")
	}
	path := filepath.Join(dir, "model.onnx")
	if _, err := os.Stat(path); err == nil {
		if err := verifySHA256(path, cfg.ModelSHA256); err != nil {
			// The cached file belongs to another model (e.g. the user
			// switched from obico to printguard): drop it and re-download.
			slog.WarnContext(ctx, "the cached model does not match the configured sha256; downloading it again", "path", path, "error", err)
			if rmErr := os.Remove(path); rmErr != nil {
				return "", rmErr
			}
		} else {
			return path, nil
		}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if err := downloadVerified(ctx, cfg.ModelURL, path, cfg.ModelSHA256); err != nil {
		return "", err
	}
	return path, nil
}

// downloadVerified fetches url into path (via a .part sibling) and checks the
// sha256 when one is configured.
//
// Every file must have a pinned sha256: without one nothing is fetched, so
// no unverified bytes are ever loaded.
func downloadVerified(ctx context.Context, url, path, sha string) error {
	if sha == "" {
		return fmt.Errorf("failure-detector: no sha256 is set for %s: set model_sha256 (or prototypes_sha256) together with a third-party URL", safeURL(url))
	}
	if !sha256Hex.MatchString(sha) {
		// It could never match: nothing is fetched, rather than the whole
		// file at every retry.
		return fmt.Errorf("failure-detector: the sha256 set for %s is not 64 hexadecimal digits", safeURL(url))
	}
	slog.InfoContext(ctx, "downloading", "url", safeURL(url), "path", filepath.Base(path))
	req, err := newGet(ctx, url)
	if err != nil {
		return err
	}
	defer req.Close()
	tmp := path + ".part"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, io.LimitReader(req, maxDownload+1))
	if err == nil && n > maxDownload {
		err = fmt.Errorf("failure-detector: %s is larger than %d bytes", safeURL(url), maxDownload)
	}
	if err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := verifySHA256(tmp, sha); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}

// printerState is the per-printer prediction state.
type printerState struct {
	printing   bool
	known      bool // printing was confirmed by a job event or a jobs query
	frames     int64
	detections int64
	maxConf    float64
	smoothed   float64
	alerting   bool
	// pauseTried is set when this print crossed the pause threshold and a
	// pause was sent, taken or not: no second pause is sent in the print
	// unless a person resumes it. paused is set when the printer took the
	// pause, and sawPaused when the device view then read anything but
	// PRINTING. A PRINTING read after that is a person's resume, which
	// clears all three; so does the end of the job.
	pauseTried bool
	paused     bool
	sawPaused  bool
	pausedAt   time.Time // when the printer took the pause
	dups       int64     // frames skipped because they were byte-identical to the previous one
	lastHash   string    // sha256 of the last processed frame, for dedup
	lastFrame  time.Time
	// cameras are the cameras whose frames the statistics of this print are
	// made of: /status shows them only to a caller who may observe each.
	cameras map[string]bool
}

func (a *app) state(printer string) *printerState {
	a.mu.Lock()
	defer a.mu.Unlock()
	s, ok := a.states[printer]
	if !ok {
		s = &printerState{}
		a.states[printer] = s
	}
	return s
}

func (a *app) setPrinting(printer string, printing bool) {
	s := a.state(printer)
	a.mu.Lock()
	s.printing = printing
	s.known = true
	if !printing {
		s.paused, s.pauseTried, s.sawPaused = false, false, false
	}
	a.mu.Unlock()
}

// resetStats clears one printer's scoring statistics, so one print's numbers
// do not carry into the next. Called when a job settles.
func (a *app) resetStats(printer string) {
	s := a.state(printer)
	a.mu.Lock()
	s.frames = 0
	s.detections = 0
	s.maxConf = 0
	s.smoothed = 0
	s.alerting = false
	s.paused, s.pauseTried, s.sawPaused = false, false, false
	s.dups = 0
	s.lastHash = ""
	s.cameras = nil
	a.mu.Unlock()
}

// resumeGrace is how long after a pause the printer took a PRINTING read is
// still the pause taking effect. A read later than that is a resume, even
// when no read saw the printer paused (snapshots come every 30 s or so, and
// a person may resume between two of them).
const resumeGrace = 2 * time.Minute

// noteDeviceState records what the printer's device view says: printing or
// not. After a pause the printer took, a read that is not PRINTING and then
// one that is, or a PRINTING read resumeGrace after the pause, means a
// person resumed the print: the smoothing starts afresh, so a failure that
// persists pauses it again after a few frames rather than at the next one. A
// pause the printer refused leaves it PRINTING, and is not mistaken for a
// resume. It runs only on a device read (printingNow); while that read
// fails, the job events alone cannot tell a resume, and the module pauses at
// most once in the job.
func (a *app) noteDeviceState(printer string, printing bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	st := a.states[printer]
	if st == nil {
		st = &printerState{}
		a.states[printer] = st
	}
	switch {
	case !printing && st.paused:
		st.sawPaused = true
	case printing && st.paused && (st.sawPaused || time.Since(st.pausedAt) >= resumeGrace):
		st.pauseTried, st.paused, st.sawPaused = false, false, false
		st.smoothed, st.alerting = 0, false
	}
	st.printing = printing
	st.known = true
}

// printingNow reports whether the printer is currently printing and not
// paused. The state is read from the host's device view on every call, so a
// pause (state PAUSED) stops detection immediately; if that read fails, the
// job-event view is the fallback, which is seeded lazily because the module
// may have started mid-print, when no job.started event will arrive.
func (a *app) printingNow(ctx context.Context, devices *deviceapi.Client, printer string) bool {
	dev, err := devices.Get(ctx, deviceapi.GetParams{ID: printer})
	if err == nil {
		if raw, ok := dev.State["/state"]; ok {
			var s string
			if json.Unmarshal(raw, &s) == nil {
				printing := s == "PRINTING"
				a.noteDeviceState(printer, printing)
				return printing
			}
		}
	}
	if err != nil {
		slog.WarnContext(ctx, "the printer's state could not be read", "printer", printer, "error", err)
	}
	a.mu.Lock()
	s, ok := a.states[printer]
	known := ok && s.known
	printing := ok && s.printing
	a.mu.Unlock()
	if known {
		return printing
	}
	jobs, jerr := devices.Jobs(ctx, deviceapi.JobsParams{ID: printer})
	if jerr != nil {
		slog.WarnContext(ctx, "the printer's jobs could not be read", "printer", printer, "error", jerr)
		return false
	}
	printing = jobs.Current != nil && jobs.Current.Ended == nil
	a.setPrinting(printer, printing)
	return printing
}

// publicError is err as /status shows it: without the server's data path.
func (a *app) publicError(err error) string {
	msg := err.Error()
	if dir := a.getDataDir(); dir != "" {
		msg = strings.ReplaceAll(msg, dir, "<data>")
	}
	return msg
}

// getStore is the store plugin.configure set, nil before.
func (a *app) getStore() *store {
	a.storeMu.Lock()
	defer a.storeMu.Unlock()
	return a.store
}

// getDataDir is the data directory plugin.configure set, empty before.
func (a *app) getDataDir() string {
	a.storeMu.Lock()
	defer a.storeMu.Unlock()
	return a.dataDir
}

// snapReads bounds the snapshot reads in flight.
var snapReads = make(chan struct{}, 2)

// throttleDue reports, without taking it, whether the printer's next check
// is due.
func (a *app) throttleDue(printer string, cfg config) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	s, ok := a.states[printer]
	return !ok || time.Since(s.lastFrame) >= time.Duration(a.intervalFor(printer, cfg))*time.Second
}

// throttle reports whether a frame of this printer may be processed now, and
// if so takes the slot.
func (a *app) throttle(printer string, cfg config) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	s, ok := a.states[printer]
	if !ok {
		s = &printerState{}
		a.states[printer] = s
	}
	if time.Since(s.lastFrame) < time.Duration(a.intervalFor(printer, cfg))*time.Second {
		return false
	}
	s.lastFrame = time.Now()
	return true
}

// cfgFor is the settings that apply to one printer: the server-wide ones
// with that printer's own (enabled, pause_on_failure, thresholds) over them.
func (a *app) cfgFor(printer string) config {
	cfg := a.settings.load()
	a.storeMu.Lock()
	st := a.store
	a.storeMu.Unlock()
	if st != nil {
		if o, ok := st.printerOverrideOf(printer); ok {
			cfg = o.apply(cfg)
		}
	}
	return cfg
}

// intervalFor is the check interval for one printer: the per-printer override
// from the Spaghetti tab when set, else the global min_interval_seconds default.
func (a *app) intervalFor(printer string, cfg config) int {
	if ov, ok := a.getStore().printerOverrideOf(printer); ok && ov.IntervalSeconds != nil {
		// Never more often than the server-wide default (see
		// POST /printer-settings), also for a value stored before.
		return max(*ov.IntervalSeconds, cfg.MinIntervalSeconds)
	}
	return cfg.MinIntervalSeconds
}

// update folds one frame's max confidence into the EWMA and reports whether
// the alert threshold is crossed and whether a pause is due (once a print).
func (a *app) update(printer, camera string, maxConf float64, nDets int) (alerting, paused bool) {
	cfg := a.cfgFor(printer)
	s := a.state(printer)
	a.mu.Lock()
	defer a.mu.Unlock()
	if s.cameras == nil {
		s.cameras = map[string]bool{}
	}
	s.cameras[camera] = true
	if s.frames == 0 {
		s.smoothed = 0
	}
	s.frames++
	s.detections += int64(nDets)
	if maxConf > s.maxConf {
		s.maxConf = maxConf
	}
	if s.frames == 1 && s.smoothed == 0 {
		s.smoothed = maxConf
	} else {
		s.smoothed = cfg.Smoothing*maxConf + (1-cfg.Smoothing)*s.smoothed
	}
	s.alerting = s.smoothed >= cfg.AlertThreshold
	paused = cfg.PauseOnFailure && s.smoothed >= cfg.PauseThreshold && !s.pauseTried
	if paused {
		s.pauseTried = true
	}
	return s.alerting, paused
}

func (a *app) setPaused(printer string, v bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if s, ok := a.states[printer]; ok {
		s.paused = v
		s.sawPaused = false
		s.pausedAt = time.Now()
	}
}

func (a *app) smoothedOf(printer string) float64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	if s, ok := a.states[printer]; ok {
		return s.smoothed
	}
	return 0
}
