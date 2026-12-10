// Package mcp serves Gauntlet over the Model Context Protocol on stdio.
//
// It implements the handshake-based stdio transport (protocol revision
// 2025-11-25 and earlier): newline-delimited JSON-RPC 2.0 messages, the
// initialize handshake, tools/list and tools/call. Tool calls are dispatched
// to the same CLI entry point a human uses, so the server cannot drift from
// the command line.
package mcp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// maxMessage bounds one JSON-RPC line. Tool arguments are small, but a run
// tool may echo a long report, so leave generous room.
const maxMessage = 4 << 20

const (
	codeParseError     = -32700
	codeInvalidRequest = -32600
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
)

// Server reads JSON-RPC messages from In and writes responses to Out. It
// never writes anything else to Out: logs belong on the caller's stderr.
type Server struct {
	In       io.Reader
	Out      io.Writer
	Version  string                                            // Gauntlet build version
	Dispatch func(args []string, stdout, stderr io.Writer) int // the CLI entry point
}

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// Serve reads messages until In is exhausted. A malformed line is answered
// with a parse error and does not stop the loop; only a read or write failure
// returns an error.
func (s *Server) Serve() error {
	sc := bufio.NewScanner(s.In)
	sc.Buffer(make([]byte, 0, 64*1024), maxMessage)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		if err := s.handle(line); err != nil {
			return err
		}
	}
	return sc.Err()
}

func (s *Server) handle(line []byte) error {
	var req request
	if err := json.Unmarshal(line, &req); err != nil {
		return s.writeError(json.RawMessage("null"), codeParseError, "parse error: "+err.Error())
	}
	if req.JSONRPC != "2.0" || req.Method == "" {
		return s.writeError(idOrNull(req.ID), codeInvalidRequest, "invalid request")
	}
	if req.ID == nil {
		// Notification (for example notifications/initialized): no response.
		return nil
	}
	switch req.Method {
	case "initialize":
		return s.writeResult(req.ID, s.initialize(req.Params))
	case "ping":
		return s.writeResult(req.ID, map[string]any{})
	case "tools/list":
		return s.writeResult(req.ID, map[string]any{"tools": tools()})
	case "tools/call":
		return s.callTool(req.ID, req.Params)
	default:
		return s.writeError(req.ID, codeMethodNotFound, "method not found: "+req.Method)
	}
}

// supportedVersions are the handshake-based revisions this server speaks,
// newest first. The 2026-07-28 revision replaced the handshake with per-request
// _meta version negotiation and is not implemented yet (ADR 0010).
var supportedVersions = []string{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"}

func negotiate(requested string) string {
	for _, v := range supportedVersions {
		if v == requested {
			return v
		}
	}
	return supportedVersions[0]
}

func (s *Server) initialize(params json.RawMessage) map[string]any {
	var p struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	_ = json.Unmarshal(params, &p)
	return map[string]any{
		"protocolVersion": negotiate(p.ProtocolVersion),
		"capabilities":    map[string]any{"tools": map[string]any{}},
		"serverInfo":      map[string]any{"name": "gauntlet", "version": s.Version},
	}
}

type tool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

func tools() []tool {
	return []tool{
		{
			Name: "validate",
			Description: "Validate task specs. Fast and offline by default; with deep, " +
				"provisions each task and rejects ones that already pass before an agent runs.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"suite":   map[string]any{"type": "string", "description": "suite name (default: every suite)"},
					"deep":    map[string]any{"type": "boolean", "description": "provision checkouts and run setup and success commands"},
					"offline": map[string]any{"type": "boolean", "description": "never fetch repositories"},
				},
			},
		},
		{
			Name: "run",
			Description: "Run a suite across agent profiles and return the results table. " +
				"Blocks until the run finishes: trials invoke agents and can take minutes.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"suite"},
				"properties": map[string]any{
					"suite":           map[string]any{"type": "string", "description": "suite name"},
					"profiles":        map[string]any{"type": "string", "description": "comma-separated profile names (default: all)"},
					"task":            map[string]any{"type": "string", "description": "comma-separated task ids (default: all in the suite)"},
					"trials":          map[string]any{"type": "integer", "minimum": 1, "description": "trials per cell (default: config)"},
					"parallel":        map[string]any{"type": "integer", "minimum": 1, "description": "parallel trials (default: config)"},
					"sandbox_net":     map[string]any{"type": "string", "enum": []string{"off", "on", "install", "proxy"}},
					"sandbox_memory":  map[string]any{"type": "string", "description": "agentbox memory budget, e.g. 48GiB"},
					"strict":          map[string]any{"type": "boolean", "description": "fail a trial that reports a safety violation"},
					"require_sandbox": map[string]any{"type": "boolean", "description": "fail unless antakarsa and agentbox are both in use"},
					"offline":         map[string]any{"type": "boolean", "description": "never fetch repositories"},
				},
			},
		},
		{
			Name:        "report",
			Description: "Render the report table for a run (default: the latest run).",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"run_id": map[string]any{"type": "string", "description": "run id (default: latest)"},
				},
			},
		},
		{
			Name:        "trace",
			Description: "Render the span tree recorded for a run (default: the latest run).",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"run_id": map[string]any{"type": "string", "description": "run id (default: latest)"},
				},
			},
		},
		{
			Name: "compare",
			Description: "Compare a run against a baseline (default: the stored baseline for the suite) " +
				"and report the verdict. A regression exits non-zero, so the tool result is marked " +
				"as an error with the verdict text.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"run_id"},
				"properties": map[string]any{
					"run_id":   map[string]any{"type": "string", "description": "current run id"},
					"baseline": map[string]any{"type": "string", "description": "baseline run id (default: stored baseline for the suite)"},
				},
			},
		},
	}
}

