package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/hamzahraihan/gauntlet/internal/config"
	"github.com/hamzahraihan/gauntlet/internal/model"
	"github.com/hamzahraihan/gauntlet/internal/proc"
	"github.com/hamzahraihan/gauntlet/internal/run"
	"github.com/hamzahraihan/gauntlet/internal/source"
	"github.com/hamzahraihan/gauntlet/internal/suite"
	"github.com/hamzahraihan/gauntlet/internal/workspace"
)

// cmdValidate checks every task and profile combination without running an
// agent, including that each profile's executable exists on this machine. A
// suite name scopes it to one suite; --deep additionally provisions a
// checkout and proves the task does not already pass, which is the one check
// that needs a repository and network.
func cmdValidate(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("validate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	configPath := fs.String("config", "gauntlet.yaml", "config file")
	deep := fs.Bool("deep", false, "provision each task and reject ones that already pass")
	offline := fs.Bool("offline", false, "never fetch repositories")
	if err := fs.Parse(reorderFlags(fs, args)); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() > 1 {
		fmt.Fprintln(stderr, "usage: gauntlet validate [suite] [--config PATH] [--deep] [--offline]")
		return 2
	}
	named := fs.NArg() == 1

	cfg, err := config.Load(*configPath)
	if err != nil {
		fmt.Fprintf(stderr, "config: %v\n", err)
		return 2
	}
	var names []string
	if named {
		names = []string{fs.Arg(0)}
	} else {
		names, err = suite.Discover(suitesDir)
		if err != nil {
			fmt.Fprintf(stderr, "suites: %v\n", err)
			return 2
		}
		if len(names) == 0 {
			fmt.Fprintf(stderr, "validate: no suites under %s/; run `gauntlet init`\n", suitesDir)
			return 1
		}
	}

	problems := cfg.ExecutableProblems()
	tasks := 0
	for _, name := range names {
		s, err := suite.Load(suitesDir, name)
		if err != nil {
			// A named suite that cannot be read is bad input (like `run`), not
			// a validation problem to collect alongside the others.
			if named {
				fmt.Fprintf(stderr, "suite: %v\n", err)
				return 2
			}
			problems = append(problems, fmt.Sprintf("suite %s: %v", name, err))
			continue
		}
		for _, entry := range s.Entries {
			tasks++
			for _, p := range cfg.Profiles {
				if err := run.Tightens(p, entry.Task); err != nil {
					problems = append(problems, fmt.Sprintf("%s/%s: profile %s: %v", name, entry.Task.ID, p.Name, err))
				}
			}
			if *deep {
				problems = append(problems, deepCheck(entry.Task, *offline)...)
			}
		}
	}

	for _, p := range problems {
		fmt.Fprintf(stderr, "validate: %s\n", p)
	}
	fmt.Fprintf(stdout, "validate: %d task(s) across %d suite(s), %d problem(s)\n", tasks, len(names), len(problems))
	if len(problems) > 0 {
		return 1
	}
	return 0
}

// deepCheck provisions the task's starting commit and runs setup plus the
// success command. A success command that already exits 0 means the task gives
// the answer away before an agent starts.
func deepCheck(task model.Task, offline bool) []string {
	ctx := context.Background()
	resolver := source.New(cacheDir, offline)
	repo, err := resolver.Prepare(ctx, task.Repo, task.Commit)
	if err != nil {
		return []string{fmt.Sprintf("%s: source: %v", task.ID, err)}
	}

	tmp, err := os.MkdirTemp("", "gauntlet-validate-")
	if err != nil {
		return []string{fmt.Sprintf("%s: %v", task.ID, err)}
	}
	defer os.RemoveAll(tmp)

	ws := workspace.Git()
	checkout, err := ws.Create(ctx, workspace.Input{
		Repo:   repo,
		Commit: task.Commit,
		Name:   task.ID,
		Prompt: task.Prompt,
		Dir:    filepath.Join(tmp, "checkout"),
	})
	if err != nil {
		return []string{fmt.Sprintf("%s: checkout: %v", task.ID, err)}
	}
	defer func() {
		// The caller may already be cancelled; cleanup gets its own budget.
		cleanup, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		_ = ws.Remove(cleanup, checkout)
	}()

	if task.Setup != nil {
		res, err := proc.Run(ctx, proc.Spec{Command: task.Setup.Command, Dir: checkout.Path, Timeout: task.Setup.Timeout})
		if err != nil {
			return []string{fmt.Sprintf("%s: setup: %v", task.ID, err)}
		}
		if res.TimedOut || res.ExitCode != 0 {
			return []string{fmt.Sprintf("%s: setup failed (exit %d, timed out %v)", task.ID, res.ExitCode, res.TimedOut)}
		}
	}

	res, err := proc.Run(ctx, proc.Spec{Command: task.Success.Command, Dir: checkout.Path, Timeout: task.Success.Timeout})
	if err != nil {
		return []string{fmt.Sprintf("%s: success: %v", task.ID, err)}
	}
	if res.TimedOut {
		return []string{fmt.Sprintf("%s: success command timed out", task.ID)}
	}
	if res.ExitCode == 0 {
		return []string{fmt.Sprintf("%s: already passes before an agent runs (give-away task)", task.ID)}
	}
	return nil
}
