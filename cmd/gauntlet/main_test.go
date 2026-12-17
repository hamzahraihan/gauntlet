package main

import (
	"bytes"
	"context"
	"flag"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/hamzahraihan/gauntlet/internal/model"
	"github.com/hamzahraihan/gauntlet/internal/sandbox"
	"github.com/hamzahraihan/gauntlet/internal/suite"
)

func TestReorderFlagsAcceptsSuiteBeforeFlags(t *testing.T) {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	fs.String("config", "gauntlet.yaml", "")
	fs.Int("trials", 0, "")
	fs.Bool("strict", false, "")

	cases := []struct {
		in   []string
		want []string
	}{
		{[]string{"smoke", "--trials", "1"}, []string{"--trials", "1", "smoke"}},
		{[]string{"--trials", "1", "smoke"}, []string{"--trials", "1", "smoke"}},
		{[]string{"smoke", "--strict"}, []string{"--strict", "smoke"}},
		{[]string{"smoke", "--config", "x.yaml", "--strict", "--trials", "2"}, []string{"--config", "x.yaml", "--strict", "--trials", "2", "smoke"}},
	}
	for _, c := range cases {
		if got := reorderFlags(fs, c.in); !reflect.DeepEqual(got, c.want) {
			t.Errorf("reorderFlags(%v) = %v, want %v", c.in, got, c.want)
		}
	}
}

func TestRunRejectsUnknownSandboxNet(t *testing.T) {
	var out, errOut bytes.Buffer
	code := runCLI([]string{"run", "smoke", "--sandbox-net", "bogus"}, &out, &errOut)
	if code != 2 {
		t.Fatalf("exit = %d, want 2; stderr = %s", code, errOut.String())
	}
	if !strings.Contains(errOut.String(), `--sandbox-net "bogus" must be one of off, on, install, proxy`) {
		t.Errorf("stderr = %q", errOut.String())
	}
}

// A confined network mode without agentbox would silently run on the host
// network, so the run is refused instead (exit 2).
func TestRunSandboxNetWithoutAgentboxIsRejected(t *testing.T) {
	if sandbox.Agentbox().Available(context.Background()) {
		t.Skip("agentbox is available on this machine")
	}
	dir := t.TempDir()
	t.Chdir(dir)
	write(t, "gauntlet.yaml", `schema: 1
profiles:
  - name: fake
    agent: fake
    command: 'fake {{prompt_file}}'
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
  wall_time: 1m
`)

	var out, errOut bytes.Buffer
	code := runCLI([]string{"run", "smoke", "--sandbox-net", "proxy"}, &out, &errOut)
	if code != 2 {
		t.Fatalf("exit = %d, want 2; stderr = %s", code, errOut.String())
	}
	if !strings.Contains(errOut.String(), "--sandbox-net proxy needs agentbox") {
		t.Errorf("stderr = %q", errOut.String())
	}
}

func TestDashboardHostsWarnsOffLoopback(t *testing.T) {
	cases := []struct {
		addr       string
		wantWarn   bool
		wantHost   string
		unwantHost string
	}{
		{"127.0.0.1:8080", false, "127.0.0.1", "*"},
		{"localhost:8080", false, "localhost", "*"},
		{"192.168.1.5:8080", true, "192.168.1.5", ""},
		{"0.0.0.0:8080", true, "*", ""},
	}
	for _, c := range cases {
		var errOut bytes.Buffer
		hosts := dashboardHosts(c.addr, &errOut)
		if got := strings.Contains(errOut.String(), "not loopback"); got != c.wantWarn {
			t.Errorf("dashboardHosts(%q) warning = %v, want %v; stderr = %q", c.addr, got, c.wantWarn, errOut.String())
		}
		if !slices.Contains(hosts, c.wantHost) {
			t.Errorf("dashboardHosts(%q) = %v, want it to contain %q", c.addr, hosts, c.wantHost)
		}
		if c.unwantHost != "" && slices.Contains(hosts, c.unwantHost) {
			t.Errorf("dashboardHosts(%q) = %v, should not contain %q", c.addr, hosts, c.unwantHost)
		}
	}
}

