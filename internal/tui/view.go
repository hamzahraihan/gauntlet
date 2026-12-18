package tui

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/list"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	gauntletmodel "github.com/hamzahraihan/gauntlet/internal/model"
)

// Styles. Colour numbers are ANSI 256-colour indices: green 42 for passed,
// red 196 for failed/tampered, yellow 214 for timeout/budget, gray 240 for
// not_run and dim text.
var (
	headerStyle = lipgloss.NewStyle().Bold(true)
	noticeStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("214"))
	footerStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("240"))
	cursorStyle = lipgloss.NewStyle().Bold(true).Reverse(true)
)

// outcomeStyle colours one outcome word.
func outcomeStyle(o gauntletmodel.Outcome) lipgloss.Style {
	switch o {
	case gauntletmodel.Passed:
		return lipgloss.NewStyle().Foreground(lipgloss.Color("42"))
	case gauntletmodel.Failed, gauntletmodel.Tampered:
		return lipgloss.NewStyle().Foreground(lipgloss.Color("196"))
	case gauntletmodel.Timeout, gauntletmodel.BudgetExceeded:
		return lipgloss.NewStyle().Foreground(lipgloss.Color("214"))
	case gauntletmodel.NotRun:
		return lipgloss.NewStyle().Foreground(lipgloss.Color("240"))
	default:
		return lipgloss.NewStyle()
	}
}

// runItem adapts a runRow to the runs list.
type runItem struct{ row runRow }

func (i runItem) Title() string { return i.row.ID }

func (i runItem) Description() string {
	parts := []string{i.row.Suite, i.row.Status, fmt.Sprintf("%d/%d passed", i.row.Passed, i.row.Ran)}
	if i.row.NotRun > 0 {
		parts = append(parts, fmt.Sprintf("%d not run", i.row.NotRun))
	}
	if !i.row.Started.IsZero() {
		parts = append(parts, i.row.Started.Format("2006-01-02 15:04"))
	}
	return strings.Join(parts, " · ")
}

func (i runItem) FilterValue() string { return i.row.ID + " " + i.row.Suite }

// trialItem adapts a Trial to the trials list. The label is task, profile,
// outcome, duration; the reason (when present) is the description line.
type trialItem struct{ trial gauntletmodel.Trial }

func (i trialItem) Title() string {
	return fmt.Sprintf("%s · %s · %s · %s", i.trial.TaskID, i.trial.Profile, i.trial.Outcome, i.trial.Duration)
}

func (i trialItem) Description() string { return sanitizeLine(i.trial.Reason) }

func (i trialItem) FilterValue() string {
	return i.trial.TaskID + " " + i.trial.Profile + " " + string(i.trial.Outcome)
}

var (
	_ list.DefaultItem = runItem{}
	_ list.DefaultItem = trialItem{}
)

// View renders the full-screen frame: header line, notice line, screen body
// and footer help. Before the first WindowSizeMsg the model carries the
// 80x24 default size from New, so the zero-size guard is only a seatbelt for
// a zero-value gauntletmodel.
func (m model) View() tea.View {
	v := tea.NewView(m.frame())
	v.AltScreen = true
	return v
}

func (m model) frame() string {
	if m.width <= 0 || m.height <= 0 {
		return "gauntlet — loading…\n"
	}
	var b strings.Builder
	b.WriteString(headerStyle.Render("gauntlet — " + m.screenTitle()))
	b.WriteString("\n")
	if m.notice != "" {
		b.WriteString(noticeStyle.Render(m.notice))
	}
	b.WriteString("\n")
	b.WriteString(strings.TrimRight(m.screenBody(), "\n"))
	b.WriteString("\n")
	b.WriteString(footerStyle.Render(m.help.ShortHelpView(m.footerBindings())))
	return b.String()
}

func (m model) screenTitle() string {
	switch m.screen {
	case screenRuns:
		return "runs"
	case screenRun:
		return "run"
	case screenTrials:
		return "trials"
	case screenTrial:
		return "trial"
	case screenTrace:
		return "trace"
	case screenCompare:
		return "compare"
	case screenLaunch:
		return "launch"
	case screenRunning:
		return "running"
	}
	return ""
}

