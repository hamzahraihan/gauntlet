package tui

import (
	"context"
	"errors"
	"fmt"

	tea "charm.land/bubbletea/v2"

	gauntletmodel "github.com/hamzahraihan/gauntlet/internal/model"
)

// launchRowKind identifies what one launch-screen row controls.
type launchRowKind int

const (
	rowSuite launchRowKind = iota
	rowTask
	rowProfile
	rowTrials
	rowParallel
	rowOffline
	rowStrict
	rowRun
)

// launchRow is one row of the launch screen. index is the suite/task/profile
// position for those kinds, unused for the scalar rows.
type launchRow struct {
	kind  launchRowKind
	index int
}

// launchRows lists every row in display order: suites, the selected suite's
// tasks, profiles, then the scalar options and finally the Run button.
func (m model) launchRows() []launchRow {
	var rows []launchRow
	for i := range m.suites {
		rows = append(rows, launchRow{kind: rowSuite, index: i})
	}
	for i := range m.suiteTasks() {
		rows = append(rows, launchRow{kind: rowTask, index: i})
	}
	for i := range m.profiles {
		rows = append(rows, launchRow{kind: rowProfile, index: i})
	}
	rows = append(rows,
		launchRow{kind: rowTrials},
		launchRow{kind: rowParallel},
		launchRow{kind: rowOffline},
		launchRow{kind: rowStrict},
		launchRow{kind: rowRun},
	)
	return rows
}

// suiteTasks returns the selected suite's tasks, or nil when there is no
// suite to select.
func (m model) suiteTasks() []TaskInfo {
	if m.suiteIdx < 0 || m.suiteIdx >= len(m.suites) {
		return nil
	}
	return m.suites[m.suiteIdx].Tasks
}

// currentSuiteName returns the selected suite's name, or "" when none.
func (m model) currentSuiteName() string {
	if m.suiteIdx < 0 || m.suiteIdx >= len(m.suites) {
		return ""
	}
	return m.suites[m.suiteIdx].Name
}

// selectSuiteLocked selects suite i (clamped) and resets the task selection
// to all of that suite's tasks: tasks from another suite are meaningless.
func (m *model) selectSuiteLocked(i int) {
	if len(m.suites) == 0 {
		m.suiteIdx = 0
		m.selectedTasks = map[string]bool{}
		m.selectedProfiles = map[string]bool{}
		return
	}
	if i < 0 {
		i = 0
	}
	if i > len(m.suites)-1 {
		i = len(m.suites) - 1
	}
	m.suiteIdx = i
	m.selectedTasks = map[string]bool{}
	for _, t := range m.suites[i].Tasks {
		m.selectedTasks[t.ID] = true
	}
	if m.selectedProfiles == nil {
		m.selectedProfiles = map[string]bool{}
	}
}

// clampLaunchCursor keeps the cursor inside the current row list (the list
// shrinks when a suite with fewer tasks is selected).
func (m *model) clampLaunchCursor() {
	rows := m.launchRows()
	if m.launchCursor >= len(rows) {
		m.launchCursor = len(rows) - 1
	}
	if m.launchCursor < 0 {
		m.launchCursor = 0
	}
}

// updateLaunchKey handles keys on the launch screen. One cursor walks every
// row; up/down (and j/k) move it. space/enter toggle checkboxes, select a
// suite radio, or activate Run. left/right adjust the numeric rows (clamped
// 1..99), toggle checkbox rows, and step the suite radio; on the Run row
// they do nothing. enter/space on numeric rows do nothing.
func (m model) updateLaunchKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch {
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
	case keyIs(msg, "up", "k"):
		m.launchCursor--
	case keyIs(msg, "down", "j"):
		m.launchCursor++
	case keyIs(msg, "space", "enter"):
		return m.activateLaunchRow()
	case keyIs(msg, "left", "h"):
		m.adjustLaunchRow(-1)
	case keyIs(msg, "right", "l"):
		m.adjustLaunchRow(1)
	case keyIs(msg, "+"):
		m.adjustLaunchRow(1)
	case keyIs(msg, "-"):
		m.adjustLaunchRow(-1)
	default:
		return m, tea.RequestWindowSize
	}
	m.clampLaunchCursor()
	return m, tea.RequestWindowSize
}

// activateLaunchRow applies space/enter to the cursor row.
func (m model) activateLaunchRow() (tea.Model, tea.Cmd) {
	rows := m.launchRows()
	if m.launchCursor < 0 || m.launchCursor >= len(rows) {
		return m, tea.RequestWindowSize
	}
	row := rows[m.launchCursor]
	switch row.kind {
	case rowSuite:
		m.selectSuiteLocked(row.index)
	case rowTask:
		tasks := m.suiteTasks()
		if row.index >= 0 && row.index < len(tasks) {
			id := tasks[row.index].ID
			m.selectedTasks[id] = !m.selectedTasks[id]
		}
	case rowProfile:
		if row.index >= 0 && row.index < len(m.profiles) {
			name := m.profiles[row.index].Name
			m.selectedProfiles[name] = !m.selectedProfiles[name]
		}
	case rowOffline:
		m.offline = !m.offline
	case rowStrict:
		m.strict = !m.strict
	case rowRun:
		return m.startLaunch()
	case rowTrials, rowParallel:
		// Numeric rows are adjusted with left/right, not toggled.
	}
	m.clampLaunchCursor()
	return m, tea.RequestWindowSize
}

