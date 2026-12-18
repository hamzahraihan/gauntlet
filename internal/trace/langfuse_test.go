package trace

import (
	"strings"
	"testing"

	"go.opentelemetry.io/otel/attribute"

	"github.com/hamzahraihan/gauntlet/internal/model"
)

func langfuseAttrs(attrs []attribute.KeyValue) map[string]string {
	out := make(map[string]string, len(attrs))
	for _, kv := range attrs {
		out[string(kv.Key)] = kv.Value.Emit()
	}
	return out
}

func TestTrialAttributesLangfuse(t *testing.T) {
	tokens := 123
	cost := 0.25
	trial := &model.Trial{
		TaskID:  "fix",
		Profile: "p1",
		Outcome: model.Passed,
		Diff:    model.Diff{Files: 2},
		Tokens:  &tokens,
		CostUSD: &cost,
	}
	attrs := langfuseAttrs(TrialAttributes(trial, Meta{Suite: "fixtures", RunID: "run-1", Version: "1.2.3"}))

	want := map[string]string{
		"langfuse.trace.metadata.suite":            "fixtures",
		"langfuse.trace.metadata.run_id":           "run-1",
		"langfuse.trace.metadata.task":             "fix",
		"langfuse.trace.metadata.profile":          "p1",
		"langfuse.trace.metadata.outcome":          "passed",
		"langfuse.version":                         "1.2.3",
		"langfuse.observation.level":               "DEFAULT",
		"langfuse.observation.metadata.diff_files": "2",
		"langfuse.observation.metadata.violations": "0",
		"langfuse.observation.input":               `{"task":"fix","profile":"p1"}`,
		"langfuse.observation.output":              `{"outcome":"passed","reason":"","diff_files":2,"violations":0}`,
		"langfuse.observation.usage_details":       `{"total":123}`,
		"langfuse.observation.cost_details":        `{"total":0.25}`,
	}
	for key, wantValue := range want {
		if attrs[key] != wantValue {
			t.Errorf("%s = %q, want %q (all: %v)", key, attrs[key], wantValue, attrs)
		}
	}
	if _, ok := attrs["langfuse.observation.status_message"]; ok {
		t.Errorf("status_message present for a passed trial with no reason: %v", attrs)
	}
	if _, ok := attrs["langfuse.observation.model.name"]; ok {
		t.Errorf("model.name present; no structured model is recorded: %v", attrs)
	}
	if _, ok := attrs["langfuse.observation.type"]; ok {
		t.Errorf("observation.type present; trial must stay a default span: %v", attrs)
	}
}

func TestTrialAttributesOmitsUnknowns(t *testing.T) {
	trial := &model.Trial{
		TaskID:  "fix",
		Profile: "p1",
		Outcome: model.Failed,
		Reason:  "success command exited 1",
	}
	attrs := langfuseAttrs(TrialAttributes(trial, Meta{}))

	if attrs["langfuse.observation.level"] != "ERROR" {
		t.Errorf("level = %q, want ERROR (%v)", attrs["langfuse.observation.level"], attrs)
	}
	if attrs["langfuse.observation.status_message"] != "success command exited 1" {
		t.Errorf("status_message = %q", attrs["langfuse.observation.status_message"])
	}
	for _, key := range []string{
		"langfuse.trace.metadata.suite",
		"langfuse.trace.metadata.run_id",
		"langfuse.version",
		"langfuse.observation.usage_details",
		"langfuse.observation.cost_details",
	} {
		if _, ok := attrs[key]; ok {
			t.Errorf("%s present; unknown/empty values must be omitted, never zeroed (%v)", key, attrs)
		}
	}
}

func TestTrialAttributesLevelMapping(t *testing.T) {
	for outcome, wantLevel := range map[model.Outcome]string{
		model.Passed:         "DEFAULT",
		model.Failed:         "ERROR",
		model.Timeout:        "ERROR",
		model.BudgetExceeded: "ERROR",
		model.Tampered:       "ERROR",
		model.NotRun:         "WARNING",
		// A trial that ended before any outcome was decided must not
		// read as a pass.
		model.Outcome(""): "WARNING",
	} {
		trial := &model.Trial{TaskID: "fix", Profile: "p1", Outcome: outcome}
		attrs := langfuseAttrs(TrialAttributes(trial, Meta{}))
		if attrs["langfuse.observation.level"] != wantLevel {
			t.Errorf("%s level = %q, want %s", outcome, attrs["langfuse.observation.level"], wantLevel)
		}
	}
}

func TestRunAttributesLangfuse(t *testing.T) {
	attrs := langfuseAttrs(RunAttributes(Meta{Suite: "fixtures", RunID: "run-1", Version: "dev"}, []string{"a", "b"}))

	want := map[string]string{
		"langfuse.trace.name":            "fixtures run run-1",
		"langfuse.trace.metadata.suite":  "fixtures",
		"langfuse.trace.metadata.run_id": "run-1",
		"langfuse.version":               "dev",
		"langfuse.observation.input":     `{"suite":"fixtures","tasks":["a","b"]}`,
	}
	for key, wantValue := range want {
		if attrs[key] != wantValue {
			t.Errorf("%s = %q, want %q (all: %v)", key, attrs[key], wantValue, attrs)
		}
	}
	for _, key := range []string{
		"langfuse.trace.metadata.task",
		"langfuse.trace.metadata.profile",
		"langfuse.trace.metadata.outcome",
		"langfuse.observation.output",
	} {
		if _, ok := attrs[key]; ok {
			t.Errorf("%s present on the run span (%v)", key, attrs)
		}
	}

	noID := langfuseAttrs(RunAttributes(Meta{Suite: "fixtures"}, nil))
	if _, ok := noID["langfuse.trace.name"]; ok {
		t.Errorf("trace.name present without a run id: %v", noID)
	}
	if got := noID["langfuse.observation.input"]; got != `{"suite":"fixtures","tasks":[]}` {
		t.Errorf("input with no tasks = %q, want empty tasks array", got)
	}
}

