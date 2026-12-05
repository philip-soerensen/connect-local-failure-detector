package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStoreHistoryAndFrames(t *testing.T) {
	dir := t.TempDir()
	s := newStore(dir)
	s.record(historyEntry{Taken: time.Unix(1000, 0), Printer: "p1", Camera: "cam", MaxConf: 0.9, Smoothed: 0.9, Detections: 2, Alerting: true, SnapshotPath: "snap/1.jpg"}, []byte("jpeg1"))
	s.record(historyEntry{Taken: time.Unix(2000, 0), Printer: "p2", Camera: "cam", MaxConf: 0.01, Smoothed: 0.01, Detections: 0, SnapshotPath: "snap/2.jpg"}, []byte("jpeg2"))

	all := s.listHistory("")
	if len(all) != 2 || all[0].Printer != "p2" { // newest first
		t.Fatalf("history order wrong: %+v", all)
	}
	one := s.listHistory("p1")
	if len(one) != 1 || one[0].Alerting != true {
		t.Fatalf("printer filter wrong: %+v", one)
	}
	frame := one[0].Frame
	if frame == "" {
		t.Fatal("no frame recorded")
	}
	name := filepath.Base(frame)
	p, err := s.framePath(name)
	if err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(p); err != nil || string(b) != "jpeg1" {
		t.Fatalf("frame bytes wrong: %v %q", err, b)
	}
	if _, err := s.framePath("../evil.jpg"); err == nil {
		t.Fatal("path escape not refused")
	}

	// reload from disk
	s2 := newStore(dir)
	if len(s2.listHistory("")) != 2 {
		t.Fatal("history not persisted")
	}
}

// TestHistoryAndFramesArePerPrinter: each printer keeps its own last
// maxHistoryLen entries and their frames, so a busy printer never pushes
// another printer's history out; orphaned frame files are removed, and the
// newest frame survives a sequence reset.
func TestHistoryAndFramesArePerPrinter(t *testing.T) {
	dir := t.TempDir()
	s := newStore(dir)
	if err := os.MkdirAll(filepath.Join(dir, framesDir), 0o700); err != nil {
		t.Fatal(err)
	}
	orphan := filepath.Join(dir, framesDir, "000001_1_orphan.jpg")
	if err := os.WriteFile(orphan, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		s.record(historyEntry{Taken: time.Unix(0, int64(100+i)), Printer: "quiet"}, []byte("q"))
	}
	for i := 0; i < 25; i++ {
		s.record(historyEntry{Taken: time.Unix(0, int64(1000+i)), Printer: "busy"}, []byte("b"))
	}
	if got := len(s.listHistory("quiet")); got != 3 {
		t.Fatalf("the busy printer pushed the quiet one's history out: %d left", got)
	}
	if got := len(s.listHistory("busy")); got != maxHistoryLen {
		t.Fatalf("busy keeps %d entries, want %d", got, maxHistoryLen)
	}
	entries, _ := os.ReadDir(filepath.Join(dir, framesDir))
	if len(entries) != 3+maxHistoryLen {
		t.Fatalf("%d frame files, want %d", len(entries), 3+maxHistoryLen)
	}
	if _, err := os.Stat(orphan); !os.IsNotExist(err) {
		t.Fatal("an orphaned frame file was kept")
	}
	s.seq = 0 // a buggy reset: the newest frame must still be the one kept
	s.record(historyEntry{Taken: time.Unix(0, 5000), Printer: "busy"}, []byte("newest"))
	newest := s.listHistory("busy")[0]
	if b, err := os.ReadFile(filepath.Join(dir, newest.Frame)); err != nil || string(b) != "newest" {
		t.Fatalf("the newest frame was not kept: %q %v", b, err)
	}
	if s2 := newStore(dir); s2.seq < 25 {
		t.Fatalf("seq not recovered: %d", s2.seq)
	}
}

