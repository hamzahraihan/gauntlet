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
		case "success-command":
			successSpan = true
			if attrs := attributes(span.Attributes()); attrs["gauntlet.exit_code"] != "0" {
				t.Errorf("success exit attr = %q", attrs["gauntlet.exit_code"])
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
