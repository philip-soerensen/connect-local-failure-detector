package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path"
	"strings"
	"testing"
	"time"

	"github.com/prusa3d/prusa-connect/sdk/accessapi"
	"github.com/prusa3d/prusa-connect/sdk/routesapi"
	"github.com/prusa3d/prusa-connect/sdk/wirerpc"
)

// TestReadRoutesRefuseWithoutAccess: a read route answers nothing about a
// printer unless access.check says its caller may observe it. With no access
// client (or an error from it) every answer is a no, so a frame, a score or a
// setting of one printer never reaches a caller who may not see it.
func TestReadRoutesRefuseWithoutAccess(t *testing.T) {
	a := newApp()
	a.store = newStore(t.TempDir())
	a.store.record(historyEntry{Taken: time.Now(), Printer: "p1", Camera: "cam"}, []byte{0xFF, 0xD8, 0xFF, 0xD9})
	entries := a.store.listHistory("p1")
	if len(entries) != 1 || entries[0].Frame == "" {
		t.Fatalf("the test frame was not recorded: %+v", entries)
	}
	frame := path.Base(entries[0].Frame)
	h := a.routes(nil) // no wire: no access client

	cases := []struct {
		path string
		want int
		leak string
	}{
		{"/history", http.StatusOK, "p1"},
		{"/history?printer=p1", http.StatusForbidden, "p1\""},
		{"/frames/" + frame, http.StatusNotFound, ""},
		{"/status?printer=p1", http.StatusForbidden, ""},
		{"/status", http.StatusOK, "p1"},
		{"/printer-settings?printer=p1", http.StatusForbidden, ""},
		{"/rtsp-sources", http.StatusOK, "p1"},
		{"/rtsp-sources/p1", http.StatusNotFound, ""},
	}
	for _, c := range cases {
		rec := getAs(t, h, c.path, "user:ada")
		if rec.Code != c.want {
			t.Fatalf("GET %s = %d, want %d (%s)", c.path, rec.Code, c.want, rec.Body.String())
		}
		if c.leak != "" && rec.Code == http.StatusOK && strings.Contains(rec.Body.String(), c.leak) {
			t.Fatalf("GET %s leaked %q: %s", c.path, c.leak, rec.Body.String())
		}
	}
}

// TestRoutesRefuseAnEmptyPrincipal: a request that names no caller is
// refused by every route but /healthz, even when access.check would allow
// anything, and access.check is never asked about it.
func TestRoutesRefuseAnEmptyPrincipal(t *testing.T) {
	a := newApp()
	a.settings.held.Store(defaultConfig())
	a.store = newStore(t.TempDir())
	g := &grantAccess{grants: map[string]bool{" observe p1": true, " operate p1": true}}
	a.access = accessapi.NewClient(g)
	h := a.routes(nil)
	for _, target := range []string{"/history", "/status", "/settings", "/settings?printer=p1", "/printer-settings?printer=p1",
		"/config", "/rtsp-sources", "/rtsp-sources/p1", "/frames/x.jpg"} {
		if rec := getAs(t, h, target, ""); rec.Code != http.StatusForbidden {
			t.Errorf("GET %s with no principal = %d, want 403", target, rec.Code)
		}
	}
	for _, target := range []string{"/settings", "/printer-settings", "/rtsp-sources/p1"} {
		if rec := postAs(t, h, target, "", `{"printer":"p1"}`); rec.Code != http.StatusForbidden {
			t.Errorf("POST %s with no principal = %d, want 403", target, rec.Code)
		}
	}
	if len(g.asked) != 0 {
		t.Fatalf("access.check was asked about an empty principal: %+v", g.asked)
	}
	if rec := getAs(t, h, "/healthz", ""); rec.Code != http.StatusOK || rec.Body.String() != "ok\n" {
		t.Fatalf("/healthz = %d %q", rec.Code, rec.Body.String())
	}
}

// grantAccess answers access.check from a fixed set of grants, keyed
// "subject action object".
type grantAccess struct {
	grants map[string]bool
	asked  []accessapi.CheckParams
}

func (g *grantAccess) Call(_ context.Context, method wirerpc.Method, params any) (json.RawMessage, error) {
	if method != accessapi.MethodCheck {
		return nil, fmt.Errorf("unexpected method %q", method)
	}
	c, ok := params.(accessapi.CheckParams)
	if !ok {
		return nil, fmt.Errorf("unexpected params %T", params)
	}
	g.asked = append(g.asked, c)
	return json.Marshal(accessapi.Decision{Allowed: g.grants[c.Subject+" "+c.Action+" "+c.ObjectID]})
}

