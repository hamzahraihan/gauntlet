// Command gauntlet runs suites of coding tasks across agent profiles and
// reports what actually happened.
package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/hamzahraihan/gauntlet/internal/compare"
	"github.com/hamzahraihan/gauntlet/internal/config"
	"github.com/hamzahraihan/gauntlet/internal/dashboard"
	"github.com/hamzahraihan/gauntlet/internal/mcp"
	"github.com/hamzahraihan/gauntlet/internal/model"
	"github.com/hamzahraihan/gauntlet/internal/report"
	"github.com/hamzahraihan/gauntlet/internal/run"
	"github.com/hamzahraihan/gauntlet/internal/runner"
	"github.com/hamzahraihan/gauntlet/internal/sandbox"
	"github.com/hamzahraihan/gauntlet/internal/store"
	"github.com/hamzahraihan/gauntlet/internal/suite"
	"github.com/hamzahraihan/gauntlet/internal/trace"
	"github.com/hamzahraihan/gauntlet/internal/workspace"
)

const (
	stateDir  = ".gauntlet"
	dbPath    = ".gauntlet/gauntlet.db"
	runsDir   = ".gauntlet/runs"
	cacheDir  = ".gauntlet/cache"
	suitesDir = "suites"
)

func main() {
	// os.Exit skips deferred calls and a panic only runs them in the goroutine
	// that unwinds, so a dying process would otherwise leave credential files
	// in checkouts. Normal exits clean up per trial; this covers the rest.
	defer runner.CleanupSecrets()
	shutdown, err := trace.Setup(context.Background(), "dev")
	if err != nil {
		fmt.Fprintln(os.Stderr, "tracing disabled:", err)
		shutdown = func(context.Context) error { return nil }
	}
	code := runCLI(os.Args[1:], os.Stdout, os.Stderr)
	if err := shutdown(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, "tracing shutdown:", err)
	}
	os.Exit(code)
}

func runCLI(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		usage(stderr)
		return 2
	}
	switch args[0] {
	case "run":
		return cmdRun(args[1:], stdout, stderr)
	case "report":
		return cmdReport(args[1:], stdout, stderr)
	case "results":
		return cmdResults(args[1:], stdout, stderr)
	case "runs":
		return cmdRuns(args[1:], stdout, stderr)
	case "dashboard":
		return cmdDashboard(args[1:], stdout, stderr)
	case "tui":
		return cmdTUI(args[1:], stdout, stderr)
	case "trace":
		return cmdTrace(args[1:], stdout, stderr)
	case "baseline":
		return cmdBaseline(args[1:], stdout, stderr)
	case "compare":
		return cmdCompare(args[1:], stdout, stderr)
	case "init":
		return cmdInit(args[1:], stdout, stderr)
	case "validate":
		return cmdValidate(args[1:], stdout, stderr)
	case "serve-mcp":
		return cmdServeMCP(args[1:], stdout, stderr)
	case "help", "-h", "--help":
		usage(stdout)
		return 0
	default:
		fmt.Fprintf(stderr, "unknown command %q\n\n", args[0])
		usage(stderr)
		return 2
	}
}

