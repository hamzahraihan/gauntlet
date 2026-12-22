// Package config loads gauntlet.yaml: the schema version, the run defaults and
// the profiles a run may invoke.
//
// Like the task loader, a config is decoded into a private wire type and only
// becomes the exported Config after it validates, so callers never hold a
// half-valid config.
package config

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/hamzahraihan/gauntlet/internal/model"
	"github.com/hamzahraihan/gauntlet/internal/profile"
)

// Schema is the config version this package understands.
const Schema = 1

// Defaults applied when the defaults block (or one of its fields) is absent.
const (
	DefaultTrials   = 3
	DefaultParallel = 2
)

var (
	namePattern       = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	promptPlaceholder = regexp.MustCompile(`\{\{\s*prompt_file\s*\}\}`)
	envNamePattern    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

// Defaults are the trial count and parallelism a run uses unless its flags
// override them.
type Defaults struct {
	Trials   int
	Parallel int
}

// Config is one validated gauntlet.yaml. Profiles are sorted by name so that
// report output and config hashes do not depend on file order.
type Config struct {
	Schema   int
	Defaults Defaults
	Profiles []model.Profile
}

// ValidationError lists every problem found in a config, not just the first.
type ValidationError struct {
	Problems []string
}

func (e *ValidationError) Error() string {
	if len(e.Problems) == 1 {
		return e.Problems[0]
	}
	return fmt.Sprintf("%d problems: %s", len(e.Problems), strings.Join(e.Problems, "; "))
}

// Load reads and validates the config at path.
func Load(path string) (*Config, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	s, err := decodeSpec(f, path)
	if err != nil {
		return nil, err
	}
	cfg, problems := s.config()
	if len(problems) > 0 {
		return nil, fmt.Errorf("%s: %w", path, &ValidationError{Problems: problems})
	}
	return cfg, nil
}

// GlobalPath is the user-wide config file: <home>/.gauntlet/gauntlet.yaml. A
// project config layers on top of it.
func GlobalPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("global config: %w", err)
	}
	return filepath.Join(home, ".gauntlet", "gauntlet.yaml"), nil
}

// LoadLayered loads the project config at projectPath on top of the user-wide
// config (GlobalPath). A missing file is fine at either layer, but at least one
// must exist; an unreadable or invalid file is an error. Defaults fall back
// project, then global, then the built-in values, and profiles merge by name
// with a project profile replacing a global one of the same name. Load stays
// single-file, so an explicit --config bypasses the global layer.
func LoadLayered(projectPath string) (*Config, error) {
	globalPath, err := GlobalPath()
	if err != nil {
		return nil, err
	}
	global, err := readSpec(globalPath)
	if err != nil {
		return nil, err
	}
	project, err := readSpec(projectPath)
	if err != nil {
		return nil, err
	}
	if global == nil && project == nil {
		// Same shape as the single-file error: it names the project path.
		return nil, &os.PathError{Op: "open", Path: projectPath, Err: os.ErrNotExist}
	}

	var sources []string
	for _, layer := range []struct {
		path string
		s    *spec
	}{{globalPath, global}, {projectPath, project}} {
		if layer.s == nil {
			continue
		}
		if err := layer.s.checkSchema(); err != nil {
			return nil, fmt.Errorf("%s: %w", layer.path, err)
		}
		sources = append(sources, layer.path)
	}

	merged := mergeSpecs(global, project)
	cfg, problems := merged.config()
	if len(problems) > 0 {
		return nil, fmt.Errorf("%s: %w", strings.Join(sources, " + "), &ValidationError{Problems: problems})
	}
	return cfg, nil
}

// decodeSpec parses one config document. Validation is left to the caller.
func decodeSpec(r io.Reader, path string) (*spec, error) {
	dec := yaml.NewDecoder(r)
	dec.KnownFields(true)

	var s spec
	if err := dec.Decode(&s); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("%s: empty document", path)
		}
		return nil, fmt.Errorf("%s: parse: %w", path, err)
	}
	return &s, nil
}

