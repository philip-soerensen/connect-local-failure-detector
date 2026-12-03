package main

import (
	"net/http"
	"net/http/httptest"
	"path"
	"strings"
	"testing"
	"time"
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
		{"/rtsp-sources", http.StatusOK, ""},
	}
	for _, c := range cases {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", c.path, nil))
		if rec.Code != c.want {
			t.Fatalf("GET %s = %d, want %d (%s)", c.path, rec.Code, c.want, rec.Body.String())
		}
		if c.leak != "" && rec.Code == http.StatusOK && strings.Contains(rec.Body.String(), c.leak) {
			t.Fatalf("GET %s leaked %q: %s", c.path, c.leak, rec.Body.String())
		}
	}
}