func cmdRun(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	fs.SetOutput(stderr)
	configPath := fs.String("config", "gauntlet.yaml", "config file")
	profileNames := fs.String("profiles", "", "comma-separated profile names (default: all)")
	taskIDs := fs.String("task", "", "comma-separated task ids (default: all in the suite)")
	trials := fs.Int("trials", 0, "trials per cell (default: config)")
	parallel := fs.Int("parallel", 0, "parallel trials (default: config)")
	requireSandbox := fs.Bool("require-sandbox", false, "fail if antakarsa and agentbox are not both in use")
	sandboxNet := fs.String("sandbox-net", "", "agentbox network mode: off, on, install, proxy (default off)")
	sandboxMem := fs.String("sandbox-memory", "", "agentbox per-run memory budget, e.g. 48GiB (default: agentbox's own)")
	strict := fs.Bool("strict", false, "fail a trial that reports a safety violation")
	offline := fs.Bool("offline", false, "never fetch repositories")
	// The documented form is `run <suite> --flags`, but flag.Parse stops at
	// the first positional, so move flags ahead of the suite name first.
	if err := fs.Parse(reorderFlags(fs, args)); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(stderr, "usage: gauntlet run <suite> [flags]")
		return 2
	}
	suiteName := fs.Arg(0)
	netMode := model.SandboxNet(*sandboxNet)
	if !netMode.Valid() {
		fmt.Fprintf(stderr, "run: --sandbox-net %q must be one of off, on, install, proxy\n", *sandboxNet)
		return 2
	}
	var memoryBytes int64
	if *sandboxMem != "" {
		parsed, perr := model.ParseBytes(*sandboxMem)
		switch {
		case perr != nil:
			fmt.Fprintf(stderr, "run: --sandbox-memory %v\n", perr)
			return 2
		case parsed == 0:
			// Passing 0 to agentbox means unlimited, which is a real choice
			// but a dangerous default to reach by typo, so it must be spelled.
			fmt.Fprintf(stderr, "run: --sandbox-memory 0 would ask the sandbox for no memory budget; omit the flag to leave the default\n")
			return 2
		}
		memoryBytes = parsed
	}

	cfg, err := loadConfig(fs, *configPath)
	if err != nil {
		fmt.Fprintf(stderr, "config: %v\n", err)
		return 2
	}
	profiles, err := selectProfiles(cfg.Profiles, *profileNames)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	if *trials == 0 {
		*trials = cfg.Defaults.Trials
	}
	if *parallel == 0 {
		*parallel = cfg.Defaults.Parallel
	}
	s, err := suite.Load(suitesDir, suiteName)
	if err != nil {
		fmt.Fprintf(stderr, "suite: %v\n", err)
		return 2
	}
	if err := selectTasks(s, *taskIDs); err != nil {
		fmt.Fprintf(stderr, "run: %v\n", err)
		return 2
	}
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	st, err := store.Open(dbPath)
	if err != nil {
		fmt.Fprintf(stderr, "store: %v\n", err)
		return 1
	}
	defer st.Close()

	ws, sb, err := pickProviders(stderr, netMode, memoryBytes)
	if err != nil {
		fmt.Fprintf(stderr, "run: %v\n", err)
		return 2
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigCh)
	go func() {
		<-sigCh
		// Stop launching trials; each running one unwinds and removes its
		// secrets on the way out.
		cancel()
		<-sigCh
		// A second signal ends the process before the run can unwind:
		// remove the credential files still live in checkouts first.
		runner.CleanupSecrets()
		os.Exit(130)
	}()

	res, err := run.Execute(ctx, run.Request{
		Suite:          s,
		Profiles:       profiles,
		Trials:         *trials,
		Parallel:       *parallel,
		Store:          st,
		Workspace:      ws,
		Sandbox:        sb,
		ArtifactsRoot:  runsDir,
		CacheDir:       cacheDir,
		Offline:        *offline,
		RequireSandbox: *requireSandbox,
		Strict:         *strict,
		ConfigHash:     configHash(*configPath, configExplicit(fs)),
		Version:        version(),
	})
	// Spans ended when Execute returned, so they are all in the recorder now.
	// Saving the trace is observability: a failure here must not turn a
	// scored run into a failed command.
	if res.Manifest.ID != "" && res.TraceID != "" {
		if spans := trace.TakeSpans(res.TraceID); len(spans) > 0 {
			if err := st.SaveSpans(context.Background(), res.Manifest.ID, spans); err != nil {
				fmt.Fprintf(stderr, "warning: save trace: %v\n", err)
			}
		}
	}
	if res.Manifest.ID != "" {
		if table, rerr := report.Render(res); rerr == nil {
			fmt.Fprint(stdout, table)
			fmt.Fprintln(stdout)
		}
		fmt.Fprintf(stdout, "run:    %s\n", res.Manifest.ID)
		fmt.Fprintf(stdout, "report: %s\n", filepath.Join(runsDir, res.Manifest.ID, "report.md"))
	}
	if err != nil {
		if res.Manifest.ID != "" {
			fmt.Fprintf(stderr, "\nrun %s (%s): %v\n", res.Manifest.ID, res.Manifest.Status, err)
		} else {
			fmt.Fprintf(stderr, "\nrun: %v\n", err)
		}
		if errors.Is(err, run.ErrInvalid) {
			return 2
		}
		return 1
	}
	return 0
}

