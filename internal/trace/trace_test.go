package trace

import (
	"context"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"

	"github.com/hamzahraihan/gauntlet/internal/model"
)

func TestSetupWithoutEndpointRecordsLocally(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "")
	t.Setenv("OTEL_SDK_DISABLED", "")

	shutdown, err := Setup(context.Background(), "test")
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	_, span := otel.Tracer("test").Start(context.Background(), "work")
	span.SetAttributes(attribute.String("k", "v"), attribute.Int("n", 3))
	span.End()
	traceID := span.SpanContext().TraceID().String()

	if got := FlushExport(context.Background()); got != model.TraceExportDisabled {
		t.Errorf("FlushExport without an endpoint = %q, want %q", got, model.TraceExportDisabled)
	}

	spans := TakeSpans(traceID)
	if len(spans) != 1 {
		t.Fatalf("TakeSpans returned %d spans, want 1", len(spans))
	}
	if spans[0].Name != "work" || spans[0].ParentID != "" {
		t.Errorf("span = %+v, want a root named work", spans[0])
	}
	if spans[0].Attributes["k"] != "v" || spans[0].Attributes["n"] != "3" {
		t.Errorf("attributes = %v, want k=v n=3", spans[0].Attributes)
	}
	if again := TakeSpans(traceID); again != nil {
		t.Errorf("second TakeSpans = %v, want nil", again)
	}
	if err := shutdown(context.Background()); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
}

// OTEL_SDK_DISABLED turns tracing off entirely: the export outcome is
// disabled even when an endpoint is named.
func TestFlushExportDisabledWhenSDKDisabled(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://127.0.0.1:4318")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "")
	t.Setenv("OTEL_SDK_DISABLED", "true")

	shutdown, err := Setup(context.Background(), "test")
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	defer func() { _ = shutdown(context.Background()) }()

	if got := FlushExport(context.Background()); got != model.TraceExportDisabled {
		t.Errorf("FlushExport with OTEL_SDK_DISABLED = %q, want %q", got, model.TraceExportDisabled)
	}
}

// An endpoint that cannot even be built fails Setup, and the recorded
// outcome is failed (not disabled): an endpoint was configured, it just
// never started. A cancelled context makes otlptracehttp.New fail in its
// Start step, which is the reliable way to force that constructor error
// through env-only configuration (a malformed endpoint URL is only logged
// by the SDK and replaced with the default).
func TestFlushExportFailedWhenExporterSetupFails(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://127.0.0.1:4318")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "")
	t.Setenv("OTEL_SDK_DISABLED", "")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Setup(ctx, "test"); err == nil {
		t.Fatal("Setup with a cancelled context = nil error, want exporter error")
	}
	if got := FlushExport(context.Background()); got != model.TraceExportFailed {
		t.Errorf("FlushExport after exporter setup failure = %q, want %q", got, model.TraceExportFailed)
	}
}

func TestRenderBuildsATree(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	spans := []model.Span{
		{SpanID: "c", ParentID: "b", Name: "success-command", Start: t0.Add(3 * time.Second), End: t0.Add(4 * time.Second)},
		{SpanID: "a", Name: "run", Start: t0, End: t0.Add(10 * time.Second), Attributes: map[string]string{"suite": "fixtures"}},
		{SpanID: "b", ParentID: "a", Name: "trial", Start: t0.Add(time.Second), End: t0.Add(5 * time.Second), Status: "Error: boom"},
		{SpanID: "d", ParentID: "not-recorded", Name: "orphan", Start: t0.Add(2 * time.Second), End: t0.Add(2 * time.Second)},
	}
	want := strings.Join([]string{
		"run  10s  suite=fixtures",
		"└─ trial  4s  [Error: boom]",
		"   └─ success-command  1s",
		"orphan",
		"",
	}, "\n")
	if got := Render(spans); got != want {
		t.Fatalf("Render:\n%s\nwant:\n%s", got, want)
	}
	if got := Render(nil); got != "" {
		t.Fatalf("Render(nil) = %q, want empty", got)
	}
}

// A tampered trial's reason embeds agent-controlled protected paths, and the
// tree goes straight to the operator's terminal. Escape sequences and C0/C1
// control bytes must be stripped, while the readable text survives.
func TestRenderStripsControlSequencesFromSpanText(t *testing.T) {
	spans := []model.Span{{
		SpanID: "a",
		Name:   "trial",
		Attributes: map[string]string{
			"reason": "changed protected path(s): \x1b[31m_test.go\x1b[0m",
			"c1":     "csi\u009b31m",
			"bell":   "ding\x07",
		},
	}}
	got := Render(spans)
	for _, bad := range []rune{0x1b, 0x07, 0x9b} {
		if strings.ContainsRune(got, bad) {
			t.Errorf("Render output contains control character %#U: %q", bad, got)
		}
	}
	if !strings.Contains(got, "changed protected path(s): _test.go") {
		t.Errorf("Render lost the readable text: %q", got)
	}
}
