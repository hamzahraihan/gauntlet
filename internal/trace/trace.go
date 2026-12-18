// Package trace configures OpenTelemetry and records spans locally. Spans are
// always kept in memory so `gauntlet trace` can show them; exporting to an OTLP
// endpoint is opt-in, so local runs and tests never touch the network.
package trace

import (
	"context"
	"fmt"
	"os"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"

	"github.com/hamzahraihan/gauntlet/internal/model"
)

const serviceName = "gauntlet"

// recorder is an in-memory span exporter. A run's spans are attributed by
// trace ID and taken once the run has finished, so nothing has to thread a
// collector through the runner.
type recorder struct {
	mu    sync.Mutex
	spans []model.Span
}

func (r *recorder) ExportSpans(_ context.Context, spans []sdktrace.ReadOnlySpan) error {
	converted := make([]model.Span, 0, len(spans))
	for _, s := range spans {
		converted = append(converted, convert(s))
	}
	r.mu.Lock()
	r.spans = append(r.spans, converted...)
	r.mu.Unlock()
	return nil
}

func (r *recorder) Shutdown(context.Context) error { return nil }

// local is the process-wide recorder. One process serves one CLI invocation,
// or many MCP tool calls; TakeSpans keeps the two cases apart by trace ID.
var local = &recorder{}

// exportState is the process-wide record of the OTLP exporter's outcome,
// beside local. Setup fills it in; the recordingExporter below counts
// successes and failures through it; FlushExport reads and resets it, so a
// long-lived process (MCP, TUI) judges each run on its own exports.
type exportState struct {
	mu          sync.Mutex
	configured  bool // an OTLP endpoint env var was set at Setup
	setupFailed bool // the endpoint was set but building the exporter failed
	provider    *sdktrace.TracerProvider
	ok          int
	errs        int
}

var currentExport = &exportState{}

// recordingExporter wraps the OTLP exporter and counts export outcomes. The
// batch processor reports asynchronous export failures only through
// otel.Handle (stderr), so without this count a failed final batch would
// look like a clean flush.
type recordingExporter struct {
	next  sdktrace.SpanExporter
	state *exportState
}

func (e *recordingExporter) ExportSpans(ctx context.Context, spans []sdktrace.ReadOnlySpan) error {
	err := e.next.ExportSpans(ctx, spans)
	e.state.mu.Lock()
	if err != nil {
		e.state.errs++
	} else {
		e.state.ok++
	}
	e.state.mu.Unlock()
	return err
}

func (e *recordingExporter) Shutdown(ctx context.Context) error {
	return e.next.Shutdown(ctx)
}

// FlushExport forces buffered spans out and reports the export outcome for
// the run that just ended: disabled when no endpoint is configured (Setup
// never called, OTEL_SDK_DISABLED, or no endpoint env), failed when the
// exporter could not be built or any export errored, and ok when the flush
// was clean. Only the outcome is returned: raw exporter errors can embed
// the endpoint URL, so they stay on stderr and never reach a manifest.
func FlushExport(ctx context.Context) model.TraceExportKind {
	currentExport.mu.Lock()
	configured, setupFailed, provider := currentExport.configured, currentExport.setupFailed, currentExport.provider
	currentExport.mu.Unlock()

	if setupFailed {
		currentExport.mu.Lock()
		currentExport.ok, currentExport.errs = 0, 0
		currentExport.mu.Unlock()
		return model.TraceExportFailed
	}
	if !configured || provider == nil {
		return model.TraceExportDisabled
	}
	flushCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	flushErr := provider.ForceFlush(flushCtx)
	currentExport.mu.Lock()
	errs := currentExport.errs
	currentExport.ok, currentExport.errs = 0, 0
	currentExport.mu.Unlock()
	if flushErr != nil || errs > 0 {
		return model.TraceExportFailed
	}
	return model.TraceExportOK
}

