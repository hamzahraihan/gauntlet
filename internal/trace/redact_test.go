package trace

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"

	"github.com/hamzahraihan/gauntlet/internal/model"
)

func otlpAttrValue(sp otlpSpan, key string) string {
	for _, a := range sp.Attributes {
		if a.Key == key {
			return a.stringValue()
		}
	}
	return ""
}

func otlpExceptionMessage(sp otlpSpan) string {
	for _, e := range sp.Events {
		for _, a := range e.Attributes {
			if a.Key == "exception.message" {
				return a.stringValue()
			}
		}
	}
	return ""
}

// otlpSpanText renders every free-text value a span carries to the wire:
// attribute values, the status description and each event's name and
// attributes.
func otlpSpanText(sp otlpSpan) map[string]string {
	out := map[string]string{"span.name": sp.Name}
	for _, a := range sp.Attributes {
		out["attribute "+a.Key] = a.stringValue()
	}
	out["status"] = sp.Status.text()
	for i, e := range sp.Events {
		out[fmt.Sprintf("event %d name", i)] = e.Name
		for _, a := range e.Attributes {
			out[fmt.Sprintf("event %d attribute %s", i, a.Key)] = a.stringValue()
		}
	}
	return out
}

func otlpSpansByName(spans []otlpSpan) map[string]otlpSpan {
	byName := make(map[string]otlpSpan, len(spans))
	for _, sp := range spans {
		byName[sp.Name] = sp
	}
	return byName
}