// pickProviders selects the workspace and sandbox providers for a run:
// Antakarsa with a Git worktree fallback, agentbox with no sandbox as the
// fallback, each degradation warned about on w. A non-off network mode or a
// memory budget without agentbox is an error, because the agent would run
// unconfined while the run records a restriction that never applied.
func pickProviders(w io.Writer, netMode model.SandboxNet, memoryBytes int64) (workspace.Provider, sandbox.Runner, error) {
	ws := workspace.Git()
	if a := workspace.Antakarsa(); a.Available(context.Background()) {
		ws = a
	} else {
		fmt.Fprintln(w, "warning: antakarsa not found; workspace is git-worktree (degraded)")
	}
	sb := sandbox.None()
	if a := sandbox.AgentboxWithLimits(netMode, memoryBytes); a.Available(context.Background()) {
		sb = a
	} else {
		fmt.Fprintln(w, "warning: agentbox not available; sandbox is none (degraded)")
	}
	// A non-off mode is an explicit request for a confined network policy.
	// Without agentbox the agent would run on the host network instead, so
	// honouring the flag silently would record a restriction that never
	// applied. Off (or unset) keeps the usual degraded Windows run working.
	if netMode != "" && netMode != model.SandboxNetOff && sb.Kind() != model.SandboxAgentbox {
		return ws, sb, fmt.Errorf("--sandbox-net %s needs agentbox, but agentbox is not available (sandbox: none)", netMode)
	}
	// Same rule for a memory budget: agentbox is the only thing that can
	// enforce it, and recording a budget on an unconfined run would be a
	// promise nothing kept.
	if memoryBytes > 0 && sb.Kind() != model.SandboxAgentbox {
		return ws, sb, fmt.Errorf("--sandbox-memory needs agentbox, but agentbox is not available (sandbox: none)")
	}
	return ws, sb, nil
}

// reorderFlags moves flags and their values ahead of positional arguments, so
// `run <suite> --trials 3` parses like `run --trials 3 <suite>`. flag.Parse
// stops at the first positional, and the suite name is documented first.
func reorderFlags(fs *flag.FlagSet, args []string) []string {
	var flags, positional []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--":
			positional = append(positional, args[i+1:]...)
			return append(flags, positional...)
		case len(a) > 1 && a[0] == '-':
			flags = append(flags, a)
			name := strings.TrimLeft(a, "-")
			if strings.Contains(name, "=") {
				continue
			}
			f := fs.Lookup(name)
			if f == nil {
				continue // let Parse report the unknown flag
			}
			if bf, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && bf.IsBoolFlag() {
				continue
			}
			if i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
		default:
			positional = append(positional, a)
		}
	}
	return append(flags, positional...)
}

// cmdServeMCP serves the CLI over the Model Context Protocol on stdio. stdout
// carries only protocol messages; every tool call is captured in memory and
// returned as its result.
func cmdServeMCP(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("serve-mcp", flag.ContinueOnError)
	fs.SetOutput(stderr)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(stderr, "usage: gauntlet serve-mcp")
		return 2
	}
	srv := mcp.Server{
		In:       os.Stdin,
		Out:      stdout,
		Version:  version(),
		Dispatch: runCLI,
	}
	if err := srv.Serve(); err != nil {
		fmt.Fprintf(stderr, "serve-mcp: %v\n", err)
		return 1
	}
	return 0
}

