package mcpproxy_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/evilgaoshu/quipu/internal/api/apitest"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/mcpproxy"
	"github.com/evilgaoshu/quipu/internal/service"
)

func TestProxyEndToEndWithMCPServer(t *testing.T) {
	e := apitest.New(t)
	_, key := e.Agent(e.Alice, "stdio-agent", domain.PermRead|domain.PermWrite|domain.PermInject, e.Project)
	_, err := e.App.Memories.Create(e.Ctx, e.Alice, service.CreateMemoryInput{
		ProjectID: e.Project.ID,
		Content:   "Always run gofmt before committing.",
		Kind:      domain.KindProcedure,
		Mode:      domain.ModePinned,
	})
	e.Must(err)

	// Feed initialize, notifications/initialized, tools/list, and tools/call (memory_search).
	msgs := []map[string]any{
		{
			"jsonrpc": "2.0",
			"id":      1,
			"method":  "initialize",
			"params": map[string]any{
				"protocolVersion": "2025-06-18",
				"capabilities":    map[string]any{},
				"clientInfo":      map[string]any{"name": "test-client", "version": "1.0"},
			},
		},
		{
			"jsonrpc": "2.0",
			"method":  "notifications/initialized",
		},
		{
			"jsonrpc": "2.0",
			"id":      2,
			"method":  "tools/list",
			"params":  map[string]any{},
		},
		{
			"jsonrpc": "2.0",
			"id":      3,
			"method":  "tools/call",
			"params": map[string]any{
				"name":      "memory_search",
				"arguments": map[string]any{"query": "gofmt"},
			},
		},
	}

	var stdin bytes.Buffer
	for _, m := range msgs {
		b, _ := json.Marshal(m)
		stdin.Write(b)
		stdin.WriteByte('\n')
	}

	var stdout, stderr bytes.Buffer
	err = mcpproxy.Run(context.Background(), mcpproxy.Options{
		Credentials: mcpproxy.Credentials{ServerURL: e.Server.URL, APIKey: key},
		Stdin:       &stdin,
		Stdout:      &stdout,
		Stderr:      &stderr,
	})
	if err != nil {
		t.Fatalf("proxy.Run: %v\nstderr=%s", err, stderr.String())
	}

	// Collect responses by id (id 2 and 3 may complete concurrently).
	byID := map[float64]map[string]any{}
	sc := bufio.NewScanner(&stdout)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var resp map[string]any
		if err := json.Unmarshal([]byte(line), &resp); err != nil {
			t.Fatalf("invalid JSON line %q: %v", line, err)
		}
		id, ok := resp["id"].(float64)
		if !ok {
			t.Fatalf("response missing numeric id: %v", resp)
		}
		byID[id] = resp
	}

	if len(byID) != 3 {
		t.Fatalf("expected 3 responses (for ids 1,2,3; none for notification), got %d: %v\nstderr=%s", len(byID), byID, stderr.String())
	}

	// 1: initialize
	initRes, _ := byID[1]["result"].(map[string]any)
	if initRes == nil || initRes["serverInfo"] == nil {
		t.Fatalf("unexpected initialize response: %v", byID[1])
	}

	// 2: tools/list
	listRes, _ := byID[2]["result"].(map[string]any)
	tools, _ := listRes["tools"].([]any)
	if len(tools) < 6 {
		t.Fatalf("expected >=6 MCP tools, got %d: %v", len(tools), byID[2])
	}

	// 3: memory_search tool call
	rawCall, _ := json.Marshal(byID[3])
	if !strings.Contains(string(rawCall), "Always run gofmt before committing.") {
		t.Fatalf("memory_search response missing expected memory: %s", rawCall)
	}
	if strings.Contains(stderr.String(), key) {
		t.Fatalf("API key leaked to stderr")
	}
}