// TakeSpans removes and returns every recorded span of one trace. It returns
// nil when the trace has no spans left, so a second call is empty.
func TakeSpans(traceID string) []model.Span {
	if traceID == "" {
		return nil
	}
	local.mu.Lock()
	defer local.mu.Unlock()
	kept := make([]model.Span, 0, len(local.spans))
	var taken []model.Span
	for _, s := range local.spans {
		if s.TraceID == traceID {
			taken = append(taken, s)
		} else {
			kept = append(kept, s)
		}
	}
	local.spans = kept
	return taken
}

// convert flattens a finished span into the persisted shape. Attribute values
// become strings: the table is for display, not for arithmetic.
func convert(s sdktrace.ReadOnlySpan) model.Span {
	sc := s.SpanContext()
	out := model.Span{
		TraceID: sc.TraceID().String(),
		SpanID:  sc.SpanID().String(),
		Name:    s.Name(),
		Start:   s.StartTime(),
		End:     s.EndTime(),
		Status:  s.Status().Code.String(),
	}
	if p := s.Parent(); p.IsValid() {
		out.ParentID = p.SpanID().String()
	}
	if d := s.Status().Description; d != "" {
		out.Status += ": " + d
	}
	if attrs := s.Attributes(); len(attrs) > 0 {
		out.Attributes = make(map[string]string, len(attrs))
		for _, kv := range attrs {
			out.Attributes[string(kv.Key)] = fmt.Sprint(kv.Value.AsInterface())
		}
	}
	return out
}

// Setup installs a tracer provider that always records spans locally and, when
// OTEL_EXPORTER_OTLP_ENDPOINT or OTEL_EXPORTER_OTLP_TRACES_ENDPOINT is set,
// also exports them over OTLP/HTTP. The returned shutdown flushes buffered
// spans; it is safe to call even when exporting is disabled.
func Setup(ctx context.Context, version string) (func(context.Context) error, error) {
	noop := func(context.Context) error { return nil }
	if os.Getenv("OTEL_SDK_DISABLED") == "true" {
		currentExport.mu.Lock()
		currentExport.configured, currentExport.setupFailed, currentExport.provider = false, false, nil
		currentExport.ok, currentExport.errs = 0, 0
		currentExport.mu.Unlock()
		return noop, nil
	}

	opts := []sdktrace.TracerProviderOption{
		// The simple processor exports synchronously, so a run's spans are
		// already in the recorder when Execute returns and the CLI saves them.
		sdktrace.WithSpanProcessor(sdktrace.NewSimpleSpanProcessor(local)),
		sdktrace.WithResource(resource.NewSchemaless(
			attribute.String("service.name", serviceName),
			attribute.String("service.version", version),
		)),
	}
	endpointConfigured := os.Getenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT") != "" || os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT") != ""
	if endpointConfigured {
		exporter, err := otlptracehttp.New(ctx)
		if err != nil {
			// Record the failure even though Setup fails: a run must be
			// able to say its export failed, not merely that tracing
			// was never installed.
			currentExport.mu.Lock()
			currentExport.configured, currentExport.setupFailed, currentExport.provider = true, true, nil
			currentExport.ok, currentExport.errs = 0, 0
			currentExport.mu.Unlock()
			return nil, fmt.Errorf("trace: exporter: %w", err)
		}
		// Redact closest to the wire: the local recorder above keeps raw
		// text, while everything the OTLP exporter sends is host-path clean.
		opts = append(opts, sdktrace.WithBatcher(&recordingExporter{
			next:  &redactingExporter{next: exporter},
			state: currentExport,
		}))
	}
	provider := sdktrace.NewTracerProvider(opts...)
	otel.SetTracerProvider(provider)
	currentExport.mu.Lock()
	currentExport.configured, currentExport.setupFailed, currentExport.provider = endpointConfigured, false, provider
	currentExport.ok, currentExport.errs = 0, 0
	currentExport.mu.Unlock()

	return func(ctx context.Context) error {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		return provider.Shutdown(ctx)
	}, nil
}
