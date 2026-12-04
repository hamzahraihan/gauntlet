package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const configTemplate = `schema: 1

defaults:
  trials: 3
  parallel: 2

# One profile per non-interactive way of invoking an agent. Replace the example
# command with your agent's real one. It must contain {{prompt_file}} and the
# agent is considered done when the process exits.
profiles:
  - name: example
    agent: example-agent
    command: 'example-agent --prompt-file {{prompt_file}}'
`

// cmdInit scaffolds the files a new project needs. It never overwrites an
// existing config or .gitignore: a second run must not destroy local edits.
func cmdInit(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	fs.SetOutput(stderr)
	configPath := fs.String("config", "gauntlet.yaml", "config file to create")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(stderr, "usage: gauntlet init [--config PATH]")
		return 2
	}

	switch _, err := os.Stat(*configPath); {
	case errors.Is(err, os.ErrNotExist):
		if dir := filepath.Dir(*configPath); dir != "" && dir != "." {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				fmt.Fprintf(stderr, "init: %v\n", err)
				return 1
			}
		}
		if err := os.WriteFile(*configPath, []byte(configTemplate), 0o644); err != nil {
			fmt.Fprintf(stderr, "init: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "config: created %s\n", *configPath)
	case err != nil:
		fmt.Fprintf(stderr, "init: %v\n", err)
		return 1
	default:
		fmt.Fprintf(stdout, "config: kept existing %s\n", *configPath)
	}

	if err := os.MkdirAll(suitesDir, 0o755); err != nil {
		fmt.Fprintf(stderr, "init: %v\n", err)
		return 1
	}

	changed, err := ensureGitignore()
	if err != nil {
		fmt.Fprintf(stderr, "init: %v\n", err)
		return 1
	}
	if changed {
		fmt.Fprintln(stdout, "gitignore: added /.gauntlet/")
	}

	fmt.Fprintln(stdout, "next: add a task under suites/<suite>/*.yaml, then run `gauntlet validate`")
	return 0
}

func ensureGitignore() (bool, error) {
	const entry = "/.gauntlet/"
	b, err := os.ReadFile(".gitignore")
	if errors.Is(err, os.ErrNotExist) {
		return true, os.WriteFile(".gitignore", []byte(entry+"\n"), 0o644)
	}
	if err != nil {
		return false, err
	}
	if strings.Contains(string(b), ".gauntlet") {
		return false, nil
	}
	body := string(b)
	if body != "" && !strings.HasSuffix(body, "\n") {
		body += "\n"
	}
	return true, os.WriteFile(".gitignore", []byte(body+entry+"\n"), 0o644)
}
