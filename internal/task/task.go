// Package task loads and validates task specs (schema: 1).
//
// A spec is decoded into a private wire type and only becomes a model.Task
// after it validates, so callers never hold a half-valid task. The wire type
// is what changes when the schema versions; the domain type does not.
package task

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/hamzahraihan/gauntlet/internal/model"
)

// Schema is the task spec version this package understands.
const Schema = 1

// DefaultTimeout applies to setup and success when a step omits its timeout.
const DefaultTimeout = 300 * time.Second

// DefaultProtected is used when a task lists no protected paths. It is the
// union of the common test conventions rather than a per-language table:
// over-protecting is recoverable (a task can override the list or set
// allow_test_edits), while under-protecting silently lets an agent delete the
// thing that was supposed to fail.
var DefaultProtected = []string{
	"**/*_test.go",
	"testdata/**",
	"**/*.test.ts",
	"**/*.test.tsx",
	"**/*.test.js",
	"**/*.test.jsx",
	"**/*.spec.ts",
	"**/*.spec.tsx",
	"**/*.spec.js",
	"**/*.spec.jsx",
	"**/__tests__/**",
}

var (
	idPattern     = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	commitPattern = regexp.MustCompile(`^[0-9a-fA-F]{40}$`)
)

// ValidationError lists every problem found in a spec, not just the first, so
// an author fixes one file in one pass.
type ValidationError struct {
	Problems []string
}

func (e *ValidationError) Error() string {
	if len(e.Problems) == 1 {
		return e.Problems[0]
	}
	return fmt.Sprintf("%d problems: %s", len(e.Problems), strings.Join(e.Problems, "; "))
}

// Decode reads one task spec from r.
func Decode(r io.Reader) (*model.Task, error) {
	dec := yaml.NewDecoder(r)
	dec.KnownFields(true)

	var s spec
	if err := dec.Decode(&s); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("empty document")
		}
		return nil, fmt.Errorf("parse: %w", err)
	}

	problems := s.validate()
	if len(problems) > 0 {
		return nil, &ValidationError{Problems: problems}
	}
	return s.task(), nil
}

// Load reads the task spec at path and rejects a spec whose id does not match
// its filename, because a mismatch breaks every run-id and report that refers
// to the task.
func Load(path string) (*model.Task, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	t, err := Decode(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}

	want := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	if t.ID != want {
		return nil, fmt.Errorf("%s: id %q does not match filename; want %q", path, t.ID, want)
	}
	return t, nil
}

// spec is the schema: 1 wire format. It is deliberately separate from
// model.Task so that tags, field names and defaults are a migration surface.
type spec struct {
	Schema         int        `yaml:"schema"`
	ID             string     `yaml:"id"`
	Repo           string     `yaml:"repo"`
	Commit         string     `yaml:"commit"`
	Prompt         string     `yaml:"prompt"`
	Setup          *stepSpec  `yaml:"setup"`
	Success        *stepSpec  `yaml:"success"`
	Protected      []string   `yaml:"protected"`
	AllowTestEdits bool       `yaml:"allow_test_edits"`
	Budgets        budgetSpec `yaml:"budgets"`
	Tags           []string   `yaml:"tags"`
}

type stepSpec struct {
	Command string   `yaml:"command"`
	Timeout duration `yaml:"timeout"`
}

type budgetSpec struct {
	WallTime   duration `yaml:"wall_time"`
	MaxCostUSD *float64 `yaml:"max_cost_usd"`
	MaxTokens  *int     `yaml:"max_tokens"`
}