func cmdReport(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("report", flag.ContinueOnError)
	fs.SetOutput(stderr)
	jsonOut := fs.Bool("json", false, "print the run result as JSON instead of a table")
	htmlOut := fs.Bool("html", false, "print the run result as a self-contained HTML page")
	if err := fs.Parse(reorderFlags(fs, args)); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() > 1 {
		fmt.Fprintln(stderr, "usage: gauntlet report [run-id] [--json|--html]")
		return 2
	}
	if *jsonOut && *htmlOut {
		fmt.Fprintln(stderr, "report: choose one of --json or --html")
		return 2
	}
	st, err := store.Open(dbPath)
	if err != nil {
		fmt.Fprintf(stderr, "store: %v\n", err)
		return 1
	}
	defer st.Close()

	ctx := context.Background()
	runID := fs.Arg(0)
	if runID == "" {
		runID, err = st.Latest(ctx)
		if err != nil {
			fmt.Fprintf(stderr, "report: %v\n", err)
			return 2
		}
	}
	res, err := st.Load(ctx, runID)
	if err != nil {
		fmt.Fprintf(stderr, "report: %v\n", err)
		return 2
	}
	res.Cells = run.Aggregate(res.Trials)
	var text string
	switch {
	case *htmlOut:
		text, err = report.HTML(res)
	case *jsonOut:
		text, err = report.JSON(res)
	default:
		text, err = report.Render(res)
	}
	if err != nil {
		fmt.Fprintf(stderr, "report: %v\n", err)
		return 1
	}
	fmt.Fprint(stdout, text)
	return 0
}

// cmdResults prints one HTML page stitched from several recorded runs.
func cmdResults(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("results", flag.ContinueOnError)
	fs.SetOutput(stderr)
	suiteName := fs.String("suite", "", "only include runs from this suite")
	limit := fs.Int("limit", 20, "maximum runs to include, newest first (ignored when run ids are given)")
	if err := fs.Parse(reorderFlags(fs, args)); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if *limit < 1 {
		fmt.Fprintln(stderr, "results: --limit must be at least 1")
		return 2
	}
	st, err := store.Open(dbPath)
	if err != nil {
		fmt.Fprintf(stderr, "store: %v\n", err)
		return 1
	}
	defer st.Close()

	ctx := context.Background()
	explicit := fs.Args()
	var ordered []string
	if len(explicit) > 0 {
		seen := make(map[string]bool, len(explicit))
		for _, id := range explicit {
			if !seen[id] {
				seen[id] = true
				ordered = append(ordered, id)
			}
		}
	} else {
		ids, err := st.List(ctx)
		if err != nil {
			fmt.Fprintf(stderr, "results: %v\n", err)
			return 1
		}
		for i := len(ids) - 1; i >= 0; i-- {
			ordered = append(ordered, ids[i])
		}
	}
	results := make([]model.RunResult, 0, len(ordered))
	for _, id := range ordered {
		if len(explicit) == 0 && len(results) >= *limit {
			break
		}
		res, err := st.Load(ctx, id)
		if err != nil {
			fmt.Fprintf(stderr, "results: load run %q: %v\n", id, err)
			return 2
		}
		if *suiteName != "" && res.Manifest.Suite != *suiteName {
			continue
		}
		res.Cells = run.Aggregate(res.Trials)
		results = append(results, res)
	}
	text, err := report.HTMLRuns(results)
	if err != nil {
		fmt.Fprintf(stderr, "results: %v\n", err)
		return 1
	}
	fmt.Fprint(stdout, text)
	return 0
}