// readSpec decodes one config file. A missing file returns (nil, nil): the
// caller decides whether that is fatal.
func readSpec(path string) (*spec, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return decodeSpec(f, path)
}

// checkSchema is the only validation done per file before merging: each file
// that participates must be a version this package understands.
func (s *spec) checkSchema() error {
	if s.Schema != Schema {
		return &ValidationError{Problems: []string{fmt.Sprintf("schema: must be %d, got %d", Schema, s.Schema)}}
	}
	return nil
}

// mergeSpecs lays project over global. Either may be nil. Defaults merge field
// by field, so a project that sets only trials keeps the global parallel.
func mergeSpecs(global, project *spec) *spec {
	merged := &spec{}
	if global != nil {
		merged.Schema = global.Schema
		merged.Defaults = global.Defaults
		merged.Profiles = append(merged.Profiles, global.Profiles...)
	}
	if project == nil {
		return merged
	}
	merged.Schema = project.Schema
	if project.Defaults != nil {
		if merged.Defaults == nil {
			merged.Defaults = &defaultsSpec{}
		} else {
			// Copy before writing: the global spec must not be mutated
			// through the shared pointer.
			d := *merged.Defaults
			merged.Defaults = &d
		}
		if project.Defaults.Trials != nil {
			merged.Defaults.Trials = project.Defaults.Trials
		}
		if project.Defaults.Parallel != nil {
			merged.Defaults.Parallel = project.Defaults.Parallel
		}
	}
	merged.Profiles = mergeProfiles(merged.Profiles, project.Profiles)
	return merged
}

// mergeProfiles drops every base profile whose name also appears in override,
// then appends all of override. Duplicates inside one file survive, so the
// merged validation reports them exactly as Load would.
func mergeProfiles(base, override []profileSpec) []profileSpec {
	replaced := make(map[string]bool, len(override))
	for _, p := range override {
		replaced[strings.TrimSpace(p.Name)] = true
	}
	out := make([]profileSpec, 0, len(base)+len(override))
	for _, p := range base {
		if replaced[strings.TrimSpace(p.Name)] {
			continue
		}
		out = append(out, p)
	}
	return append(out, override...)
}

// ExecutableProblems returns one problem per profile whose executable — the
// first token of its command template — cannot be found on this machine. A
// token containing a path separator, or an absolute path, is checked with
// os.Stat; any other token is looked up on PATH with exec.LookPath.
//
// It is deliberately not part of Load: a config stays loadable when a
// profile's binary lives on another machine (or has not been installed yet),
// and only `gauntlet validate` reports the missing executable.
func (c *Config) ExecutableProblems() []string {
	if c == nil {
		return nil
	}
	var problems []string
	for _, p := range c.Profiles {
		exe := commandExecutable(p.Command)
		if exe == "" || executableExists(exe) {
			continue
		}
		problems = append(problems, fmt.Sprintf("profile %s: executable %q not found", p.Name, exe))
	}
	return problems
}

// commandExecutable extracts the first token of a command template, honouring
// a quoted first token such as `"C:\path with space\agent.exe" -p ...`.
func commandExecutable(command string) string {
	s := strings.TrimSpace(command)
	if s == "" {
		return ""
	}
	if s[0] == '"' || s[0] == '\'' {
		if i := strings.IndexByte(s[1:], s[0]); i >= 0 {
			return s[1 : 1+i]
		}
		return strings.TrimSpace(s[1:])
	}
	return strings.Fields(s)[0]
}

