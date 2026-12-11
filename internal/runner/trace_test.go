package runner

import (
	"context"
	"testing"

	"github.com/hamzahraihan/gauntlet/internal/model"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestTrialEmitsRunAndSuccessSpans(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(provider)
	t.Cleanup(func() {
		otel.SetTracerProvider(previous)
		_ = provider.Shutdown(context.Background())
	})

	repo, commit := newRepo(t)
	trial := runTrial(t, testTask(repo, commit), testProfile(t, "fix"))
	if trial.Outcome != model.Passed {
		t.Fatalf("Outcome = %s, reason = %s", trial.Outcome, trial.Reason)
	}

	var trialSpan, successSpan bool
	for _, span := range recorder.Ended() {
		switch span.Name() {
		case "trial":
			trialSpan = true
			attrs := attributes(span.Attributes())
			if attrs["gauntlet.outcome"] != string(model.Passed) {
				t.Errorf("trial outcome attr = %q", attrs["gauntlet.outcome"])
			}
			if attrs["gauntlet.task"] != trial.TaskID {
				t.Errorf("trial task attr = %q", attrs["gauntlet.task"])
			}
			langfuse := map[string]string{
				"langfuse.trace.metadata.suite":   "fixtures",
				"langfuse.trace.metadata.run_id":  "run-1",
				"langfuse.trace.metadata.task":    "fix-it",
				"langfuse.trace.metadata.profile": "helper-fix",
				"langfuse.trace.metadata.outcome": "passed",
				"langfuse.version":                "test-version",
				"langfuse.observation.level":      "DEFAULT",
				"langfuse.observation.input":      `{"task":"fix-it","profile":"helper-fix"}`,
			}
			for key, want := range langfuse {
				if attrs[key] != want {
					t.Errorf("trial %s = %q, want %q", key, attrs[key], want)
				}
			}
			for _, key := range []string{
				"langfuse.observation.usage_details",
				"langfuse.observation.cost_details",
				"langfuse.observation.model.name",
				"langfuse.observation.type",
			} {
				if _, ok := attrs[key]; ok {
					t.Errorf("trial %s present; helper trial reports no usage or model", key)
				}
			}
		case "success-command":
			successSpan = true
			attrs := attributes(span.Attributes())
			if attrs["gauntlet.exit_code"] != "0" {
				t.Errorf("success exit attr = %q", attrs["gauntlet.exit_code"])
			}
			langfuse := map[string]string{
				"langfuse.trace.metadata.suite":           "fixtures",
				"langfuse.trace.metadata.run_id":          "run-1",
				"langfuse.trace.metadata.task":            "fix-it",
				"langfuse.trace.metadata.profile":         "helper-fix",
				"langfuse.version":                        "test-version",
				"langfuse.observation.metadata.exit_code": "0",
				"langfuse.observation.metadata.timed_out": "false",
			}
			for key, want := range langfuse {
				if attrs[key] != want {
					t.Errorf("success %s = %q, want %q", key, attrs[key], want)
				}
			}
			if _, ok := attrs["langfuse.trace.metadata.outcome"]; ok {
				t.Error("success span carries trial outcome; it ends before the outcome is decided")
			}
		}
	}
	if !trialSpan {
		t.Error("no trial span recorded")
	}
	if !successSpan {
		t.Error("no success-command span recorded")
	}
}

func attributes(attrs []attribute.KeyValue) map[string]string {
	out := make(map[string]string, len(attrs))
	for _, kv := range attrs {
		out[string(kv.Key)] = kv.Value.Emit()
	}
	return out
}
