package trace

import (
	"context"

	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

// redactingExporter wraps the OTLP exporter so host-path redaction happens at
// the export boundary, not only in the langfuse.* copies built by
// TrialAttributes: every attribute, status description and event leaving the
// machine passes through it (ADR 0013: no host paths are exported). The local
// recorder is a separate sink and keeps raw text for `gauntlet trace`.
type redactingExporter struct {
	next sdktrace.SpanExporter
}

func (e *redactingExporter) ExportSpans(ctx context.Context, spans []sdktrace.ReadOnlySpan) error {
	redacted := make([]sdktrace.ReadOnlySpan, len(spans))
	for i, span := range spans {
		redacted[i] = redactedSpan{ReadOnlySpan: span}
	}
	return e.next.ExportSpans(ctx, redacted)
}

func (e *redactingExporter) Shutdown(ctx context.Context) error {
	return e.next.Shutdown(ctx)
}

// redactedSpan overrides the text-carrying accessors an exporter reads.
// Everything else (identity, resource, timing) is the original span.
type redactedSpan struct {
	sdktrace.ReadOnlySpan
}

func (s redactedSpan) Attributes() []attribute.KeyValue {
	return redactAttributes(s.ReadOnlySpan.Attributes())
}

func (s redactedSpan) Status() sdktrace.Status {
	status := s.ReadOnlySpan.Status()
	status.Description = redactHostPaths(status.Description)
	return status
}

func (s redactedSpan) Events() []sdktrace.Event {
	events := s.ReadOnlySpan.Events()
	if len(events) == 0 {
		return events
	}
	out := make([]sdktrace.Event, len(events))
	for i, event := range events {
		out[i] = sdktrace.Event{
			Name:                  redactHostPaths(event.Name),
			Attributes:            redactAttributes(event.Attributes),
			Time:                  event.Time,
			DroppedAttributeCount: event.DroppedAttributeCount,
		}
	}
	return out
}

// redactAttributes redacts every string-valued attribute, including string
// slices and map values, and leaves non-string values untouched.
func redactAttributes(attrs []attribute.KeyValue) []attribute.KeyValue {
	if len(attrs) == 0 {
		return attrs
	}
	out := make([]attribute.KeyValue, len(attrs))
	for i, kv := range attrs {
		out[i] = attribute.KeyValue{Key: kv.Key, Value: redactValue(kv.Value)}
	}
	return out
}

func redactValue(v attribute.Value) attribute.Value {
	switch v.Type() {
	case attribute.STRING:
		return attribute.StringValue(redactHostPaths(v.AsString()))
	case attribute.STRINGSLICE:
		values := v.AsStringSlice()
		redacted := make([]string, len(values))
		for i, value := range values {
			redacted[i] = redactHostPaths(value)
		}
		return attribute.StringSliceValue(redacted)
	case attribute.MAP:
		entries := v.AsMap()
		redacted := make([]attribute.KeyValue, len(entries))
		for i, entry := range entries {
			redacted[i] = attribute.KeyValue{Key: entry.Key, Value: redactValue(entry.Value)}
		}
		return attribute.MapValue(redacted...)
	default:
		return v
	}
}