func (m model) screenBody() string {
	switch m.screen {
	case screenRuns:
		return m.runsBody()
	case screenRun, screenTrial, screenTrace, screenCompare:
		return m.vp.View()
	case screenTrials:
		if len(m.current.Trials) == 0 {
			return "no trials in this run\n"
		}
		return m.trialsList.View()
	case screenLaunch:
		return m.launchBody()
	case screenRunning:
		return m.runningBody()
	}
	return ""
}

func (m model) runsBody() string {
	if m.data == nil {
		return "no data source\n"
	}
	if !m.runsLoaded {
		return "loading…\n"
	}
	if len(m.rows) == 0 {
		return "no runs recorded yet\n"
	}
	return m.runsList.View()
}

// launchBody renders the launch form: one row per launchRow, cursor row
// highlighted. Suite and checkbox glyphs are plain text so the rows stay
// greppable in tests and logs.
func (m model) launchBody() string {
	var b strings.Builder
	if len(m.suites) == 0 {
		b.WriteString("no suites found\n")
	}
	rows := m.launchRows()
	cursor := m.launchCursor
	if cursor >= len(rows) {
		cursor = len(rows) - 1
	}
	if cursor < 0 {
		cursor = 0
	}
	for i, row := range rows {
		line := m.launchRowText(row)
		if i == cursor {
			line = cursorStyle.Render(line)
		}
		prefix := "  "
		if i == cursor {
			prefix = "> "
		}
		b.WriteString(prefix + line + "\n")
	}
	return b.String()
}

func (m model) launchRowText(row launchRow) string {
	switch row.kind {
	case rowSuite:
		name := ""
		if row.index >= 0 && row.index < len(m.suites) {
			name = m.suites[row.index].Name
		}
		if row.index == m.suiteIdx {
			return "● " + name
		}
		return "○ " + name
	case rowTask:
		tasks := m.suiteTasks()
		id := ""
		if row.index >= 0 && row.index < len(tasks) {
			id = tasks[row.index].ID
		}
		return checkbox(m.selectedTasks[id]) + " " + id
	case rowProfile:
		name := ""
		if row.index >= 0 && row.index < len(m.profiles) {
			name = m.profiles[row.index].Name
		}
		return checkbox(m.selectedProfiles[name]) + " " + name
	case rowTrials:
		return fmt.Sprintf("Trials per cell: %d (←/→)", m.trials)
	case rowParallel:
		return fmt.Sprintf("Parallel: %d (←/→)", m.parallel)
	case rowOffline:
		return "Offline: " + checkbox(m.offline)
	case rowStrict:
		return "Strict: " + checkbox(m.strict)
	case rowRun:
		if len(m.suites) == 0 {
			return "[ Run ] (disabled)"
		}
		return "[ Run ]"
	}
	return ""
}

func checkbox(on bool) string {
	if on {
		return "☑"
	}
	return "☐"
}

// runningBody renders the running screen: title, progress bar, counts and
// the tail of completed-trial lines that fits the body height.
func (m model) runningBody() string {
	var b strings.Builder
	b.WriteString("Running…\n")
	if m.cancelling {
		b.WriteString("cancelling…\n")
	}
	frac := 0.0
	if m.total > 0 {
		frac = float64(m.completed) / float64(m.total)
	}
	b.WriteString(m.progress.ViewAs(frac) + "\n")
	fmt.Fprintf(&b, "%d/%d trials completed\n", m.completed, m.total)

	used := 3
	if m.cancelling {
		used++
	}
	avail := m.bodyHeight() - used
	if avail > 0 && len(m.trialLines) > 0 {
		start := len(m.trialLines) - avail
		if start < 0 {
			start = 0
		}
		for _, line := range m.trialLines[start:] {
			b.WriteString(line + "\n")
		}
	}
	return b.String()
}

