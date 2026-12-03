package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// overridePatch is the part of the settings the Spaghetti tab on a printer's
// page may flip at run time, without a restart of the instance. It is kept in
// the module's data directory and laid over the host-delivered config.
type overridePatch struct {
	Enabled            *bool    `json:"enabled,omitempty"`
	PauseOnFailure     *bool    `json:"pause_on_failure,omitempty"`
	MinIntervalSeconds *int     `json:"min_interval_seconds,omitempty"`
	AlertThreshold     *float64 `json:"alert_threshold,omitempty"`
	PauseThreshold     *float64 `json:"pause_threshold,omitempty"`
	Model              *string  `json:"model,omitempty"`
	TileSizePx         *int     `json:"tile_size_px,omitempty"`
	TileOverlap        *float64 `json:"tile_overlap,omitempty"`
}

// effective overlays the patch on the host-delivered config.
func (p overridePatch) effective(cfg config) config {
	if p.Enabled != nil {
		cfg.Enabled = *p.Enabled
	}
	if p.PauseOnFailure != nil {
		cfg.PauseOnFailure = *p.PauseOnFailure
	}
	if p.MinIntervalSeconds != nil {
		cfg.MinIntervalSeconds = *p.MinIntervalSeconds
	}
	if p.AlertThreshold != nil {
		cfg.AlertThreshold = *p.AlertThreshold
	}
	if p.PauseThreshold != nil {
		cfg.PauseThreshold = *p.PauseThreshold
	}
	if p.Model != nil {
		cfg.Model = *p.Model
	}
	if p.TileSizePx != nil {
		cfg.TileSizePx = *p.TileSizePx
	}
	if p.TileOverlap != nil {
		cfg.TileOverlap = *p.TileOverlap
	}
	// Re-resolve so a model switched from the tab also switches the
	// url/sha: otherwise the effective config would pair model=printguard
	// with obico's url+sha and the stale cached weights would verify.
	cfg.resolve()
	return cfg
}

const (
	historyFile   = "history.jsonl"
	feedersFile   = "feeders.json"
	printerFile   = "printer-overrides.json"
	framesDir     = "frames"
	maxHistoryLen = 10 // per printer
	maxFrames     = 10 // per printer
	// maxFramePhoto bounds one stored frame photo.
	maxFramePhoto = 2 << 20
	// minPrinterInterval is the shortest per-printer check interval, so one
	// printer cannot take the detector from the others.
	minPrinterInterval = 5
	// maxHistoryTotal bounds the history file whatever the number of printers.
	maxHistoryTotal = 200
)

// printerOverride is the per-printer run-time settings the Spaghetti tab sets.
// Each field supersedes the global option of the same name when set.
type printerOverride struct {
	IntervalSeconds *int `json:"interval_seconds,omitempty"`
	// The settings that decide what happens to one printer. Each is set
	// from that printer's Spaghetti tab by a caller who may operate that
	// printer, and touches no other printer.
	Enabled        *bool    `json:"enabled,omitempty"`
	PauseOnFailure *bool    `json:"pause_on_failure,omitempty"`
	AlertThreshold *float64 `json:"alert_threshold,omitempty"`
	PauseThreshold *float64 `json:"pause_threshold,omitempty"`
}

// apply overlays one printer's settings on the server-wide ones. The
// server-wide enabled is a master switch: a printer can turn detection off
// for itself, never on while it is off for all.
func (o printerOverride) apply(cfg config) config {
	if o.Enabled != nil {
		cfg.Enabled = cfg.Enabled && *o.Enabled
	}
	if o.PauseOnFailure != nil {
		cfg.PauseOnFailure = *o.PauseOnFailure
	}
	if o.AlertThreshold != nil {
		cfg.AlertThreshold = *o.AlertThreshold
	}
	if o.PauseThreshold != nil {
		cfg.PauseThreshold = *o.PauseThreshold
	}
	return cfg
}

