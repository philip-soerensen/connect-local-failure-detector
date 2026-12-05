package main

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/prusa3d/prusa-connect/sdk/accessapi"
)

// TestPauseOncePerPrintAndAgainAfterResume: crossing the pause threshold asks
// for one pause per print, whether or not the printer takes it; only a pause
// the printer took shows as paused by the module; and after a person resumes
// the print, a failure that persists pauses it again.
func TestPauseOncePerPrintAndAgainAfterResume(t *testing.T) {
	a := newApp()
	cfg := defaultConfig()
	cfg.PauseOnFailure = true
	a.settings.held.Store(cfg)

	if _, pause := a.update("p", "cam", 0.9, 1); !pause {
		t.Fatal("the first failing frame asked for no pause")
	}
	if _, pause := a.update("p", "cam", 0.9, 1); pause {
		t.Fatal("a pause was asked for again in the same print")
	}
	if a.states["p"].paused {
		t.Fatal("a pause nobody confirmed shows as paused by the module")
	}
	a.setPaused("p", true)       // the printer took it
	a.noteDeviceState("p", true) // read before the pause took effect
	if !a.states["p"].pauseTried || !a.states["p"].paused {
		t.Fatal("a PRINTING read just after the pause was taken for a resume")
	}
	a.noteDeviceState("p", false) // PAUSED
	if !a.states["p"].pauseTried || !a.states["p"].paused {
		t.Fatal("a paused printer lost the pause state its resume is told by")
	}
	a.noteDeviceState("p", true) // a person resumed it
	if a.states["p"].paused || a.states["p"].smoothed != 0 {
		t.Fatalf("a resume left %+v", *a.states["p"])
	}
	_, first := a.update("p", "cam", 0.9, 1)  // 0.4*0.9 = 0.36 < 0.4
	_, second := a.update("p", "cam", 0.9, 1) // 0.36*0.6 + 0.36 = 0.576
	if first || !second {
		t.Fatalf("after a resume: pauses %v then %v, want false then true", first, second)
	}
}

// TestStatusHidesScoresOfHiddenCameras: a print's scores are shown only to a
// caller who may observe every camera they were made from.
func TestStatusHidesScoresOfHiddenCameras(t *testing.T) {
	a := newApp()
	a.settings.held.Store(defaultConfig())
	a.store = newStore(t.TempDir())
	a.update("p1", "c9", 0.3, 1)
	a.access = accessapi.NewClient(&grantAccess{grants: map[string]bool{"user:ada observe p1": true}})
	h := a.routes(nil)
	rec := getAs(t, h, "/status?printer=p1", "user:ada")
	var st struct {
		Printers map[string]map[string]any `json:"printers"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("/status: %d %s", rec.Code, rec.Body.String())
	}
	if st.Printers["p1"]["frames_hidden"] != true || strings.Contains(rec.Body.String(), "smoothed") {
		t.Fatalf("scores of a hidden camera shown: %s", rec.Body.String())
	}
	a.access = accessapi.NewClient(&grantAccess{grants: map[string]bool{"user:ada observe p1": true, "user:ada observe c9": true}})
	h = a.routes(nil)
	if rec := getAs(t, h, "/status?printer=p1", "user:ada"); !strings.Contains(rec.Body.String(), "smoothed") {
		t.Fatalf("scores hidden from a caller who may see the camera: %s", rec.Body.String())
	}
}

// TestModelDigestIsNormalised: a pinned digest is read in any case, and one
// that is not 64 hex digits is refused at configure.
func TestModelDigestIsNormalised(t *testing.T) {
	a := newApp()
	held := defaultConfig()
	held.ModelURL = "https://example.invalid/m.onnx"
	held.ModelSHA256 = " " + strings.Repeat("AB", 32) + " "
	if err := a.configure(t.Context(), held, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if got := a.settings.load().ModelSHA256; got != strings.Repeat("ab", 32) {
		t.Fatalf("model_sha256 kept as %q", got)
	}
	held.ModelSHA256 = "SHA256:" + strings.Repeat("CD", 32)
	if err := a.configure(t.Context(), held, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if got := a.settings.load().ModelSHA256; got != strings.Repeat("cd", 32) {
		t.Fatalf("a prefixed digest kept as %q", got)
	}
	// A digest that could never match still lets the module start; the
	// download refuses it without fetching anything.
	held.ModelSHA256 = "abc"
	if err := a.configure(t.Context(), held, t.TempDir()); err != nil {
		t.Fatalf("a malformed digest stopped the module: %v", err)
	}
	if err := downloadVerified(t.Context(), "https://example.invalid/m.onnx", filepath.Join(t.TempDir(), "m"), "abc"); err == nil || !strings.Contains(err.Error(), "64 hexadecimal") {
		t.Fatalf("a malformed digest was fetched with: %v", err)
	}
}

// TestRefusedPauseIsNotResent: a pause the printer refused leaves it
// printing, which is not a resume: no second pause in the print, and the
// smoothing is kept.
func TestRefusedPauseIsNotResent(t *testing.T) {
	a := newApp()
	cfg := defaultConfig()
	cfg.PauseOnFailure = true
	a.settings.held.Store(cfg)
	pauses := 0
	for i := 0; i < 12; i++ {
		if _, pause := a.update("p", "cam", 0.9, 1); pause {
			pauses++ // refused: setPaused is not called
		}
		a.noteDeviceState("p", true) // still PRINTING
	}
	if pauses != 1 {
		t.Fatalf("%d pauses sent for one refused pause, want 1", pauses)
	}
	if s := a.states["p"].smoothed; s < 0.85 {
		t.Fatalf("the smoothing was wiped by a refused pause: %v", s)
	}
}

// TestQuickResumeIsSeen: a resume between two snapshots, so no read saw the
// printer paused, is still a resume once resumeGrace has passed.
func TestQuickResumeIsSeen(t *testing.T) {
	a := newApp()
	cfg := defaultConfig()
	cfg.PauseOnFailure = true
	a.settings.held.Store(cfg)
	a.update("p", "cam", 0.9, 1)
	a.setPaused("p", true)
	a.noteDeviceState("p", true)
	if !a.states["p"].paused {
		t.Fatal("a PRINTING read right after the pause was taken for a resume")
	}
	a.states["p"].pausedAt = a.states["p"].pausedAt.Add(-resumeGrace)
	a.noteDeviceState("p", true)
	if a.states["p"].paused || a.states["p"].pauseTried {
		t.Fatal("a printer printing long after the pause still shows paused by the module")
	}
}
