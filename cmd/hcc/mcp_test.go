package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMCPMessages(t *testing.T) {
	for in, want := range map[string]string{
		`{"jsonrpc":"2.0","id":"a","method":"initialize","params":{"protocolVersion":"2025-11-25"}}`:                                        `"protocolVersion":"2025-11-25"`,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`:                                          `"protocolVersion":"2024-11-05"`,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2030-01-01"}}`:                                          `"protocolVersion":"2025-11-25"`,
		`{"jsonrpc":"2.0","id":1,"method":"initialize"}`:                                                                                    `"protocolVersion":"2024-11-05"`,
		`{"jsonrpc":"2.0","id":7,"method":"ping"}`:                                                                                          `{"id":7,"jsonrpc":"2.0","result":{}}`,
		`{"jsonrpc":"2.0","id":7,"method":"resources/list"}`:                                                                                `"code":-32601`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"shell"}}`:                                                          `"code":-32602`,
		`{"jsonrpc":"2.0","id":"d","method":"server/discover","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"}}}`: `"supportedVersions":["2026-07-28",`,
		`{"jsonrpc":"2.0","id":"d","method":"tools/list","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"}}}`:      `"resultType":"complete"`,
		`{"jsonrpc":"2.0","id":"d","method":"tools/list","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"1900-01-01"}}}`:      `"code":-32022,"message":"Unsupported protocol version","data":{"requested":"1900-01-01","supported":["2026-07-28",`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`:                                                                            "",
		`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":3}}`:                                                     "",
		`{"jsonrpc":"2.0","id":3,"result":{}}`:                                                                                              "",
		`{`:                                                                                                                                 `"id":null`,
		`[{"jsonrpc":"2.0","id":1,"method":"ping"}]`:                                                                                        `"code":-32600`,
	} {
		var out bytes.Buffer
		(&mcpServer{out: &out, calls: map[string]bool{}}).serve(strings.NewReader(in + "\n\n"))
		if got := out.String(); !strings.Contains(got, want) || want == "" && got != "" || strings.Count(got, "\n") > 1 {
			t.Errorf("%s\ngot  %s\nwant %s", in, got, want)
		}
	}
}

func TestMCPTools(t *testing.T) {
	seen := map[string]bool{}
	for _, tool := range mcpTools() {
		b, err := json.Marshal(tool)
		if err != nil || seen[tool.Name] || tool.Description == "" {
			t.Errorf("%s: %v", b, err)
		}
		seen[tool.Name] = true
	}
	for _, name := range []string{"programs", "result", "patch", "restart", "output"} {
		if !seen[name] {
			t.Errorf("no tool %q", name)
		}
	}
}

func TestLastLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "out")
	long := strings.Repeat("0123456789\n", mostOutput/8)
	for _, c := range []struct {
		text  string
		lines int
		want  string
	}{
		{"", 5, ""},
		{"a\nb\nc\n", 2, "b\nc"},
		{"a\nb\nc", 2, "b\nc"},
		{"a\nb\n", 0, "a\nb"},
		{"a\xff\n", 1, "a\uFFFD"},
		{long, 1, "0123456789"},
		{long, 1 << 30, strings.TrimSuffix(long[:mostOutput/11*11], "\n")},
	} {
		if err := os.WriteFile(path, []byte(c.text), 0o600); err != nil {
			t.Fatal(err)
		}
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := lastLines(f, c.lines); got != c.want || err != nil {
			t.Errorf("%d lines of %d bytes: %d bytes, %v", c.lines, len(c.text), len(got), err)
		}
		f.Close()
	}
}
