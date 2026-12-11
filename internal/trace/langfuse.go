package trace

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"

	"go.opentelemetry.io/otel/attribute"

	"github.com/hamzahraihan/gauntlet/internal/model"
)

// Langfuse attributes, dual-written alongside the gauntlet.* attributes at
// each span site (ADR 0013). Langfuse v4 queries observations, so trace-level
// fields are copied onto every span: values set only on the root span are
// invisible on its children. Empty and unknown values are omitted, never
// sent as zero — Langfuse reads absence as unknown, matching the rule that
// unreported tokens and cost are null, never estimated. Observation type is
// deliberately never set: trial and success-command stay default spans
// until a profile reports structured agent output.

// Meta identifies the enclosing run on every span it produces. Version is
// the Gauntlet service version, exported as langfuse.version.
type Meta struct {
	Suite   string
	RunID   string
	Version string
}

// RunAttributes returns the Langfuse attributes for the root run span.
func RunAttributes(meta Meta, taskIDs []string) []attribute.KeyValue {
	attrs := traceMetadata(meta, "", "", "")
	if meta.RunID != "" {
		name := "run " + meta.RunID
		if meta.Suite != "" {
			name = meta.Suite + " run " + meta.RunID
		}
		attrs = append(attrs, attribute.String("langfuse.trace.name", name))
	}
	attrs = appendVersion(attrs, meta.Version)
	if taskIDs == nil {
		taskIDs = []string{}
	}
	input := struct {
		Suite string   `json:"suite"`
		Tasks []string `json:"tasks"`
	}{Suite: meta.Suite, Tasks: taskIDs}
	return append(attrs, attribute.String("langfuse.observation.input", jsonString(input)))
}

// TrialAttributes returns the Langfuse attributes for one trial span.
// Usage and cost are emitted only when the trial recorded them; the model
// name is never emitted because no structured model field exists to read
// it from. The trial reason is exported with host paths redacted: reasons
// embed log paths and raw errors, and exported spans may leave the machine.
func TrialAttributes(t *model.Trial, meta Meta) []attribute.KeyValue {
	attrs := traceMetadata(meta, t.TaskID, t.Profile, string(t.Outcome))
	attrs = appendVersion(attrs, meta.Version)
	attrs = append(attrs,
		attribute.String("langfuse.observation.level", outcomeLevel(t.Outcome)),
		attribute.Int("langfuse.observation.metadata.diff_files", t.Diff.Files),
		attribute.Int("langfuse.observation.metadata.violations", len(t.Violations)),
	)
	reason := redactHostPaths(t.Reason)
	if t.Reason != "" {
		attrs = append(attrs, attribute.String("langfuse.observation.status_message", reason))
	}
	input := struct {
		Task    string `json:"task"`
		Profile string `json:"profile"`
	}{Task: t.TaskID, Profile: t.Profile}
	output := struct {
		Outcome    string `json:"outcome"`
		Reason     string `json:"reason"`
		DiffFiles  int    `json:"diff_files"`
		Violations int    `json:"violations"`
	}{Outcome: string(t.Outcome), Reason: reason, DiffFiles: t.Diff.Files, Violations: len(t.Violations)}
	attrs = append(attrs,
		attribute.String("langfuse.observation.input", jsonString(input)),
		attribute.String("langfuse.observation.output", jsonString(output)),
	)
	if t.Tokens != nil {
		usage := struct {
			Total int `json:"total"`
		}{Total: *t.Tokens}
		attrs = append(attrs, attribute.String("langfuse.observation.usage_details", jsonString(usage)))
	}
	if t.CostUSD != nil {
		cost := struct {
			Total float64 `json:"total"`
		}{Total: *t.CostUSD}
		attrs = append(attrs, attribute.String("langfuse.observation.cost_details", jsonString(cost)))
	}
	return attrs
}

// SuccessAttributes returns the Langfuse attributes for a success-command
// span. The trial outcome is not set here: it is decided by the caller
// after this span ends.
func SuccessAttributes(exitCode int, timedOut bool, task, profile string, meta Meta) []attribute.KeyValue {
	attrs := traceMetadata(meta, task, profile, "")
	attrs = appendVersion(attrs, meta.Version)
	return append(attrs,
		attribute.Int("langfuse.observation.metadata.exit_code", exitCode),
		attribute.Bool("langfuse.observation.metadata.timed_out", timedOut),
	)
}

func traceMetadata(meta Meta, task, profile, outcome string) []attribute.KeyValue {
	var attrs []attribute.KeyValue
	for _, pair := range []struct{ key, value string }{
		{"langfuse.trace.metadata.suite", meta.Suite},
		{"langfuse.trace.metadata.run_id", meta.RunID},
		{"langfuse.trace.metadata.task", task},
		{"langfuse.trace.metadata.profile", profile},
		{"langfuse.trace.metadata.outcome", outcome},
	} {
		if pair.value != "" {
			attrs = append(attrs, attribute.String(pair.key, pair.value))
		}
	}
	return attrs
}

func appendVersion(attrs []attribute.KeyValue, version string) []attribute.KeyValue {
	if version != "" {
		attrs = append(attrs, attribute.String("langfuse.version", version))
	}
	return attrs
}

func outcomeLevel(outcome model.Outcome) string {
	switch outcome {
	case model.Passed:
		return "DEFAULT"
	case model.Failed, model.Timeout, model.BudgetExceeded, model.Tampered:
		return "ERROR"
	default:
		// not_run, and a trial that ended before any outcome was decided
		// (a harness error): undecided must not read as a pass.
		return "WARNING"
	}
}

// hostPathPatterns match absolute paths as they appear in trial reasons:
// Windows drive paths (either separator), UNC paths, and Unix paths
// following a separator. Windows and UNC forms run first so a drive
// path's colon is not consumed as a Unix-path separator.
var hostPathPatterns = []*regexp.Regexp{
	regexp.MustCompile(`[A-Za-z]:[\\/][^\s"',;()\[\]]*`),
	regexp.MustCompile(`\\\\[^\s"',;()\[\]]+`),
}

var unixPathPattern = regexp.MustCompile(`(^|[\s:;(\[])((?:/[^\s"',;:()\[\]]+)+)`)

// redactHostPaths replaces absolute host paths in s with <path>.
func redactHostPaths(s string) string {
	for _, pattern := range hostPathPatterns {
		s = pattern.ReplaceAllString(s, "<path>")
	}
	return unixPathPattern.ReplaceAllString(s, "${1}<path>")
}

// jsonString marshals the small summary structs above without HTML
// escaping, so values read back in Langfuse exactly as recorded. Their
// fields are primitives, so marshaling cannot fail; the fallback keeps a
// would-be panic path out of span construction regardless.
func jsonString(v any) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "{}"
	}
	return strings.TrimSpace(buf.String())
}