// validate refuses a per-printer value the module cannot work with.
func (o printerOverride) validate() error {
	if o.IntervalSeconds != nil && *o.IntervalSeconds != 0 && (*o.IntervalSeconds < minPrinterInterval || *o.IntervalSeconds > 3600) {
		return fmt.Errorf("interval_seconds must be 0 (the default) or %d to 3600", minPrinterInterval)
	}
	if o.AlertThreshold != nil && (*o.AlertThreshold <= 0 || *o.AlertThreshold > 1) {
		return fmt.Errorf("alert_threshold must be in (0, 1]")
	}
	if o.PauseThreshold != nil && (*o.PauseThreshold <= 0 || *o.PauseThreshold > 1) {
		return fmt.Errorf("pause_threshold must be in (0, 1]")
	}
	return nil
}

// empty reports whether the override sets nothing.
func (o printerOverride) empty() bool {
	return o.IntervalSeconds == nil && o.Enabled == nil && o.PauseOnFailure == nil &&
		o.AlertThreshold == nil && o.PauseThreshold == nil
}

// feederConf is the per-printer camera source the built-in feeder uses:
// push JPEG frames grabbed from rtsp_url (via system ffmpeg) or fetched from
// snapshot_url (HTTP) to the named camera. Per printer, because the camera is
// the printer's, not the module's.
type feederConf struct {
	Camera      string `json:"camera"`
	RTSPURL     string `json:"rtsp_url,omitempty"`
	SnapshotURL string `json:"snapshot_url,omitempty"`
	User        string `json:"user,omitempty"`
	Token       string `json:"token,omitempty"`
}

// publicFeeder is what GET /feeders may answer with: the camera source
// without the secret. The token is never sent back, only whether one is set.
type publicFeeder struct {
	Camera      string `json:"camera"`
	RTSPURL     string `json:"rtsp_url,omitempty"`
	SnapshotURL string `json:"snapshot_url,omitempty"`
	User        string `json:"user,omitempty"`
	TokenSet    bool   `json:"token_set,omitempty"`
}

func (c feederConf) public() publicFeeder {
	return publicFeeder{
		Camera:      c.Camera,
		RTSPURL:     c.RTSPURL,
		SnapshotURL: c.SnapshotURL,
		User:        c.User,
		TokenSet:    c.Token != "",
	}
}

var frameNameOK = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

// historyEntry is one scored camera frame.
type historyEntry struct {
	Taken        time.Time `json:"taken"`
	Printer      string    `json:"printer"`
	Camera       string    `json:"camera"`
	MaxConf      float64   `json:"max_confidence"`
	Smoothed     float64   `json:"smoothed"`
	Detections   int       `json:"detections"`
	Alerting     bool      `json:"alerting"`
	Frame        string    `json:"frame,omitempty"`
	SnapshotPath string    `json:"snapshot"`
}

// store keeps the run-time overrides, the per-printer feeder config and the
// frame history in the module's data directory.
type store struct {
	dir string

	mu       sync.Mutex
	feeders  map[string]feederConf      // printer id -> camera source
	printers map[string]printerOverride // printer id -> per-printer settings
	history  []historyEntry
	seq      int64 // makes frame file names unique even for repeated snapshots
}

func newStore(dataDir string) *store {
	s := &store{dir: dataDir}
	if dataDir != "" {
		s.load()
	}
	return s
}