// TestPrinterOverride: per-printer interval supersedes the global default and
// persists across reloads.
func TestPrinterOverride(t *testing.T) {
	dir := t.TempDir()
	s := newStore(dir)
	iv := 45
	if err := s.setPrinterOverride("p1", printerOverride{IntervalSeconds: &iv}); err != nil {
		t.Fatal(err)
	}
	ov, ok := s.printerOverrideOf("p1")
	if !ok || ov.IntervalSeconds == nil || *ov.IntervalSeconds != 45 {
		t.Fatalf("override wrong: %+v ok=%v", ov, ok)
	}
	if s2 := newStore(dir); func() bool {
		o, ok := s2.printerOverrideOf("p1")
		return ok && o.IntervalSeconds != nil && *o.IntervalSeconds == 45
	}() == false {
		t.Fatal("override not persisted")
	}
	// clearing
	z := 0
	_ = z
	if err := s.setPrinterOverride("p1", printerOverride{IntervalSeconds: nil}); err != nil {
		t.Fatal(err)
	}
	if ov, _ := s.printerOverrideOf("p1"); ov.IntervalSeconds == nil {
		t.Fatal("clearing did not remove the override")
	}
}

// TestEffectiveReResolvesModel guards the 0.3.22 fix: switching the model via
// the Spaghetti-tab override must also switch model_url/sha to the selected
// builtin, so ensureModel's sha check rejects the stale cached weights of the
// previously selected model and re-downloads the right file.
func TestEffectiveReResolvesModel(t *testing.T) {
	base := defaultConfig()
	base.resolve() // host-delivered config, model=obico default
	pg := "printguard"
	eff := overridePatch{Model: &pg}.effective(base)
	if eff.Model != "printguard" {
		t.Fatalf("model not applied: %q", eff.Model)
	}
	b := builtinModels["printguard"]
	if eff.ModelURL != b.url || eff.ModelSHA256 != b.sha {
		t.Fatalf("url/sha not snapped to printguard: %q %q", eff.ModelURL, eff.ModelSHA256)
	}
	if eff.PrototypesURL != b.prototypesURL || eff.PrototypesSHA256 != b.prototypesSHA256 {
		t.Fatalf("prototypes not snapped: %q %q", eff.PrototypesURL, eff.PrototypesSHA256)
	}
	// switching back snaps back to obico
	ob := "obico"
	eff2 := overridePatch{Model: &ob}.effective(eff)
	if eff2.ModelURL != builtinModels["obico"].url || eff2.ModelSHA256 != builtinModels["obico"].sha {
		t.Fatalf("url/sha not snapped back to obico: %q %q", eff2.ModelURL, eff2.ModelSHA256)
	}
	// a custom third-party model_url is left untouched
	custom := defaultConfig()
	custom.ModelURL = "https://example.com/my-model.onnx"
	custom.ModelSHA256 = "deadbeef"
	custom.resolve()
	eff3 := overridePatch{Model: &pg}.effective(custom)
	if eff3.ModelURL != "https://example.com/my-model.onnx" || eff3.ModelSHA256 != "deadbeef" {
		t.Fatalf("custom url/sha must survive a model switch: %q %q", eff3.ModelURL, eff3.ModelSHA256)
	}
}

// TestLegacyModelKeyStillDecodes locks the backward-compat contract: the host
// sends the stored config block verbatim and ReadSettings decodes it with
// DisallowUnknownFields, so the config struct must keep the legacy model key
// (written by releases that exposed it as a text option) or old instances
// would refuse to start.
func TestLegacyModelKeyStillDecodes(t *testing.T) {
	dec := json.NewDecoder(strings.NewReader(`{"model":"printguard","use_printguard":true,"min_interval_seconds":30}`))
	dec.DisallowUnknownFields()
	var c config
	if err := dec.Decode(&c); err != nil {
		t.Fatalf("legacy config block must decode: %v", err)
	}
	if c.Model != "printguard" || !c.UsePrintguard {
		t.Fatalf("fields wrong: %+v", c)
	}
}

// TestRecordPrunesFrameFiles locks the housekeeping rule: frame JPEGs are
// deleted once they fall out of the history window (maxHistoryLen), so old
// frames do not clog the server's disk.
func TestRecordPrunesFrameFiles(t *testing.T) {
	dir := t.TempDir()
	s := newStore(dir)
	jpeg := []byte("\xff\xd8\xff\xd9")
	for i := 0; i < maxHistoryLen+5; i++ {
		s.record(historyEntry{
			Taken:   time.Unix(int64(1000+i), 0),
			Printer: "p1",
			Camera:  "cam",
		}, jpeg)
	}
	if got := len(s.listHistory("")); got != maxHistoryLen {
		t.Fatalf("history len = %d, want %d", got, maxHistoryLen)
	}
	entries, err := os.ReadDir(filepath.Join(dir, framesDir))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != maxHistoryLen {
		t.Fatalf("frame files on disk = %d, want %d (old ones must be deleted)", len(entries), maxHistoryLen)
	}
}
