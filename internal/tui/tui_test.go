package tui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"

	gauntletmodel "github.com/hamzahraihan/gauntlet/internal/model"
	"github.com/hamzahraihan/gauntlet/internal/store"
)

// fakeData is an in-memory DataSource. List returns insertion order (oldest
// first), matching store.Store.
type fakeData struct {
	mu        sync.Mutex
	runs      map[string]gauntletmodel.RunResult
	order     []string
	spans     map[string][]gauntletmodel.Span
	baselines map[string]store.Baseline
}

func newFakeData() *fakeData {
	return &fakeData{
		runs:      map[string]gauntletmodel.RunResult{},
		spans:     map[string][]gauntletmodel.Span{},
		baselines: map[string]store.Baseline{},
	}
}

func (f *fakeData) add(res gauntletmodel.RunResult) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.runs[res.Manifest.ID]; !ok {
		f.order = append(f.order, res.Manifest.ID)
	}
	f.runs[res.Manifest.ID] = res
}

func (f *fakeData) List(context.Context) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.order...), nil
}

func (f *fakeData) Load(_ context.Context, runID string) (gauntletmodel.RunResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	res, ok := f.runs[runID]
	if !ok {
		return gauntletmodel.RunResult{}, fmt.Errorf("run %q not found", runID)
	}
	return res, nil
}

func (f *fakeData) LoadSpans(_ context.Context, runID string) ([]gauntletmodel.Span, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.spans[runID], nil
}

func (f *fakeData) Baseline(_ context.Context, suite string) (store.Baseline, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	base, ok := f.baselines[suite]
	if !ok {
		return store.Baseline{}, store.ErrNoBaseline
	}
	return base, nil
}

func (f *fakeData) SetBaseline(_ context.Context, suite, runID string, cells []gauntletmodel.CellScore, at time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.baselines[suite] = store.Baseline{RunID: runID, Cells: cells, At: at}
	return nil
}

// fakeLauncher records its request, reports two canned trials, inserts the
// new run into the fake store (so the pending-detail load can find it) and
// returns it.
type fakeLauncher struct {
	data   *fakeData
	mu     sync.Mutex
	got    *LaunchRequest
	trials []gauntletmodel.Trial
}

func (l *fakeLauncher) Launch(ctx context.Context, req LaunchRequest, onTrial func(gauntletmodel.Trial)) (gauntletmodel.RunResult, error) {
	l.mu.Lock()
	r := req
	l.got = &r
	l.mu.Unlock()

	res := cannedRun("run-new", req.Suite, l.trials)
	l.data.add(res)
	for _, t := range l.trials {
		if err := ctx.Err(); err != nil {
			return gauntletmodel.RunResult{}, err
		}
		onTrial(t)
	}
	return res, nil
}

func cannedRun(id, suite string, trials []gauntletmodel.Trial) gauntletmodel.RunResult {
	return gauntletmodel.RunResult{
		Manifest: gauntletmodel.RunManifest{
			ID:        id,
			Suite:     suite,
			Status:    gauntletmodel.RunCompleted,
			StartedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		},
		Trials: trials,
	}
}

// sampleTrial is a passed trial whose agent log and diff.patch live in dir.
func sampleTrial(dir string) gauntletmodel.Trial {
	logPath := filepath.Join(dir, "agent.log")
	return gauntletmodel.Trial{
		TaskID:   "task-a",
		Profile:  "prof-1",
		Outcome:  gauntletmodel.Passed,
		Duration: 1500 * time.Millisecond,
		Steps: []gauntletmodel.StepRun{
			{Name: "agent", ExitCode: 0, Duration: 1400 * time.Millisecond, LogPath: logPath},
		},
	}
}

func testOptions(data *fakeData, launcher *fakeLauncher) Options {
	return Options{
		Data:     data,
		Launcher: launcher,
		Suites: []SuiteInfo{
			{Name: "suite-a", Tasks: []TaskInfo{{ID: "task-a"}, {ID: "task-b"}}},
			{Name: "suite-b", Tasks: []TaskInfo{{ID: "task-c"}}},
		},
		Profiles: []ProfileInfo{{Name: "prof-1", Agent: "opencode"}},
	}
}

func newModel(t *testing.T, opts Options) model {
	t.Helper()
	raw := New(opts)
	m, ok := raw.(model)
	if !ok {
		t.Fatalf("New() returned %T, want model", raw)
	}
	m, _ = send(m, tea.WindowSizeMsg{Width: 80, Height: 24})
	return m
}

func send(m model, msg tea.Msg) (model, tea.Cmd) {
	um, cmd := m.Update(msg)
	return um.(model), cmd
}

func execCmd(t *testing.T, cmd tea.Cmd) tea.Msg {
	t.Helper()
	if cmd == nil {
		t.Fatal("cmd is nil")
	}
	return cmd()
}

