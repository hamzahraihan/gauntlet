package trace

import (
	"bytes"
	"encoding/json"
	"os"
	"regexp"
	"sort"
	"strconv"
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

// hostPathPatterns match absolute paths without spaces, as they appear in
// trial reasons: Windows drive paths (either separator), UNC paths, and Unix
// paths following a separator. Windows and UNC forms run first so a drive
// path's colon is not consumed as a Unix-path separator.
var hostPathPatterns = []*regexp.Regexp{
	regexp.MustCompile(`[A-Za-z]:[\\/][^\s"',;()\[\]]*`),
	regexp.MustCompile(`\\\\[^\s"',;()\[\]]+`),
}

var unixPathPattern = regexp.MustCompile(`(^|[\s:;(\[])((?:/[^\s"',;:()\[\]]+)+)`)

// urlSchemePattern matches a URL's "://" separator. Left alone, "p://" reads
// as a drive path and "://host/path" as a Unix path, so path redaction would
// chew through URLs; they are protected while it runs.
var urlSchemePattern = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]+://`)

// urlMarker stands in for a protected "://" and carries an index so each one
// is restored exactly.
const urlMarker = "\x00url"

// redactHostPaths replaces absolute host paths in s with <path>. Paths under
// a known host root are redacted first, so a path containing spaces (a user
// profile, a program directory) is removed whole instead of leaving its
// post-space fragments behind. The patterns then catch the rest. URL shapes
// are kept, except file: URLs, which name host paths.
func redactHostPaths(s string) string {
	s, urls := protectURLs(s)
	s = redactRootedPaths(s, hostRoots())
	for _, pattern := range hostPathPatterns {
		s = pattern.ReplaceAllString(s, "<path>")
	}
	s = unixPathPattern.ReplaceAllString(s, "${1}<path>")
	for i := 0; i < urls; i++ {
		s = strings.Replace(s, urlMarker+strconv.Itoa(i)+"\x00", "://", 1)
	}
	return s
}

// protectURLs replaces the "://" of every non-file URL with a marker and
// returns how many markers were written. file: URLs are left as they are:
// they name a host path and must still be redacted.
func protectURLs(s string) (string, int) {
	n := 0
	s = urlSchemePattern.ReplaceAllStringFunc(s, func(m string) string {
		if strings.EqualFold(m[:len(m)-len("://")], "file") {
			return m
		}
		marker := urlMarker + strconv.Itoa(n) + "\x00"
		n++
		return m[:len(m)-len("://")] + marker
	})
	return s, n
}

// hostRoots lists the absolute prefixes host paths in trial reasons normally
// start with: the home, working and temp directories plus the platform's
// well-known data and install roots. Longest first, so a nested root wins
// over its parent.
func hostRoots() []string {
	var roots []string
	add := func(p string) {
		if p != "" && p != "/" {
			roots = append(roots, p)
		}
	}
	if home, err := os.UserHomeDir(); err == nil {
		add(home)
	}
	if wd, err := os.Getwd(); err == nil {
		add(wd)
	}
	add(os.TempDir())
	for _, key := range []string{
		"USERPROFILE", "APPDATA", "LOCALAPPDATA", "PROGRAMDATA",
		"PROGRAMFILES", "PROGRAMFILES(X86)", "SYSTEMROOT", "TMP", "TEMP",
	} {
		add(os.Getenv(key))
	}
	sort.Slice(roots, func(i, j int) bool { return len(roots[i]) > len(roots[j]) })
	return roots
}

// redactRootedPaths replaces every path that starts with one of roots. A path
// may contain spaces, so a space stays inside it only while the following
// token still looks like a path segment (see continuesPath).
func redactRootedPaths(s string, roots []string) string {
	for _, root := range roots {
		for {
			i := indexRoot(s, root)
			if i < 0 {
				break
			}
			end := consumePath(s, i+len(root))
			s = s[:i] + "<path>" + s[end:]
		}
	}
	return s
}

// indexRoot finds root in s ignoring case: Windows paths are
// case-insensitive and a reason may echo them in any case.
func indexRoot(s, root string) int {
	for i := 0; i+len(root) <= len(s); i++ {
		if strings.EqualFold(s[i:i+len(root)], root) {
			return i
		}
	}
	return -1
}

// pathDelimiters end a path wherever they appear: quotes, list punctuation
// and line breaks. Space is not here because path segments may contain it.
const pathDelimiters = `"',;()[]<>|` + "\r\n\t"

// consumePath returns the end of the path that starts at i: everything up to
// a delimiter, with spaces kept only when the next token continues the path.
func consumePath(s string, i int) int {
	for i < len(s) {
		c := s[i]
		switch {
		case strings.IndexByte(pathDelimiters, c) >= 0:
			return i
		case c == ' ':
			j := i + 1
			for j < len(s) && s[j] == ' ' {
				j++
			}
			if j >= len(s) || strings.IndexByte(pathDelimiters, s[j]) >= 0 || !continuesPath(s, i, j) {
				return i
			}
			i = j
		default:
			i++
		}
	}
	return i
}

// continuesPath reports whether the token at j belongs to the path that
// started before the space at i: the path ended a segment with a separator,
// or the token itself contains one.
func continuesPath(s string, i, j int) bool {
	if i > 0 && (s[i-1] == '\\' || s[i-1] == '/') {
		return true
	}
	for k := j; k < len(s); k++ {
		if s[k] == ' ' || strings.IndexByte(pathDelimiters, s[k]) >= 0 {
			return false
		}
		if s[k] == '\\' || s[k] == '/' {
			return true
		}
	}
	return false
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
