package config

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func loadBody(t *testing.T, body string) (*Config, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "gauntlet.yaml")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return Load(path)
}

func TestLoad(t *testing.T) {
	tests := []struct {
		name    string
		yaml    string
		wantErr string
		check   func(t *testing.T, c *Config)
	}{
		{
			name: "minimal config uses default trials and parallel",
			yaml: `
schema: 1
profiles:
  - name: opencode-sonnet
    agent: opencode
    command: opencode run --dir {{workdir}} --prompt {{prompt_file}}
`,
			check: func(t *testing.T, c *Config) {
				if c.Schema != 1 {
					t.Errorf("Schema = %d", c.Schema)
				}
				if c.Defaults != (Defaults{Trials: 3, Parallel: 2}) {
					t.Errorf("Defaults = %+v", c.Defaults)
				}
				if len(c.Profiles) != 1 || c.Profiles[0].Name != "opencode-sonnet" {
					t.Fatalf("Profiles = %+v", c.Profiles)
				}
				if c.Profiles[0].Budgets != nil {
					t.Errorf("Budgets = %+v, want nil", c.Profiles[0].Budgets)
				}
				if c.Profiles[0].Env != nil {
					t.Errorf("Env = %v, want nil", c.Profiles[0].Env)
				}
			},
		},
		{
			name: "profiles sorted by name, explicit trials kept",
			yaml: `
schema: 1
defaults:
  trials: 5
profiles:
  - name: zeta
    agent: a
    command: a {{prompt_file}}
  - name: alpha
    agent: b
    command: b {{prompt_file}}
`,
			check: func(t *testing.T, c *Config) {
				if c.Defaults.Trials != 5 || c.Defaults.Parallel != 2 {
					t.Errorf("Defaults = %+v", c.Defaults)
				}
				names := []string{c.Profiles[0].Name, c.Profiles[1].Name}
				if strings.Join(names, ",") != "alpha,zeta" {
					t.Errorf("profile order = %v", names)
				}
			},
		},
		{
			name: "defaults may set only parallel",
			yaml: `
schema: 1
defaults:
  parallel: 4
profiles:
  - name: p
    agent: a
    command: a {{prompt_file}}
`,
			check: func(t *testing.T, c *Config) {
				if c.Defaults != (Defaults{Trials: 3, Parallel: 4}) {
					t.Errorf("Defaults = %+v", c.Defaults)
				}
			},
		},
		{
			name: "budgets parsed into the model type",
			yaml: `
schema: 1
profiles:
  - name: p
    agent: a
    command: a {{prompt_file}}
    budgets:
      wall_time: 10m
      max_cost_usd: 0.5
      max_tokens: 100000
`,
			check: func(t *testing.T, c *Config) {
				b := c.Profiles[0].Budgets
				if b == nil {
					t.Fatal("Budgets = nil")
				}
				if b.WallTime != 10*time.Minute {
					t.Errorf("WallTime = %v", b.WallTime)
				}
				if b.MaxCostUSD == nil || *b.MaxCostUSD != 0.5 {
					t.Errorf("MaxCostUSD = %v", b.MaxCostUSD)
				}
				if b.MaxTokens == nil || *b.MaxTokens != 100000 {
					t.Errorf("MaxTokens = %v", b.MaxTokens)
				}
			},
		},
		{
			name: "empty budgets block means no budget",
			yaml: `
schema: 1
profiles:
  - name: p
    agent: a
    command: a {{prompt_file}}
    budgets: {}
`,
			check: func(t *testing.T, c *Config) {
				if c.Profiles[0].Budgets != nil {
					t.Errorf("Budgets = %+v, want nil", c.Profiles[0].Budgets)
				}
			},
		},
		{
			name: "env entries preserved verbatim",
			yaml: `
schema: 1
profiles:
  - name: p
    agent: a
    command: a {{prompt_file}}
    env:
      - API_KEY=secret
      - EMPTY=
`,
			check: func(t *testing.T, c *Config) {
				env := c.Profiles[0].Env
				if len(env) != 2 || env[0] != "API_KEY=secret" || env[1] != "EMPTY=" {
					t.Fatalf("Env = %v", env)
				}
			},
		},
		{
			name: "secrets keep paths and source names, never bodies",
			yaml: `
schema: 1
profiles:
  - name: p
    agent: a
    command: a {{prompt_file}}
    secrets:
      - file: opencode.json
        from_env: OPENCODE_SANDBOX_JSON
      - file: nested/auth.json
        from_file: /host/auth.json
`,
			check: func(t *testing.T, c *Config) {
				s := c.Profiles[0].Secrets
				if len(s) != 2 {
					t.Fatalf("Secrets = %+v", s)
				}
				if s[0].File != "opencode.json" || s[0].FromEnv != "OPENCODE_SANDBOX_JSON" || s[0].FromFile != "" {
					t.Errorf("secret 0 = %+v", s[0])
				}
				if s[1].File != "nested/auth.json" || s[1].FromFile != "/host/auth.json" || s[1].FromEnv != "" {
					t.Errorf("secret 1 = %+v", s[1])
				}
			},
		},
		{
			name: "a secret file name may start with dots",
			yaml: `
schema: 1
profiles:
  - name: p
    agent: a
    command: a {{prompt_file}}
    secrets:
      - file: ..env.json
        from_env: KEY
`,
			check: func(t *testing.T, c *Config) {
				if got := c.Profiles[0].Secrets[0].File; got != "..env.json" {
					t.Errorf("File = %q", got)
				}
			},
		},
		{
			name: "secret file must stay inside the checkout",
			yaml: `
schema: 1
profiles:
  - name: p
    agent: a
    command: a {{prompt_file}}
    secrets:
      - file: ../escape.json
        from_env: KEY
`,
			wantErr: "relative path inside the checkout",
		},
		{
			name: "secret file must not be under .git",
			yaml: `
schema: 1
profiles:
  - name: p
    agent: a
    command: a {{prompt_file}}
    secrets:
      - file: .git/config
        from_env: KEY
`,
			wantErr: "must not live under .git",
		},
		{
			name: "secret needs exactly one source",
			yaml: `
schema: 1
profiles:
  - name: p
    agent: a
    command: a {{prompt_file}}
    secrets:
      - file: a.json
`,
			wantErr: "one of from_env or from_file is required",
		},
		{
			name: "secret source is exclusive",
			yaml: `
schema: 1
profiles:
  - name: p
    agent: a
    command: a {{prompt_file}}
    secrets:
      - file: a.json
        from_env: KEY
        from_file: /host/key
`,
			wantErr: "mutually exclusive",
		},
		{
			name: "duplicate secret file rejected",
			yaml: `
schema: 1
profiles:
  - name: p
    agent: a
    command: a {{prompt_file}}
    secrets:
      - file: a.json
        from_env: KEY
      - file: a.json
        from_env: OTHER
`,
			wantErr: "duplicate secret file",
		},
		{
			name: "spaced placeholder renders",
			yaml: `
schema: 1
profiles:
  - name: p
    agent: a
    command: 'a "{{ prompt_file }}"'
`,
			check: func(t *testing.T, c *Config) {
				if c.Profiles[0].Command != `a "{{ prompt_file }}"` {
					t.Errorf("Command = %q", c.Profiles[0].Command)
				}
			},
		},
		{
			name:    "schema missing",
			yaml:    "profiles:\n  - name: p\n    agent: a\n    command: a {{prompt_file}}\n",
			wantErr: "schema",
		},
		{
			name:    "schema wrong",
			yaml:    "schema: 2\nprofiles:\n  - name: p\n    agent: a\n    command: a {{prompt_file}}\n",
			wantErr: "schema",
		},
		{
			name:    "defaults trials zero",
			yaml:    "schema: 1\ndefaults:\n  trials: 0\nprofiles:\n  - name: p\n    agent: a\n    command: a {{prompt_file}}\n",
			wantErr: "defaults.trials",
		},
		{
			name:    "defaults parallel negative",
			yaml:    "schema: 1\ndefaults:\n  parallel: -1\nprofiles:\n  - name: p\n    agent: a\n    command: a {{prompt_file}}\n",
			wantErr: "defaults.parallel",
		},
		{
			name:    "no profiles",
			yaml:    "schema: 1\nprofiles: []\n",
			wantErr: "at least one profile",
		},
		{
			name: "duplicate profile names",
			yaml: `
schema: 1
profiles:
  - name: same
    agent: a
    command: a {{prompt_file}}
  - name: same
    agent: b
    command: b {{prompt_file}}
`,
			wantErr: "duplicate",
		},
		{
			name:    "name not a slug",
			yaml:    "schema: 1\nprofiles:\n  - name: Build\n    agent: a\n    command: a {{prompt_file}}\n",
			wantErr: "slug",
		},
		{
			name:    "name with underscore",
			yaml:    "schema: 1\nprofiles:\n  - name: build_two\n    agent: a\n    command: a {{prompt_file}}\n",
			wantErr: "slug",
		},
		{
			name:    "empty agent",
			yaml:    "schema: 1\nprofiles:\n  - name: p\n    agent: \"\"\n    command: a {{prompt_file}}\n",
			wantErr: "agent",
		},
		{
			name:    "command missing prompt placeholder",
			yaml:    "schema: 1\nprofiles:\n  - name: p\n    agent: a\n    command: a --dir {{workdir}}\n",
			wantErr: "{{prompt_file}}",
		},
		{
			name:    "command with unknown placeholder",
			yaml:    "schema: 1\nprofiles:\n  - name: p\n    agent: a\n    command: a {{promt_file}}\n",
			wantErr: "unknown placeholder",
		},
		{
			name:    "empty command",
			yaml:    "schema: 1\nprofiles:\n  - name: p\n    agent: a\n    command: \"  \"\n",
			wantErr: "command",
		},
		{
			name: "env entry without equals",
			yaml: `
schema: 1
profiles:
  - name: p
    agent: a
    command: a {{prompt_file}}
    env:
      - NOVALUE
`,
			wantErr: "KEY=VALUE",
		},
		{
			name: "env entry with empty key",
			yaml: `
schema: 1
profiles:
  - name: p
    agent: a
    command: a {{prompt_file}}
    env:
      - "=value"
`,
			wantErr: "empty key",
		},
		{
			name: "budgets wall_time zero",
			yaml: `
schema: 1
profiles:
  - name: p
    agent: a
    command: a {{prompt_file}}
    budgets:
      wall_time: 0s
`,
			wantErr: "budgets.wall_time",
		},
		{
			name: "budgets cost zero",
			yaml: `
schema: 1
profiles:
  - name: p
    agent: a
    command: a {{prompt_file}}
    budgets:
      max_cost_usd: 0
`,
			wantErr: "max_cost_usd",
		},
		{
			name: "budgets tokens negative",
			yaml: `
schema: 1
profiles:
  - name: p
    agent: a
    command: a {{prompt_file}}
    budgets:
      max_tokens: -1
`,
			wantErr: "max_tokens",
		},
		{
			name: "budgets wall_time without units",
			yaml: `
schema: 1
profiles:
  - name: p
    agent: a
    command: a {{prompt_file}}
    budgets:
      wall_time: 10
`,
			wantErr: "units",
		},
		{
			name:    "unknown field",
			yaml:    "schema: 1\ntrial_count: 3\nprofiles:\n  - name: p\n    agent: a\n    command: a {{prompt_file}}\n",
			wantErr: "field",
		},
		{
			name:    "empty document",
			yaml:    "",
			wantErr: "empty document",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := loadBody(t, tt.yaml)
			if tt.wantErr != "" {
				if err == nil {
					t.Fatalf("Load succeeded, want error containing %q", tt.wantErr)
				}
				if !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("error = %q, want substring %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if tt.check != nil {
				tt.check(t, cfg)
			}
		})
	}
}

