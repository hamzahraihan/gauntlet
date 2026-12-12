// Package tui is Gauntlet's full-screen terminal interface: a viewer for
// recorded runs (report, trials, trace, compare) and a launcher for new runs.
//
// The TUI owns no persistence or execution of its own. Viewing goes through
// DataSource (satisfied by store.Store) and launching through Launcher; both
// are injected via Options so the package stays headless-testable: tests drive
// Update/View directly and execute the returned commands synchronously.
//
// Layout of the package mirrors the screen state machine: tui.go holds the
// model and Update routing, view.go renders, launch.go holds the launch-form
// state machine, and load.go holds the asynchronous loading commands. All IO
// happens in commands (goroutines owned by Bubble Tea), including the trial
// detail screen's log reads, which are bounded to the file tail.
package tui

import (
	"context"
	"time"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/list"
	"charm.land/bubbles/v2/progress"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"

	gauntletmodel "github.com/hamzahraihan/gauntlet/internal/model"
	"github.com/hamzahraihan/gauntlet/internal/store"
)

// DataSource is the read/write surface the viewer and launcher need from the
// store. store.Store already satisfies it.
type DataSource interface {
	List(ctx context.Context) ([]string, error)
	Load(ctx context.Context, runID string) (gauntletmodel.RunResult, error)
	LoadSpans(ctx context.Context, runID string) ([]gauntletmodel.Span, error)
	Baseline(ctx context.Context, suite string) (store.Baseline, error)
	SetBaseline(ctx context.Context, suite, runID string, cells []gauntletmodel.CellScore, at time.Time) error
}

// SuiteInfo describes one suite the launcher can offer: its tasks, in display
// order.
type SuiteInfo struct {
	Name  string
	Tasks []TaskInfo
}

// TaskInfo is one selectable task in a suite.
type TaskInfo struct {
	ID     string
	Repo   string
	Prompt string
}

// ProfileInfo is one selectable profile (a named way of invoking an agent).
type ProfileInfo struct {
	Name  string
	Agent string
}

// LaunchRequest is one launcher submission: a suite, the selected tasks and
// profiles, and the run's shape. It mirrors the CLI's run flags.
type LaunchRequest struct {
	Suite        string
	TaskIDs      []string
	ProfileNames []string
	Trials       int
	Parallel     int
	Offline      bool
	Strict       bool
}

// Launcher runs one gauntlet run and reports each finished trial through
// onTrial. It must honour ctx cancellation: the running screen cancels the
// context on ctrl+c/q and waits for Launch to return.
type Launcher interface {
	Launch(ctx context.Context, req LaunchRequest, onTrial func(gauntletmodel.Trial)) (gauntletmodel.RunResult, error)
}

// Options configures the TUI. Data may be nil (viewer screens then show "no
// data source") and Launcher may be nil (launching is then disabled).
type Options struct {
	Data            DataSource
	Launcher        Launcher
	Suites          []SuiteInfo
	Profiles        []ProfileInfo
	DefaultTrials   int // 0 means 3
	DefaultParallel int // 0 means 2
	RunLimit        int // 0 means 20
	// Ctx bounds every load/launch operation the TUI starts. Run derives a
	// cancellable context when nil and cancels it as the program exits, so
	// quitting drops in-flight loads instead of abandoning them.
	Ctx context.Context
}

// screen identifies which view the model is showing.
type screen int

const (
	screenRuns screen = iota
	screenRun
	screenTrials
	screenTrial
	screenTrace
	screenCompare
	screenLaunch
	screenRunning
)

// runRow is one line of the runs list: the facts the CLI's `runs` listing and
// the dashboard index show, without holding the whole run.
type runRow struct {
	ID      string
	Suite   string
	Status  string
	Started time.Time
	Passed  int
	Ran     int
	NotRun  int
}

// Messages exchanged between the load/launch commands and Update. Their names
// and fields are part of the package's internal contract with its tests.

type runsLoadedMsg struct {
	rows    []runRow
	total   int // runs recorded, before the limit
	skipped int // runs that failed to load individually
	err     error
}

type trialDetailLoadedMsg struct {
	text string
	gen  int
}

type runLoadedMsg struct {
	res gauntletmodel.RunResult
	err error
}

type traceLoadedMsg struct {
	text  string
	gen   int
	runID string
}

type compareLoadedMsg struct {
	text  string
	gen   int
	runID string
}