func (s *store) load() {
	if s.dir == "" {
		return
	}
	if raw, err := os.ReadFile(filepath.Join(s.dir, historyFile)); err == nil {
		for _, line := range strings.Split(string(raw), "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			var e historyEntry
			if json.Unmarshal([]byte(line), &e) == nil {
				s.history = append(s.history, e)
				// Recover the frame sequence counter so names never restart
				// after a restart (a restarted seq would sort before older
				// frames and get the newest files pruned first).
				if n := frameSeq(e.Frame); n > s.seq {
					s.seq = n
				}
			}
		}
	}
	if raw, err := os.ReadFile(filepath.Join(s.dir, feedersFile)); err == nil {
		_ = json.Unmarshal(raw, &s.feeders)
		// The feeder of 0.3.x is retired; only its camera names are still
		// read (for the tab's notice). Its addresses and tokens are dropped
		// from the disk, not kept forever.
		scrubbed := false
		for p, c := range s.feeders {
			if c.RTSPURL != "" || c.SnapshotURL != "" || c.User != "" || c.Token != "" {
				s.feeders[p] = feederConf{Camera: c.Camera}
				scrubbed = true
			}
		}
		if scrubbed {
			if raw, err := json.Marshal(s.feeders); err == nil {
				_ = writeFileAtomic(filepath.Join(s.dir, feedersFile), raw)
			}
		}
	}
	if s.feeders == nil {
		s.feeders = map[string]feederConf{}
	}
	if raw, err := os.ReadFile(filepath.Join(s.dir, printerFile)); err == nil {
		_ = json.Unmarshal(raw, &s.printers)
	}
	if s.printers == nil {
		s.printers = map[string]printerOverride{}
	}
	// Drop history entries whose frame file is gone (pruned), so the tab
	// does not render dead image links.
	kept := s.history[:0]
	for _, e := range s.history {
		if e.Frame != "" {
			if _, err := os.Stat(filepath.Join(s.dir, e.Frame)); err != nil {
				continue
			}
		}
		kept = append(kept, e)
	}
	s.history = kept
	// Recover the frame sequence counter from the files on disk as well, so
	// names never restart even if the history was pruned.
	if entries, err := os.ReadDir(filepath.Join(s.dir, framesDir)); err == nil {
		for _, e := range entries {
			if n := frameSeq(framesDir + "/" + e.Name()); n > s.seq {
				s.seq = n
			}
		}
	}
}

// allFeeders returns a copy of every configured printer feeder.
func (s *store) allFeeders() map[string]feederConf {
	if s == nil {
		return map[string]feederConf{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]feederConf, len(s.feeders))
	for k, v := range s.feeders {
		out[k] = v
	}
	return out
}