func TestLoadMissingFile(t *testing.T) {
	if _, err := Load(filepath.Join(t.TempDir(), "absent.yaml")); err == nil {
		t.Fatal("Load succeeded for a missing file")
	}
}

// setHome points os.UserHomeDir at dir on every platform Go supports here:
// HOME on Unix, USERPROFILE on Windows.
func setHome(t *testing.T, dir string) {
	t.Helper()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
}

func writeConfigFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func profileNames(c *Config) string {
	var names []string
	for _, p := range c.Profiles {
		names = append(names, p.Name)
	}
	return strings.Join(names, ",")
}

func TestGlobalPath(t *testing.T) {
	home := t.TempDir()
	setHome(t, home)

	got, err := GlobalPath()
	if err != nil {
		t.Fatalf("GlobalPath: %v", err)
	}
	want := filepath.Join(home, ".gauntlet", "gauntlet.yaml")
	if got != want {
		t.Errorf("GlobalPath = %q, want %q", got, want)
	}
}

func TestLoadLayered(t *testing.T) {
	const (
		globalOnly = `schema: 1
defaults:
  trials: 7
  parallel: 5
profiles:
  - name: zeta
    agent: global
    command: global {{prompt_file}}
`
		projectOnly = `schema: 1
profiles:
  - name: alpha
    agent: project
    command: project {{prompt_file}}
`
		projectTrialsOnly = `schema: 1
defaults:
  trials: 9
profiles:
  - name: alpha
    agent: project
    command: project {{prompt_file}}
`
		projectReplacesZeta = `schema: 1
profiles:
  - name: zeta
    agent: project
    command: project {{prompt_file}}
`
	)

	tests := []struct {
		name    string
		global  string // "" means the global file is absent
		project string // "" means the project file is absent
		wantErr string
		check   func(t *testing.T, c *Config)
	}{
		{
			name:   "global only",
			global: globalOnly,
			check: func(t *testing.T, c *Config) {
				if c.Defaults != (Defaults{Trials: 7, Parallel: 5}) {
					t.Errorf("Defaults = %+v", c.Defaults)
				}
				if got := profileNames(c); got != "zeta" {
					t.Errorf("profiles = %s", got)
				}
				if c.Profiles[0].Agent != "global" {
					t.Errorf("Agent = %q", c.Profiles[0].Agent)
				}
			},
		},
		{
			name:    "project only",
			project: projectOnly,
			check: func(t *testing.T, c *Config) {
				if c.Defaults != (Defaults{Trials: DefaultTrials, Parallel: DefaultParallel}) {
					t.Errorf("Defaults = %+v", c.Defaults)
				}
				if got := profileNames(c); got != "alpha" {
					t.Errorf("profiles = %s", got)
				}
			},
		},
		{
			name:    "project overrides one default and keeps the other",
			global:  globalOnly,
			project: projectTrialsOnly,
			check: func(t *testing.T, c *Config) {
				if c.Defaults != (Defaults{Trials: 9, Parallel: 5}) {
					t.Errorf("Defaults = %+v, want project trials and global parallel", c.Defaults)
				}
			},
		},
		{
			name:    "profile overridden by name",
			global:  globalOnly,
			project: projectReplacesZeta,
			check: func(t *testing.T, c *Config) {
				if got := profileNames(c); got != "zeta" {
					t.Fatalf("profiles = %s, want only zeta", got)
				}
				if c.Profiles[0].Agent != "project" {
					t.Errorf("Agent = %q, want the project definition", c.Profiles[0].Agent)
				}
			},
		},
		{
			name:    "profiles union sorted by name",
			global:  globalOnly,
			project: projectOnly,
			check: func(t *testing.T, c *Config) {
				if got := profileNames(c); got != "alpha,zeta" {
					t.Errorf("profiles = %s, want alpha,zeta", got)
				}
			},
		},
		{
			name: "neither file",
			check: func(t *testing.T, c *Config) {
				// The error is checked below; it must name the project path.
			},
			wantErr: "gauntlet.yaml",
		},
		{
			name:    "invalid global file",
			global:  "schema: 2\nprofiles:\n  - name: p\n    agent: a\n    command: a {{prompt_file}}\n",
			project: projectOnly,
			wantErr: "schema",
		},
		{
			name:    "invalid merged result",
			global:  "schema: 1\nprofiles: []\n",
			project: "schema: 1\ndefaults:\n  trials: 0\nprofiles:\n  - name: p\n    agent: a\n    command: a {{prompt_file}}\n",
			wantErr: "defaults.trials",
		},
		{
			name: "duplicate names inside one file are not hidden by the merge",
			global: `schema: 1
profiles:
  - name: same
    agent: a
    command: a {{prompt_file}}
  - name: same
    agent: b
    command: b {{prompt_file}}
`,
			wantErr: "duplicate",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			home := t.TempDir()
			setHome(t, home)
			projectPath := filepath.Join(t.TempDir(), "gauntlet.yaml")
			if tt.global != "" {
				writeConfigFile(t, filepath.Join(home, ".gauntlet", "gauntlet.yaml"), tt.global)
			}
			if tt.project != "" {
				writeConfigFile(t, projectPath, tt.project)
			}

			cfg, err := LoadLayered(projectPath)
			if tt.wantErr != "" {
				if err == nil {
					t.Fatalf("LoadLayered succeeded, want error containing %q", tt.wantErr)
				}
				if !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("error = %q, want substring %q", err, tt.wantErr)
				}
				if tt.name == "neither file" && !strings.Contains(err.Error(), projectPath) {
					t.Errorf("error = %q, want it to name %q", err, projectPath)
				}
				return
			}
			if err != nil {
				t.Fatalf("LoadLayered: %v", err)
			}
			if tt.check != nil {
				tt.check(t, cfg)
			}
		})
	}
}