type noticeMsg struct {
	text string
}

type trialDoneMsg struct {
	trial gauntletmodel.Trial
}

type launchDoneMsg struct {
	res gauntletmodel.RunResult
	err error
}

// model is the whole TUI state: one Bubble Tea model switching screens. The
// screen lists a screen needs (runs, trials) are rebuilt when their data
// arrives; the single viewport is re-filled on every screen entry.
type model struct {
	data     DataSource
	launcher Launcher
	suites   []SuiteInfo
	profiles []ProfileInfo
	ctx      context.Context

	runLimit int

	width  int
	height int

	screen screen

	runsList   list.Model
	trialsList list.Model
	vp         viewport.Model
	progress   progress.Model
	help       help.Model

	notice string

	runsLoaded bool
	rows       []runRow
	current    gauntletmodel.RunResult

	traceText   string
	compareText string

	// pendingDetail is set while a just-launched run is being loaded for
	// display; needRunsRefresh marks that returning to the runs list must
	// reload it so the new run appears. pendingNotice carries a launch
	// error (cancelled/failed launch that still saved a run) across that
	// load so it surfaces on the run screen instead of being dropped.
	pendingDetail   bool
	pendingNotice   string
	needRunsRefresh bool

	// traceGen/compareGen invalidate stale asynchronous trace/compare
	// results: each request bumps its counter, and a result is applied
	// only while its generation is still current for the run on screen.
	traceGen   int
	compareGen int
	trialGen   int

	// Launch-form state (screenLaunch).
	suiteIdx         int
	selectedTasks    map[string]bool
	selectedProfiles map[string]bool
	trials           int
	parallel         int
	offline          bool
	strict           bool
	launchCursor     int

	// Running state (screenRunning).
	events       chan tea.Msg
	cancel       context.CancelFunc
	total        int
	completed    int
	trialLines   []string
	cancelling   bool
	currentTrial gauntletmodel.Trial
}

// New builds the initial TUI model for opts: the runs screen, sized 80x24
// until the first WindowSizeMsg arrives. Zero-valued numeric options take
// their documented defaults.
func New(opts Options) tea.Model {
	trials := opts.DefaultTrials
	if trials <= 0 {
		trials = 3
	}
	parallel := opts.DefaultParallel
	if parallel <= 0 {
		parallel = 2
	}
	runLimit := opts.RunLimit
	if runLimit <= 0 {
		runLimit = 20
	}
	ctx := opts.Ctx
	if ctx == nil {
		ctx = context.Background()
	}

	m := model{
		data:     opts.Data,
		launcher: opts.Launcher,
		suites:   opts.Suites,
		profiles: opts.Profiles,
		ctx:      ctx,
		runLimit: runLimit,

		width:  80,
		height: 24,
		screen: screenRuns,

		trials:   trials,
		parallel: parallel,
	}

	m.runsList = newList(m.bodyWidth(), m.bodyHeight())
	m.trialsList = newList(m.bodyWidth(), m.bodyHeight())
	m.vp = viewport.New(viewport.WithWidth(m.bodyWidth()), viewport.WithHeight(m.bodyHeight()))
	m.progress = progress.New(progress.WithWidth(progressWidth(m.bodyWidth())), progress.WithDefaultBlend())
	m.help = help.New()
	m.help.SetWidth(m.bodyWidth())

	m.selectSuiteLocked(0)
	for _, p := range m.profiles {
		m.selectedProfiles[p.Name] = true
	}
	return m
}

// context returns the model's operation context, guarding zero-value models.
func (m model) context() context.Context {
	if m.ctx != nil {
		return m.ctx
	}
	return context.Background()
}

// Run runs the TUI as a full-screen Bubble Tea program and returns the
// program's error, if any. The program context is cancelled when Run
// returns, so quitting (or an external cancel via Options.Ctx) aborts
// in-flight loads rather than leaving them running against a dead screen.
func Run(opts Options) error {
	if opts.Ctx == nil {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		opts.Ctx = ctx
	}
	_, err := tea.NewProgram(New(opts), tea.WithContext(opts.Ctx)).Run()
	return err
}

