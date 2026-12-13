package main

import (
	"bufio"
	"encoding/json"
	"io"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// mcpClient drives a `gauntlet serve-mcp` process over its stdio pipes.
type mcpClient struct {
	t     *testing.T
	cmd   *exec.Cmd
	stdin io.WriteCloser
	scan  *bufio.Scanner
	id    int
}

// startMCP builds the CLI and starts `gauntlet serve-mcp` from the repository
// root, so tool calls see the real suites.
func startMCP(t *testing.T) *mcpClient {
	t.Helper()

	name := "gauntlet"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	bin := filepath.Join(t.TempDir(), name)
	build := exec.Command("go", "build", "-o", bin, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}

	cmd := exec.Command(bin, "serve-mcp")
	cmd.Dir = filepath.Join("..", "..")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		stdin.Close()
		if err := cmd.Wait(); err != nil {
			t.Errorf("serve-mcp exited: %v", err)
		}
	})
	return &mcpClient{t: t, cmd: cmd, stdin: stdin, scan: bufio.NewScanner(stdout)}
}

// call sends one JSON-RPC request and returns its result, failing the test on
// a transport or protocol error.
func (c *mcpClient) call(method string, params any) map[string]any {
	c.t.Helper()
	c.id++
	req := map[string]any{"jsonrpc": "2.0", "id": c.id, "method": method}
	if params != nil {
		req["params"] = params
	}
	if err := json.NewEncoder(c.stdin).Encode(req); err != nil {
		c.t.Fatalf("write %s: %v", method, err)
	}
	if !c.scan.Scan() {
		c.t.Fatalf("no response to %s (stderr not captured)", method)
	}
	var resp struct {
		ID     int             `json:"id"`
		Result json.RawMessage `json:"result"`
		Error  json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(c.scan.Bytes(), &resp); err != nil {
		c.t.Fatalf("decode response to %s: %v", method, err)
	}
	if resp.ID != c.id {
		c.t.Fatalf("%s: response id %d, want %d", method, resp.ID, c.id)
	}
	if len(resp.Error) > 0 {
		c.t.Fatalf("%s: protocol error %s", method, resp.Error)
	}
	var result map[string]any
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		c.t.Fatalf("%s: decode result: %v", method, err)
	}
	return result
}

// callError sends one request expected to fail at the protocol level and
// returns the error object.
func (c *mcpClient) callError(method string, params any) map[string]any {
	c.t.Helper()
	c.id++
	req := map[string]any{"jsonrpc": "2.0", "id": c.id, "method": method}
	if params != nil {
		req["params"] = params
	}
	if err := json.NewEncoder(c.stdin).Encode(req); err != nil {
		c.t.Fatalf("write %s: %v", method, err)
	}
	if !c.scan.Scan() {
		c.t.Fatalf("no response to %s", method)
	}
	var resp struct {
		Error json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(c.scan.Bytes(), &resp); err != nil {
		c.t.Fatalf("decode response to %s: %v", method, err)
	}
	if len(resp.Error) == 0 {
		c.t.Fatalf("%s: want a protocol error, got none", method)
	}
	var rpcErr map[string]any
	if err := json.Unmarshal(resp.Error, &rpcErr); err != nil {
		c.t.Fatalf("%s: decode error: %v", method, err)
	}
	return rpcErr
}

// toolText returns the text of the first content item of a tools/call result.
func toolText(t *testing.T, result map[string]any) (string, bool) {
	t.Helper()
	content, ok := result["content"].([]any)
	if !ok || len(content) == 0 {
		t.Fatalf("tools/call result has no content: %v", result)
	}
	item, ok := content[0].(map[string]any)
	if !ok || item["type"] != "text" {
		t.Fatalf("first content item is not text: %v", content[0])
	}
	text, ok := item["text"].(string)
	if !ok {
		t.Fatalf("content text is not a string: %v", item["text"])
	}
	isError, _ := result["isError"].(bool)
	return text, isError
}

func TestServeMCPEndToEnd(t *testing.T) {
	c := startMCP(t)

	init := c.call("initialize", map[string]any{
		"protocolVersion": "2025-06-18",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "gauntlet-test", "version": "0"},
	})
	if got := init["protocolVersion"]; got != "2025-06-18" {
		t.Fatalf("protocolVersion = %v, want 2025-06-18", got)
	}
	info, _ := init["serverInfo"].(map[string]any)
	if info["name"] != "gauntlet" {
		t.Fatalf("serverInfo.name = %v, want gauntlet", info["name"])
	}

	list := c.call("tools/list", nil)
	tools, _ := list["tools"].([]any)
	var names []string
	for _, tool := range tools {
		entry, _ := tool.(map[string]any)
		name, _ := entry["name"].(string)
		names = append(names, name)
	}
	if got := strings.Join(names, ","); got != "validate,run,report,trace,compare" {
		t.Fatalf("tools = %s, want validate,run,report,trace,compare", got)
	}

	validate := c.call("tools/call", map[string]any{"name": "validate", "arguments": map[string]any{}})
	text, _ := toolText(t, validate)
	// The repository profiles name machine-local executables (opencode on
	// PATH, an absolute omp.exe path), which validate now reports when they
	// are absent — as on a clean CI runner. This call checks the tool wiring
	// and summary shape, not that this machine has every profile installed.
	if !strings.Contains(text, "task(s) across") || !strings.Contains(text, "problem(s)") {
		t.Fatalf("validate output = %q, want a summary", text)
	}

	unknown := c.callError("tools/call", map[string]any{"name": "nope"})
	if code, _ := unknown["code"].(float64); code != -32602 {
		t.Fatalf("unknown tool error code = %v, want -32602", unknown["code"])
	}
	if msg, _ := unknown["message"].(string); !strings.Contains(msg, `unknown tool "nope"`) {
		t.Fatalf("unknown tool message = %q", msg)
	}
}