func viewOf(m model) string { return m.View().Content }

// keyOf builds a KeyPressMsg the way a tester at a terminal would produce it.
func keyOf(name string) tea.KeyPressMsg {
	switch name {
	case "enter":
		return tea.KeyPressMsg(tea.Key{Code: tea.KeyEnter})
	case "esc":
		return tea.KeyPressMsg(tea.Key{Code: tea.KeyEscape})
	case "up":
		return tea.KeyPressMsg(tea.Key{Code: tea.KeyUp})
	case "down":
		return tea.KeyPressMsg(tea.Key{Code: tea.KeyDown})
	case "left":
		return tea.KeyPressMsg(tea.Key{Code: tea.KeyLeft})
	case "right":
		return tea.KeyPressMsg(tea.Key{Code: tea.KeyRight})
	case "space":
		return tea.KeyPressMsg(tea.Key{Code: tea.KeySpace})
	case "ctrl+c":
		return tea.KeyPressMsg(tea.Key{Code: 'c', Mod: tea.ModCtrl})
	default:
		r := []rune(name)[0]
		return tea.KeyPressMsg(tea.Key{Code: r, Text: name, ShiftedCode: r})
	}
}

// loadedRunsModel drives Init to completion and returns a model on the runs
// screen with run-1 (and its sampled trial) recorded.
func loadedRunsModel(t *testing.T) (model, *fakeData, *fakeLauncher, string) {
	t.Helper()
	dir := t.TempDir()
	logPath := filepath.Join(dir, "agent.log")
	if err := os.WriteFile(logPath, []byte("agent log line hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "diff.patch"), []byte("patch content xyz\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	data := newFakeData()
	data.add(cannedRun("run-1", "suite-a", []gauntletmodel.Trial{sampleTrial(dir)}))
	data.add(cannedRun("run-2", "suite-a", nil))
	data.spans["run-1"] = []gauntletmodel.Span{{
		TraceID: "t1", SpanID: "s1", Name: "run-span",
		Start: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		End:   time.Date(2026, 1, 2, 3, 4, 6, 0, time.UTC),
	}}
	launcher := &fakeLauncher{data: data}
	m := newModel(t, testOptions(data, launcher))
	msg := execCmd(t, m.Init())
	if _, ok := msg.(runsLoadedMsg); !ok {
		t.Fatalf("Init cmd yielded %T, want runsLoadedMsg", msg)
	}
	m, _ = send(m, msg)
	return m, data, launcher, dir
}

func TestRunsListShowsNewestFirst(t *testing.T) {
	m, _, _, _ := loadedRunsModel(t)
	v := viewOf(m)
	if !strings.Contains(v, "run-1") || !strings.Contains(v, "suite-a") {
		t.Fatalf("runs view missing run/suite:\n%s", v)
	}
	if strings.Index(v, "run-2") > strings.Index(v, "run-1") {
		t.Fatalf("runs not newest-first:\n%s", v)
	}
}

func TestEnterOpensRunWithReport(t *testing.T) {
	m, _, _, _ := loadedRunsModel(t)
	// Cursor starts on run-2 (newest); move down is not needed to use run-1:
	// select the first item by going to start via up past the top is a no-op,
	// so instead press enter on run-2 and then check task rows via run-1 by
	// moving down once.
	m, _ = send(m, keyOf("down"))
	_, cmd := send(m, keyOf("enter"))
	msg := execCmd(t, cmd)
	if _, ok := msg.(runLoadedMsg); !ok {
		t.Fatalf("enter cmd yielded %T, want runLoadedMsg", msg)
	}
	m, _ = send(m, msg)
	if m.screen != screenRun {
		t.Fatalf("screen = %v, want screenRun", m.screen)
	}
	v := viewOf(m)
	if !strings.Contains(v, "task-a") {
		t.Fatalf("run view (report) missing task id:\n%s", v)
	}
	if !strings.Contains(v, "run-1") {
		t.Fatalf("run view missing run id:\n%s", v)
	}
}

func TestTrialDetailShowsLogAndPatchAndNA(t *testing.T) {
	m, _, _, _ := loadedRunsModel(t)
	m, _ = send(m, keyOf("down"))
	_, cmd := send(m, keyOf("enter"))
	m, _ = send(m, execCmd(t, cmd))

	m, _ = send(m, keyOf("t"))
	if m.screen != screenTrials {
		t.Fatalf("screen = %v, want screenTrials", m.screen)
	}
	if v := viewOf(m); !strings.Contains(v, "passed") || !strings.Contains(v, "task-a") {
		t.Fatalf("trials view missing outcome/task:\n%s", v)
	}

	m, cmd = send(m, keyOf("enter"))
	if m.screen != screenTrial {
		t.Fatalf("screen = %v, want screenTrial", m.screen)
	}
	detailMsg := execCmd(t, cmd)
	if _, ok := detailMsg.(trialDetailLoadedMsg); !ok {
		t.Fatalf("trial enter cmd yielded %T, want trialDetailLoadedMsg", detailMsg)
	}
	m, _ = send(m, detailMsg)
	v := viewOf(m)
	if !strings.Contains(v, "agent") || !strings.Contains(v, "agent log line hello") {
		t.Fatalf("trial detail missing agent log:\n%s", v)
	}
	if !strings.Contains(v, "patch content xyz") {
		t.Fatalf("trial detail missing diff.patch tail:\n%s", v)
	}
	if !strings.Contains(v, "n/a") {
		t.Fatalf("trial detail should show n/a for unknown cost/tokens:\n%s", v)
	}
	if strings.Contains(v, "$0.00") {
		t.Fatalf("nil cost rendered as $0.00:\n%s", v)
	}
}

func TestEscChainBackToRuns(t *testing.T) {
	m, _, _, _ := loadedRunsModel(t)
	m, _ = send(m, keyOf("down"))
	_, cmd := send(m, keyOf("enter"))
	m, _ = send(m, execCmd(t, cmd))
	m, _ = send(m, keyOf("t"))
	m, _ = send(m, keyOf("enter"))
	if m.screen != screenTrial {
		t.Fatalf("screen = %v, want screenTrial", m.screen)
	}
	m, _ = send(m, keyOf("esc"))
	if m.screen != screenTrials {
		t.Fatalf("after esc screen = %v, want screenTrials", m.screen)
	}
	m, _ = send(m, keyOf("esc"))
	if m.screen != screenRun {
		t.Fatalf("after esc screen = %v, want screenRun", m.screen)
	}
	m, _ = send(m, keyOf("esc"))
	if m.screen != screenRuns {
		t.Fatalf("after esc screen = %v, want screenRuns", m.screen)
	}
	if v := viewOf(m); !strings.Contains(v, "run-1") {
		t.Fatalf("back on runs view missing runs:\n%s", v)
	}
}

func TestTraceScreenLoadsSpans(t *testing.T) {
	m, _, _, _ := loadedRunsModel(t)
	m, _ = send(m, keyOf("down"))
	_, cmd := send(m, keyOf("enter"))
	m, _ = send(m, execCmd(t, cmd))

	m, cmd = send(m, keyOf("x"))
	msg := execCmd(t, cmd)
	if _, ok := msg.(traceLoadedMsg); !ok {
		t.Fatalf("'x' cmd yielded %T, want traceLoadedMsg", msg)
	}
	m, _ = send(m, msg)
	if m.screen != screenTrace {
		t.Fatalf("screen = %v, want screenTrace", m.screen)
	}
	if v := viewOf(m); !strings.Contains(v, "run-span") {
		t.Fatalf("trace view missing span:\n%s", v)
	}
}

func TestLaunchFlow(t *testing.T) {
	m, _, launcher, _ := loadedRunsModel(t)
	launcher.trials = []gauntletmodel.Trial{
		{TaskID: "task-a", Profile: "prof-1", Outcome: gauntletmodel.Passed, Duration: time.Second},
		{TaskID: "task-b", Profile: "prof-1", Outcome: gauntletmodel.Failed, Duration: 2 * time.Second},
	}

	m, _ = send(m, keyOf("r"))
	if m.screen != screenLaunch {
		t.Fatalf("screen = %v, want screenLaunch", m.screen)
	}
	if !m.selectedTasks["task-a"] || !m.selectedTasks["task-b"] {
		t.Fatalf("initial task selection = %v, want all selected", m.selectedTasks)
	}

	// Rows: suite-a, suite-b, task-a, task-b, prof-1, trials, parallel,
	// offline, strict, run.
	m, _ = send(m, keyOf("down")) // suite-b
	m, _ = send(m, keyOf("down")) // task-a
	m, _ = send(m, keyOf("down")) // task-b
	m, _ = send(m, keyOf("space"))
	if m.selectedTasks["task-b"] {
		t.Fatalf("task-b still selected after space: %v", m.selectedTasks)
	}
	m, _ = send(m, keyOf("down")) // prof-1
	m, _ = send(m, keyOf("down")) // trials row
	m, _ = send(m, keyOf("right"))
	if m.trials != 4 {
		t.Fatalf("trials = %d, want 4 after right arrow from default 3", m.trials)
	}
	for i := 0; i < 4; i++ { // parallel, offline, strict, run
		m, _ = send(m, keyOf("down"))
	}
	m, cmd := send(m, keyOf("enter"))
	if m.screen != screenRunning {
		t.Fatalf("screen = %v, want screenRunning", m.screen)
	}
	if cmd == nil {
		t.Fatal("launch enter returned nil cmd, want waitCmd")
	}

	// Drain: waitCmd blocks on the launch channel, so run each command in a
	// goroutine and fail fast on timeout instead of hanging.
	var runningView string
	sawLaunchDone, sawRunLoaded := false, false
	for i := 0; i < 50 && !sawRunLoaded; i++ {
		ch := make(chan tea.Msg, 1)
		c := cmd
		go func() { ch <- c() }()
		var msg tea.Msg
		select {
		case msg = <-ch:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for launch command result")
		}
		m, cmd = send(m, msg)
		switch msg.(type) {
		case trialDoneMsg:
			runningView = viewOf(m)
		case launchDoneMsg:
			sawLaunchDone = true
		case runLoadedMsg:
			sawRunLoaded = true
		}
	}
	if !sawLaunchDone {
		t.Fatal("never received launchDoneMsg")
	}
	if !sawRunLoaded {
		t.Fatal("never received runLoadedMsg after launch")
	}
	if m.completed != 2 {
		t.Fatalf("completed = %d, want 2", m.completed)
	}
	if !strings.Contains(runningView, "2/4 trials completed") {
		t.Fatalf("running view missing progress text:\n%s", runningView)
	}

	launcher.mu.Lock()
	got := launcher.got
	launcher.mu.Unlock()
	if got == nil {
		t.Fatal("launcher was never called")
	}
	if got.Suite != "suite-a" {
		t.Errorf("req.Suite = %q, want suite-a", got.Suite)
	}
	if len(got.TaskIDs) != 1 || got.TaskIDs[0] != "task-a" {
		t.Errorf("req.TaskIDs = %v, want [task-a]", got.TaskIDs)
	}
	if len(got.ProfileNames) != 1 || got.ProfileNames[0] != "prof-1" {
		t.Errorf("req.ProfileNames = %v, want [prof-1]", got.ProfileNames)
	}
	if got.Trials != 4 {
		t.Errorf("req.Trials = %d, want 4", got.Trials)
	}

	if m.screen != screenRun {
		t.Fatalf("after launch drain screen = %v, want screenRun", m.screen)
	}
	if v := viewOf(m); !strings.Contains(v, "run-new") {
		t.Fatalf("landed run view missing run-new:\n%s", v)
	}
}

func TestLaunchValidationRequiresTaskAndProfile(t *testing.T) {
	m, _, launcher, _ := loadedRunsModel(t)
	m, _ = send(m, keyOf("r"))
	// Down to the profile row (suite-a, suite-b, task-a, task-b, prof-1) and
	// toggle it off.
	for i := 0; i < 4; i++ {
		m, _ = send(m, keyOf("down"))
	}
	m, _ = send(m, keyOf("space"))
	// Down to the Run row: trials, parallel, offline, strict, run.
	for i := 0; i < 5; i++ {
		m, _ = send(m, keyOf("down"))
	}
	m, cmd := send(m, keyOf("enter"))
	if m.screen != screenLaunch {
		t.Fatalf("screen = %v, want to stay on screenLaunch", m.screen)
	}
	if cmd != nil {
		t.Fatalf("validation failure returned a cmd (%v), want nil", cmd)
	}
	if !strings.Contains(viewOf(m), "select at least one task and profile") {
		t.Fatalf("validation status line missing:\n%s", viewOf(m))
	}
	launcher.mu.Lock()
	defer launcher.mu.Unlock()
	if launcher.got != nil {
		t.Fatal("launcher called despite validation failure")
	}
}

func TestCtrlCQuitsFromRuns(t *testing.T) {
	m, _, _, _ := loadedRunsModel(t)
	_, cmd := send(m, keyOf("ctrl+c"))
	if cmd == nil {
		t.Fatal("ctrl+c returned nil cmd, want tea.Quit")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatalf("ctrl+c cmd yielded %T, want tea.QuitMsg", cmd())
	}
}

func TestNoDataSourceAndNoLauncher(t *testing.T) {
	m := newModel(t, Options{})
	if cmd := m.Init(); cmd != nil {
		t.Fatalf("Init with no data source returned cmd %v, want nil", cmd)
	}
	if v := viewOf(m); !strings.Contains(v, "no data source") {
		t.Fatalf("runs view missing no-data-source text:\n%s", v)
	}
	m, _ = send(m, keyOf("r"))
	if m.screen != screenRuns {
		t.Fatalf("screen = %v, want to stay on screenRuns", m.screen)
	}
	if !strings.Contains(viewOf(m), "launcher unavailable") {
		t.Fatalf("missing launcher-unavailable notice:\n%s", viewOf(m))
	}
}

func TestReadTailTruncates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "big.log")
	body := strings.Repeat("a", maxTailBytes) + "TAIL"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	tail, err := readTail(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(tail, "[truncated]\n") {
		t.Fatalf("tail missing truncation prefix: %.20q", tail)
	}
	if !strings.HasSuffix(tail, "TAIL") {
		t.Fatalf("tail missing end of file: %q", tail[len(tail)-10:])
	}
	if len(tail) != len("[truncated]\n")+maxTailBytes {
		t.Fatalf("tail length = %d, want %d", len(tail), len("[truncated]\n")+maxTailBytes)
	}
}

func TestSanitizeText(t *testing.T) {
	cases := []struct{ in, want string }{
		{"\x1b[31mred\x1b[0m plain", "red plain"},
		{"\x1b]0;window title\x07keep", "keep"},
		{"a\x00\x07b\rc\x7fd", "abcd"},
		{"line one\n\tindented", "line one\n\tindented"},
		{"plain ascii 123 !@#", "plain ascii 123 !@#"},
		{"trailing escape\x1b", "trailing escape"},
	}
	for _, c := range cases {
		if got := sanitizeText(c.in); got != c.want {
			t.Errorf("sanitizeText(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	if got := sanitizeLine("first\x1b[31m line\nsecond line"); got != "first line" {
		t.Errorf("sanitizeLine = %q, want %q", got, "first line")
	}
}

// C1 controls arrive UTF-8-encoded (0xc2 0x9b for CSI, 0xc2 0x9d for OSC,
// 0xc2 0x9c for ST) from agent logs and reasons, and a terminal that
// interprets 8-bit controls would execute them. They must not survive.
func TestSanitizeTextStripsC1Controls(t *testing.T) {
	cases := []struct{ in, want string }{
		{"\xc2\x9b2J", "2J"},
		{"\xc2\x9d0;window title\xc2\x9c", "0;window title"},
		{"before \xc2\x9b31m after", "before 31m after"},
	}
	for _, c := range cases {
		got := sanitizeText(c.in)
		if got != c.want {
			t.Errorf("sanitizeText(%q) = %q, want %q", c.in, got, c.want)
		}
		for _, r := range got {
			if r >= 0x80 && r <= 0x9f {
				t.Errorf("sanitizeText(%q) still contains C1 control %#U", c.in, r)
			}
		}
		for i := 0; i+1 < len(got); i++ {
			if got[i] == 0xc2 && got[i+1] >= 0x80 && got[i+1] <= 0x9f {
				t.Errorf("sanitizeText(%q) still contains C1 bytes %#x %#x", c.in, got[i], got[i+1])
			}
		}
	}
}

// The C1 filter must not touch printable multi-byte text, and invalid UTF-8
// keeps passing through byte for byte as before.
func TestSanitizeTextPreservesUnicodeAndInvalidUTF8(t *testing.T) {
	for _, in := range []string{
		"héllo wörld 日本語 └─ ✓ 🎉",
		"invalid \xff utf-8 \xc2 kept",
	} {
		if got := sanitizeText(in); got != in {
			t.Errorf("sanitizeText(%q) = %q, want unchanged", in, got)
		}
	}
}

func TestTrialDetailSanitizesUntrustedText(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "agent.log")
	if err := os.WriteFile(logPath, []byte("\x1b[31malert hello\x1b[0m\nsecond log line\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "diff.patch"), []byte("patch\x1b]8;;http://x\x07link\x1b]8;;\x07 end\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	trial := sampleTrial(dir)
	trial.Reason = "bad \x1b[31mreason\x1b[0m\nhidden-reason-tail"
	trial.Violations = []gauntletmodel.Violation{
		{Kind: "denied", Operation: "open", Path: "/etc/passwd", Raw: "\x1b[31mraw\x1b[0m syscalls"},
	}

	text := trialDetailText(trial)
	// The outcome word legitimately carries the TUI's own styling; the
	// untrusted sequences planted above must not survive.
	for _, seq := range []string{"\x1b[31m", "\x1b]8", "\x1b[0mraw"} {
		if strings.Contains(text, seq) {
			t.Fatalf("detail contains untrusted escape sequence %q:\n%q", seq, text)
		}
	}
	if strings.Contains(text, dir) {
		t.Fatalf("detail leaks the absolute log directory %q:\n%s", dir, text)
	}
	if !strings.Contains(text, "alert hello") || !strings.Contains(text, "log: agent.log") || !strings.Contains(text, "agent log (agent.log):") {
		t.Fatalf("detail missing sanitized log content or base-name log path:\n%s", text)
	}
	if !strings.Contains(text, "reason:   bad reason") {
		t.Fatalf("detail reason not sanitized to one line:\n%s", text)
	}
	if strings.Contains(text, "hidden-reason-tail") {
		t.Fatalf("detail shows second line of multi-line reason:\n%s", text)
	}
	if !strings.Contains(text, "raw syscalls") {
		t.Fatalf("detail missing sanitized violation raw text:\n%s", text)
	}
	if !strings.Contains(text, "diff.patch (diff.patch):") {
		t.Fatalf("detail diff header should show only the base name:\n%s", text)
	}
}

func openRun1(t *testing.T, m model) model {
	t.Helper()
	m, _ = send(m, keyOf("down"))
	_, cmd := send(m, keyOf("enter"))
	m, _ = send(m, execCmd(t, cmd))
	if m.screen != screenRun {
		t.Fatalf("screen = %v, want screenRun", m.screen)
	}
	return m
}

func TestStaleTraceAndCompareResultsDropped(t *testing.T) {
	m, _, _, _ := loadedRunsModel(t)
	m = openRun1(t, m)
	runID := m.current.Manifest.ID

	// A result from a superseded request (wrong generation) is dropped.
	m, _ = send(m, traceLoadedMsg{text: "stale trace\n", gen: m.traceGen + 99, runID: runID})
	if m.screen != screenRun || m.traceText != "" {
		t.Fatalf("stale-gen trace hijacked navigation: screen=%v traceText=%q", m.screen, m.traceText)
	}
	// A result for a different run is dropped even at the current generation.
	m, _ = send(m, compareLoadedMsg{text: "stale compare\n", gen: m.compareGen, runID: "run-other"})
	if m.screen != screenRun || m.compareText != "" {
		t.Fatalf("wrong-run compare hijacked navigation: screen=%v compareText=%q", m.screen, m.compareText)
	}

	// A result that arrives after the user navigated away is dropped.
	m, cmd := send(m, keyOf("x"))
	msg := execCmd(t, cmd)
	m, _ = send(m, keyOf("t"))
	m, _ = send(m, msg)
	if m.screen != screenTrials {
		t.Fatalf("late trace result landed: screen = %v, want screenTrials", m.screen)
	}

	// Back on the run screen the same request works again.
	m, _ = send(m, keyOf("esc"))
	m, cmd = send(m, keyOf("x"))
	m, _ = send(m, execCmd(t, cmd))
	if m.screen != screenTrace {
		t.Fatalf("fresh trace result not applied: screen = %v, want screenTrace", m.screen)
	}
	m, _ = send(m, keyOf("esc"))
	m, cmd = send(m, keyOf("c"))
	m, _ = send(m, execCmd(t, cmd))
	if m.screen != screenCompare {
		t.Fatalf("fresh compare result not applied: screen = %v, want screenCompare", m.screen)
	}
}

func TestCancelledLaunchStillLoadsSavedRun(t *testing.T) {
	m, data, _, _ := loadedRunsModel(t)
	data.add(cannedRun("run-partial", "suite-a", []gauntletmodel.Trial{
		{TaskID: "task-a", Profile: "prof-1", Outcome: gauntletmodel.NotRun},
	}))
	m.screen = screenRunning

	// A cancelled launch that still saved a run (manifest ID present)
	// loads that run instead of dropping it.
	m, cmd := send(m, launchDoneMsg{
		res: cannedRun("run-partial", "suite-a", nil),
		err: errors.New("context canceled\nsecond line must not show"),
	})
	msg := execCmd(t, cmd)
	if _, ok := msg.(runLoadedMsg); !ok {
		t.Fatalf("cancelled launch cmd yielded %T, want runLoadedMsg", msg)
	}
	m, _ = send(m, msg)
	if m.screen != screenRun {
		t.Fatalf("screen = %v, want screenRun (saved run must be shown)", m.screen)
	}
	if m.notice != "context canceled" {
		t.Fatalf("notice = %q, want the single-line launch error", m.notice)
	}

	// Returning to the runs list reloads it so the partial run appears.
	_, cmd = send(m, keyOf("esc"))
	msg = execCmd(t, cmd)
	if _, ok := msg.(runsLoadedMsg); !ok {
		t.Fatalf("esc cmd yielded %T, want runsLoadedMsg (refresh)", msg)
	}
	m, _ = send(m, msg)
	if v := viewOf(m); !strings.Contains(v, "run-partial") {
		t.Fatalf("refreshed runs view missing run-partial:\n%s", v)
	}
}

func TestLaunchEscRefreshesRunsWhenNeeded(t *testing.T) {
	m, _, _, _ := loadedRunsModel(t)
	m, _ = send(m, keyOf("r"))
	m.needRunsRefresh = true
	_, cmd := send(m, keyOf("esc"))
	msg := execCmd(t, cmd)
	if _, ok := msg.(runsLoadedMsg); !ok {
		t.Fatalf("esc from launcher yielded %T, want runsLoadedMsg (refresh)", msg)
	}
}

func TestTrialDetailLoadsAsyncAndStaleDropped(t *testing.T) {
	m, _, _, _ := loadedRunsModel(t)
	m = openRun1(t, m)
	m, _ = send(m, keyOf("t"))

	// Enter loads asynchronously: the screen shows a placeholder until the
	// loaded message arrives.
	m, cmd := send(m, keyOf("enter"))
	if m.screen != screenTrial {
		t.Fatalf("screen = %v, want screenTrial", m.screen)
	}
	if v := viewOf(m); !strings.Contains(v, "loading") || strings.Contains(v, "agent log line hello") {
		t.Fatalf("trial screen should show a loading placeholder first:\n%s", v)
	}
	msg := execCmd(t, cmd)

	// Navigating away before the result lands drops it.
	m, _ = send(m, keyOf("esc"))
	m, _ = send(m, msg)
	if m.screen != screenTrials {
		t.Fatalf("stale trial detail landed: screen = %v, want screenTrials", m.screen)
	}

	// Re-entering loads the detail normally.
	m, cmd = send(m, keyOf("enter"))
	m, _ = send(m, execCmd(t, cmd))
	if v := viewOf(m); !strings.Contains(v, "agent log line hello") {
		t.Fatalf("trial detail missing log after load:\n%s", v)
	}
}

func TestRunsListNoticeReportsSkippedAndTruncated(t *testing.T) {
	data := newFakeData()
	data.add(cannedRun("run-1", "suite-a", nil))
	data.add(cannedRun("run-bad", "suite-a", nil))
	delete(data.runs, "run-bad") // order keeps the ID; Load now fails
	data.add(cannedRun("run-2", "suite-a", nil))
	opts := testOptions(data, &fakeLauncher{data: data})
	opts.RunLimit = 2
	m := newModel(t, opts)
	m, _ = send(m, execCmd(t, m.Init()))

	if len(m.rows) != 2 {
		t.Fatalf("rows = %d, want 2 loaded runs", len(m.rows))
	}
	if want := "showing 2 of 3 runs; 1 unreadable"; m.notice != want {
		t.Fatalf("notice = %q, want %q", m.notice, want)
	}
	if v := viewOf(m); !strings.Contains(v, "1 unreadable") {
		t.Fatalf("runs view missing truncation notice:\n%s", v)
	}
}

func TestOptionsContextPropagatesToModel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := newModel(t, Options{Ctx: ctx})
	if m.context() != ctx {
		t.Fatal("model context is not the Options.Ctx")
	}
}

func TestTrialDetailFallsBackToLoggedStepForDiff(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "setup.log"), []byte("setup log hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "diff.patch"), []byte("fallback patch xyz\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	trial := sampleTrial(dir)
	trial.Steps = []gauntletmodel.StepRun{
		{Name: "setup", ExitCode: 0, LogPath: filepath.Join(dir, "setup.log")},
		{Name: "agent", ExitCode: 0}, // no log recorded for the agent step
	}
	text := trialDetailText(trial)
	if !strings.Contains(text, "agent log (setup.log):") || !strings.Contains(text, "setup log hello") {
		t.Fatalf("detail should fall back to the logged setup step:\n%s", text)
	}
	if !strings.Contains(text, "fallback patch xyz") {
		t.Fatalf("detail missing diff.patch beside the fallback log:\n%s", text)
	}
}

func TestTrialDetailNoLogAnywhereShowsDiffNA(t *testing.T) {
	trial := sampleTrial(t.TempDir())
	trial.Steps = []gauntletmodel.StepRun{{Name: "agent", ExitCode: 0}}
	text := trialDetailText(trial)
	if !strings.Contains(text, "agent log: n/a (no step log recorded)") {
		t.Fatalf("detail missing agent-log n/a:\n%s", text)
	}
	if !strings.Contains(text, "diff.patch: n/a (no step log recorded)") {
		t.Fatalf("detail missing diff.patch n/a:\n%s", text)
	}
}

func TestTrialDetailNotRunShowsDiffNA(t *testing.T) {
	trial := sampleTrial(t.TempDir())
	trial.Outcome = gauntletmodel.NotRun
	text := trialDetailText(trial)
	if !strings.Contains(text, "diff:     n/a") {
		t.Fatalf("not_run detail should show diff n/a:\n%s", text)
	}
	if strings.Contains(text, "file(s)") {
		t.Fatalf("not_run detail shows unknown diff counts as numbers:\n%s", text)
	}
}

func TestRunsListDescriptionShowsNotRun(t *testing.T) {
	res := cannedRun("run-x", "suite-a", []gauntletmodel.Trial{
		{TaskID: "task-a", Profile: "prof-1", Outcome: gauntletmodel.NotRun},
		{TaskID: "task-a", Profile: "prof-1", Outcome: gauntletmodel.NotRun},
		{TaskID: "task-a", Profile: "prof-1", Outcome: gauntletmodel.Passed},
	})
	row := summarizeRun(res)
	if row.NotRun != 2 {
		t.Fatalf("summarizeRun NotRun = %d, want 2", row.NotRun)
	}
	desc := runItem{row: row}.Description()
	if !strings.Contains(desc, "1/1 passed") || !strings.Contains(desc, "2 not run") {
		t.Fatalf("description = %q, want passed and not-run counts", desc)
	}

	allNotRun := summarizeRun(cannedRun("run-y", "suite-a", []gauntletmodel.Trial{
		{TaskID: "task-a", Profile: "prof-1", Outcome: gauntletmodel.NotRun},
		{TaskID: "task-a", Profile: "prof-1", Outcome: gauntletmodel.NotRun},
	}))
	desc = runItem{row: allNotRun}.Description()
	if !strings.Contains(desc, "0/0 passed") || !strings.Contains(desc, "2 not run") {
		t.Fatalf("all-not_run description = %q, must not read as just 0/0 passed", desc)
	}
}

func TestReadTailInvalidUTF8(t *testing.T) {
	path := filepath.Join(t.TempDir(), "small.log")
	data := []byte{0xff, 0xfe, 'h', 'i', '\n', 0xc3, 0x28, '\n'}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	tail, err := readTail(path)
	if err != nil {
		t.Fatal(err)
	}
	if !utf8.ValidString(tail) {
		t.Fatalf("tail is not valid UTF-8: %q", tail)
	}
	if !strings.Contains(tail, "hi") {
		t.Fatalf("tail lost valid content: %q", tail)
	}
	if strings.Contains(tail, "�") {
		t.Fatalf("tail contains replacement-char garbage: %q", tail)
	}
}

func TestNoticeClearedOnBackNavigation(t *testing.T) {
	m, _, _, _ := loadedRunsModel(t)
	m = openRun1(t, m)

	// A same-screen result (e.g. baseline set) shows on the run screen.
	m, _ = send(m, noticeMsg{text: "baseline set for suite \"suite-a\" (run-1)"})
	if m.notice == "" {
		t.Fatal("baseline notice should survive on the run screen")
	}

	// Trial detail back to the trials list clears it.
	m, _ = send(m, keyOf("t"))
	m, _ = send(m, keyOf("enter"))
	if m.screen != screenTrial {
		t.Fatalf("screen = %v, want screenTrial", m.screen)
	}
	m, _ = send(m, noticeMsg{text: "stale trial notice"})
	m, _ = send(m, keyOf("esc"))
	if m.screen != screenTrials {
		t.Fatalf("after esc screen = %v, want screenTrials", m.screen)
	}
	if m.notice != "" {
		t.Fatalf("notice after trial->trials esc = %q, want cleared", m.notice)
	}

	// Trials back to the run screen (toRunScreen) clears it too.
	m, _ = send(m, noticeMsg{text: "stale trials notice"})
	m, _ = send(m, keyOf("esc"))
	if m.screen != screenRun {
		t.Fatalf("after esc screen = %v, want screenRun", m.screen)
	}
	if m.notice != "" {
		t.Fatalf("notice after trials->run esc = %q, want cleared", m.notice)
	}

	// Run back to the runs list clears it.
	m, _ = send(m, noticeMsg{text: "baseline set for suite \"suite-a\" (run-1)"})
	m, _ = send(m, keyOf("esc"))
	if m.screen != screenRuns {
		t.Fatalf("after esc screen = %v, want screenRuns", m.screen)
	}
	if m.notice != "" {
		t.Fatalf("notice after run->runs esc = %q, want cleared", m.notice)
	}

	// Launch back to the runs list clears it.
	m, _ = send(m, keyOf("r"))
	if m.screen != screenLaunch {
		t.Fatalf("screen = %v, want screenLaunch", m.screen)
	}
	m, _ = send(m, noticeMsg{text: "stale launch notice"})
	m, _ = send(m, keyOf("esc"))
	if m.screen != screenRuns {
		t.Fatalf("after esc screen = %v, want screenRuns", m.screen)
	}
	if m.notice != "" {
		t.Fatalf("notice after launch->runs esc = %q, want cleared", m.notice)
	}
}

func TestProgramSmokeQuitOnQ(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	p := tea.NewProgram(New(Options{}),
		tea.WithInput(strings.NewReader("q")),
		tea.WithOutput(&bytes.Buffer{}),
		tea.WithWindowSize(80, 24),
		tea.WithContext(ctx),
	)
	if _, err := p.Run(); err != nil {
		t.Fatalf("program run: %v", err)
	}
}