// cmdRuns lists recorded runs, newest first. With --clean it first marks any
// run still recorded as running (its process died) as incomplete.
func cmdRuns(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("runs", flag.ContinueOnError)
	fs.SetOutput(stderr)
	clean := fs.Bool("clean", false, "mark runs left running by an interrupted process as incomplete")
	if err := fs.Parse(reorderFlags(fs, args)); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintln(stderr, "usage: gauntlet runs [--clean]")
		return 2
	}
	st, err := store.Open(dbPath)
	if err != nil {
		fmt.Fprintf(stderr, "store: %v\n", err)
		return 1
	}
	defer st.Close()

	ctx := context.Background()
	ids, err := st.List(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "runs: %v\n", err)
		return 1
	}
	if len(ids) == 0 {
		fmt.Fprintln(stdout, "No runs recorded.")
		return 0
	}
	if *clean {
		marked := 0
		for _, id := range ids {
			res, err := st.Load(ctx, id)
			if err != nil {
				fmt.Fprintf(stderr, "runs: %v\n", err)
				return 1
			}
			if res.Manifest.Status != model.RunRunning {
				continue
			}
			if err := st.FinishRun(ctx, id, model.RunIncomplete, time.Now().UTC()); err != nil {
				fmt.Fprintf(stderr, "runs: %v\n", err)
				return 1
			}
			marked++
		}
		fmt.Fprintf(stdout, "marked %d abandoned run(s) incomplete\n\n", marked)
	}
	fmt.Fprintf(stdout, "%-24s  %-12s  %-10s  %s\n", "RUN", "SUITE", "STATUS", "STARTED")
	for i := len(ids) - 1; i >= 0; i-- {
		res, err := st.Load(ctx, ids[i])
		if err != nil {
			fmt.Fprintf(stderr, "runs: %v\n", err)
			return 1
		}
		m := res.Manifest
		fmt.Fprintf(stdout, "%-24s  %-12s  %-10s  %s\n", m.ID, m.Suite, m.Status, m.StartedAt.UTC().Format("2006-01-02 15:04"))
	}
	return 0
}

// cmdDashboard serves recorded runs as read-only web pages.
func cmdDashboard(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("dashboard", flag.ContinueOnError)
	fs.SetOutput(stderr)
	addr := fs.String("addr", "127.0.0.1:8080", "listen address")
	suiteName := fs.String("suite", "", "only serve runs from this suite")
	limit := fs.Int("limit", 20, "maximum runs per page")
	if err := fs.Parse(reorderFlags(fs, args)); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintln(stderr, "usage: gauntlet dashboard [--addr HOST:PORT] [--suite NAME] [--limit N]")
		return 2
	}
	if *limit < 1 {
		fmt.Fprintln(stderr, "dashboard: --limit must be at least 1")
		return 2
	}
	st, err := store.Open(dbPath)
	if err != nil {
		fmt.Fprintf(stderr, "store: %v\n", err)
		return 1
	}
	defer st.Close()

	hosts := dashboardHosts(*addr, stderr)
	var tokenBytes [32]byte
	if _, err := rand.Read(tokenBytes[:]); err != nil {
		fmt.Fprintf(stderr, "dashboard: %v\n", err)
		return 1
	}
	token := hex.EncodeToString(tokenBytes[:])

	fmt.Fprintf(stdout, "dashboard: serving on http://%s/?token=%s\n", *addr, token)
	srv := &http.Server{
		Addr:              *addr,
		Handler:           dashboard.New(st, dashboard.Options{Limit: *limit, Suite: *suiteName, Token: token, Hosts: hosts}),
		ReadHeaderTimeout: 5 * time.Second,
	}
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		fmt.Fprintf(stderr, "dashboard: %v\n", err)
		return 1
	}
	return 0
}

// dashboardHosts returns the Host-header allowlist for a listen address and
// warns when that address is reachable from outside the machine.
func dashboardHosts(addr string, stderr io.Writer) []string {
	hosts := []string{"127.0.0.1", "localhost", "::1"}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		fmt.Fprintf(stderr, "dashboard: warning: cannot parse %q as host:port; accepting any Host header\n", addr)
		return append(hosts, "*")
	}
	if host == "localhost" {
		return hosts
	}
	ip := net.ParseIP(host)
	if ip != nil && ip.IsLoopback() {
		return hosts
	}
	fmt.Fprintf(stderr, "dashboard: warning: %s is not loopback; the dashboard is reachable from the network\n", addr)
	if host == "" || (ip != nil && ip.IsUnspecified()) {
		// A wildcard bind answers to any name, so the Host allowlist cannot
		// narrow it; the session token remains the access control.
		return append(hosts, "*")
	}
	return append(hosts, host)
}