// The earlier repro shape: five places exported raw host paths - the
// gauntlet.reason attribute, the trial and run status descriptions and both
// exception events. Redaction now sits at the OTLP boundary, so all five are
// clean, the langfuse.* copies stay redacted, non-path text and URLs survive,
// and the local recorder (a different sink) still keeps the raw reason.
func TestOTLPExportRedactsHostPathsEverywhere(t *testing.T) {
	capture := newCaptureServer(t, http.StatusOK)
	setupCaptureExporter(t, capture.server)

	const hostPath = `C:\runs\r1\setup.log`
	const reason = "setup failed; see " + hostPath
	const endpoint = "http://127.0.0.1:4318/v1/traces"

	ctx, runSpan := otel.Tracer("gauntlet/run").Start(context.Background(), "run")
	runErr := errors.New("artifact write failed at " + hostPath)
	runSpan.SetStatus(codes.Error, runErr.Error())
	runSpan.RecordError(runErr)

	_, trialSpan := otel.Tracer("gauntlet/runner").Start(ctx, "trial")
	trial := &model.Trial{TaskID: "fix", Profile: "p1", Outcome: model.Failed, Reason: reason}
	trialSpan.SetAttributes(
		attribute.String("gauntlet.reason", reason),
		attribute.String("gauntlet.endpoint", endpoint),
		attribute.String("gauntlet.note", "success command exited 1"),
	)
	trialSpan.SetAttributes(TrialAttributes(trial, Meta{Suite: "fixtures", RunID: "run-1", Version: "test-version"})...)
	trialSpan.SetStatus(codes.Error, reason)
	trialSpan.RecordError(errors.New(reason))
	trialSpan.End()
	runSpan.End()
	traceID := runSpan.SpanContext().TraceID().String()

	if got := FlushExport(context.Background()); got != model.TraceExportOK {
		t.Fatalf("FlushExport = %q, want %q", got, model.TraceExportOK)
	}

	requests := capture.captured()
	spans := decodeOTLPSpans(t, requests)
	if len(spans) == 0 {
		t.Fatal("capture server received no spans")
	}
	// Nothing anywhere in the wire payload, decoded or raw (JSON escapes the
	// backslash as "\\"), may carry the host path.
	for _, req := range requests {
		for _, leak := range []string{`C:\runs`, `C:\\runs`} {
			if strings.Contains(string(req.body), leak) {
				t.Errorf("raw OTLP payload contains %q: %s", leak, req.body)
			}
		}
	}
	for _, sp := range spans {
		for where, text := range otlpSpanText(sp) {
			if strings.Contains(text, `C:\runs`) {
				t.Errorf("%s %s still contains the host path: %q", sp.Name, where, text)
			}
		}
	}

	byName := otlpSpansByName(spans)
	trialSpanOut, ok := byName["trial"]
	if !ok {
		t.Fatalf("no trial span captured; spans = %v", spans)
	}
	runSpanOut, ok := byName["run"]
	if !ok {
		t.Fatalf("no run span captured; spans = %v", spans)
	}

	for name, got := range map[string]string{
		"gauntlet.reason":                     otlpAttrValue(trialSpanOut, "gauntlet.reason"),
		"trial status":                        trialSpanOut.Status.text(),
		"trial exception.message":             otlpExceptionMessage(trialSpanOut),
		"run status":                          runSpanOut.Status.text(),
		"run exception.message":               otlpExceptionMessage(runSpanOut),
		"langfuse.observation.status_message": otlpAttrValue(trialSpanOut, "langfuse.observation.status_message"),
	} {
		if strings.Contains(got, hostPath) {
			t.Errorf("%s = %q, still the raw host path", name, got)
		}
		if !strings.Contains(got, "<path>") {
			t.Errorf("%s = %q, want the <path> replacement", name, got)
		}
		if !strings.Contains(got, "failed") && !strings.Contains(got, "see") {
			t.Errorf("%s = %q, lost the non-path text", name, got)
		}
	}

	if got := otlpAttrValue(trialSpanOut, "gauntlet.reason"); got != "setup failed; see <path>" {
		t.Errorf("gauntlet.reason = %q, want %q", got, "setup failed; see <path>")
	}
	if got := otlpAttrValue(trialSpanOut, "langfuse.observation.status_message"); got != "setup failed; see <path>" {
		t.Errorf("langfuse status_message = %q, want the same redaction as gauntlet.reason", got)
	}
	if got := otlpAttrValue(trialSpanOut, "langfuse.observation.output"); !strings.Contains(got, "<path>") || strings.Contains(got, `C:\runs`) {
		t.Errorf("langfuse.observation.output = %q, want <path> and no host path", got)
	}
	if got := otlpAttrValue(trialSpanOut, "gauntlet.endpoint"); got != endpoint {
		t.Errorf("URL attribute = %q, want it unchanged %q", got, endpoint)
	}
	if got := otlpAttrValue(trialSpanOut, "gauntlet.note"); got != "success command exited 1" {
		t.Errorf("plain text attribute = %q, want it unchanged", got)
	}
	if got := trialSpanOut.Status.text(); got != "setup failed; see <path>" {
		t.Errorf("trial status = %q, want %q", got, "setup failed; see <path>")
	}
	if got := runSpanOut.Status.text(); got != "artifact write failed at <path>" {
		t.Errorf("run status = %q, want %q", got, "artifact write failed at <path>")
	}

	// The local recorder feeds SQLite and `gauntlet trace`, never OTLP: it
	// keeps the raw reason.
	var localTrial model.Span
	found := false
	for _, sp := range TakeSpans(traceID) {
		if sp.Name == "trial" {
			localTrial, found = sp, true
			break
		}
	}
	if !found {
		t.Fatal("local recorder has no trial span")
	}
	if got := localTrial.Attributes["gauntlet.reason"]; got != reason {
		t.Errorf("local gauntlet.reason = %q, want the raw reason %q (only OTLP is redacted)", got, reason)
	}
}

// Every host-path form the helper knows is redacted on export, not just the
// Windows drive path.
func TestOTLPExportRedactsPathForms(t *testing.T) {
	capture := newCaptureServer(t, http.StatusOK)
	setupCaptureExporter(t, capture.server)

	const reason = `checks failed at C:\runs\r1\setup.log, \\office\share\setup.log and /var/tmp/run-1/setup.log`
	_, span := otel.Tracer("gauntlet/runner").Start(context.Background(), "trial")
	span.SetAttributes(attribute.String("gauntlet.reason", reason))
	span.End()

	if got := FlushExport(context.Background()); got != model.TraceExportOK {
		t.Fatalf("FlushExport = %q, want %q", got, model.TraceExportOK)
	}
	spans := decodeOTLPSpans(t, capture.captured())
	if len(spans) != 1 {
		t.Fatalf("captured %d spans, want 1", len(spans))
	}
	got := otlpAttrValue(spans[0], "gauntlet.reason")
	want := "checks failed at <path>, <path> and <path>"
	if got != want {
		t.Errorf("gauntlet.reason = %q, want %q", got, want)
	}
}
