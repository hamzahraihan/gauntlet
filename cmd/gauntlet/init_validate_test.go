package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/hamzahraihan/gauntlet/internal/config"
)

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// fakeExePath writes a stand-in profile executable and returns its path.
// Validate only checks that the file exists, so its content is never run.
func fakeExePath(t *testing.T, dir string) string {
	t.Helper()
	path := filepath.Join(dir, "fake-exe")
	write(t, path, "")
	return path
}

func TestInitScaffoldsAConfigAndGitignore(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)

	var out, errOut bytes.Buffer
	if code := runCLI([]string{"init"}, &out, &errOut); code != 0 {
		t.Fatalf("init exit = %d, stderr = %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "created gauntlet.yaml") {
		t.Errorf("output = %q", out.String())
	}
	if _, err := os.Stat(filepath.Join(dir, "suites")); err != nil {
		t.Errorf("suites/: %v", err)
	}
	if !strings.Contains(read(t, ".gitignore"), "/.gauntlet/") {
		t.Errorf(".gitignore = %q", read(t, ".gitignore"))
	}
	if _, err := os.Stat("gauntlet.yaml"); err != nil {
		t.Fatalf("gauntlet.yaml: %v", err)
	}
	if _, err := config.Load("gauntlet.yaml"); err != nil {
		t.Fatalf("scaffolded config is invalid: %v", err)
	}
}

func TestInitKeepsExistingFiles(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	write(t, "gauntlet.yaml", "# hand written\n")
	write(t, ".gitignore", "node_modules/\n")

	var out, errOut bytes.Buffer
	if code := runCLI([]string{"init"}, &out, &errOut); code != 0 {
		t.Fatalf("init exit = %d, stderr = %s", code, errOut.String())
	}
	if got := read(t, "gauntlet.yaml"); got != "# hand written\n" {
		t.Errorf("config was overwritten: %q", got)
	}
	if !strings.Contains(out.String(), "kept existing") {
		t.Errorf("output = %q", out.String())
	}
	ignore := read(t, ".gitignore")
	if !strings.HasPrefix(ignore, "node_modules/\n") || !strings.Contains(ignore, "/.gauntlet/") {
		t.Errorf(".gitignore = %q", ignore)
	}
}

// newProject makes a project directory beside a victim file, so a symlink in
// the project can try to escape to it.
func newProject(t *testing.T) (project, outside string) {
	t.Helper()
	base := t.TempDir()
	project = filepath.Join(base, "project")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}
	return project, base
}