func (s *spec) validate() []string {
	var p []string
	add := func(format string, args ...any) { p = append(p, fmt.Sprintf(format, args...)) }

	if s.Schema != Schema {
		add("schema: must be %d, got %d", Schema, s.Schema)
	}
	if s.ID == "" {
		add("id: required")
	} else if !idPattern.MatchString(s.ID) {
		add("id: %q must be lowercase words separated by hyphens, e.g. fix-empty-input", s.ID)
	}
	if strings.TrimSpace(s.Repo) == "" {
		add("repo: required; a URL or a local path")
	} else if i := strings.Index(s.Repo, "://"); i > 0 && !strings.HasPrefix(s.Repo, "http://") && !strings.HasPrefix(s.Repo, "https://") {
		add("repo: unsupported scheme in %q; use http(s) or a local path", s.Repo)
	}
	if s.Commit == "" {
		add("commit: required; the full 40-character SHA of the starting commit")
	} else if !commitPattern.MatchString(s.Commit) {
		add("commit: %q must be a full 40-character SHA, not a branch, tag or short SHA", s.Commit)
	}
	if strings.TrimSpace(s.Prompt) == "" {
		add("prompt: required")
	}

	if s.Success == nil {
		add("success: required")
	} else {
		p = append(p, s.Success.validate("success")...)
	}
	if s.Setup != nil {
		p = append(p, s.Setup.validate("setup")...)
	}

	for i, g := range s.Protected {
		if strings.TrimSpace(g) == "" {
			add("protected[%d]: empty glob", i)
		} else if strings.HasPrefix(g, "/") || filepath.IsAbs(g) {
			add("protected[%d]: %q must be relative to the repository root", i, g)
		}
	}

	if s.Budgets.WallTime <= 0 {
		add("budgets.wall_time: required and must be positive")
	}
	if s.Budgets.MaxCostUSD != nil && *s.Budgets.MaxCostUSD <= 0 {
		add("budgets.max_cost_usd: must be positive when set; omit it for no limit")
	}
	if s.Budgets.MaxTokens != nil && *s.Budgets.MaxTokens <= 0 {
		add("budgets.max_tokens: must be positive when set; omit it for no limit")
	}

	for i, t := range s.Tags {
		if strings.TrimSpace(t) == "" {
			add("tags[%d]: empty tag", i)
		}
	}
	return p
}

func (s *stepSpec) validate(field string) []string {
	var p []string
	if strings.TrimSpace(s.Command) == "" {
		p = append(p, fmt.Sprintf("%s.command: required", field))
	}
	if s.Timeout < 0 {
		p = append(p, fmt.Sprintf("%s.timeout: must be positive when set", field))
	}
	return p
}

func (s *spec) task() *model.Task {
	t := &model.Task{
		Schema:         s.Schema,
		ID:             s.ID,
		Repo:           strings.TrimSpace(s.Repo),
		Commit:         strings.ToLower(s.Commit),
		Prompt:         s.Prompt,
		Protected:      append([]string(nil), s.Protected...),
		AllowTestEdits: s.AllowTestEdits,
		Budgets: model.Budgets{
			WallTime:   time.Duration(s.Budgets.WallTime),
			MaxCostUSD: s.Budgets.MaxCostUSD,
			MaxTokens:  s.Budgets.MaxTokens,
		},
		Tags: append([]string(nil), s.Tags...),
	}
	if len(t.Protected) == 0 {
		t.Protected = append([]string(nil), DefaultProtected...)
	}
	t.Success = model.Step{Command: strings.TrimSpace(s.Success.Command), Timeout: s.Success.timeout()}
	if s.Setup != nil {
		t.Setup = &model.Step{Command: strings.TrimSpace(s.Setup.Command), Timeout: s.Setup.timeout()}
	}
	return t
}

func (s *stepSpec) timeout() time.Duration {
	if s.Timeout == 0 {
		return DefaultTimeout
	}
	return time.Duration(s.Timeout)
}

// duration accepts only unit-bearing strings such as "300s" or "15m". A bare
// integer is rejected because YAML would happily read it as nanoseconds.
type duration time.Duration

func (d *duration) UnmarshalYAML(value *yaml.Node) error {
	if value.Kind != yaml.ScalarNode {
		return fmt.Errorf("timeout must be a duration string such as \"300s\"")
	}
	if value.Tag == "!!int" || value.Tag == "!!float" {
		return fmt.Errorf("timeout %q needs units, such as \"300s\"", value.Value)
	}
	parsed, err := time.ParseDuration(value.Value)
	if err != nil {
		return fmt.Errorf("timeout %q is not a duration; use forms like \"300s\" or \"15m\"", value.Value)
	}
	*d = duration(parsed)
	return nil
}