// newList builds a single-column list with the chrome (title, status bar,
// filter, help, pagination) turned off: the TUI supplies its own header and
// footer, and the list's quit bindings are disabled because Update handles
// q/ctrl+c/esc per screen.
func newList(w, h int) list.Model {
	l := list.New(nil, list.NewDefaultDelegate(), w, h)
	l.SetShowTitle(false)
	l.SetShowStatusBar(false)
	l.SetShowHelp(false)
	l.SetShowFilter(false)
	l.SetFilteringEnabled(false)
	l.SetShowPagination(false)
	l.DisableQuitKeybindings()
	return l
}

// Init starts the initial runs load. With no data source there is nothing to
// load and the runs screen explains itself.
func (m model) Init() tea.Cmd {
	if m.data == nil {
		return nil
	}
	return m.loadRunsCmd()
}

// Update routes every message: window resizes, the asynchronous result
// messages from load.go/launch.go, keypresses (per-screen handling in
// updateKey), and everything else to the active screen's component.
func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		if msg.Width > 0 {
			m.width = msg.Width
		}
		if msg.Height > 0 {
			m.height = msg.Height
		}
		m.resize()
		return m, nil

	case runsLoadedMsg:
		if msg.err != nil {
			m.notice = sanitizeLine(msg.err.Error())
			return m, nil
		}
		m.rows = msg.rows
		m.runsLoaded = true
		m.notice = runsListNotice(len(msg.rows), msg.total, msg.skipped)
		items := make([]list.Item, 0, len(msg.rows))
		for _, r := range msg.rows {
			items = append(items, runItem{row: r})
		}
		_ = m.runsList.SetItems(items)
		return m, nil

	case runLoadedMsg:
		return m.handleRunLoaded(msg)

	case trialDetailLoadedMsg:
		if msg.gen != m.trialGen || m.screen != screenTrial {
			return m, nil
		}
		m.setViewportContent(msg.text)
		return m, nil

	case traceLoadedMsg:
		// Drop stale results: a newer request superseded this one, the
		// run changed under it, or the user already navigated away from
		// the run screen it was loaded for.
		if msg.gen != m.traceGen || msg.runID != m.current.Manifest.ID || m.screen != screenRun {
			return m, nil
		}
		m.traceText = sanitizeText(msg.text)
		m.screen = screenTrace
		m.notice = ""
		m.setViewportContent(m.traceText)
		return m, nil

	case compareLoadedMsg:
		if msg.gen != m.compareGen || msg.runID != m.current.Manifest.ID || m.screen != screenRun {
			return m, nil
		}
		m.compareText = sanitizeText(msg.text)
		m.screen = screenCompare
		m.notice = ""
		m.setViewportContent(m.compareText)
		return m, nil

	case noticeMsg:
		m.notice = msg.text
		return m, nil

	case trialDoneMsg:
		m.completed++
		m.trialLines = append(m.trialLines, trialLine(msg.trial))
		if m.events != nil && m.screen == screenRunning {
			return m, m.waitCmd()
		}
		return m, nil

	case launchDoneMsg:
		return m.handleLaunchDone(msg)

	case tea.KeyPressMsg:
		return m.updateKey(msg)

	default:
		return m.updateComponent(msg)
	}
}

// handleRunLoaded stores a freshly loaded run, aggregates its cells exactly
// as cmdReport does, rebuilds the trials list and opens the run screen. A
// failure while loading a just-launched run returns to the launch screen;
// any other failure stays put and shows as a notice.
func (m model) handleRunLoaded(msg runLoadedMsg) (tea.Model, tea.Cmd) {
	if msg.err != nil {
		m.notice = sanitizeLine(msg.err.Error())
		if m.pendingDetail {
			m.pendingDetail = false
			m.pendingNotice = ""
			m.needRunsRefresh = true
			m.screen = screenLaunch
		}
		return m, nil
	}
	m.current = msg.res
	m.current.Cells = aggregate(m.current.Trials)
	m.buildTrialsList()
	m.notice = m.pendingNotice
	m.pendingNotice = ""
	m.screen = screenRun
	m.setViewportContent(reportText(m.current))
	if m.pendingDetail {
		m.pendingDetail = false
		m.needRunsRefresh = true
	}
	return m, nil
}

