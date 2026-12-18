package trace

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"go.opentelemetry.io/otel"

	"github.com/hamzahraihan/gauntlet/internal/model"
)

// capturedRequest is one OTLP/HTTP export attempt as the receiver saw it.
type capturedRequest struct {
	path             string
	authorization    string
	ingestionVersion string
	contentType      string
	body             []byte
}

// captureServer is a local OTLP/HTTP receiver: it records every export
// attempt and replies with a fixed status, so tests can prove a real
// payload arrived and flip the outcome by failing the receiver.
type captureServer struct {
	mu       sync.Mutex
	status   int
	requests []capturedRequest
	server   *httptest.Server
}

func newCaptureServer(t *testing.T, status int) *captureServer {
	t.Helper()
	c := &captureServer{status: status}
	c.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("capture server read body: %v", err)
		}
		c.mu.Lock()
		c.requests = append(c.requests, capturedRequest{
			path:             r.URL.Path,
			authorization:    r.Header.Get("Authorization"),
			ingestionVersion: r.Header.Get("X-Langfuse-Ingestion-Version"),
			contentType:      r.Header.Get("Content-Type"),
			body:             body,
		})
		c.mu.Unlock()
		w.WriteHeader(c.status)
	}))
	t.Cleanup(c.server.Close)
	return c
}

func (c *captureServer) captured() []capturedRequest {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]capturedRequest(nil), c.requests...)
}

// setupCaptureExporter points Setup at the capture server over the JSON
// wire protocol (OTEL_EXPORTER_OTLP_TRACES_PROTOCOL=http/json — the bare
// value "json" falls back to protobuf in SDK v1.48.0) with the Langfuse
// headers Gauntlet forwards unchanged.
func setupCaptureExporter(t *testing.T, srv *httptest.Server) func(context.Context) error {
	t.Helper()
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", srv.URL+"/v1/traces")
	t.Setenv("OTEL_EXPORTER_OTLP_PROTOCOL", "")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_PROTOCOL", "http/json")
	t.Setenv("OTEL_EXPORTER_OTLP_HEADERS", "Authorization=Basic dGVzdA==,x-langfuse-ingestion-version=4")
	t.Setenv("OTEL_SDK_DISABLED", "")

	shutdown, err := Setup(context.Background(), "test-version")
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	t.Cleanup(func() { _ = shutdown(context.Background()) })
	return shutdown
}

// emitRunSpans ends one run span with one trial span inside it, carrying
// the Langfuse attributes production spans carry.
func emitRunSpans(ctx context.Context) {
	meta := Meta{Suite: "fixtures", RunID: "run-1", Version: "test-version"}
	ctx, runSpan := otel.Tracer("gauntlet/run").Start(ctx, "run")
	runSpan.SetAttributes(RunAttributes(meta, []string{"fix"})...)

	_, trialSpan := otel.Tracer("gauntlet/runner").Start(ctx, "trial")
	trial := &model.Trial{
		TaskID:  "fix",
		Profile: "p1",
		Outcome: model.Passed,
		Diff:    model.Diff{Files: 1},
	}
	trialSpan.SetAttributes(TrialAttributes(trial, meta)...)
	trialSpan.End()
	runSpan.End()
}

// otlpAttribute decodes one OTLP/JSON attribute value enough to assert on.
type otlpAttribute struct {
	Key   string                     `json:"key"`
	Value map[string]json.RawMessage `json:"value"`
}

func (a otlpAttribute) stringValue() string {
	for _, field := range []string{"stringValue", "intValue", "boolValue", "doubleValue"} {
		raw, ok := a.Value[field]
		if !ok {
			continue
		}
		var s string
		if err := json.Unmarshal(raw, &s); err == nil {
			return s
		}
		return string(raw)
	}
	return ""
}

type otlpSpan struct {
	Name       string          `json:"name"`
	Attributes []otlpAttribute `json:"attributes"`
	Status     otlpSpanStatus  `json:"status"`
	Events     []otlpSpanEvent `json:"events"`
}

// otlpSpanStatus decodes both protojson's "message" and a plain "description"
// spelling, so the assertion does not depend on which field name the encoder
// uses.
type otlpSpanStatus struct {
	Code        int    `json:"code"`
	Message     string `json:"message"`
	Description string `json:"description"`
}

func (s otlpSpanStatus) text() string {
	if s.Message != "" {
		return s.Message
	}
	return s.Description
}

type otlpSpanEvent struct {
	Name       string          `json:"name"`
	Attributes []otlpAttribute `json:"attributes"`
}

