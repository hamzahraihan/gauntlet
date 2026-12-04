// Command gauntlet runs suites of coding tasks across agent profiles and
// reports what actually happened.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"sort"
	"strings"

	"github.com/hamzahraihan/gauntlet/internal/config"
	"github.com/hamzahraihan/gauntlet/internal/model"
	"github.com/hamzahraihan/gauntlet/internal/report"
	"github.com/hamzahraihan/gauntlet/internal/run"
	"github.com/hamzahraihan/gauntlet/internal/sandbox"
	"github.com/hamzahraihan/gauntlet/internal/store"
	"github.com/hamzahraihan/gauntlet/internal/suite"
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
	os.Exit(runCLI(os.Args[1:], os.Stdout, os.Stderr))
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
	trials := fs.Int("trials", 0, "trials per cell (default: config)")
	parallel := fs.Int("parallel", 0, "parallel trials (default: config)")
	requireSandbox := fs.Bool("require-sandbox", false, "fail if antakarsa and agentbox are not both in use")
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

	cfg, err := config.Load(*configPath)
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

	ws := workspace.Git()
	if a := workspace.Antakarsa(); a.Available(context.Background()) {
		ws = a
	} else {
		fmt.Fprintln(stderr, "warning: antakarsa not found; workspace is git-worktree (degraded)")
	}
	sb := sandbox.None()
	if a := sandbox.Agentbox(); a.Available(context.Background()) {
		sb = a
	} else {
		fmt.Fprintln(stderr, "warning: agentbox not available; sandbox is none (degraded)")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	// After the first interrupt the run is already cancelling; restore the
	// default handler so a second Ctrl-C can kill a wedged agent.
	go func() {
		<-ctx.Done()
		stop()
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
		ConfigHash:     fileHash(*configPath),
		Version:        version(),
	})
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

func cmdReport(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("report", flag.ContinueOnError)
	fs.SetOutput(stderr)
	if err := fs.Parse(reorderFlags(fs, args)); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() > 1 {
		fmt.Fprintln(stderr, "usage: gauntlet report [run-id]")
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
	table, err := report.Render(res)
	if err != nil {
		fmt.Fprintf(stderr, "report: %v\n", err)
		return 1
	}
	fmt.Fprint(stdout, table)
	return 0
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

func fileHash(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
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
  gauntlet run <suite> [flags]
  gauntlet report [run-id]

run flags:
  --config PATH         config file (default gauntlet.yaml)
  --profiles a,b        profiles to run (default: all)
  --trials N            trials per cell (default: config, 3)
  --parallel N          concurrent trials (default: config, 2)
  --require-sandbox     fail unless antakarsa and agentbox are both in use
  --strict              fail a trial that reports a safety violation
  --offline             never fetch repositories

exit codes:
  run: 0 completed (even with failed trials), 1 harness failure/interrupted, 2 invalid input
  report: 0 ok, 2 unknown run
`)
}