// updateComponent delegates non-key messages (mouse, progress frames, list
// internals) to the component the current screen is showing.
func (m model) updateComponent(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch m.screen {
	case screenRuns:
		var cmd tea.Cmd
		m.runsList, cmd = m.runsList.Update(msg)
		return m, cmd
	case screenTrials:
		var cmd tea.Cmd
		m.trialsList, cmd = m.trialsList.Update(msg)
		return m, cmd
	case screenRun, screenTrial, screenTrace, screenCompare:
		var cmd tea.Cmd
		m.vp, cmd = m.vp.Update(msg)
		return m, cmd
	case screenRunning:
		var cmd tea.Cmd
		m.progress, cmd = m.progress.Update(msg)
		return m, cmd
	}
	return m, nil
}

// updateKey handles one keypress. Global rules first: ctrl+c and q quit from
// every screen except screenRunning, where they cancel the launch instead
// and the screen stays until launchDoneMsg arrives. esc means "back" per
// screen (and nothing on the runs screen). Everything else is per-screen.
//
// Keypresses that produce no other command return tea.RequestWindowSize so
// layouts self-heal on platforms (Windows) where resize messages may not be
// delivered unprompted. Commands with a caller-visible contract — quit and
// the load/launch commands — are returned unwrapped so executing them yields
// exactly their message (tea.QuitMsg, runsLoadedMsg, ...). Per-keypress
// RequestWindowSize is an accepted Windows trade-off pending manual resize
// validation.
func (m model) updateKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	if m.screen == screenRunning {
		if keyIs(msg, "ctrl+c", "q") {
			if m.cancel != nil {
				m.cancel()
			}
			m.cancelling = true
		}
		// esc and everything else are ignored while running.
		return m, tea.RequestWindowSize
	}

	if keyIs(msg, "ctrl+c", "q") {
		return m, tea.Quit
	}

	switch m.screen {
	case screenRuns:
		return m.updateRunsKey(msg)
	case screenRun:
		return m.updateRunKey(msg)
	case screenTrials:
		return m.updateTrialsKey(msg)
	case screenTrial:
		if keyIs(msg, "esc") {
			m.notice = ""
			m.screen = screenTrials
			return m, tea.RequestWindowSize
		}
		return m.delegateViewport(msg)
	case screenTrace, screenCompare:
		if keyIs(msg, "esc") {
			m.toRunScreen()
			return m, tea.RequestWindowSize
		}
		return m.delegateViewport(msg)
	case screenLaunch:
		return m.updateLaunchKey(msg)
	}
	return m, tea.RequestWindowSize
}

func (m model) updateRunsKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch {
	case keyIs(msg, "enter"):
		if m.data == nil {
			m.notice = "no data source"
			return m, nil
		}
		item, ok := m.runsList.SelectedItem().(runItem)
		if !ok {
			return m, tea.RequestWindowSize
		}
		return m, m.loadRunCmd(item.row.ID)
	case keyIs(msg, "r"):
		if m.launcher == nil {
			m.notice = "launcher unavailable"
			return m, nil
		}
		m.notice = ""
		m.screen = screenLaunch
		return m, tea.RequestWindowSize
	case keyIs(msg, "esc"):
		// Nothing to go back to.
		return m, tea.RequestWindowSize
	}
	var cmd tea.Cmd
	m.runsList, cmd = m.runsList.Update(msg)
	if cmd != nil {
		return m, cmd
	}
	return m, tea.RequestWindowSize
}

func (m model) updateRunKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch {
	case keyIs(msg, "t"):
		m.screen = screenTrials
		m.buildTrialsList()
		return m, tea.RequestWindowSize
	case keyIs(msg, "x"):
		if m.data == nil {
			m.notice = "no data source"
			return m, nil
		}
		m.traceGen++
		return m, m.loadTraceCmd(m.current.Manifest.ID)
	case keyIs(msg, "c"):
		if m.data == nil {
			m.notice = "no data source"
			return m, nil
		}
		m.compareGen++
		return m, m.loadCompareCmd()
	case keyIs(msg, "B"):
		if m.data == nil {
			m.notice = "no data source"
			return m, nil
		}
		return m, m.setBaselineCmd(m.current.Manifest.Suite, m.current.Manifest.ID, m.current.Cells)
	case keyIs(msg, "esc"):
		m.notice = ""
		m.screen = screenRuns
		if m.needRunsRefresh {
			m.needRunsRefresh = false
			if m.data != nil {
				return m, m.loadRunsCmd()
			}
		}
		return m, tea.RequestWindowSize
	}
	return m.delegateViewport(msg)
}