func postAs(t *testing.T, h http.Handler, path, principal, body string) *httptest.ResponseRecorder {
	t.Helper()
	r, err := routesapi.Request{Method: "POST", Path: path, Principal: principal, Body: []byte(body)}.HTTP(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec
}

// TestSettingsArePerPrinter: detection and pausing set at run time apply to
// one printer alone and need operate on it; nothing at run time changes what
// every printer gets (that is the extension's options); a request with no
// principal is refused without asking.
func TestSettingsArePerPrinter(t *testing.T) {
	a := newApp()
	a.base.Store(defaultConfig())
	a.settings.held.Store(defaultConfig())
	a.store = newStore(t.TempDir())
	g := &grantAccess{grants: map[string]bool{"user:ada operate p1": true, "user:ada observe p1": true}}
	a.access = accessapi.NewClient(g)
	h := a.routes(nil)

	rec := postAs(t, h, "/settings", "user:ada", `{"printer":"p1","pause_on_failure":true,"pause_threshold":0.3,"enabled":false}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("own printer refused: %d %s", rec.Code, rec.Body.String())
	}
	p1, p2 := a.cfgFor("p1"), a.cfgFor("p2")
	if !p1.PauseOnFailure || p1.PauseThreshold != 0.3 || p1.Enabled {
		t.Fatalf("p1 settings not applied: %+v", p1)
	}
	if p2.PauseOnFailure || p2.PauseThreshold != defaultConfig().PauseThreshold || !p2.Enabled {
		t.Fatalf("p1's settings leaked to p2: %+v", p2)
	}
	if g := a.settings.load(); g.PauseOnFailure || !g.Enabled {
		t.Fatalf("p1's settings changed the server-wide ones: %+v", g)
	}

	// No run-time request changes what every printer gets: not without a
	// printer, and not a server-wide field with one, whoever asks.
	for _, body := range []string{
		`{"pause_on_failure":true,"pause_threshold":0.01,"alert_threshold":0.01}`,
		`{"enabled":false}`,
		`{"printer":"p1","model":"printguard"}`,
		`{"printer":"p1","min_interval_seconds":2000000000}`,
		`{"printer":"p1","tile_size_px":16}`,
	} {
		for _, who := range []string{"user:ada", "user:mallory"} {
			if rec := postAs(t, h, "/settings", who, body); rec.Code == http.StatusOK {
				t.Errorf("%s changed server-wide settings with %s", who, body)
			}
		}
	}
	if g := a.settings.load(); g != defaultConfig() {
		t.Fatalf("server-wide settings changed: %+v", g)
	}
	if c := a.cfgFor("p2"); c.PauseOnFailure || c.PauseThreshold != defaultConfig().PauseThreshold || !c.Enabled {
		t.Fatalf("p2 changed: %+v", c)
	}

	// A printer the caller may not operate is refused, also when the body
	// only asks for that printer's settings back (no read leak).
	for _, body := range []string{`{"printer":"p2","pause_on_failure":true}`, `{"printer":"p2"}`} {
		if rec := postAs(t, h, "/settings", "user:ada", body); rec.Code != http.StatusForbidden {
			t.Fatalf("other printer %s: %d", body, rec.Code)
		}
	}
	if rec := postAs(t, h, "/printer-settings", "user:ada", `{"printer":"p2","enabled":false}`); rec.Code != http.StatusForbidden {
		t.Fatalf("other printer via /printer-settings: %d", rec.Code)
	}
	if rec := postAs(t, h, "/printer-settings", "user:ada", `{"printer":"p1","interval_seconds":2000000000}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("an absurd interval was accepted: %d", rec.Code)
	}
	// A printer may not be checked more often than the server-wide default
	// (30 s), so it cannot take the shared detector from the others.
	if rec := postAs(t, h, "/printer-settings", "user:ada", `{"printer":"p1","interval_seconds":10}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("an interval under the server-wide default was accepted: %d", rec.Code)
	}
	if rec := postAs(t, h, "/printer-settings", "user:ada", `{"printer":"p1","interval_seconds":60}`); rec.Code != http.StatusOK {
		t.Fatalf("a longer interval was refused: %d %s", rec.Code, rec.Body.String())
	}
	// A request with no principal is refused without asking access.check,
	// which would read the empty subject as the instance itself.
	before := len(g.asked)
	if rec := postAs(t, h, "/settings", "", `{"printer":"p1","enabled":true}`); rec.Code != http.StatusForbidden {
		t.Fatalf("empty principal: %d", rec.Code)
	}
	if len(g.asked) != before {
		t.Fatal("an empty principal was asked about")
	}
	// The server-wide master switch (an option) wins over a printer's own.
	off := defaultConfig()
	off.Enabled = false
	a.settings.held.Store(off)
	if err := a.store.setPrinterOverride("p2", printerOverride{Enabled: boolPtr(true)}); err != nil {
		t.Fatal(err)
	}
	if a.cfgFor("p2").Enabled {
		t.Fatal("a printer turned detection on while it is off server-wide")
	}
}

func boolPtr(b bool) *bool { return &b }

// getAs runs one GET as principal.
func getAs(t *testing.T, h http.Handler, target, principal string) *httptest.ResponseRecorder {
	t.Helper()
	p, q, _ := strings.Cut(target, "?")
	r, err := routesapi.Request{Method: "GET", Path: p, Query: q, Principal: principal}.HTTP(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec
}

// TestReadRoutesShowOnlyObservedPrinters: a caller who may observe printer
// p1 only sees nothing of p2 on any read route.
func TestReadRoutesShowOnlyObservedPrinters(t *testing.T) {
	a := newApp()
	a.settings.held.Store(defaultConfig())
	a.store = newStore(t.TempDir())
	a.store.record(historyEntry{Taken: time.Now(), Printer: "p2", Camera: "c2"}, []byte{0xFF, 0xD8, 2})
	// p1's frames: one of a camera ada may observe, one of its RTSP source,
	// and one of a camera whose grant ada lost (cameras are devices of
	// their own).
	a.store.record(historyEntry{Taken: time.Now(), Printer: "p1", Camera: "c3", SnapshotPath: "/snapshots/c3.jpg"}, []byte{0xFF, 0xD8, 3})
	a.store.record(historyEntry{Taken: time.Now(), Printer: "p1", Camera: rtspCamera}, []byte{0xFF, 0xD8, 4})
	a.store.record(historyEntry{Taken: time.Now(), Printer: "p1", Camera: "c1", SnapshotPath: "/snapshots/c1.jpg"}, []byte{0xFF, 0xD8, 1})
	a.mu.Lock()
	a.states["p1"], a.states["p2"] = &printerState{frames: 1}, &printerState{frames: 1}
	a.mu.Unlock()
	a.access = accessapi.NewClient(&grantAccess{grants: map[string]bool{"user:ada observe p1": true, "user:ada observe c1": true}})
	h := a.routes(nil)

	for _, target := range []string{"/history", "/status", "/rtsp-sources"} {
		rec := getAs(t, h, target, "user:ada")
		if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "p2") {
			t.Errorf("GET %s leaks p2: %d %s", target, rec.Code, rec.Body.String())
		}
	}
	rec := getAs(t, h, "/history", "user:ada")
	var hist struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &hist); err != nil || len(hist.Items) != 2 {
		t.Fatalf("GET /history = %s (%v), want p1's c1 and RTSP frames", rec.Body.String(), err)
	}
	if strings.Contains(rec.Body.String(), "c3") || strings.Contains(rec.Body.String(), "/snapshots/") {
		t.Errorf("GET /history shows a camera the caller may not see, or a snapshot path: %s", rec.Body.String())
	}
	for _, target := range []string{"/history?printer=p2", "/status?printer=p2", "/settings?printer=p2", "/printer-settings?printer=p2"} {
		if rec := getAs(t, h, target, "user:ada"); rec.Code != http.StatusForbidden {
			t.Errorf("GET %s = %d, want 403", target, rec.Code)
		}
	}
	p2frame := path.Base(a.store.listHistory("p2")[0].Frame)
	if rec := getAs(t, h, "/frames/"+p2frame, "user:ada"); rec.Code != http.StatusNotFound {
		t.Errorf("p2's frame = %d, want 404", rec.Code)
	}
	for _, e := range a.store.listHistory("p1") {
		rec := getAs(t, h, "/frames/"+path.Base(e.Frame), "user:ada")
		want := http.StatusOK
		if e.Camera == "c3" {
			want = http.StatusNotFound
		}
		if rec.Code != want {
			t.Errorf("p1's frame of camera %s = %d, want %d", e.Camera, rec.Code, want)
		}
		if rec.Code == http.StatusOK && (rec.Header().Get("X-Content-Type-Options") != "nosniff" || rec.Header().Get("Content-Type") != "image/jpeg") {
			t.Errorf("a frame is served without nosniff or as %q", rec.Header().Get("Content-Type"))
		}
	}
}

// TestModelFailureWaits: a model that failed to load is not tried again for
// modelRetry, and other model settings drop what failed.
func TestModelFailureWaits(t *testing.T) {
	a := newApp() // no data directory: every load fails
	cfg := defaultConfig()
	if _, err := a.getDetector(context.Background(), cfg); err == nil {
		t.Fatal("a model loaded without a data directory")
	}
	first := a.detFailed
	if first.IsZero() {
		t.Fatal("the failure was not remembered")
	}
	if _, err := a.getDetector(context.Background(), cfg); err == nil || a.detFailed != first {
		t.Fatal("the load was tried again at once")
	}
	other := cfg
	other.Model = "printguard"
	other.resolve()
	if _, err := a.getDetector(context.Background(), other); err == nil || a.detFailed == first {
		t.Fatal("other model settings did not try again")
	}
}