func TestLoadSingleFileIgnoresGlobal(t *testing.T) {
	home := t.TempDir()
	setHome(t, home)
	writeConfigFile(t, filepath.Join(home, ".gauntlet", "gauntlet.yaml"), `schema: 1
defaults:
  trials: 11
profiles:
  - name: global-only
    agent: g
    command: g {{prompt_file}}
`)
	projectPath := filepath.Join(t.TempDir(), "gauntlet.yaml")
	writeConfigFile(t, projectPath, `schema: 1
profiles:
  - name: project-only
    agent: p
    command: p {{prompt_file}}
`)

	cfg, err := Load(projectPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := profileNames(cfg); got != "project-only" {
		t.Errorf("profiles = %s, want only the project profile", got)
	}
	if cfg.Defaults.Trials != DefaultTrials {
		t.Errorf("Trials = %d, want %d (global defaults must not apply)", cfg.Defaults.Trials, DefaultTrials)
	}
}

func TestExecutableProblems(t *testing.T) {
	// The spaced directory also proves a quoted first token is parsed as one
	// path, not split at the space (the omp profile's path contains one).
	dir := filepath.Join(t.TempDir(), "dir with space")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	realExe := filepath.Join(dir, "fake-exe")
	if err := os.WriteFile(realExe, []byte("not really an executable"), 0o644); err != nil {
		t.Fatalf("write exe: %v", err)
	}
	missingExe := filepath.Join(dir, "no-such-exe")

	tests := []struct {
		name    string
		command string
		wantExe string // executable named in the problem; empty means no problem
	}{
		{"nonexistent absolute path", `"` + missingExe + `" {{prompt_file}}`, missingExe},
		{"real temp file", `"` + realExe + `" {{prompt_file}}`, ""},
		{"bare name not on PATH", "gauntlet-no-such-binary-xyz {{prompt_file}}", "gauntlet-no-such-binary-xyz"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := loadBody(t, "schema: 1\nprofiles:\n  - name: p\n    agent: a\n    command: '"+tt.command+"'\n")
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			problems := cfg.ExecutableProblems()
			if tt.wantExe == "" {
				if len(problems) != 0 {
					t.Fatalf("ExecutableProblems = %v, want none", problems)
				}
				return
			}
			if len(problems) != 1 {
				t.Fatalf("ExecutableProblems = %v, want exactly one problem", problems)
			}
			if !strings.Contains(problems[0], "profile p") || !strings.Contains(problems[0], strconv.Quote(tt.wantExe)) {
				t.Fatalf("problem = %q, want it to name profile p and executable %q", problems[0], tt.wantExe)
			}
		})
	}
}

func TestLoadReportsEveryProblem(t *testing.T) {
	_, err := loadBody(t, "schema: 2\nprofiles:\n  - name: p\n    agent: \"\"\n    command: a\n")
	if err == nil {
		t.Fatal("Load accepted an invalid config")
	}
	var ve *ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("error type = %T, want *ValidationError", err)
	}
	if len(ve.Problems) < 2 {
		t.Fatalf("Problems = %v, want one per field", ve.Problems)
	}
}