func TestSuccessAttributesLangfuse(t *testing.T) {
	attrs := langfuseAttrs(SuccessAttributes(3, true, "fix", "p1", Meta{Suite: "fixtures", RunID: "run-1", Version: "dev"}))

	want := map[string]string{
		"langfuse.trace.metadata.suite":           "fixtures",
		"langfuse.trace.metadata.run_id":          "run-1",
		"langfuse.trace.metadata.task":            "fix",
		"langfuse.trace.metadata.profile":         "p1",
		"langfuse.version":                        "dev",
		"langfuse.observation.metadata.exit_code": "3",
		"langfuse.observation.metadata.timed_out": "true",
	}
	for key, wantValue := range want {
		if attrs[key] != wantValue {
			t.Errorf("%s = %q, want %q (all: %v)", key, attrs[key], wantValue, attrs)
		}
	}
	for _, key := range []string{
		"langfuse.trace.metadata.outcome",
		"langfuse.observation.input",
		"langfuse.observation.output",
		"langfuse.observation.type",
		"langfuse.observation.level",
	} {
		if _, ok := attrs[key]; ok {
			t.Errorf("%s present on the success-command span (%v)", key, attrs)
		}
	}
}

// Trial reasons routinely embed log paths ("see %s") and raw errors.
// Exported spans may leave the machine, so no host path may survive into
// either the status message or the output summary.
func TestTrialAttributesRedactsHostPathsFromReason(t *testing.T) {
	trial := &model.Trial{
		TaskID:  "fix",
		Profile: "p1",
		Outcome: model.Failed,
		Reason:  `setup failed; see C:\runs\run-1\logs\setup.log, /var/tmp/run-1/setup.log and \\office\share\setup.log`,
	}
	attrs := langfuseAttrs(TrialAttributes(trial, Meta{}))

	for _, leaked := range []string{`C:\runs`, "/var/tmp", `\office\share`} {
		for key, value := range attrs {
			if strings.Contains(value, leaked) {
				t.Errorf("%s = %q contains host path %q", key, value, leaked)
			}
		}
	}
	for _, key := range []string{"langfuse.observation.status_message", "langfuse.observation.output"} {
		if got := strings.Count(attrs[key], "<path>"); got != 3 {
			t.Errorf("%s redacts %d paths, want 3 (%q)", key, got, attrs[key])
		}
	}
}

// A host path can contain spaces (a user profile such as
// "C:\Users\Asep Saepuloh"). Splitting on whitespace redacted only the part
// before the first space and left the rest of the path in the exported value.
func TestRedactRootedPathsKeepsSpaceContainingPathsWhole(t *testing.T) {
	roots := []string{`C:\Users\Asep Saepuloh`, `/home/asep saepuloh`}
	cases := []struct{ name, in, want string }{
		{
			name: "windows root with trailing fragment",
			in:   `see C:\Users\Asep Saepuloh\... Last\runs\setup.log now`,
			want: `see <path> now`,
		},
		{
			name: "unix root",
			in:   `see /home/asep saepuloh/runs/setup.log now`,
			want: `see <path> now`,
		},
		{
			name: "plain text is unchanged",
			in:   `success command exited 1`,
			want: `success command exited 1`,
		},
		{
			name: "prose after the root survives",
			in:   `home is C:\Users\Asep Saepuloh today`,
			want: `home is <path> today`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := redactRootedPaths(tc.in, roots); got != tc.want {
				t.Errorf("redactRootedPaths(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestRedactHostPathsLeavesPlainText(t *testing.T) {
	const in = "success command exited 1 after 2s"
	if got := redactHostPaths(in); got != in {
		t.Errorf("redactHostPaths(%q) = %q, want unchanged", in, got)
	}
}

// URLs are not host paths: the drive-path and Unix-path patterns used to
// chew through "http://..." and leave a mangled "htt<path>". A URL keeps its
// shape while a host path embedded in it is still removed.
func TestRedactHostPathsKeepsURLs(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"https URL with a path", "see https://example.com/a/b now", "see https://example.com/a/b now"},
		{"loopback endpoint", "endpoint http://127.0.0.1:4318/v1/traces", "endpoint http://127.0.0.1:4318/v1/traces"},
		{"path after a URL", `at https://example.com then C:\runs\setup.log`, `at https://example.com then <path>`},
		{"path inside a URL query", `at https://example.com/?log=C:\runs\setup.log`, `at https://example.com/?log=<path>`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := redactHostPaths(tc.in); got != tc.want {
				t.Errorf("redactHostPaths(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
	// A file: URL names a host path, so it must not survive intact.
	if got := redactHostPaths(`open file:///C:/runs/r1/setup.log`); strings.Contains(got, `C:/runs`) {
		t.Errorf("file URL kept its host path: %q", got)
	}
}