// footerBindings returns the current screen's short-help bindings.
func (m model) footerBindings() []key.Binding {
	switch m.screen {
	case screenRuns:
		return []key.Binding{
			key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "open run")),
			key.NewBinding(key.WithKeys("r"), key.WithHelp("r", "new run")),
			quitBinding(),
		}
	case screenRun:
		return []key.Binding{
			key.NewBinding(key.WithKeys("t"), key.WithHelp("t", "trials")),
			key.NewBinding(key.WithKeys("x"), key.WithHelp("x", "trace")),
			key.NewBinding(key.WithKeys("c"), key.WithHelp("c", "compare")),
			key.NewBinding(key.WithKeys("B"), key.WithHelp("B", "set baseline")),
			key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "back")),
			quitBinding(),
		}
	case screenTrials:
		return []key.Binding{
			key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "open trial")),
			key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "back")),
			quitBinding(),
		}
	case screenTrial, screenTrace, screenCompare:
		return []key.Binding{
			key.NewBinding(key.WithKeys("up", "down"), key.WithHelp("↑/↓", "scroll")),
			key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "back")),
			quitBinding(),
		}
	case screenLaunch:
		return []key.Binding{
			key.NewBinding(key.WithKeys("up", "down", "j", "k"), key.WithHelp("↑/↓", "move")),
			key.NewBinding(key.WithKeys("space", "enter"), key.WithHelp("space", "toggle/select, run")),
			key.NewBinding(key.WithKeys("left", "right"), key.WithHelp("←/→", "adjust/toggle")),
			key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "back")),
			quitBinding(),
		}
	case screenRunning:
		return []key.Binding{bindCancelLaunch}
	}
	return nil
}

// trialDetailText builds the screenTrial body: the trial's recorded facts,
// its steps, then the agent log tail and the diff.patch tail. Unknown cost
// and tokens are "n/a", never 0 — mirroring the rest of Gauntlet.
func trialDetailText(t gauntletmodel.Trial) string {
	var b strings.Builder
	fmt.Fprintf(&b, "task:     %s\n", t.TaskID)
	fmt.Fprintf(&b, "profile:  %s\n", t.Profile)
	fmt.Fprintf(&b, "outcome:  %s\n", outcomeStyle(t.Outcome).Render(string(t.Outcome)))
	fmt.Fprintf(&b, "duration: %s\n", t.Duration)
	if t.Reason != "" {
		fmt.Fprintf(&b, "reason:   %s\n", sanitizeLine(t.Reason))
	}
	fmt.Fprintf(&b, "cost:     %s\n", formatCostPtr(t.CostUSD))
	fmt.Fprintf(&b, "tokens:   %s\n", formatTokensPtr(t.Tokens))
	if t.Outcome == gauntletmodel.NotRun {
		fmt.Fprintf(&b, "diff:     n/a\n")
	} else {
		fmt.Fprintf(&b, "diff:     %d file(s), +%d -%d\n", t.Diff.Files, t.Diff.Added, t.Diff.Removed)
	}

	if len(t.Tampered) > 0 {
		b.WriteString("\ntampered paths:\n")
		for _, p := range t.Tampered {
			fmt.Fprintf(&b, "  - %s\n", sanitizeLine(p))
		}
	}
	if len(t.Violations) > 0 {
		b.WriteString("\nviolations:\n")
		for _, v := range t.Violations {
			fmt.Fprintf(&b, "  - %s\n", violationLine(v))
		}
	}

	b.WriteString("\nsteps:\n")
	if len(t.Steps) == 0 {
		b.WriteString("  (none recorded)\n")
	}
	for _, s := range t.Steps {
		line := fmt.Sprintf("  - %s: exit %d, %s", sanitizeLine(s.Name), s.ExitCode, s.Duration)
		if s.TimedOut {
			line += ", timed out"
		}
		if s.LogPath != "" {
			line += ", log: " + filepath.Base(s.LogPath)
		}
		b.WriteString(line + "\n")
	}

	step, ok := agentStep(t)
	if !ok {
		b.WriteString("\nagent log: n/a (no step log recorded)\n")
		b.WriteString("diff.patch: n/a (no step log recorded)\n")
		return b.String()
	}
	fmt.Fprintf(&b, "\nagent log (%s):\n", filepath.Base(step.LogPath))
	b.WriteString(tailOrNote(step.LogPath))

	patchPath := filepath.Join(filepath.Dir(step.LogPath), "diff.patch")
	if tail, err := readTail(patchPath); err == nil {
		fmt.Fprintf(&b, "\ndiff.patch (%s):\n%s", filepath.Base(patchPath), ensureTrailingNewline(tail))
	} else {
		fmt.Fprintf(&b, "\ndiff.patch (%s unavailable: %s)\n", filepath.Base(patchPath), shortPathErr(patchPath, err))
	}
	return b.String()
}

// agentStep finds the step whose log to show: the "agent" step, falling back
// to the first step with a log path.
func agentStep(t gauntletmodel.Trial) (gauntletmodel.StepRun, bool) {
	for _, s := range t.Steps {
		if s.Name == "agent" && s.LogPath != "" {
			return s, true
		}
	}
	for _, s := range t.Steps {
		if s.LogPath != "" {
			return s, true
		}
	}
	return gauntletmodel.StepRun{}, false
}

