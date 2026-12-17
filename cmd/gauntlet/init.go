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
	if !filepath.IsLocal(*configPath) {
		fmt.Fprintf(stderr, "init: --config must stay inside the project directory: %s\n", *configPath)
		return 2
	}

	// All writes go through a handle on the project directory, so a symlink
	// planted in the checkout cannot redirect them outside it.
	root, err := os.OpenRoot(".")
	if err != nil {
		fmt.Fprintf(stderr, "init: %v\n", err)
		return 1
	}
	defer root.Close()

	switch fi, err := root.Lstat(*configPath); {
	case errors.Is(err, os.ErrNotExist):
		if dir := filepath.Dir(*configPath); dir != "" && dir != "." {
			if err := root.MkdirAll(dir, 0o755); err != nil {
				fmt.Fprintf(stderr, "init: %v\n", err)
				return 1
			}
		}
		if err := createFile(root, *configPath, configTemplate); err != nil {
			fmt.Fprintf(stderr, "init: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "config: created %s\n", *configPath)
	case err != nil:
		fmt.Fprintf(stderr, "init: %v\n", err)
		return 1
	case fi.Mode()&os.ModeSymlink != 0:
		fmt.Fprintf(stderr, "init: %s is a symbolic link; refusing to write through it\n", *configPath)
		return 1
	default:
		fmt.Fprintf(stdout, "config: kept existing %s\n", *configPath)
	}

	if err := root.MkdirAll(suitesDir, 0o755); err != nil {
		fmt.Fprintf(stderr, "init: %v\n", err)
		return 1
	}

	changed, err := ensureGitignore(root)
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

// createFile creates name under root with body. O_EXCL means an existing
// file, symlink or concurrent creator is never overwritten.
func createFile(root *os.Root, name, body string) error {
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, werr := io.WriteString(f, body)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	return werr
}

// ensureGitignore appends /.gauntlet/ to .gitignore unless it is already
// ignored. It reads, decides and writes through one handle opened without
// following a symlink, so the target cannot be swapped in between.
func ensureGitignore(root *os.Root) (bool, error) {
	const entry = "/.gauntlet/"
	f, err := openNoFollow(root, ".gitignore", os.O_RDWR, 0)
	if errors.Is(err, os.ErrNotExist) {
		return true, createFile(root, ".gitignore", entry+"\n")
	}
	if err != nil {
		return false, err
	}
	defer f.Close()
	b, err := io.ReadAll(f)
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
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return false, err
	}
	if err := f.Truncate(0); err != nil {
		return false, err
	}
	_, err = io.WriteString(f, body+entry+"\n")
	return true, err
}

// openNoFollow opens name under root, rejecting a symlink at the final
// component. Lstat is checked against the opened handle, so a swap between
// the check and the open cannot redirect the write.
func openNoFollow(root *os.Root, name string, flag int, perm os.FileMode) (*os.File, error) {
	before, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if before.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%s is a symbolic link", name)
	}
	f, err := root.OpenFile(name, flag, perm)
	if err != nil {
		return nil, err
	}
	after, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	if !os.SameFile(before, after) {
		f.Close()
		return nil, fmt.Errorf("%s changed while opening", name)
	}
	return f, nil
}