// adjustLaunchRow applies left/right (+/-) to the cursor row by delta (+1 for
// right/+, -1 for left/-): numeric rows step by delta, checkbox rows toggle,
// suite rows step the selection, the Run row ignores it.
func (m *model) adjustLaunchRow(delta int) {
	rows := m.launchRows()
	if m.launchCursor < 0 || m.launchCursor >= len(rows) {
		return
	}
	switch rows[m.launchCursor].kind {
	case rowSuite:
		m.selectSuiteLocked(m.suiteIdx + delta)
	case rowTrials:
		m.trials = clampCount(m.trials + delta)
	case rowParallel:
		m.parallel = clampCount(m.parallel + delta)
	case rowTask, rowProfile, rowOffline, rowStrict:
		m.toggleRow(rows[m.launchCursor])
	}
	m.clampLaunchCursor()
}

// toggleRow flips the given checkbox row in place.
func (m *model) toggleRow(row launchRow) {
	switch row.kind {
	case rowTask:
		tasks := m.suiteTasks()
		if row.index >= 0 && row.index < len(tasks) {
			id := tasks[row.index].ID
			m.selectedTasks[id] = !m.selectedTasks[id]
		}
	case rowProfile:
		if row.index >= 0 && row.index < len(m.profiles) {
			name := m.profiles[row.index].Name
			m.selectedProfiles[name] = !m.selectedProfiles[name]
		}
	case rowOffline:
		m.offline = !m.offline
	case rowStrict:
		m.strict = !m.strict
	}
}

func clampCount(n int) int {
	if n < 1 {
		return 1
	}
	if n > 99 {
		return 99
	}
	return n
}

// selectedTaskIDs returns the checked tasks of the selected suite, in suite
// order.
func (m model) selectedTaskIDs() []string {
	var ids []string
	for _, t := range m.suiteTasks() {
		if m.selectedTasks[t.ID] {
			ids = append(ids, t.ID)
		}
	}
	return ids
}

// selectedProfileNames returns the checked profiles, in profile order.
func (m model) selectedProfileNames() []string {
	var names []string
	for _, p := range m.profiles {
		if m.selectedProfiles[p.Name] {
			names = append(names, p.Name)
		}
	}
	return names
}

// startLaunch validates the form and starts a run. The launcher runs in a
// goroutine feeding a buffered channel (total+1 slots, so sends never block
// even after cancellation); Update consumes it one message at a time via
// waitCmd. Validation failures are a status line on the launch screen, never
// a half-started launch.
func (m model) startLaunch() (tea.Model, tea.Cmd) {
	if m.launcher == nil {
		m.notice = "launcher unavailable"
		return m, nil
	}
	if len(m.suites) == 0 {
		m.notice = "no suites found"
		return m, nil
	}
	tasks := m.selectedTaskIDs()
	profiles := m.selectedProfileNames()
	if len(tasks) == 0 || len(profiles) == 0 {
		m.notice = "select at least one task and profile"
		return m, nil
	}

	req := LaunchRequest{
		Suite:        m.currentSuiteName(),
		TaskIDs:      tasks,
		ProfileNames: profiles,
		Trials:       m.trials,
		Parallel:     m.parallel,
		Offline:      m.offline,
		Strict:       m.strict,
	}
	total := len(tasks) * len(profiles) * m.trials

	ctx, cancel := context.WithCancel(m.context())
	events := make(chan tea.Msg, total+1)
	launcher := m.launcher
	go func() {
		res, err := launcher.Launch(ctx, req, func(t gauntletmodel.Trial) {
			select {
			case events <- trialDoneMsg{trial: t}:
			case <-ctx.Done():
			}
		})
		events <- launchDoneMsg{res: res, err: err}
		// Defensive pair for waitCmd's !ok branch: the done message
		// above is buffered and consumed first, so a closed channel
		// only surfaces if a consumer waits again after it.
		close(events)
	}()

	m.screen = screenRunning
	m.events = events
	m.cancel = cancel
	m.total = total
	m.completed = 0
	m.trialLines = nil
	m.cancelling = false
	m.notice = ""
	m.pendingNotice = ""
	return m, m.waitCmd()
}

// waitCmd returns the command that blocks for the next launch event. It is
// re-issued after every trialDoneMsg until launchDoneMsg ends the launch.
func (m model) waitCmd() tea.Cmd {
	events := m.events
	return func() tea.Msg {
		msg, ok := <-events
		if !ok {
			return launchDoneMsg{err: errors.New("launch ended without result")}
		}
		return msg
	}
}

// handleLaunchDone ends a launch. Whenever the launch saved a run (a
// manifest ID is present), that run is loaded for display (pendingDetail)
// — including cancelled or failed launches, whose incomplete trial set is
// still recorded work that must not be hidden. A launch error rides along
// as pendingNotice and surfaces on the run screen. Only a launch that
// saved nothing returns to the launch screen with the error as the status
// line. The launch context is always cancelled as cleanup.
func (m model) handleLaunchDone(msg launchDoneMsg) (tea.Model, tea.Cmd) {
	if m.cancel != nil {
		m.cancel()
		m.cancel = nil
	}
	m.events = nil
	if msg.res.Manifest.ID != "" && m.data != nil {
		m.pendingDetail = true
		if msg.err != nil {
			m.pendingNotice = sanitizeLine(msg.err.Error())
		}
		return m, m.loadRunCmd(msg.res.Manifest.ID)
	}
	m.screen = screenLaunch
	m.cancelling = false
	m.pendingNotice = ""
	switch {
	case msg.err != nil:
		m.notice = sanitizeLine(msg.err.Error())
	case m.data == nil:
		m.notice = "no data source"
	default:
		m.notice = "launch ended without a run"
	}
	return m, nil
}

// trialLine formats one finished trial for the running screen's tail.
func trialLine(t gauntletmodel.Trial) string {
	return fmt.Sprintf("%s · %s · %s · %s", t.TaskID, t.Profile, t.Outcome, t.Duration)
}
