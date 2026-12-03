package main

import (
	"os"
	"strings"
	"testing"

	"github.com/prusa3d/prusa-connect/sdk/manifest"
	"github.com/prusa3d/prusa-connect/sdk/routesapi"
	"gopkg.in/yaml.v3"
)

// TestManifestParses runs the host's own manifest parser over module.yaml, so
// a manifest the host would refuse fails the build instead of at install.
func TestManifestParses(t *testing.T) {
	raw, err := os.ReadFile("module.yaml")
	if err != nil {
		t.Fatal(err)
	}
	m, err := manifest.Parse("module.yaml", raw, yaml.Unmarshal)
	if err != nil {
		t.Fatalf("module.yaml: %v", err)
	}
	if m.Name != name {
		t.Errorf("manifest name %q, binary name %q", m.Name, name)
	}
	if m.Version != string(release) {
		t.Errorf("manifest version %q, binary version %q", m.Version, release)
	}
	if len(m.Summary) > 500 {
		t.Errorf("summary is %d characters, the marketplace allows at most 500", len(m.Summary))
	}
	declared := map[string]manifest.Option{}
	for _, opt := range m.Options {
		declared[opt.Key] = opt
	}
	for _, e := range m.Egress {
		if e.Option != "" {
			if _, ok := declared[e.Option]; !ok {
				t.Errorf("egress option %q is not a declared option", e.Option)
			}
		}
		t.Logf("egress: %s", e.Line())
	}
	// The model hosts must be readable in the defaults: each built-in model
	// URL must be visible in module.yaml.
	for model, b := range builtinModels {
		for _, u := range []string{b.url, b.prototypesURL} {
			if u != "" && !strings.Contains(string(raw), u) {
				t.Errorf("the %s URL %s is not shown in module.yaml", model, u)
			}
		}
	}
	if got := declared["model_url"].Default; got != builtinModels["obico"].url {
		t.Errorf("model_url default %q, want the Obico model", got)
	}
	// Frame capture must not depend on operate: no camera type (which would
	// need camera.accept, and so operate), no camera section.
	if len(m.CameraTypes) != 0 {
		t.Errorf("camera_types %+v, want none", m.CameraTypes)
	}
	if m.UI == nil {
		t.Fatal("no ui block")
	}
	if s := m.UI.Contributes.Sections[manifest.SlotCameraSection]; len(s) != 0 {
		t.Errorf("camera_section %+v, want none", s)
	}
	if s := m.UI.Contributes.Sections[manifest.SlotDeviceTab]; len(s) != 1 || s[0].ID != "spaghetti" {
		t.Errorf("device_tab %+v", s)
	}
	if len(m.UI.Contributes.Pages) != 2 {
		t.Errorf("pages %+v, want guide and operator-permission", m.UI.Contributes.Pages)
	}
}

// TestOpenAPIParses runs the host's fragment parser over openapi.json.
func TestOpenAPIParses(t *testing.T) {
	raw, err := os.ReadFile("openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := routesapi.ParseFragment(raw); err != nil {
		t.Fatalf("openapi.json: %v", err)
	}
	if strings.Contains(string(raw), "/feeders") {
		t.Error("openapi.json still describes the retired /feeders routes")
	}
}
