package task

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const validYAML = `
schema: 1
id: fix-empty-input
repo: https://github.com/example/small-repo
commit: 3f9c2b1e5d7a40c8b6e2f1a9d0c3b5e7f8a1d2c4
prompt: Fix issue #5: the parser crashes on empty input.
success:
  command: go test ./...
budgets:
  wall_time: 15m
`

func TestDecodeMinimalAppliesDefaults(t *testing.T) {
	got, err := Decode(strings.NewReader(validYAML))
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}

	if got.ID != "fix-empty-input" {
		t.Errorf("ID = %q", got.ID)
	}
	if got.Schema != Schema {
		t.Errorf("Schema = %d", got.Schema)
	}
	if got.Success.Command != "go test ./..." {
		t.Errorf("Success.Command = %q", got.Success.Command)
	}
	if got.Success.Timeout != DefaultTimeout {
		t.Errorf("Success.Timeout = %v, want %v", got.Success.Timeout, DefaultTimeout)
	}
	if got.Setup != nil {
		t.Errorf("Setup = %+v, want nil", got.Setup)
	}
	if got.Budgets.WallTime != 15*time.Minute {
		t.Errorf("WallTime = %v", got.Budgets.WallTime)
	}
	if got.Budgets.MaxCostUSD != nil || got.Budgets.MaxTokens != nil {
		t.Errorf("unset budgets must stay nil, got %v / %v", got.Budgets.MaxCostUSD, got.Budgets.MaxTokens)
	}
	if len(got.Protected) != len(DefaultProtected) {
		t.Errorf("Protected = %v, want defaults", got.Protected)
	}
	if got.AllowTestEdits {
		t.Error("AllowTestEdits = true by default")
	}
}

func TestDecodeFullSpec(t *testing.T) {
	src := `
schema: 1
id: fix-empty-input
repo: /home/me/repos/small-repo
commit: 3F9C2B1E5D7A40C8B6E2F1A9D0C3B5E7F8A1D2C4
prompt: Fix it.
setup:
  command: go mod download
  timeout: 120s
success:
  command: go test ./...
  timeout: 60s
protected:
  - internal/parser/testdata/**
allow_test_edits: true
budgets:
  wall_time: 15m
  max_cost_usd: 0.5
  max_tokens: 200000
tags: [go, bugfix]
`
	got, err := Decode(strings.NewReader(src))
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if got.Setup == nil || got.Setup.Timeout != 120*time.Second {
		t.Errorf("Setup = %+v", got.Setup)
	}
	if got.Success.Timeout != 60*time.Second {
		t.Errorf("Success.Timeout = %v", got.Success.Timeout)
	}
	if len(got.Protected) != 1 || got.Protected[0] != "internal/parser/testdata/**" {
		t.Errorf("Protected = %v, want the explicit list", got.Protected)
	}
	if !got.AllowTestEdits {
		t.Error("AllowTestEdits not honored")
	}
	if got.Commit != strings.ToLower(got.Commit) {
		t.Errorf("Commit not normalized: %q", got.Commit)
	}
	if got.Budgets.MaxCostUSD == nil || *got.Budgets.MaxCostUSD != 0.5 {
		t.Errorf("MaxCostUSD = %v", got.Budgets.MaxCostUSD)
	}
	if got.Budgets.MaxTokens == nil || *got.Budgets.MaxTokens != 200000 {
		t.Errorf("MaxTokens = %v", got.Budgets.MaxTokens)
	}
}

