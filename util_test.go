package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestModelURLsHTTPSOnly: the model files are fetched over HTTPS only, and
// a configuration naming another scheme is refused.
func TestModelURLsHTTPSOnly(t *testing.T) {
	for _, u := range []string{"http://www.obico.io/m.onnx", "ftp://x/m.onnx", "file:///etc/passwd", "https://"} {
		if isHTTPS(u) {
			t.Errorf("%q counted as https", u)
		}
		if _, err := newGet(context.Background(), u); err == nil {
			t.Errorf("newGet fetched %q", u)
		}
	}
	if !isHTTPS(builtinModels["obico"].url) || !isHTTPS(builtinModels["printguard"].url) || !isHTTPS(builtinModels["printguard"].prototypesURL) {
		t.Fatal("a built-in model URL is not https")
	}
	a := newApp()
	held := defaultConfig()
	held.ModelURL = "http://www.obico.io/static_pub/ml-models/model-weights-5a6b1be1fa.onnx"
	if err := a.configure(context.Background(), held, t.TempDir()); err == nil {
		t.Fatal("configure accepted an http:// model_url")
	}
}

// TestModelDownloadRules: no download without a sha256, only port 443, and a
// redirect only to the declared GitHub hosts.
func TestModelDownloadRules(t *testing.T) {
	if err := downloadVerified(context.Background(), "https://www.obico.io/x.onnx", filepath.Join(t.TempDir(), "m"), ""); err == nil {
		t.Fatal("a download without a sha256 was started")
	}
	for _, u := range []string{"https://www.obico.io:8443/m.onnx", "https://user:pw@www.obico.io/m.onnx"} {
		if isHTTPS(u) {
			t.Errorf("%s accepted", u)
		}
	}
	if !isHTTPS("https://www.obico.io:443/m.onnx") {
		t.Error("port 443 refused")
	}
	if got := safeURL("https://u:secret@host.example/m.onnx?sig=secret"); strings.Contains(got, "secret") {
		t.Errorf("safeURL = %q", got)
	}
	if !redirectHosts["release-assets.githubusercontent.com"] || redirectHosts["evil.example"] {
		t.Fatal("redirect hosts are wrong")
	}
	for _, h := range []string{"github.com", "release-assets.githubusercontent.com", "objects.githubusercontent.com"} {
		raw, _ := os.ReadFile("module.yaml")
		if !strings.Contains(string(raw), "host: "+h) {
			t.Errorf("redirect host %s is not declared under egress in module.yaml", h)
		}
	}
}
