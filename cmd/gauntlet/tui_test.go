package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadTUIConfigMissingFileDegrades(t *testing.T) {
	var stderr bytes.Buffer
	cfg, ok := loadTUIConfig(filepath.Join(t.TempDir(), "absent.yaml"), true, &stderr)
	if ok {
		t.Fatal("loadTUIConfig with a missing file returned ok=true, want false")
	}
	if cfg == nil {
		t.Fatal("loadTUIConfig returned a nil config on failure, want an empty config")
	}
	if !strings.Contains(stderr.String(), "config:") {
		t.Fatalf("stderr = %q, want a config warning", stderr.String())
	}
}

func TestLoadTUIConfigValidFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gauntlet.yaml")
	body := "schema: 1\nprofiles:\n  - name: p1\n    agent: opencode\n    command: \"true {{prompt_file}} {{workdir}}\"\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, ok := loadTUIConfig(path, true, &bytes.Buffer{})
	if !ok {
		t.Fatal("loadTUIConfig with a valid file returned ok=false, want true")
	}
	if len(cfg.Profiles) != 1 || cfg.Profiles[0].Name != "p1" {
		t.Fatalf("profiles = %+v, want one profile named p1", cfg.Profiles)
	}
}
