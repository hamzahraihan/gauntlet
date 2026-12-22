package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/hamzahraihan/gauntlet/internal/config"
	"github.com/hamzahraihan/gauntlet/internal/model"
	"github.com/hamzahraihan/gauntlet/internal/run"
	"github.com/hamzahraihan/gauntlet/internal/store"
	"github.com/hamzahraihan/gauntlet/internal/suite"
	"github.com/hamzahraihan/gauntlet/internal/trace"
	"github.com/hamzahraihan/gauntlet/internal/tui"
)

// cmdTUI opens the terminal viewer for recorded runs, with the ability to
// launch new runs from inside it.
func cmdTUI(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("tui", flag.ContinueOnError)
	fs.SetOutput(stderr)
	configPath := fs.String("config", "gauntlet.yaml", "config file")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(stderr, "usage: gauntlet tui [--config PATH]")
		return 2
	}

	// Browsing recorded runs needs only the store, so a missing or broken
	// config degrades to viewer-only (no launcher) instead of exiting.
	explicit := configExplicit(fs)
	cfg, cfgOK := loadTUIConfig(*configPath, explicit, stderr)

	// A missing or broken suites directory must not stop the viewer: recorded
	// runs are still browsable, only launching is unavailable.
	var suites []tui.SuiteInfo
	names, derr := suite.Discover(suitesDir)
	if derr != nil {
		fmt.Fprintf(stderr, "tui: %v\n", derr)
	} else {
		for _, name := range names {
			s, err := suite.Load(suitesDir, name)
			if err != nil {
				fmt.Fprintf(stderr, "tui: %v\n", err)
				continue
			}
			info := tui.SuiteInfo{
				Name:  s.Name,
				Tasks: make([]tui.TaskInfo, 0, len(s.Entries)),
			}
			for _, e := range s.Entries {
				info.Tasks = append(info.Tasks, tui.TaskInfo{
					ID:     e.Task.ID,
					Repo:   e.Task.Repo,
					Prompt: e.Task.Prompt,
				})
			}
			suites = append(suites, info)
		}
	}

	profiles := make([]tui.ProfileInfo, 0, len(cfg.Profiles))
	for _, p := range cfg.Profiles {
		profiles = append(profiles, tui.ProfileInfo{Name: p.Name, Agent: p.Agent})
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

	var launcher tui.Launcher
	if cfgOK {
		launcher = &tuiLauncher{cfg: cfg, configPath: *configPath, configExplicit: explicit, store: st}
	}
	if err := tui.Run(tui.Options{
		Data:            st,
		Launcher:        launcher,
		Suites:          suites,
		Profiles:        profiles,
		DefaultTrials:   cfg.Defaults.Trials,
		DefaultParallel: cfg.Defaults.Parallel,
	}); err != nil {
		fmt.Fprintf(stderr, "tui: %v\n", err)
		return 1
	}
	return 0
}

// loadTUIConfig loads the config for the TUI. On failure it warns to stderr
// and returns an empty config with ok=false, so the caller can open the
// viewer without a launcher instead of refusing to start.
func loadTUIConfig(path string, explicit bool, stderr io.Writer) (cfg *config.Config, ok bool) {
	cfg, err := loadConfigPath(path, explicit)
	if err != nil {
		fmt.Fprintf(stderr, "config: %v\n", err)
		return &config.Config{}, false
	}
	return cfg, true
}

// tuiLauncher adapts a LaunchRequest from the TUI to a run.Execute call, the
// same way cmdRun does for the CLI.
type tuiLauncher struct {
	cfg            *config.Config
	configPath     string
	configExplicit bool
	store          store.Store
}

func (l *tuiLauncher) Launch(ctx context.Context, req tui.LaunchRequest, onTrial func(model.Trial)) (model.RunResult, error) {
	s, err := suite.Load(suitesDir, req.Suite)
	if err != nil {
		return model.RunResult{}, err
	}
	if err := selectTasks(s, strings.Join(req.TaskIDs, ",")); err != nil {
		return model.RunResult{}, err
	}
	profiles, err := selectProfiles(l.cfg.Profiles, strings.Join(req.ProfileNames, ","))
	if err != nil {
		return model.RunResult{}, err
	}
	trials := req.Trials
	if trials == 0 {
		trials = l.cfg.Defaults.Trials
	}
	parallel := req.Parallel
	if parallel == 0 {
		parallel = l.cfg.Defaults.Parallel
	}

	// Stderr writes would corrupt the Bubble Tea alt-screen. Degradation is
	// recorded in the manifest and per-trial facts instead, and the TUI
	// report shows it.
	ws, sb, err := pickProviders(io.Discard, model.SandboxNetOff, 0)
	if err != nil {
		return model.RunResult{}, err
	}

	res, err := run.Execute(ctx, run.Request{
		Suite:         s,
		Profiles:      profiles,
		Trials:        trials,
		Parallel:      parallel,
		Store:         l.store,
		Workspace:     ws,
		Sandbox:       sb,
		ArtifactsRoot: runsDir,
		CacheDir:      cacheDir,
		Offline:       req.Offline,
		Strict:        req.Strict,
		ConfigHash:    configHash(l.configPath, l.configExplicit),
		Version:       version(),
		OnTrial:       onTrial,
	})
	// Spans ended when Execute returned, so they are all in the recorder now.
	// Saving the trace is observability: a failure here must not fail the
	// launched run. The error is ignored silently because writing to stderr
	// would corrupt the Bubble Tea alt-screen; the TUI shows the report, so
	// no table is printed here either.
	if res.Manifest.ID != "" && res.TraceID != "" {
		if spans := trace.TakeSpans(res.TraceID); len(spans) > 0 {
			_ = l.store.SaveSpans(context.Background(), res.Manifest.ID, spans)
		}
	}
	return res, err
}