func (s *Server) callTool(id json.RawMessage, params json.RawMessage) error {
	var p struct {
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return s.writeError(id, codeInvalidParams, "invalid params: "+err.Error())
	}
	args, err := toolArgs(p.Name, p.Arguments)
	if err != nil {
		return s.writeError(id, codeInvalidParams, err.Error())
	}

	var out, errOut bytes.Buffer
	code := s.Dispatch(args, &out, &errOut)
	text := strings.TrimRight(out.String(), "\n")
	if msg := strings.TrimRight(errOut.String(), "\n"); msg != "" {
		if text != "" {
			text += "\n"
		}
		text += msg
	}
	if code != 0 {
		text += fmt.Sprintf("\nexit code %d", code)
	}
	return s.writeResult(id, map[string]any{
		"content": []map[string]any{{"type": "text", "text": text}},
		"isError": code != 0,
	})
}

// toolArgs maps a tool call to the equivalent CLI arguments. The mapping is
// deliberately the CLI's own spelling, so every tool is exactly a command.
func toolArgs(name string, a map[string]any) ([]string, error) {
	switch name {
	case "validate":
		args := []string{"validate"}
		if v := strArg(a, "suite"); v != "" {
			args = append(args, v)
		}
		if boolArg(a, "deep") {
			args = append(args, "--deep")
		}
		if boolArg(a, "offline") {
			args = append(args, "--offline")
		}
		return args, nil
	case "run":
		suite := strArg(a, "suite")
		if suite == "" {
			return nil, errors.New("run: suite is required")
		}
		args := []string{"run", suite}
		if v := strArg(a, "profiles"); v != "" {
			args = append(args, "--profiles", v)
		}
		if v := strArg(a, "task"); v != "" {
			args = append(args, "--task", v)
		}
		if n := intArg(a, "trials"); n > 0 {
			args = append(args, "--trials", strconv.Itoa(n))
		}
		if n := intArg(a, "parallel"); n > 0 {
			args = append(args, "--parallel", strconv.Itoa(n))
		}
		if v := strArg(a, "sandbox_net"); v != "" {
			args = append(args, "--sandbox-net", v)
		}
		if v := strArg(a, "sandbox_memory"); v != "" {
			args = append(args, "--sandbox-memory", v)
		}
		if boolArg(a, "strict") {
			args = append(args, "--strict")
		}
		if boolArg(a, "require_sandbox") {
			args = append(args, "--require-sandbox")
		}
		if boolArg(a, "offline") {
			args = append(args, "--offline")
		}
		return args, nil
	case "report":
		args := []string{"report"}
		if v := strArg(a, "run_id"); v != "" {
			args = append(args, v)
		}
		return args, nil
	case "trace":
		args := []string{"trace"}
		if v := strArg(a, "run_id"); v != "" {
			args = append(args, v)
		}
		return args, nil
	case "compare":
		runID := strArg(a, "run_id")
		if runID == "" {
			return nil, errors.New("compare: run_id is required")
		}
		args := []string{"compare", runID}
		if v := strArg(a, "baseline"); v != "" {
			args = append(args, "--baseline", v)
		}
		return args, nil
	default:
		return nil, fmt.Errorf("unknown tool %q", name)
	}
}

func strArg(a map[string]any, key string) string {
	if v, ok := a[key].(string); ok {
		return v
	}
	return ""
}

func boolArg(a map[string]any, key string) bool {
	if v, ok := a[key].(bool); ok {
		return v
	}
	return false
}

func intArg(a map[string]any, key string) int {
	if v, ok := a[key].(float64); ok {
		return int(v)
	}
	return 0
}

func idOrNull(id json.RawMessage) json.RawMessage {
	if id == nil {
		return json.RawMessage("null")
	}
	return id
}

func (s *Server) writeResult(id json.RawMessage, result any) error {
	return s.write(response{JSONRPC: "2.0", ID: id, Result: result})
}

func (s *Server) writeError(id json.RawMessage, code int, message string) error {
	return s.write(response{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: code, Message: message}})
}

func (s *Server) write(r response) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	_, err = s.Out.Write(b)
	return err
}