func executableExists(exe string) bool {
	if strings.ContainsAny(exe, `/\`) || filepath.IsAbs(exe) {
		info, err := os.Stat(exe)
		return err == nil && !info.IsDir()
	}
	// ErrDot means the executable was found relative to the current
	// directory (PATH containing "."), which the shell would still run.
	_, err := exec.LookPath(exe)
	return err == nil || errors.Is(err, exec.ErrDot)
}

// spec is the schema: 1 wire format, kept separate from Config so field names
// and defaults stay a migration surface.
type spec struct {
	Schema   int           `yaml:"schema"`
	Defaults *defaultsSpec `yaml:"defaults"`
	Profiles []profileSpec `yaml:"profiles"`
}

type defaultsSpec struct {
	Trials   *int `yaml:"trials"`
	Parallel *int `yaml:"parallel"`
}

type profileSpec struct {
	Name    string       `yaml:"name"`
	Agent   string       `yaml:"agent"`
	Command string       `yaml:"command"`
	Env     []string     `yaml:"env"`
	Secrets []secretSpec `yaml:"secrets"`
	Budgets *budgetSpec  `yaml:"budgets"`
}

// secretSpec is one credential file: where it goes in the checkout, and where
// its body comes from. The body itself never appears in gauntlet.yaml.
type secretSpec struct {
	File     string `yaml:"file"`
	FromEnv  string `yaml:"from_env"`
	FromFile string `yaml:"from_file"`
}

type budgetSpec struct {
	WallTime   *duration `yaml:"wall_time"`
	MaxCostUSD *float64  `yaml:"max_cost_usd"`
	MaxTokens  *int      `yaml:"max_tokens"`
}

func (s *spec) config() (*Config, []string) {
	var p []string
	add := func(format string, args ...any) { p = append(p, fmt.Sprintf(format, args...)) }

	if s.Schema != Schema {
		add("schema: must be %d, got %d", Schema, s.Schema)
	}

	defaults := Defaults{Trials: DefaultTrials, Parallel: DefaultParallel}
	if s.Defaults != nil {
		if v := s.Defaults.Trials; v != nil {
			if *v <= 0 {
				add("defaults.trials: must be positive when set")
			} else {
				defaults.Trials = *v
			}
		}
		if v := s.Defaults.Parallel; v != nil {
			if *v <= 0 {
				add("defaults.parallel: must be positive when set")
			} else {
				defaults.Parallel = *v
			}
		}
	}

	if len(s.Profiles) == 0 {
		add("profiles: at least one profile is required")
	}

	seen := make(map[string]bool, len(s.Profiles))
	profiles := make([]model.Profile, 0, len(s.Profiles))
	for i := range s.Profiles {
		field := fmt.Sprintf("profiles[%d]", i)
		p = append(p, s.Profiles[i].validate(field, seen)...)
		profiles = append(profiles, s.Profiles[i].profile())
	}

	sort.Slice(profiles, func(i, j int) bool { return profiles[i].Name < profiles[j].Name })

	if len(p) > 0 {
		return nil, p
	}
	return &Config{Schema: s.Schema, Defaults: defaults, Profiles: profiles}, nil
}

func (p *profileSpec) validate(field string, seen map[string]bool) []string {
	var problems []string
	add := func(format string, args ...any) {
		problems = append(problems, fmt.Sprintf(format, args...))
	}

	name := strings.TrimSpace(p.Name)
	switch {
	case name == "":
		add("%s.name: required", field)
	case !namePattern.MatchString(name):
		add("%s.name: %q must be a lowercase slug such as opencode-sonnet", field, p.Name)
	case seen[name]:
		add("%s.name: duplicate profile name %q", field, name)
	default:
		seen[name] = true
	}

	if strings.TrimSpace(p.Agent) == "" {
		add("%s.agent: required", field)
	}

	switch {
	case strings.TrimSpace(p.Command) == "":
		add("%s.command: required", field)
	default:
		if _, err := profile.Render(p.Command, "/work", "/prompt"); err != nil {
			add("%s.command: %v", field, err)
		} else if !promptPlaceholder.MatchString(p.Command) {
			add("%s.command: must contain the {{prompt_file}} placeholder", field)
		}
	}

	for i, entry := range p.Env {
		key, _, ok := strings.Cut(entry, "=")
		if !ok {
			add("%s.env[%d]: %q must be KEY=VALUE", field, i, entry)
			continue
		}
		if strings.TrimSpace(key) == "" {
			add("%s.env[%d]: %q has an empty key", field, i, entry)
		}
	}

	seenFiles := make(map[string]bool, len(p.Secrets))
	for i, s := range p.Secrets {
		sf := fmt.Sprintf("%s.secrets[%d]", field, i)
		file := strings.TrimSpace(s.File)
		switch {
		case file == "":
			add("%s.file: required", sf)
		case strings.Contains(file, `\`):
			add("%s.file: %q must use forward slashes", sf, s.File)
		case path.IsAbs(file) || path.Clean(file) != file || file == "." ||
			path.Clean(file) == ".." || strings.HasPrefix(path.Clean(file), "../"):
			add("%s.file: %q must be a clean relative path inside the checkout", sf, s.File)
		case path.Clean(file) == ".git" || strings.HasPrefix(path.Clean(file), ".git/"):
			add("%s.file: %q must not live under .git", sf, s.File)
		case seenFiles[path.Clean(file)]:
			add("%s.file: duplicate secret file %q", sf, file)
		default:
			seenFiles[path.Clean(file)] = true
		}
		switch {
		case s.FromEnv == "" && s.FromFile == "":
			add("%s: one of from_env or from_file is required", sf)
		case s.FromEnv != "" && s.FromFile != "":
			add("%s: from_env and from_file are mutually exclusive", sf)
		}
		if s.FromEnv != "" && !envNamePattern.MatchString(s.FromEnv) {
			add("%s.from_env: %q must be an environment variable name", sf, s.FromEnv)
		}
	}

	if b := p.Budgets; b != nil {
		if b.WallTime != nil && time.Duration(*b.WallTime) <= 0 {
			add("%s.budgets.wall_time: must be positive when set; omit it for no limit", field)
		}
		if b.MaxCostUSD != nil && *b.MaxCostUSD <= 0 {
			add("%s.budgets.max_cost_usd: must be positive when set; omit it for no limit", field)
		}
		if b.MaxTokens != nil && *b.MaxTokens <= 0 {
			add("%s.budgets.max_tokens: must be positive when set; omit it for no limit", field)
		}
	}

	return problems
}

func (p *profileSpec) profile() model.Profile {
	out := model.Profile{
		Name:    strings.TrimSpace(p.Name),
		Agent:   strings.TrimSpace(p.Agent),
		Command: strings.TrimSpace(p.Command),
	}
	if len(p.Env) > 0 {
		out.Env = append([]string(nil), p.Env...)
	}
	for _, s := range p.Secrets {
		out.Secrets = append(out.Secrets, model.Secret{
			File:     path.Clean(strings.TrimSpace(s.File)),
			FromEnv:  strings.TrimSpace(s.FromEnv),
			FromFile: strings.TrimSpace(s.FromFile),
		})
	}
	if b := p.Budgets.budgets(); b != nil {
		out.Budgets = b
	}
	return out
}

// budgets returns nil when the block imposes nothing, so "no profile budget"
// and "empty profile budget" cannot be confused downstream.
func (b *budgetSpec) budgets() *model.Budgets {
	if b == nil {
		return nil
	}
	out := &model.Budgets{MaxCostUSD: b.MaxCostUSD, MaxTokens: b.MaxTokens}
	if b.WallTime != nil {
		out.WallTime = time.Duration(*b.WallTime)
	}
	if out.WallTime == 0 && out.MaxCostUSD == nil && out.MaxTokens == nil {
		return nil
	}
	return out
}

// duration accepts only unit-bearing strings such as "10m" or "300s". A bare
// integer is rejected because YAML would happily read it as nanoseconds.
type duration time.Duration

func (d *duration) UnmarshalYAML(value *yaml.Node) error {
	if value.Kind != yaml.ScalarNode {
		return fmt.Errorf("duration must be a string such as \"10m\"")
	}
	if value.Tag == "!!int" || value.Tag == "!!float" {
		return fmt.Errorf("duration %q needs units, such as \"10m\"", value.Value)
	}
	parsed, err := time.ParseDuration(value.Value)
	if err != nil {
		return fmt.Errorf("%q is not a duration; use forms like \"10m\" or \"300s\"", value.Value)
	}
	*d = duration(parsed)
	return nil
}