func TestDecodeRejects(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want string
	}{
		{"empty document", "", "empty document"},
		{"missing schema", strings.Replace(validYAML, "schema: 1", "", 1), "schema: must be 1"},
		{"wrong schema", strings.Replace(validYAML, "schema: 1", "schema: 2", 1), "schema: must be 1"},
		{"missing id", strings.Replace(validYAML, "id: fix-empty-input", "", 1), "id: required"},
		{"bad id", strings.Replace(validYAML, "id: fix-empty-input", "id: Fix_Empty", 1), "lowercase words"},
		{"missing repo", strings.Replace(validYAML, "repo: https://github.com/example/small-repo", "", 1), "repo: required"},
		{"bad scheme", strings.Replace(validYAML, "repo: https://github.com/example/small-repo", "repo: ftp://example/x", 1), "unsupported scheme"},
		{"short sha", strings.Replace(validYAML, "3f9c2b1e5d7a40c8b6e2f1a9d0c3b5e7f8a1d2c4", "3f9c2b1", 1), "full 40-character SHA"},
		{"branch instead of sha", strings.Replace(validYAML, "3f9c2b1e5d7a40c8b6e2f1a9d0c3b5e7f8a1d2c4", "main", 1), "full 40-character SHA"},
		{"blank prompt", strings.Replace(validYAML, "prompt: Fix issue #5: the parser crashes on empty input.", "prompt: \"   \"", 1), "prompt: required"},
		{"missing success", strings.Replace(validYAML, "success:\n  command: go test ./...", "", 1), "success: required"},
		{"blank success command", strings.Replace(validYAML, "command: go test ./...", "command: \"\"", 1), "success.command: required"},
		{"missing wall time", strings.Replace(validYAML, "budgets:\n  wall_time: 15m", "", 1), "budgets.wall_time: required"},
		{"negative wall time", strings.Replace(validYAML, "wall_time: 15m", "wall_time: -15m", 1), "budgets.wall_time"},
		{"zero cost budget", strings.Replace(validYAML, "wall_time: 15m", "wall_time: 15m\n  max_cost_usd: 0", 1), "budgets.max_cost_usd"},
		{"empty protected glob", validYAML + "protected: [\"\"]\n", "protected[0]: empty glob"},
		{"absolute protected glob", validYAML + "protected: [\"/etc/passwd\"]\n", "relative to the repository root"},
		{"unknown field", validYAML + "budget: {}\n", "budget"},
		{"duration without units", strings.Replace(validYAML, "wall_time: 15m", "wall_time: 900", 1), "needs units"},
		{"garbage duration", strings.Replace(validYAML, "wall_time: 15m", "wall_time: soon", 1), "not a duration"},
		{"empty setup command", validYAML + "setup: {command: \"\"}\n", "setup.command: required"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Decode(strings.NewReader(tc.src))
			if err == nil {
				t.Fatalf("Decode accepted invalid spec")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not mention %q", err, tc.want)
			}
		})
	}
}

func TestValidationReportsAllProblems(t *testing.T) {
	src := strings.NewReplacer(
		"schema: 1", "schema: 3",
		"id: fix-empty-input", "id: Bad_ID",
		"commit: 3f9c2b1e5d7a40c8b6e2f1a9d0c3b5e7f8a1d2c4", "commit: abc",
	).Replace(validYAML)

	_, err := Decode(strings.NewReader(src))
	var ve *ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("err = %v, want *ValidationError", err)
	}
	if len(ve.Problems) != 3 {
		t.Fatalf("Problems = %v, want 3", ve.Problems)
	}
}

func TestLoadRequiresIDToMatchFilename(t *testing.T) {
	dir := t.TempDir()

	matching := filepath.Join(dir, "fix-empty-input.yaml")
	if err := os.WriteFile(matching, []byte(validYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(matching); err != nil {
		t.Fatalf("Load matching: %v", err)
	}

	mismatched := filepath.Join(dir, "wrong-name.yaml")
	if err := os.WriteFile(mismatched, []byte(validYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Load(mismatched)
	if err == nil || !strings.Contains(err.Error(), "does not match filename") {
		t.Fatalf("Load mismatched: %v", err)
	}

	if _, err := Load(filepath.Join(dir, "absent.yaml")); err == nil {
		t.Fatal("Load of missing file succeeded")
	}
}