// feeder returns the camera source configured for one printer.
func (s *store) feeder(printer string) (feederConf, bool) {
	if s == nil {
		return feederConf{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.feeders[printer]
	return c, ok
}

// printerOverrideOf returns the per-printer settings for one printer.
func (s *store) printerOverrideOf(printer string) (printerOverride, bool) {
	if s == nil {
		return printerOverride{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	o, ok := s.printers[printer]
	return o, ok
}

// setPrinterOverride merges per-printer settings and persists them.
func (s *store) setPrinterOverride(printer string, o printerOverride) error {
	if s == nil || s.dir == "" {
		return fmt.Errorf("failure-detector: no data directory granted")
	}
	if err := o.validate(); err != nil {
		return err
	}
	s.mu.Lock()
	cur := s.printers[printer]
	if o.IntervalSeconds != nil {
		cur.IntervalSeconds = o.IntervalSeconds
	}
	if o.Enabled != nil {
		cur.Enabled = o.Enabled
	}
	if o.PauseOnFailure != nil {
		cur.PauseOnFailure = o.PauseOnFailure
	}
	if o.AlertThreshold != nil {
		cur.AlertThreshold = o.AlertThreshold
	}
	if o.PauseThreshold != nil {
		cur.PauseThreshold = o.PauseThreshold
	}
	if cur.empty() {
		delete(s.printers, printer)
	} else {
		s.printers[printer] = cur
	}
	raw, err := json.Marshal(s.printers)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	// Written under the lock and atomically: two writes never land out of
	// order, and a crash never leaves a torn file that would drop every
	// printer back to the server-wide pause settings.
	err = writeFileAtomic(filepath.Join(s.dir, printerFile), raw)
	s.mu.Unlock()
	return err
}

// writeFileAtomic replaces path with data through a temporary file and a
// rename, so a reader never sees half a file.
func writeFileAtomic(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// record appends one scored frame to the history and saves its JPEG. The
// frame file is named so the names sort by time.
func (s *store) record(e historyEntry, jpeg []byte) {
	if s.dir == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	// A frame photo is kept only up to maxFramePhoto: the history is for
	// looking back, and the photos of every printer share the disk.
	if len(jpeg) > maxFramePhoto {
		jpeg = nil
	}
	if len(jpeg) > 0 {
		s.seq++
		name := fmt.Sprintf("%06d_%d_%s.jpg", s.seq, e.Taken.UnixNano(), sanitize(e.Printer))
		_ = os.MkdirAll(filepath.Join(s.dir, framesDir), 0o700)
		if os.WriteFile(filepath.Join(s.dir, framesDir, name), jpeg, 0o600) == nil {
			e.Frame = framesDir + "/" + name
		}
	}

	s.history = append(s.history, e)
	s.trimHistoryLocked()
	s.pruneFramesLocked()
	// Rewrite the JSONL whole; the file is small and this keeps it parseable.
	var b strings.Builder
	for _, h := range s.history {
		raw, err := json.Marshal(h)
		if err != nil {
			continue
		}
		b.Write(raw)
		b.WriteByte('\n')
	}
	_ = writeFileAtomic(filepath.Join(s.dir, historyFile), []byte(b.String()))
}

// frameSeq extracts the sequence number from a frame name
// ("frames/000123_1794..._printer.jpg" -> 123), or 0.
func frameSeq(frame string) int64 {
	base := strings.TrimPrefix(frame, framesDir+"/")
	if i := strings.IndexByte(base, '_'); i > 0 {
		if n, err := strconv.ParseInt(base[:i], 10, 64); err == nil {
			return n
		}
	}
	return 0
}

// frameNano extracts the unix-nano timestamp from a frame name, or 0. Frame
// names are "<seq>_<nano>_<printer>.jpg"; the seq restarts after a module
// restart, so time order must come from the nano field, not the name.
func frameNano(name string) int64 {
	parts := strings.SplitN(name, "_", 3)
	if len(parts) == 3 {
		if n, err := strconv.ParseInt(parts[1], 10, 64); err == nil {
			return n
		}
	}
	return 0
}

// trimHistoryLocked keeps the last maxHistoryLen entries of each printer, so
// one busy printer never pushes another's history out, and at most
// maxHistoryTotal in all. s.mu is held.
func (s *store) trimHistoryLocked() {
	seen := map[string]int{}
	keep := make([]bool, len(s.history))
	kept := 0
	for i := len(s.history) - 1; i >= 0 && kept < maxHistoryTotal; i-- {
		p := s.history[i].Printer
		if seen[p] < maxHistoryLen {
			seen[p]++
			keep[i] = true
			kept++
		}
	}
	out := s.history[:0]
	for i, h := range s.history {
		if keep[i] {
			out = append(out, h)
		}
	}
	s.history = out
}

// pruneFramesLocked deletes the frame files no kept history entry names, and
// keeps at most maxFrames per printer among those. s.mu is held.
func (s *store) pruneFramesLocked() {
	named := map[string]bool{}
	for _, h := range s.history {
		if h.Frame != "" {
			named[filepath.Base(h.Frame)] = true
		}
	}
	dir := filepath.Join(s.dir, framesDir)
	if entries, err := os.ReadDir(dir); err == nil {
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".jpg") && !named[e.Name()] {
				_ = os.Remove(filepath.Join(dir, e.Name()))
			}
		}
	}
}

// listHistory returns the newest entries first, optionally narrowed to one
// printer.
func (s *store) listHistory(printer string) []historyEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []historyEntry
	for i := len(s.history) - 1; i >= 0; i-- {
		e := s.history[i]
		if printer == "" || e.Printer == printer {
			out = append(out, e)
		}
	}
	return out
}

// framePath resolves a frame name from the URL to a file inside the frames
// directory, refusing anything that escapes it.
func (s *store) framePath(name string) (string, error) {
	if s.dir == "" || !frameNameOK.MatchString(name) || strings.Contains(name, "..") {
		return "", fmt.Errorf("bad frame name")
	}
	p := filepath.Join(s.dir, framesDir, name)
	if filepath.Dir(p) != filepath.Join(s.dir, framesDir) {
		return "", fmt.Errorf("bad frame name")
	}
	return p, nil
}

func sanitize(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			return r
		default:
			return '_'
		}
	}, s)
}

// frameOwner answers the printer whose history entry holds the saved frame
// name, so the frame route can ask whether its caller may see that printer.
// A frame no entry holds any more answers false.
func (s *store) frameOwner(name string) (printer, camera string, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	want := framesDir + "/" + name
	for _, e := range s.history {
		if e.Frame == want {
			return e.Printer, e.Camera, true
		}
	}
	return "", "", false
}
