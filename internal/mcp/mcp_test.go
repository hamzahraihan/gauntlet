package mcp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"strings"
	"testing"
)

// serve runs one server session over the given JSON-RPC lines and returns the
// decoded responses.
func serve(t *testing.T, dispatch func([]string, io.Writer, io.Writer) int, lines ...string) []map[string]any {
	t.Helper()
	var out bytes.Buffer
	s := Server{
		In:       strings.NewReader(strings.Join(lines, "\n") + "\n"),
		Out:      &out,
		Version:  "test",
		Dispatch: dispatch,
	}
	if err := s.Serve(); err != nil {
		t.Fatalf("Serve: %v", err)
	}
	var resps []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if line == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("response %q is not JSON: %v", line, err)
		}
		resps = append(resps, m)
	}
	return resps
}

func resultOf(t *testing.T, resp map[string]any) map[string]any {
	t.Helper()
	if e, ok := resp["error"].(map[string]any); ok {
		t.Fatalf("unexpected error response: %v", e)
	}
	res, ok := resp["result"].(map[string]any)
	if !ok {
		t.Fatalf("response has no result object: %v", resp)
	}
	return res
}

func TestInitializeNegotiatesProtocolVersion(t *testing.T) {
	resps := serve(t, nil,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","clientInfo":{"name":"t","version":"0"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
	)
	if len(resps) != 1 {
		t.Fatalf("got %d responses, want 1 (the notification must be silent): %v", len(resps), resps)
	}
	res := resultOf(t, resps[0])
	if res["protocolVersion"] != "2025-06-18" {
		t.Errorf("protocolVersion = %v, want the client's 2025-06-18", res["protocolVersion"])
	}
	info := res["serverInfo"].(map[string]any)
	if info["name"] != "gauntlet" || info["version"] != "test" {
		t.Errorf("serverInfo = %v", info)
	}
	if caps, ok := res["capabilities"].(map[string]any); !ok || caps["tools"] == nil {
		t.Errorf("capabilities = %v, want tools", res["capabilities"])
	}
}

func TestInitializeFallsBackToNewestSupportedVersion(t *testing.T) {
	resps := serve(t, nil, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"1999-01-01"}}`)
	if got := resultOf(t, resps[0])["protocolVersion"]; got != supportedVersions[0] {
		t.Errorf("protocolVersion = %v, want fallback %s", got, supportedVersions[0])
	}
}

func TestToolsListExposesTheCLI(t *testing.T) {
	resps := serve(t, nil, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	raw, ok := resultOf(t, resps[0])["tools"].([]any)
	if !ok {
		t.Fatalf("tools is not an array: %v", resps[0])
	}
	var names []string
	for _, item := range raw {
		names = append(names, item.(map[string]any)["name"].(string))
	}
	want := []string{"validate", "run", "report", "trace", "compare"}
	if !reflect.DeepEqual(names, want) {
		t.Errorf("tools = %v, want %v", names, want)
	}
}

func TestToolCallMapsToCLIArguments(t *testing.T) {
	var got []string
	dispatch := func(args []string, stdout, stderr io.Writer) int {
		got = args
		fmt.Fprint(stdout, "ok\n")
		return 0
	}
	resps := serve(t, dispatch,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"run","arguments":{"suite":"fixtures","profiles":"p1","task":"a,b","trials":2,"parallel":3,"sandbox_net":"proxy","sandbox_memory":"48GiB","strict":true,"offline":true}}}`,
	)
	want := []string{"run", "fixtures", "--profiles", "p1", "--task", "a,b", "--trials", "2", "--parallel", "3", "--sandbox-net", "proxy", "--sandbox-memory", "48GiB", "--strict", "--offline"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("dispatch args = %v, want %v", got, want)
	}
	res := resultOf(t, resps[0])
	if res["isError"] != false {
		t.Errorf("isError = %v, want false", res["isError"])
	}
	content := res["content"].([]any)[0].(map[string]any)
	if content["type"] != "text" || content["text"] != "ok" {
		t.Errorf("content = %v", content)
	}
}

func TestToolCallReportsFailure(t *testing.T) {
	dispatch := func(args []string, stdout, stderr io.Writer) int {
		fmt.Fprint(stderr, "suite: nope not found\n")
		return 2
	}
	resps := serve(t, dispatch,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"validate","arguments":{"suite":"nope"}}}`,
	)
	res := resultOf(t, resps[0])
	if res["isError"] != true {
		t.Errorf("isError = %v, want true", res["isError"])
	}
	text := res["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(text, "suite: nope not found") || !strings.Contains(text, "exit code 2") {
		t.Errorf("text = %q, want stderr and exit code", text)
	}
}

func TestToolCallMapsTraceAndCompare(t *testing.T) {
	cases := []struct {
		line string
		want []string
	}{
		{`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"trace","arguments":{"run_id":"r1"}}}`, []string{"trace", "r1"}},
		{`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"trace","arguments":{}}}`, []string{"trace"}},
		{`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"compare","arguments":{"run_id":"r2","baseline":"r1"}}}`, []string{"compare", "r2", "--baseline", "r1"}},
		{`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"compare","arguments":{"run_id":"r2"}}}`, []string{"compare", "r2"}},
	}
	for _, c := range cases {
		var got []string
		dispatch := func(args []string, stdout, stderr io.Writer) int {
			got = args
			return 0
		}
		serve(t, dispatch, c.line)
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: dispatch args = %v, want %v", c.line, got, c.want)
		}
	}
}

func TestToolCallRejectsUnknownToolAndMissingSuite(t *testing.T) {
	cases := []struct {
		line string
		want string
	}{
		{`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"nope","arguments":{}}}`, `unknown tool "nope"`},
		{`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"run","arguments":{}}}`, "suite is required"},
		{`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"compare","arguments":{}}}`, "run_id is required"},
	}
	for _, c := range cases {
		resps := serve(t, func([]string, io.Writer, io.Writer) int { return 0 }, c.line)
		e, ok := resps[0]["error"].(map[string]any)
		if !ok || int(e["code"].(float64)) != codeInvalidParams || !strings.Contains(e["message"].(string), c.want) {
			t.Errorf("%s: error = %v, want -32602 containing %q", c.line, resps[0]["error"], c.want)
		}
	}
}

func TestUnknownMethodAndParseError(t *testing.T) {
	resps := serve(t, nil,
		`{"jsonrpc":"2.0","id":7,"method":"resources/list"}`,
		`{not json`,
	)
	if len(resps) != 2 {
		t.Fatalf("got %d responses, want 2: %v", len(resps), resps)
	}
	e := resps[0]["error"].(map[string]any)
	if int(e["code"].(float64)) != codeMethodNotFound {
		t.Errorf("unknown method code = %v, want %d", e["code"], codeMethodNotFound)
	}
	if resps[1]["id"] != nil {
		t.Errorf("parse error id = %v, want null", resps[1]["id"])
	}
	e = resps[1]["error"].(map[string]any)
	if int(e["code"].(float64)) != codeParseError {
		t.Errorf("parse error code = %v, want %d", e["code"], codeParseError)
	}
}

func TestPing(t *testing.T) {
	resps := serve(t, nil, `{"jsonrpc":"2.0","id":9,"method":"ping"}`)
	res := resultOf(t, resps[0])
	if len(res) != 0 {
		t.Errorf("ping result = %v, want empty object", res)
	}
}