// cmdTrace prints a run's recorded spans as an indented tree.
func cmdTrace(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("trace", flag.ContinueOnError)
	fs.SetOutput(stderr)
	if err := fs.Parse(reorderFlags(fs, args)); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() > 1 {
		fmt.Fprintln(stderr, "usage: gauntlet trace [run-id]")
		return 2
	}
	st, err := store.Open(dbPath)
	if err != nil {
		fmt.Fprintf(stderr, "store: %v\n", err)
		return 1
	}
	defer st.Close()

	ctx := context.Background()
	runID := fs.Arg(0)
	if runID == "" {
		runID, err = st.Latest(ctx)
		if err != nil {
			fmt.Fprintf(stderr, "trace: %v\n", err)
			return 2
		}
	}
	spans, err := st.LoadSpans(ctx, runID)
	if err != nil {
		fmt.Fprintf(stderr, "trace: %v\n", err)
		return 1
	}
	if len(spans) == 0 {
		if _, err := st.Load(ctx, runID); errors.Is(err, store.ErrRunNotFound) {
			fmt.Fprintf(stderr, "trace: run %q not found\n", runID)
		} else {
			fmt.Fprintf(stderr, "trace: run %s has no recorded spans\n", runID)
		}
		return 2
	}
	fmt.Fprint(stdout, trace.Render(spans))
	return 0
}