func violationLine(v gauntletmodel.Violation) string {
	parts := make([]string, 0, 4)
	for _, p := range []string{v.Kind, v.Operation, v.Path, v.Raw} {
		if p != "" {
			parts = append(parts, p)
		}
	}
	return sanitizeLine(strings.Join(parts, " "))
}

func formatCostPtr(p *float64) string {
	if p == nil {
		return "n/a"
	}
	return fmt.Sprintf("$%.2f", *p)
}

func formatTokensPtr(p *int) string {
	if p == nil {
		return "n/a"
	}
	return fmt.Sprintf("%d", *p)
}

const maxTailBytes = 32768

// readTail reads only the last maxTailBytes of a file (seeking straight
// there, so a huge log costs a bounded read), prefixed with "[truncated]"
// when anything was cut. The content is untrusted agent output, so it is
// sanitized before it reaches the screen.
func readTail(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	truncated := info.Size() > maxTailBytes
	if truncated {
		if _, err := f.Seek(info.Size()-maxTailBytes, io.SeekStart); err != nil {
			return "", err
		}
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return "", err
	}
	if truncated {
		s := strings.ToValidUTF8(string(data), "")
		// The seek lands mid-line; drop the partial first line so the
		// tail starts at a line boundary (kept whole when there is no
		// newline at all).
		if i := strings.IndexByte(s, '\n'); i >= 0 {
			s = s[i+1:]
		}
		return "[truncated]\n" + sanitizeText(s), nil
	}
	return sanitizeText(strings.ToValidUTF8(string(data), "")), nil
}

func tailOrNote(path string) string {
	tail, err := readTail(path)
	if err != nil {
		return fmt.Sprintf("(log unavailable: %s)\n", shortPathErr(path, err))
	}
	return ensureTrailingNewline(tail) + "\n"
}

// sanitizeText strips ANSI escape sequences and C0/C1 control characters
// (except newline and tab) from untrusted text, so agent output cannot drive
// the terminal. Plain text passes through unchanged; invalid UTF-8 bytes are
// kept as-is rather than replaced.
func sanitizeText(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		c := s[i]
		if c == 0x1b {
			if i+1 >= len(s) {
				break
			}
			switch s[i+1] {
			case '[': // CSI: consume up to and including the final byte.
				j := i + 2
				for j < len(s) && !(s[j] >= 0x40 && s[j] <= 0x7e) {
					j++
				}
				i = j + 1
			case ']': // OSC: consume up to BEL or ESC \.
				j := i + 2
				for j < len(s) {
					if s[j] == 0x07 {
						j++
						break
					}
					if s[j] == 0x1b && j+1 < len(s) && s[j+1] == '\\' {
						j += 2
						break
					}
					j++
				}
				i = j
			default: // Two-character escape.
				i += 2
			}
			continue
		}
		if (c < 0x20 && c != '\n' && c != '\t') || c == 0x7f {
			i++
			continue
		}
		// C1 controls (U+0080-U+009F, e.g. CSI U+009B or OSC U+009D) are
		// terminal controls too when a terminal interprets 8-bit
		// sequences, so drop the whole rune. Invalid bytes decode to
		// U+FFFD with size 1 and are written back unchanged.
		r, size := utf8.DecodeRuneInString(s[i:])
		if r >= 0x80 && r <= 0x9f {
			i += size
			continue
		}
		b.WriteString(s[i : i+size])
		i += size
	}
	return b.String()
}

// sanitizeLine reduces untrusted text to one safe line: ANSI/control
// stripping plus first line only, so notices and reasons cannot break the
// frame layout.
func sanitizeLine(s string) string {
	s = sanitizeText(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return strings.TrimRight(s, "\r")
}

// shortPathErr renders err on one line with any occurrence of the full path
// replaced by its base name, so host directory layouts stay off screen.
func shortPathErr(path string, err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	if path != "" {
		msg = strings.ReplaceAll(msg, path, filepath.Base(path))
	}
	return sanitizeLine(msg)
}

func ensureTrailingNewline(s string) string {
	if s == "" || strings.HasSuffix(s, "\n") {
		return s
	}
	return s + "\n"
}