// text renders the event name and every attribute value, the places an
// exporter can carry free text.
func (e otlpSpanEvent) text() string {
	parts := []string{e.Name}
	for _, a := range e.Attributes {
		parts = append(parts, a.stringValue())
	}
	return strings.Join(parts, " ")
}

// decodeOTLPSpans flattens every captured request body into spans.
func decodeOTLPSpans(t *testing.T, requests []capturedRequest) []otlpSpan {
	t.Helper()
	var spans []otlpSpan
	for _, req := range requests {
		var payload struct {
			ResourceSpans []struct {
				ScopeSpans []struct {
					Spans []otlpSpan `json:"spans"`
				} `json:"scopeSpans"`
			} `json:"resourceSpans"`
		}
		if err := json.Unmarshal(req.body, &payload); err != nil {
			t.Fatalf("captured body is not OTLP/JSON (%v): %s", err, req.body)
		}
		for _, rs := range payload.ResourceSpans {
			for _, ss := range rs.ScopeSpans {
				spans = append(spans, ss.Spans...)
			}
		}
	}
	return spans
}

// decodeSpans flattens every captured request body into spans by name,
// with attributes rendered as strings.
func decodeSpans(t *testing.T, requests []capturedRequest) map[string]map[string]string {
	t.Helper()
	spans := make(map[string]map[string]string)
	for _, sp := range decodeOTLPSpans(t, requests) {
		attrs := make(map[string]string, len(sp.Attributes))
		for _, a := range sp.Attributes {
			attrs[a.Key] = a.stringValue()
		}
		spans[sp.Name] = attrs
	}
	return spans
}

func TestFlushExportOKCapturesOTLPJSON(t *testing.T) {
	capture := newCaptureServer(t, http.StatusOK)
	setupCaptureExporter(t, capture.server)

	emitRunSpans(context.Background())

	if got := FlushExport(context.Background()); got != model.TraceExportOK {
		t.Fatalf("FlushExport = %q, want %q", got, model.TraceExportOK)
	}

	requests := capture.captured()
	if len(requests) == 0 {
		t.Fatal("capture server received no export request")
	}
	first := requests[0]
	if first.path != "/v1/traces" {
		t.Errorf("path = %q, want /v1/traces", first.path)
	}
	if first.authorization != "Basic dGVzdA==" {
		t.Errorf("Authorization = %q, want %q (headers must be forwarded unchanged)", first.authorization, "Basic dGVzdA==")
	}
	if first.ingestionVersion != "4" {
		t.Errorf("x-langfuse-ingestion-version = %q, want 4", first.ingestionVersion)
	}
	if !strings.Contains(first.contentType, "application/json") {
		t.Errorf("Content-Type = %q, want application/json (http/json protocol)", first.contentType)
	}

	spans := decodeSpans(t, requests)
	runAttrs, ok := spans["run"]
	if !ok {
		t.Fatalf("no run span in captured payload; spans = %v", spans)
	}
	for key, want := range map[string]string{
		"langfuse.trace.name":            "fixtures run run-1",
		"langfuse.trace.metadata.suite":  "fixtures",
		"langfuse.trace.metadata.run_id": "run-1",
	} {
		if runAttrs[key] != want {
			t.Errorf("run span %s = %q, want %q", key, runAttrs[key], want)
		}
	}

	trialAttrs, ok := spans["trial"]
	if !ok {
		t.Fatalf("no trial span in captured payload; spans = %v", spans)
	}
	for key, want := range map[string]string{
		"langfuse.trace.metadata.suite":   "fixtures",
		"langfuse.trace.metadata.run_id":  "run-1",
		"langfuse.trace.metadata.task":    "fix",
		"langfuse.trace.metadata.profile": "p1",
		"langfuse.trace.metadata.outcome": "passed",
		"langfuse.observation.level":      "DEFAULT",
	} {
		if trialAttrs[key] != want {
			t.Errorf("trial span %s = %q, want %q", key, trialAttrs[key], want)
		}
	}
}

// The same export against a receiver that rejects it (401: not retryable)
// must flip the recorded fact to failed.
func TestFlushExportFailedOnReceiverFailure(t *testing.T) {
	capture := newCaptureServer(t, http.StatusUnauthorized)
	setupCaptureExporter(t, capture.server)

	emitRunSpans(context.Background())

	if got := FlushExport(context.Background()); got != model.TraceExportFailed {
		t.Fatalf("FlushExport = %q, want %q", got, model.TraceExportFailed)
	}
	if len(capture.captured()) == 0 {
		t.Fatal("capture server received no export attempt; failure must come from the receiver, not a skipped flush")
	}
}