func (m model) updateTrialsKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch {
	case keyIs(msg, "enter"):
		item, ok := m.trialsList.SelectedItem().(trialItem)
		if !ok {
			return m, tea.RequestWindowSize
		}
		m.currentTrial = item.trial
		m.screen = screenTrial
		m.trialGen++
		m.setViewportContent("loading…\n")
		return m, m.loadTrialDetailCmd(item.trial, m.trialGen)
	case keyIs(msg, "esc"):
		m.toRunScreen()
		return m, tea.RequestWindowSize
	}
	var cmd tea.Cmd
	m.trialsList, cmd = m.trialsList.Update(msg)
	if cmd != nil {
		return m, cmd
	}
	return m, tea.RequestWindowSize
}

// toRunScreen returns to the run screen with its report restored in the
// shared viewport.
func (m *model) toRunScreen() {
	m.notice = ""
	m.screen = screenRun
	m.setViewportContent(reportText(m.current))
}

func (m model) delegateViewport(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	m.vp, cmd = m.vp.Update(msg)
	if cmd != nil {
		return m, cmd
	}
	return m, tea.RequestWindowSize
}

// buildTrialsList (re)builds the trials list from the current run, in stored
// order.
func (m *model) buildTrialsList() {
	items := make([]list.Item, 0, len(m.current.Trials))
	for _, t := range m.current.Trials {
		items = append(items, trialItem{trial: t})
	}
	_ = m.trialsList.SetItems(items)
}

// setViewportContent replaces the viewport text and returns to the top.
func (m *model) setViewportContent(text string) {
	m.vp.SetContent(text)
	m.vp.GotoTop()
}

// resize pushes the current width/height into every component.
func (m *model) resize() {
	w, h := m.bodyWidth(), m.bodyHeight()
	m.runsList.SetSize(w, h)
	m.trialsList.SetSize(w, h)
	m.vp.SetWidth(w)
	m.vp.SetHeight(h)
	m.progress.SetWidth(progressWidth(w))
	m.help.SetWidth(w)
}

// bodyWidth is the usable width, guarding the pre-first-WindowSizeMsg phase.
func (m model) bodyWidth() int {
	if m.width <= 0 {
		return 80
	}
	return m.width
}

// bodyHeight is the usable height: the frame is header, notice line, body,
// footer.
func (m model) bodyHeight() int {
	h := m.height - 3
	if h < 3 {
		h = 3
	}
	return h
}

// progressWidth caps the progress bar so it does not stretch edge to edge on
// wide terminals.
func progressWidth(w int) int {
	pw := w - 4
	if pw > 60 {
		pw = 60
	}
	if pw < 10 {
		pw = 10
	}
	return pw
}

// keyIs reports whether a keypress matches any of the given keystroke names
// (as returned by KeyPressMsg.String). It also accepts the raw rune forms a
// caller may construct directly: Text, Code and ShiftedCode, so
// tea.KeyPressMsg{Code: 'B'} matches "B" and a space key matches "space"
// however it was built.
func keyIs(msg tea.KeyPressMsg, names ...string) bool {
	s := msg.String()
	k := msg.Key()
	alts := []string{"", k.Text}
	if k.Code != 0 {
		alts = append(alts, string(k.Code))
	}
	if k.ShiftedCode != 0 {
		alts = append(alts, string(k.ShiftedCode))
	}
	for _, n := range names {
		if s == n {
			return true
		}
		for _, a := range alts {
			if a != "" && a == n {
				return true
			}
		}
		switch n {
		case "space":
			if k.Code == tea.KeySpace {
				return true
			}
		case "enter":
			if k.Code == tea.KeyEnter || k.Code == tea.KeyReturn {
				return true
			}
		case "esc":
			if k.Code == tea.KeyEscape || k.Code == tea.KeyEsc {
				return true
			}
		case "ctrl+c":
			if k.Mod&tea.ModCtrl != 0 && (k.Code == 'c' || k.Code == 'C') {
				return true
			}
		}
	}
	return false
}

// Keybindings used by the footers. They are built once; help renders them in
// order.
var (
	bindQuit = key.NewBinding(
		key.WithKeys("q", "ctrl+c"),
		key.WithHelp("q", "quit"),
	)
	bindCancelLaunch = key.NewBinding(
		key.WithKeys("q", "ctrl+c"),
		key.WithHelp("ctrl+c/q", "cancel launch"),
	)
)

func quitBinding() key.Binding { return bindQuit }