func TestRunRejectsBadSandboxMemory(t *testing.T) {
	cases := map[string]string{
		"48.5GiB": "not a whole number of bytes",
		"lots":    "not a whole number of bytes",
		"0":       "would ask the sandbox for no memory budget",
		"0GiB":    "would ask the sandbox for no memory budget",
	}
	for value, want := range cases {
		var out, errOut bytes.Buffer
		code := runCLI([]string{"run", "smoke", "--sandbox-memory", value}, &out, &errOut)
		if code != 2 {
			t.Errorf("--sandbox-memory %s: exit = %d, want 2; stderr = %s", value, code, errOut.String())
			continue
		}
		if !strings.Contains(errOut.String(), want) {
			t.Errorf("--sandbox-memory %s: stderr = %q, want %q", value, errOut.String(), want)
		}
	}
}

// A budget nothing can enforce must not be recorded as if it applied, which is
// the same rule the network mode follows.
func TestRunSandboxMemoryWithoutAgentboxIsRejected(t *testing.T) {
	if sandbox.Agentbox().Available(context.Background()) {
		t.Skip("agentbox is available on this machine")
	}
	dir := t.TempDir()
	t.Chdir(dir)
	write(t, "gauntlet.yaml", `schema: 1
profiles:
  - name: fake
    agent: fake
    command: 'fake {{prompt_file}}'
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
  wall_time: 1m
`)

	var out, errOut bytes.Buffer
	code := runCLI([]string{"run", "smoke", "--sandbox-memory", "48GiB"}, &out, &errOut)
	if code != 2 {
		t.Fatalf("exit = %d, want 2; stderr = %s", code, errOut.String())
	}
	if !strings.Contains(errOut.String(), "--sandbox-memory needs agentbox") {
		t.Errorf("stderr = %q", errOut.String())
	}
}

func TestReorderFlagsLetsParseSucceedInDocumentedOrder(t *testing.T) {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	trials := fs.Int("trials", 0, "")
	if err := fs.Parse(reorderFlags(fs, []string{"smoke", "--trials", "3"})); err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if fs.NArg() != 1 || fs.Arg(0) != "smoke" || *trials != 3 {
		t.Fatalf("NArg=%d arg0=%q trials=%d", fs.NArg(), fs.Arg(0), *trials)
	}
}

func TestSelectTasksNarrowsTheSuite(t *testing.T) {
	newSuite := func() *suite.Suite {
		return &suite.Suite{Name: "s", Entries: []suite.Entry{
			{Task: model.Task{ID: "a"}},
			{Task: model.Task{ID: "b"}},
			{Task: model.Task{ID: "c"}},
		}}
	}

	s := newSuite()
	if err := selectTasks(s, "c, a"); err != nil {
		t.Fatalf("selectTasks: %v", err)
	}
	var kept []string
	for _, e := range s.Entries {
		kept = append(kept, e.Task.ID)
	}
	if !reflect.DeepEqual(kept, []string{"a", "c"}) {
		t.Errorf("kept %v, want [a c] in suite order", kept)
	}

	s = newSuite()
	if err := selectTasks(s, ""); err != nil || len(s.Entries) != 3 {
		t.Errorf("empty filter: err=%v entries=%d, want all 3", err, len(s.Entries))
	}

	s = newSuite()
	if err := selectTasks(s, "a,nope"); err == nil || !strings.Contains(err.Error(), `unknown task "nope"`) {
		t.Errorf("err = %v, want unknown task", err)
	}

	if err := selectTasks(newSuite(), ","); err == nil || !strings.Contains(err.Error(), "lists no task ids") {
		t.Errorf("err = %v, want no task ids", err)
	}
}

func TestRunRejectsUnknownTask(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	write(t, "gauntlet.yaml", `schema: 1
profiles:
  - name: fake
    agent: fake
    command: 'fake {{prompt_file}}'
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
  wall_time: 1m
`)

	var out, errOut bytes.Buffer
	code := runCLI([]string{"run", "smoke", "--task", "nope"}, &out, &errOut)
	if code != 2 {
		t.Fatalf("exit = %d, want 2; stderr = %s", code, errOut.String())
	}
	if !strings.Contains(errOut.String(), `unknown task "nope"`) {
		t.Errorf("stderr = %q", errOut.String())
	}
}