func TestProxyErrorsAndSSE(t *testing.T) {
	t.Run("401 returns JSON-RPC error without leaking key", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"code":"unauthenticated","message":"invalid key"}}`))
		}))
		defer srv.Close()

		secretKey := "qp_supersecretkeyvalue1234567890"
		in := strings.NewReader(`{"jsonrpc":"2.0","id":"req-1","method":"tools/list","params":{}}` + "\n")
		var out, errBuf bytes.Buffer
		err := mcpproxy.Run(context.Background(), mcpproxy.Options{
			Credentials: mcpproxy.Credentials{ServerURL: srv.URL, APIKey: secretKey},
			Stdin:       in,
			Stdout:      &out,
			Stderr:      &errBuf,
		})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out.String(), secretKey) || strings.Contains(errBuf.String(), secretKey) {
			t.Fatalf("secret key leaked! out=%s err=%s", out.String(), errBuf.String())
		}
		var resp struct {
			ID    string `json:"id"`
			Error struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(bytes.TrimSpace(out.Bytes()), &resp); err != nil {
			t.Fatalf("unmarshal error response %q: %v", out.String(), err)
		}
		if resp.ID != "req-1" || !strings.Contains(resp.Error.Message, "401 Unauthorized") {
			t.Fatalf("unexpected rpc error: %+v", resp)
		}
	})

	t.Run("unreachable server returns actionable JSON-RPC error", func(t *testing.T) {
		in := strings.NewReader(`{"jsonrpc":"2.0","id":7,"method":"initialize","params":{}}` + "\n")
		var out, errBuf bytes.Buffer
		err := mcpproxy.Run(context.Background(), mcpproxy.Options{
			Credentials: mcpproxy.Credentials{ServerURL: "http://127.0.0.1:1", APIKey: "qp_test"},
			Stdin:       in,
			Stdout:      &out,
			Stderr:      &errBuf,
		})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), "quipu server unreachable") || !strings.Contains(out.String(), "quipu service install") {
			t.Fatalf("unexpected unreachable response: %s", out.String())
		}
	})

	t.Run("SSE response and protocol version header forwarding", func(t *testing.T) {
		var sawDiscoverProto, sawProto, sawSession string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			if strings.Contains(string(body), `"server/discover"`) {
				sawDiscoverProto = r.Header.Get("MCP-Protocol-Version")
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":"probe-1","result":{}}`))
				return
			}
			if strings.Contains(string(body), `"initialize"`) {
				w.Header().Set("Content-Type", "text/event-stream")
				w.Header().Set("Mcp-Session-Id", "sess-42")
				_, _ = w.Write([]byte("event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"protocolVersion\":\"2025-06-18\"}}\n\n"))
				return
			}
			sawProto = r.Header.Get("MCP-Protocol-Version")
			sawSession = r.Header.Get("Mcp-Session-Id")
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":2,"result":{"ok":true}}`))
		}))
		defer srv.Close()

		in := strings.NewReader(
			`{"jsonrpc":"2.0","id":"probe-1","method":"server/discover","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"}}}` + "\n" +
				`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}` + "\n" +
				`{"jsonrpc":"2.0","id":2,"method":"ping"}` + "\n",
		)
		var out, errBuf bytes.Buffer
		if err := mcpproxy.Run(context.Background(), mcpproxy.Options{
			Credentials: mcpproxy.Credentials{ServerURL: srv.URL, APIKey: "qp_sse"},
			Stdin:       in,
			Stdout:      &out,
			Stderr:      &errBuf,
		}); err != nil {
			t.Fatal(err)
		}
		if sawDiscoverProto != "2026-07-28" || sawProto != "2025-06-18" || sawSession != "sess-42" {
			t.Fatalf("headers not forwarded: discoverProto=%q proto=%q session=%q", sawDiscoverProto, sawProto, sawSession)
		}
		lines := strings.Split(strings.TrimSpace(out.String()), "\n")
		if len(lines) != 3 {
			t.Fatalf("unexpected output:\n%s", out.String())
		}
	})
}
