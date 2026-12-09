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
	if os.Getenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT") != "" || os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT") != "" {
		exporter, err := otlptracehttp.New(ctx)
		if err != nil {
			return nil, fmt.Errorf("trace: exporter: %w", err)
		}
		opts = append(opts, sdktrace.WithBatcher(exporter))
	}
	provider := sdktrace.NewTracerProvider(opts...)
	otel.SetTracerProvider(provider)

	return func(ctx context.Context) error {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		return provider.Shutdown(ctx)
	}, nil
}
