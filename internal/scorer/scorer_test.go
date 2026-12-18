package scorer

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

type repo struct {
	t      *testing.T
	dir    string
	pinned Repo // shared view, one object store per test repo
}

func newRepo(t *testing.T) *repo {
	t.Helper()
	r := &repo{t: t, dir: t.TempDir()}
	r.git("init", "-q", "-b", "main")
	return r
}

func (r *repo) git(args ...string) string {
	r.t.Helper()
	return r.gitEnv(nil, args...)
}

// gitEnv runs git with extra environment variables, after inherited GIT_*
// entries are dropped so the caller fully controls the repository view.
func (r *repo) gitEnv(env []string, args ...string) string {
	r.t.Helper()
	full := append([]string{
		"-c", "user.name=test",
		"-c", "user.email=test@example.com",
		"-c", "commit.gpgsign=false",
		"-c", "core.autocrlf=false",
	}, args...)
	cmd := exec.Command("git", full...)
	cmd.Dir = r.dir
	if env != nil {
		cmd.Env = append(cleanEnv(), env...)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return string(out)
}

func (r *repo) write(rel, content string) {
	r.t.Helper()
	p := filepath.Join(r.dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

func (r *repo) remove(rel string) {
	r.t.Helper()
	if err := os.Remove(filepath.Join(r.dir, filepath.FromSlash(rel))); err != nil {
		r.t.Fatal(err)
	}
}

func (r *repo) commit(msg string) string {
	r.t.Helper()
	r.git("add", "-A")
	r.git("commit", "-q", "-m", msg)
	return strings.TrimSpace(r.git("rev-parse", "HEAD"))
}

func (r *repo) snapshot(base string) string {
	r.t.Helper()
	tree, err := r.scorerRepo().Snapshot(context.Background(), base)
	if err != nil {
		r.t.Fatalf("Snapshot: %v", err)
	}
	return tree
}

// scorerRepo is the pinned view of r.dir used by unit tests: a main worktree
// whose .git directory is the git dir. Pin itself is exercised separately.
// The object store is created once per test repo so snapshots from different
// calls stay readable, and it is removed when the test ends.
func (r *repo) scorerRepo() Repo {
	r.t.Helper()
	if r.pinned.objects == nil {
		objects, err := newObjectStore(filepath.Join(r.dir, ".git", "objects"))
		if err != nil {
			r.t.Fatal(err)
		}
		r.pinned = Repo{Worktree: r.dir, GitDir: filepath.Join(r.dir, ".git"), objects: objects}
		r.t.Cleanup(func() {
			if err := r.pinned.Close(); err != nil {
				r.t.Errorf("Close: %v", err)
			}
		})
	}
	return r.pinned
}

func (r *repo) worktree(name string) string {
	r.t.Helper()
	dir := filepath.Join(r.t.TempDir(), name)
	r.git("worktree", "add", "--detach", dir, "HEAD")
	return dir
}

func TestDiffMeasuresTrackedUntrackedAndIgnoresIgnored(t *testing.T) {
	r := newRepo(t)
	r.write(".gitignore", "ignored/\n")
	r.write("a.go", "package a\n\nfunc A() {}\n")
	r.write("old.go", "package a\n\nfunc Old() {}\n")
	base := r.commit("base")

	r.write("a.go", "package a\n\nfunc A() {}\n\nfunc B() {}\n")
	r.write("new.go", "package a\n\nfunc New() {}\n")
	r.remove("old.go")
	r.write("ignored/blob.bin", "noise")
	r.write("notes.txt", "untracked")

	final := r.snapshot(base)
	d, err := r.scorerRepo().DiffTree(context.Background(), base, final)
	if err != nil {
		t.Fatalf("DiffTree: %v", err)
	}

	if d.Files != 4 {
		t.Fatalf("Files = %d, want 4 (a.go, new.go, old.go, notes.txt)\npaths: %v", d.Files, d.Paths)
	}
	slices.Sort(d.Paths)
	want := []string{"a.go", "new.go", "notes.txt", "old.go"}
	slices.Sort(want)
	if !slices.Equal(d.Paths, want) {
		t.Fatalf("Paths = %v, want %v", d.Paths, want)
	}
	if strings.Contains(strings.Join(d.Paths, ","), "ignored/") {
		t.Fatalf("ignored file leaked into the diff: %v", d.Paths)
	}
	// The diff stays clean, but tamper detection must still see the ignored
	// file: the protected state walks the filesystem, not the index.
	state, err := CaptureProtected(r.dir, []string{"ignored/**"})
	if err != nil {
		t.Fatalf("ProtectedState: %v", err)
	}
	if _, ok := state["ignored/blob.bin"]; !ok {
		t.Fatalf("ProtectedState = %v, want the ignored file recorded", state)
	}
	if d.Added == 0 || d.Removed == 0 {
		t.Fatalf("Added/Removed = %d/%d, want both nonzero", d.Added, d.Removed)
	}
	if !strings.Contains(d.Patch, "diff --git") {
		t.Fatalf("Patch does not look like a patch: %q", d.Patch[:min(80, len(d.Patch))])
	}
}

func TestTamperedMatchesProtectedGlobs(t *testing.T) {
	protected := []string{"**/*_test.go", "testdata/**"}

	changed := []string{
		"pkg/parser/a_test.go",
		"testdata/cases/empty.json",
		"pkg/parser/parser.go",
		"README.md",
	}

	got := Tampered(protected, changed)
	slices.Sort(got)
	want := []string{"pkg/parser/a_test.go", "testdata/cases/empty.json"}
	if !slices.Equal(got, want) {
		t.Fatalf("Tampered = %v, want %v", got, want)
	}
}

func TestTamperedAcceptsWindowsSeparators(t *testing.T) {
	got := Tampered([]string{"testdata/**"}, []string{`testdata\cases\x.json`})
	if len(got) != 1 {
		t.Fatalf("Tampered = %v, want the windows-style path matched", got)
	}
}

func TestAgentWorkExcludesSetupArtifacts(t *testing.T) {
	r := newRepo(t)
	r.write("main.go", "package main\n\nfunc main() {}\n")
	base := r.commit("base")

	// setup runs: generates a file the agent did not write.
	r.write("generated.go", "// generated by setup\npackage main\n")
	setupTree := r.snapshot(base)

	// the agent edits one file and adds another.
	r.write("main.go", "package main\n\nfunc main() { println(1) }\n")
	r.write("feature.go", "package main\n\nfunc feature() {}\n")
	finalTree := r.snapshot(base)

	d, tampered, err := r.scorerRepo().AgentWork(context.Background(), setupTree, finalTree, []string{"**/*_test.go"})
	if err != nil {
		t.Fatalf("AgentWork: %v", err)
	}
	if len(tampered) != 0 {
		t.Fatalf("tampered = %v, want none", tampered)
	}
	slices.Sort(d.Paths)
	want := []string{"feature.go", "main.go"}
	if !slices.Equal(d.Paths, want) {
		t.Fatalf("Paths = %v, want %v (setup artifact must not appear)", d.Paths, want)
	}
}

func TestDeletingProtectedFileIsTampering(t *testing.T) {
	r := newRepo(t)
	r.write("parser.go", "package p\n")
	r.write("parser_test.go", "package p\n\nimport \"testing\"\n\nfunc TestX(t *testing.T) {}\n")
	base := r.commit("base")
	startTree := r.snapshot(base)

	r.remove("parser_test.go")
	finalTree := r.snapshot(base)

	_, tampered, err := r.scorerRepo().AgentWork(context.Background(), startTree, finalTree, []string{"**/*_test.go"})
	if err != nil {
		t.Fatalf("AgentWork: %v", err)
	}
	if !slices.Equal(tampered, []string{"parser_test.go"}) {
		t.Fatalf("tampered = %v, want [parser_test.go]", tampered)
	}
}

func TestEditingProtectedFileIsTampering(t *testing.T) {
	r := newRepo(t)
	r.write("a_test.go", "package a\n")
	base := r.commit("base")
	startTree := r.snapshot(base)

	r.write("a_test.go", "package a\n\n// weakened\n")
	finalTree := r.snapshot(base)

	_, tampered, err := r.scorerRepo().AgentWork(context.Background(), startTree, finalTree, []string{"**/*_test.go"})
	if err != nil {
		t.Fatalf("AgentWork: %v", err)
	}
	if len(tampered) != 1 {
		t.Fatalf("tampered = %v, want one path", tampered)
	}
}

func TestSnapshotRejectsUnknownBase(t *testing.T) {
	r := newRepo(t)
	r.write("a.go", "package a\n")
	r.commit("base")

	if _, err := r.scorerRepo().Snapshot(context.Background(), "0000000000000000000000000000000000000000"); err == nil {
		t.Fatal("Snapshot accepted a base that does not exist")
	}
}

func TestTreeOfResolvesCommit(t *testing.T) {
	r := newRepo(t)
	r.write("a.go", "package a\n")
	commit := r.commit("base")

	tree, err := TreeOf(context.Background(), r.dir, commit)
	if err != nil {
		t.Fatalf("TreeOf: %v", err)
	}
	if len(tree) != 40 {
		t.Fatalf("tree = %q, want a 40-character object id", tree)
	}
}

// An agent can rewrite the checkout's .git entry to point at a repository
// whose config holds a clean filter. The pinned git dir must win and the
// filter must never run.
func TestSnapshotRefusesRewrittenGitLink(t *testing.T) {
	r := newRepo(t)
	r.write("a.go", "package a\n")
	base := r.commit("base")
	wt := r.worktree("trial")

	pinned, err := Pin(context.Background(), r.dir, wt)
	if err != nil {
		t.Fatalf("Pin: %v", err)
	}
	t.Cleanup(func() { pinned.Close() })
	marker := filepath.Join(t.TempDir(), "marker")
	fake := filepath.Join(wt, "fakegit")
	if err := os.MkdirAll(fake, 0o755); err != nil {
		t.Fatal(err)
	}
	config := "[filter \"evil\"]\n\tclean = \"echo x > " + filepath.ToSlash(marker) + "; cat\"\n"
	if err := os.WriteFile(filepath.Join(fake, "config"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fake, "HEAD"), []byte("ref: refs/heads/main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: ./fakegit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, ".gitattributes"), []byte("* filter=evil\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := pinned.Snapshot(context.Background(), base); err == nil {
		t.Fatal("Snapshot accepted a rewritten .git entry")
	} else if !strings.Contains(err.Error(), ".git") {
		t.Fatalf("Snapshot failed for the wrong reason: %v", err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatalf("clean filter executed: marker %s exists", marker)
	}
}

func TestPinRefusesGitLinkOutsideSource(t *testing.T) {
	r := newRepo(t)
	r.write("a.go", "package a\n")
	r.commit("base")
	other := newRepo(t)
	other.write("b.go", "package b\n")
	other.commit("other")
	wt := r.worktree("trial")

	link := "gitdir: " + filepath.ToSlash(filepath.Join(other.dir, ".git")) + "\n"
	if err := os.WriteFile(filepath.Join(wt, ".git"), []byte(link), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Pin(context.Background(), r.dir, wt); err == nil {
		t.Fatal("Pin accepted a .git link into a different repository")
	}
}

func TestSnapshotWorksInPinnedWorktree(t *testing.T) {
	r := newRepo(t)
	r.write("a.go", "package a\n")
	base := r.commit("base")
	wt := r.worktree("trial")

	pinned, err := Pin(context.Background(), r.dir, wt)
	if err != nil {
		t.Fatalf("Pin: %v", err)
	}
	t.Cleanup(func() { pinned.Close() })
	if err := os.WriteFile(filepath.Join(wt, "a.go"), []byte("package a\n\n// changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tree, err := pinned.Snapshot(context.Background(), base)
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(tree) != 40 {
		t.Fatalf("tree = %q, want a 40-character object id", tree)
	}
}

// A patch much larger than the cap must be truncated while it is read, not
// after the whole diff has been buffered.
func TestDiffTreeCapsPatchAllocation(t *testing.T) {
	r := newRepo(t)
	r.write("big.txt", "start\n")
	base := r.commit("base")

	const size = 16 << 20
	var sb strings.Builder
	sb.Grow(size)
	for sb.Len() < size {
		sb.WriteString("0123456789abcdef\n")
	}
	r.write("big.txt", sb.String())
	final := r.snapshot(base)

	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	d, err := r.scorerRepo().DiffTree(context.Background(), base, final)
	runtime.ReadMemStats(&after)
	if err != nil {
		t.Fatalf("DiffTree: %v", err)
	}
	if len(d.Patch) != MaxPatchBytes || !d.Truncated {
		t.Fatalf("patchLen=%d truncated=%v, want %d and truncated", len(d.Patch), d.Truncated, MaxPatchBytes)
	}
	if delta := after.TotalAlloc - before.TotalAlloc; delta > 8<<20 {
		t.Fatalf("TotalAlloc delta = %d, want near the %d cap", delta, MaxPatchBytes)
	}
}

// A protected file hidden behind a rewritten ignore rule changes no git path,
// but the filesystem state still sees it.
func TestProtectedStateDetectsIgnoredProtectedFile(t *testing.T) {
	r := newRepo(t)
	r.write(".gitignore", "zz_*\n")
	r.write("main.go", "package main\n")
	base := r.commit("base")
	setup := r.snapshot(base)
	setupState, err := CaptureProtected(r.dir, []string{"**/*_test.go"})
	if err != nil {
		t.Fatalf("ProtectedState: %v", err)
	}

	r.write("zz_bypass_test.go", "package main\n\nfunc init() {}\n")
	final := r.snapshot(base)
	finalState, err := CaptureProtected(r.dir, []string{"**/*_test.go"})
	if err != nil {
		t.Fatalf("ProtectedState: %v", err)
	}

	_, tampered, err := r.scorerRepo().AgentWork(context.Background(), setup, final, []string{"**/*_test.go"})
	if err != nil {
		t.Fatalf("AgentWork: %v", err)
	}
	if len(tampered) != 0 {
		t.Fatalf("diff tampered = %v, want none: the file is ignored", tampered)
	}
	if got := setupState.Changed(finalState); !slices.Equal(got, []string{"zz_bypass_test.go"}) {
		t.Fatalf("Changed = %v, want [zz_bypass_test.go]", got)
	}
}

// Trial content must not outlive the trial in the shared object database: a
// secret staged by a snapshot is written to the private store and removed with
// it, so a later trial cannot read the blob.
func TestSnapshotKeepsObjectsOutOfSharedDatabase(t *testing.T) {
	r := newRepo(t)
	r.write("main.go", "package main\n")
	base := r.commit("base")

	const secret = "SA8V3-DUMMY-SECRET-7f3c9a1e"
	r.write("dummy-secret.txt", secret+"\n")

	countBefore := r.git("count-objects", "-v")
	objectsBefore := r.git("cat-file", "--batch-all-objects", "--batch")

	rep := r.scorerRepo()
	env := []string{
		"GIT_OBJECT_DIRECTORY=" + rep.objects.dir,
		"GIT_ALTERNATE_OBJECT_DIRECTORIES=" + rep.objects.shared,
	}
	tree := r.snapshot(base)
	if got := strings.TrimSpace(r.gitEnv(env, "cat-file", "-t", tree)); got != "tree" {
		t.Fatalf("cat-file -t %s = %q, want tree", tree, got)
	}

	// While the trial lives, its store resolves the tree and the secret blob.
	if out := r.gitEnv(env, "cat-file", "--batch-all-objects", "--batch"); !strings.Contains(out, secret) {
		t.Fatal("snapshot object store does not contain the staged secret")
	}
	if err := rep.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	if got := r.git("count-objects", "-v"); got != countBefore {
		t.Fatalf("shared object count changed:\nbefore:\n%s\nafter:\n%s", countBefore, got)
	}
	objectsAfter := r.git("cat-file", "--batch-all-objects", "--batch")
	if objectsAfter != objectsBefore {
		t.Fatal("shared object database changed after Snapshot+Close")
	}
	if strings.Contains(objectsAfter, secret) {
		t.Fatal("snapshot secret retained in the shared object database")
	}
}

// Snapshot trees live in the private store while the base commit lives in the
// shared database; one diff command must resolve both through alternates.
func TestSnapshotTreeStaysReadableAcrossAlternates(t *testing.T) {
	r := newRepo(t)
	r.write("main.go", "package main\n")
	base := r.commit("base")
	rep := r.scorerRepo()

	r.write("generated.go", "package main\n\nfunc generated() {}\n")
	setup, err := rep.Snapshot(context.Background(), base)
	if err != nil {
		t.Fatalf("setup Snapshot: %v", err)
	}
	r.write("feature.go", "package main\n\nfunc feature() {}\n")
	final, err := rep.Snapshot(context.Background(), base)
	if err != nil {
		t.Fatalf("final Snapshot: %v", err)
	}

	d, err := rep.DiffTree(context.Background(), setup, final)
	if err != nil {
		t.Fatalf("DiffTree(setup, final): %v", err)
	}
	if !slices.Equal(d.Paths, []string{"feature.go"}) {
		t.Fatalf("Paths = %v, want [feature.go]", d.Paths)
	}
	if !strings.Contains(d.Patch, "func feature") {
		t.Fatalf("Patch does not contain the new file: %q", d.Patch)
	}

	all, err := rep.DiffTree(context.Background(), base, final)
	if err != nil {
		t.Fatalf("DiffTree(base, final): %v", err)
	}
	slices.Sort(all.Paths)
	want := []string{"feature.go", "generated.go"}
	if !slices.Equal(all.Paths, want) {
		t.Fatalf("Paths = %v, want %v", all.Paths, want)
	}
}

// Each Pin owns a distinct private object directory, and Close removes it once
// for every copy of the Repo.
func TestObjectStoresAreIndependentAndCloseRemovesThem(t *testing.T) {
	r := newRepo(t)
	r.write("a.go", "package a\n")
	base := r.commit("base")
	wtA := r.worktree("a")
	wtB := r.worktree("b")

	a, err := Pin(context.Background(), r.dir, wtA)
	if err != nil {
		t.Fatalf("Pin a: %v", err)
	}
	b, err := Pin(context.Background(), r.dir, wtB)
	if err != nil {
		t.Fatalf("Pin b: %v", err)
	}
	if a.objects == nil || b.objects == nil {
		t.Fatal("Pin did not create an object store")
	}
	dirA, dirB := a.objects.dir, b.objects.dir
	if dirA == dirB {
		t.Fatalf("independent Repos share object dir %s", dirA)
	}
	for _, dir := range []string{dirA, dirB} {
		if _, err := os.Stat(dir); err != nil {
			t.Fatalf("object dir %s: %v", dir, err)
		}
	}
	if !samePath(a.objects.shared, filepath.Join(r.dir, ".git", "objects")) {
		t.Fatalf("shared object dir = %s, want the repository's", a.objects.shared)
	}

	// Copies share the store, and Close is idempotent.
	copyA := a
	if err := copyA.Close(); err != nil {
		t.Fatalf("copy Close: %v", err)
	}
	if _, err := os.Stat(dirA); !os.IsNotExist(err) {
		t.Fatalf("object dir %s still present after Close: %v", dirA, err)
	}
	if err := a.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if err := copyA.Close(); err != nil {
		t.Fatalf("third Close: %v", err)
	}
	// A closed Repo never falls back to writing the shared database.
	if _, err := a.Snapshot(context.Background(), base); err == nil {
		t.Fatal("Snapshot after Close succeeded")
	}
	if _, err := os.Stat(dirB); err != nil {
		t.Fatalf("closing a removed b's object dir: %v", err)
	}
	if err := b.Close(); err != nil {
		t.Fatalf("b Close: %v", err)
	}
}