func cmdBaseline(args []string, stdout, stderr io.Writer) int {
	if len(args) != 2 || args[0] != "set" {
		fmt.Fprintln(stderr, "usage: gauntlet baseline set <run-id>")
		return 2
	}
	runID := args[1]
	st, err := store.Open(dbPath)
	if err != nil {
		fmt.Fprintf(stderr, "store: %v\n", err)
		return 1
	}
	defer st.Close()

	ctx := context.Background()
	res, err := st.Load(ctx, runID)
	if errors.Is(err, store.ErrRunNotFound) {
		fmt.Fprintf(stderr, "baseline: run %q not found\n", runID)
		return 2
	}
	if err != nil {
		fmt.Fprintf(stderr, "baseline: %v\n", err)
		return 1
	}
	if res.Manifest.Status != model.RunCompleted {
		fmt.Fprintf(stderr, "baseline: run %s is %s; only completed runs can be a baseline\n", runID, res.Manifest.Status)
		return 2
	}
	if res.Manifest.Suite == "" {
		fmt.Fprintf(stderr, "baseline: run %s has no suite\n", runID)
		return 2
	}
	cells := run.Aggregate(res.Trials)
	if len(cells) == 0 {
		fmt.Fprintf(stderr, "baseline: run %s has no cells; a baseline needs at least one task/profile with trials\n", runID)
		return 2
	}
	var weak []string
	for _, c := range cells {
		if c.Ran < compare.MinTrials {
			weak = append(weak, fmt.Sprintf("%s/%s (N=%d)", c.TaskID, c.Profile, c.Ran))
		}
	}
	if len(weak) > 0 {
		fmt.Fprintf(stderr, "baseline: run %s is too thin to baseline: %s; need at least %d trials per cell\n",
			runID, strings.Join(weak, ", "), compare.MinTrials)
		return 2
	}

	var replaced string
	if prev, err := st.Baseline(ctx, res.Manifest.Suite); err == nil {
		replaced = prev.RunID
	} else if !errors.Is(err, store.ErrNoBaseline) {
		fmt.Fprintf(stderr, "baseline: %v\n", err)
		return 1
	}
	if err := st.SetBaseline(ctx, res.Manifest.Suite, runID, cells, time.Now().UTC()); err != nil {
		fmt.Fprintf(stderr, "baseline: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "baseline: %s = %s\n", res.Manifest.Suite, runID)
	if replaced != "" && replaced != runID {
		fmt.Fprintf(stdout, "replaced: %s\n", replaced)
	}
	return 0
}

func cmdCompare(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("compare", flag.ContinueOnError)
	fs.SetOutput(stderr)
	baselineID := fs.String("baseline", "", "baseline run id (default: stored baseline for the suite)")
	if err := fs.Parse(reorderFlags(fs, args)); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(stderr, "usage: gauntlet compare <run-id> [--baseline <run-id>]")
		return 2
	}
	currentID := fs.Arg(0)

	st, err := store.Open(dbPath)
	if err != nil {
		fmt.Fprintf(stderr, "store: %v\n", err)
		return 1
	}
	defer st.Close()
	ctx := context.Background()

	current, err := loadRun(ctx, st, currentID, "compare: current run")
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	if current.Manifest.Status != model.RunCompleted {
		fmt.Fprintf(stderr, "compare: run %s is %s; only completed runs can be compared\n", currentID, current.Manifest.Status)
		return 2
	}

	stored, storedErr := st.Baseline(ctx, current.Manifest.Suite)
	if storedErr != nil && !errors.Is(storedErr, store.ErrNoBaseline) {
		fmt.Fprintf(stderr, "compare: %v\n", storedErr)
		return 1
	}

	var baseCells []model.CellScore
	baseID := *baselineID
	switch {
	case baseID == "":
		if errors.Is(storedErr, store.ErrNoBaseline) {
			fmt.Fprintf(stderr, "compare: no baseline for suite %q; record one with `gauntlet baseline set <run-id>`\n", current.Manifest.Suite)
			return 2
		}
		if len(stored.Cells) == 0 {
			fmt.Fprintf(stderr, "compare: stored baseline %s has no cells; re-record it with `gauntlet baseline set %s`\n", stored.RunID, stored.RunID)
			return 2
		}
		baseID = stored.RunID
		baseCells = stored.Cells
	case storedErr == nil && stored.RunID == baseID && len(stored.Cells) > 0:
		// The explicit id names the stored baseline: its snapshot is already
		// the frozen aggregation, so use it rather than recomputing.
		baseCells = stored.Cells
	default:
		fmt.Fprintf(stdout, "note: recomputed baseline cells from live rows for %s; `gauntlet baseline set %s` freezes them\n", baseID, baseID)
	}
	if baseID == currentID {
		fmt.Fprintf(stderr, "compare: run %s is the baseline; nothing to compare\n", currentID)
		return 2
	}
	baseline, err := loadRun(ctx, st, baseID, "compare: baseline run")
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	if baseline.Manifest.Status != model.RunCompleted {
		fmt.Fprintf(stderr, "compare: baseline run %s is %s; only completed runs can be a baseline\n", baseID, baseline.Manifest.Status)
		return 2
	}

	current.Cells = run.Aggregate(current.Trials)
	if baseCells != nil {
		// The stored snapshot is authoritative: it freezes the aggregation
		// that produced the baseline.
		baseline.Cells = baseCells
	} else {
		baseline.Cells = run.Aggregate(baseline.Trials)
	}

	rep, err := compare.Compare(current, baseline)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	out, err := compare.Render(rep)
	if err != nil {
		fmt.Fprintf(stderr, "compare: %v\n", err)
		return 1
	}
	fmt.Fprint(stdout, out)
	return rep.ExitCode
}

func loadRun(ctx context.Context, st store.Store, id, label string) (model.RunResult, error) {
	res, err := st.Load(ctx, id)
	if errors.Is(err, store.ErrRunNotFound) {
		return model.RunResult{}, fmt.Errorf("%s %q not found", label, id)
	}
	if err != nil {
		return model.RunResult{}, fmt.Errorf("%s: %w", label, err)
	}
	return res, nil
}

func selectProfiles(all []model.Profile, names string) ([]model.Profile, error) {
	if strings.TrimSpace(names) == "" {
		out := append([]model.Profile(nil), all...)
		sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
		return out, nil
	}
	byName := map[string]model.Profile{}
	for _, p := range all {
		byName[p.Name] = p
	}
	var out []model.Profile
	for _, name := range strings.Split(names, ",") {
		name = strings.TrimSpace(name)
		p, ok := byName[name]
		if !ok {
			return nil, fmt.Errorf("unknown profile %q", name)
		}
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// selectTasks narrows the suite to the given comma-separated task ids. An
// empty list keeps every task; naming an id the suite does not contain is an
// input error, not a silently smaller run.
func selectTasks(s *suite.Suite, ids string) error {
	if strings.TrimSpace(ids) == "" {
		return nil
	}
	available := map[string]bool{}
	for _, e := range s.Entries {
		available[e.Task.ID] = true
	}
	want := map[string]bool{}
	for _, id := range strings.Split(ids, ",") {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if !available[id] {
			return fmt.Errorf("unknown task %q", id)
		}
		want[id] = true
	}
	if len(want) == 0 {
		return errors.New("--task lists no task ids")
	}
	kept := make([]suite.Entry, 0, len(s.Entries))
	for _, e := range s.Entries {
		if want[e.Task.ID] {
			kept = append(kept, e)
		}
	}
	s.Entries = kept
	return nil
}

// loadConfig loads the project config. Without an explicit --config it layers
// the user-wide global config underneath; an explicit --config is a bypass
// that reads only that file.
func loadConfig(fs *flag.FlagSet, projectPath string) (*config.Config, error) {
	return loadConfigPath(projectPath, configExplicit(fs))
}

func loadConfigPath(projectPath string, explicit bool) (*config.Config, error) {
	if explicit {
		return config.Load(projectPath)
	}
	return config.LoadLayered(projectPath)
}

// configExplicit reports whether --config was passed, rather than left at its
// default. The default value alone cannot tell the two apart.
func configExplicit(fs *flag.FlagSet) bool {
	explicit := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "config" {
			explicit = true
		}
	})
	return explicit
}

// configHash covers every config file that fed a run, so a change in either the
// global or the project config changes the recorded hash. An explicit --config
// bypasses the global layer, so only that file is hashed.
func configHash(projectPath string, explicit bool) string {
	paths := []string{projectPath}
	if !explicit {
		if globalPath, err := config.GlobalPath(); err == nil {
			paths = append([]string{globalPath}, paths...)
		}
	}
	return filesHash(paths...)
}

// filesHash hashes the contents of the files that exist, in order, with a
// length prefix so adjacent contents cannot be confused. It returns "" when
// none can be read, matching the old single-file hash of a missing file.
func filesHash(paths ...string) string {
	h := sha256.New()
	read := false
	for _, path := range paths {
		b, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		read = true
		fmt.Fprintf(h, "%d\x00", len(b))
		h.Write(b)
	}
	if !read {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}

func version() string {
	info, ok := debug.ReadBuildInfo()
	if !ok || info.Main.Version == "" {
		return "(devel)"
	}
	return info.Main.Version
}

func usage(w io.Writer) {
	fmt.Fprint(w, `gauntlet runs coding tasks across agent profiles and reports the results.

usage:
  gauntlet init [--config PATH]
  gauntlet validate [suite] [--config PATH] [--deep] [--offline]
  gauntlet run <suite> [flags]
  gauntlet report [run-id] [--json|--html]
  gauntlet results [--suite NAME] [--limit N] [run-id ...]
  gauntlet runs [--clean]
  gauntlet dashboard [--addr HOST:PORT] [--suite NAME] [--limit N]
  gauntlet tui [--config PATH]
  gauntlet trace [run-id]
  gauntlet baseline set <run-id>
  gauntlet compare <run-id> [--baseline <run-id>]
  gauntlet serve-mcp

compare flags:
  --baseline RUN_ID     baseline run (default: stored baseline for the suite)

run flags:
  --config PATH         config file (default gauntlet.yaml, layered over ~/.gauntlet/gauntlet.yaml)
  --profiles a,b        profiles to run (default: all)
  --task a,b            only these task ids (default: all in the suite)
  --trials N            trials per cell (default: config, 3)
  --parallel N          concurrent trials (default: config, 2)
  --require-sandbox     fail unless antakarsa and agentbox are both in use
  --sandbox-net MODE    agentbox network mode: off, on, install, proxy (default off)
  --sandbox-memory SIZE agentbox per-run memory budget, e.g. 48GiB (default: agentbox's own)
  --strict              fail a trial that reports a safety violation
  --offline             never fetch repositories

exit codes:
  run: 0 completed (even with failed trials), 1 harness failure/interrupted, 2 invalid input
  report: 0 ok, 2 unknown run
  runs: 0 ok, 2 invalid input
  trace: 0 ok, 2 unknown run or no recorded spans
  compare: 0 fully covered clean, 1 regression, 2 invalid/insufficient/uncovered
  validate: 0 valid, 1 problems found, 2 unreadable config or suites
  tui: 0 ok, 1 runtime error, 2 invalid input
`)
}
