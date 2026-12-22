package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

// setTestHome points os.UserHomeDir at dir: HOME on Unix, USERPROFILE on
// Windows.
func setTestHome(t *testing.T, dir string) {
	t.Helper()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
}

// writeSmokeSuite writes one valid task so validate has something to check.
func writeSmokeSuite(t *testing.T, dir string) {
	t.Helper()
	write(t, "suites/smoke/task.yaml", `schema: 1
id: task
repo: `+dir+`
commit: `+strings.Repeat("a", 40)+`
prompt: "do it"
success:
  command: "exit 1"
  timeout: 30s
budgets:
  wall_time: 1m
`)
}

// An explicit --config must bypass the global layer entirely: here the global
// file is invalid, so loading it would fail the command.
func TestExplicitConfigBypassesGlobalLayer(t *testing.T) {
	home := t.TempDir()
	setTestHome(t, home)
	dir := t.TempDir()
	t.Chdir(dir)
	exe := fakeExePath(t, dir)

	write(t, filepath.Join(home, ".gauntlet", "gauntlet.yaml"), `schema: 2
profiles:
  - name: global-bad
    agent: bad
    command: bad {{prompt_file}}
`)
	write(t, "custom.yaml", `schema: 1
profiles:
  - name: fake
    agent: fake
    command: '"`+exe+`" {{prompt_file}}'
`)
	writeSmokeSuite(t, dir)

	var out, errOut bytes.Buffer
	if code := runCLI([]string{"validate", "--config", "custom.yaml"}, &out, &errOut); code != 0 {
		t.Fatalf("validate --config custom.yaml exit = %d, want 0; stdout = %s stderr = %s",
			code, out.String(), errOut.String())
	}
}

// Without --config the global file is layered in: its profile is validated
// alongside the project one, so a missing global executable is reported.
func TestLayeredConfigAppliesWhenFlagOmitted(t *testing.T) {
	home := t.TempDir()
	setTestHome(t, home)
	dir := t.TempDir()
	t.Chdir(dir)
	exe := fakeExePath(t, dir)
	missing := filepath.Join(dir, "no-such-exe")

	write(t, filepath.Join(home, ".gauntlet", "gauntlet.yaml"), `schema: 1
profiles:
  - name: global-gone
    agent: gone
    command: '"`+missing+`" {{prompt_file}}'
`)
	write(t, "gauntlet.yaml", `schema: 1
profiles:
  - name: fake
    agent: fake
    command: '"`+exe+`" {{prompt_file}}'
`)
	writeSmokeSuite(t, dir)

	var out, errOut bytes.Buffer
	code := runCLI([]string{"validate"}, &out, &errOut)
	if code != 1 {
		t.Fatalf("validate exit = %d, want 1; stdout = %s stderr = %s", code, out.String(), errOut.String())
	}
	if !strings.Contains(errOut.String(), "profile global-gone") {
		t.Errorf("stderr = %q, want the global profile's missing executable", errOut.String())
	}
	if !strings.Contains(out.String(), "1 problem(s)") {
		t.Errorf("stdout = %q", out.String())
	}
}

// The recorded hash must move when either config file changes, and an explicit
// --config must hash only that file.
func TestConfigHashCoversEveryConfigFile(t *testing.T) {
	home := t.TempDir()
	setTestHome(t, home)
	dir := t.TempDir()
	project := filepath.Join(dir, "gauntlet.yaml")
	global := filepath.Join(home, ".gauntlet", "gauntlet.yaml")
	write(t, project, "project\n")
	write(t, global, "global one\n")

	layered := configHash(project, false)
	explicit := configHash(project, true)
	if layered == "" || explicit == "" {
		t.Fatalf("hashes = %q, %q; want non-empty", layered, explicit)
	}
	if explicit != filesHash(project) {
		t.Errorf("explicit hash = %q, want just the project file", explicit)
	}

	write(t, global, "global two\n")
	if got := configHash(project, false); got == layered {
		t.Error("changing the global config did not change the layered hash")
	}
	if got := configHash(project, true); got != explicit {
		t.Error("changing the global config changed the explicit hash")
	}
}