func TestInitDoesNotWriteThroughGitignoreSymlink(t *testing.T) {
	project, base := newProject(t)
	victim := filepath.Join(base, "victim.txt")
	write(t, victim, "keep me\n")
	if err := os.Symlink(filepath.Join("..", "victim.txt"), filepath.Join(project, ".gitignore")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	t.Chdir(project)

	var out, errOut bytes.Buffer
	if code := runCLI([]string{"init"}, &out, &errOut); code == 0 {
		t.Fatalf("init exit = 0, want failure for a symlinked .gitignore; stdout = %s", out.String())
	}
	if got := read(t, victim); got != "keep me\n" {
		t.Errorf("victim.txt was modified through the symlink: %q", got)
	}
}

func TestInitDoesNotCreateThroughDanglingConfigSymlink(t *testing.T) {
	project, base := newProject(t)
	target := filepath.Join(base, "outside.yaml")
	if err := os.Symlink(filepath.Join("..", "outside.yaml"), filepath.Join(project, "gauntlet.yaml")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	t.Chdir(project)

	var out, errOut bytes.Buffer
	if code := runCLI([]string{"init"}, &out, &errOut); code == 0 {
		t.Fatalf("init exit = 0, want failure for a dangling config symlink; stdout = %s", out.String())
	}
	if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("init created the symlink target %s (Lstat err = %v)", target, err)
	}
}

func TestValidateRejectsAProfileThatWidensABudget(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	exe := fakeExePath(t, dir)
	write(t, "gauntlet.yaml", `schema: 1
profiles:
  - name: wide
    agent: fake
    command: '"`+exe+`" {{prompt_file}}'
    budgets:
      wall_time: 20m
`)
	write(t, "suites/smoke/task.yaml", `schema: 1
id: task
repo: `+dir+`
commit: `+strings.Repeat("a", 40)+`
prompt: "do it"
success:
  command: "exit 1"
  timeout: 30s
budgets:
  wall_time: 10m
`)

	var out, errOut bytes.Buffer
	code := runCLI([]string{"validate"}, &out, &errOut)
	if code != 1 {
		t.Fatalf("validate exit = %d, want 1; stderr = %s", code, errOut.String())
	}
	if !strings.Contains(errOut.String(), "widens") {
		t.Errorf("stderr = %q", errOut.String())
	}
	if !strings.Contains(out.String(), "1 problem(s)") {
		t.Errorf("stdout = %q", out.String())
	}
}

func TestValidateScopesToANamedSuite(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	exe := fakeExePath(t, dir)
	write(t, "gauntlet.yaml", `schema: 1
profiles:
  - name: fake
    agent: fake
    command: '"`+exe+`" {{prompt_file}}'
`)
	valid := `schema: 1
id: task
repo: ` + dir + `
commit: ` + strings.Repeat("a", 40) + `
prompt: "do it"
success:
  command: "exit 1"
  timeout: 30s
budgets:
  wall_time: 10m
`
	write(t, "suites/smoke/task.yaml", valid)
	// A short commit is invalid, so this suite cannot load.
	write(t, "suites/broken/bad.yaml", strings.Replace(valid, strings.Repeat("a", 40), "abc", 1))

	cases := []struct {
		name string
		args []string
		want int
	}{
		{"named valid suite", []string{"validate", "smoke"}, 0},
		{"named broken suite", []string{"validate", "broken"}, 2},
		{"unknown suite", []string{"validate", "nope"}, 2},
		{"all suites", []string{"validate"}, 1},
		{"too many arguments", []string{"validate", "smoke", "broken"}, 2},
	}
	for _, c := range cases {
		var out, errOut bytes.Buffer
		if got := runCLI(c.args, &out, &errOut); got != c.want {
			t.Errorf("%s: exit = %d, want %d; stdout = %s stderr = %s", c.name, got, c.want, out.String(), errOut.String())
		}
	}
}

func TestValidateReportsMissingProfileExecutable(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	missing := filepath.Join(dir, "no-such-exe")
	write(t, "gauntlet.yaml", `schema: 1
profiles:
  - name: gone
    agent: fake
    command: '"`+missing+`" {{prompt_file}}'
`)
	write(t, "suites/smoke/task.yaml", `schema: 1
id: task
repo: `+dir+`
commit: `+strings.Repeat("a", 40)+`
prompt: "do it"
success:
  command: "exit 1"
  timeout: 30s
budgets:
  wall_time: 10m
`)

	var out, errOut bytes.Buffer
	code := runCLI([]string{"validate"}, &out, &errOut)
	if code != 1 {
		t.Fatalf("validate exit = %d, want 1; stderr = %s", code, errOut.String())
	}
	if !strings.Contains(errOut.String(), "profile gone") || !strings.Contains(errOut.String(), strconv.Quote(missing)) {
		t.Errorf("stderr = %q, want a problem naming profile gone and %q", errOut.String(), missing)
	}
	if !strings.Contains(out.String(), "1 problem(s)") {
		t.Errorf("stdout = %q", out.String())
	}
}

func TestValidateAcceptsExistingProfileExecutable(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	exe := fakeExePath(t, dir)
	write(t, "gauntlet.yaml", `schema: 1
profiles:
  - name: fake
    agent: fake
    command: '"`+exe+`" {{prompt_file}}'
`)
	write(t, "suites/smoke/task.yaml", `schema: 1
id: task
repo: `+dir+`
commit: `+strings.Repeat("a", 40)+`
prompt: "do it"
success:
  command: "exit 1"
  timeout: 30s
budgets:
  wall_time: 10m
`)

	var out, errOut bytes.Buffer
	code := runCLI([]string{"validate"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("validate exit = %d, want 0; stderr = %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "0 problem(s)") {
		t.Errorf("stdout = %q", out.String())
	}
}

func TestValidateDeepRejectsAGiveAwayTask(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)

	repo := filepath.Join(dir, "fixture")
	write(t, filepath.Join(repo, "main.go"), "package main\n")
	for _, args := range [][]string{
		{"init", "-b", "main"},
		{"add", "-A"},
		{"-c", "user.name=gauntlet", "-c", "user.email=gauntlet@example.com", "commit", "-m", "init"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	commit := strings.TrimSpace(string(mustRun(t, repo, "git", "rev-parse", "HEAD")))

	exe := fakeExePath(t, dir)
	write(t, "gauntlet.yaml", `schema: 1
profiles:
  - name: fake
    agent: fake
    command: '"`+exe+`" {{prompt_file}}'
`)
	task := func(id, success string) string {
		return `schema: 1
id: ` + id + `
repo: ` + repo + `
commit: ` + commit + `
prompt: "do it"
success:
  command: "` + success + `"
  timeout: 30s
budgets:
  wall_time: 1m
`
	}
	write(t, "suites/smoke/give-away.yaml", task("give-away", "exit 0"))
	write(t, "suites/smoke/real.yaml", task("real", "exit 1"))

	var out, errOut bytes.Buffer
	code := runCLI([]string{"validate", "--deep"}, &out, &errOut)
	if code != 1 {
		t.Fatalf("validate --deep exit = %d, want 1; stderr = %s", code, errOut.String())
	}
	if !strings.Contains(errOut.String(), "give-away: already passes") {
		t.Errorf("stderr = %q", errOut.String())
	}
	if strings.Contains(errOut.String(), "real: already passes") {
		t.Errorf("real task was misjudged: %q", errOut.String())
	}
}

func mustRun(t *testing.T, dir, name string, args ...string) []byte {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %v: %v\n%s", name, args, err, out)
	}
	return out
}
