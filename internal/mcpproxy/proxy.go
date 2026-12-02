// Package mcpproxy implements a lightweight stdio <-> Streamable HTTP proxy
// for `quipu mcp stdio` (Experimental, may change in 1.x).
//
// Coding harnesses such as Claude Code and Codex CLI launch `quipu mcp stdio`
// as a local stdio MCP server. The proxy reads newline-delimited JSON-RPC
// messages from stdin, forwards each message to the configured Quipu server's
// /mcp endpoint with the Bearer API key loaded from ~/.quipu/client.toml (or
// the active profile), and writes the JSON-RPC responses back to stdout.
//
// Because Quipu's /mcp endpoint is stateless Streamable HTTP, no API key ever
// needs to be placed in harness configuration files or shell environment
// variables, and server restarts are handled seamlessly.
package mcpproxy

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/evilgaoshu/quipu/internal/buildinfo"
	"github.com/evilgaoshu/quipu/internal/domain"
)

const (
	// DefaultTimeout is the per-request HTTP timeout when none is configured.
	DefaultTimeout = 30 * time.Second
	maxMessageSize = 16 << 20 // 16 MiB
	maxConcurrent  = 16
)

// Credentials holds the target Quipu server URL and Bearer API key.
type Credentials struct {
	ServerURL string
	APIKey    string
	Profile   string
}

// Options configures a stdio <-> /mcp proxy session.
type Options struct {
	// Credentials supplies static server URL and API key.
	Credentials Credentials
	// Resolve optionally reloads credentials (used when Credentials has no key
	// or to pick up updates).
	Resolve func() (Credentials, error)
	// Stdin, Stdout and Stderr are the stdio streams.
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	// HTTPClient overrides the HTTP client (default 30s timeout).
	HTTPClient *http.Client
	// UserAgent overrides the HTTP User-Agent header.
	UserAgent string
}

// Run bridges newline-delimited JSON-RPC on o.Stdin/o.Stdout to POST <server>/mcp
// until stdin reaches EOF or ctx is cancelled.
func Run(ctx context.Context, o Options) error {
	if o.Stdin == nil || o.Stdout == nil {
		return errors.New("mcpproxy: stdin and stdout are required")
	}
	if o.Stderr == nil {
		o.Stderr = io.Discard
	}
	client := o.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: DefaultTimeout}
	}
	ua := o.UserAgent
	if ua == "" {
		ua = "quipu-mcp-stdio/" + buildinfo.Get().Version
	}

	p := &proxy{
		creds:  o.Credentials,
		res:    o.Resolve,
		stdout: o.Stdout,
		stderr: o.Stderr,
		client: client,
		ua:     ua,
		sem:    make(chan struct{}, maxConcurrent),
	}

	br := bufio.NewReaderSize(o.Stdin, 64*1024)
	var wg sync.WaitGroup
	for {
		line, err := readLine(br, maxMessageSize)
		if len(line) > 0 {
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) > 0 {
				meta := inspectEnvelope(trimmed)
				if meta.method == "initialize" {
					// Handle initialize synchronously so protocolVersion and
					// session ID are established before subsequent messages.
					p.handle(ctx, trimmed, meta)
				} else {
					select {
					case p.sem <- struct{}{}:
					case <-ctx.Done():
						wg.Wait()
						return nil
					}
					msg := append([]byte(nil), trimmed...)
					wg.Add(1)
					go func() {
						defer wg.Done()
						defer func() { <-p.sem }()
						p.handle(ctx, msg, meta)
					}()
				}
			}
		}
		if err != nil {
			wg.Wait()
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
	}
}

type proxy struct {
	mu        sync.Mutex
	creds     Credentials
	res       func() (Credentials, error)
	protoVer  string
	sessionID string
	stdoutMu  sync.Mutex
	stdout    io.Writer
	stderrMu  sync.Mutex
	stderr    io.Writer
	client    *http.Client
	ua        string
	sem       chan struct{}
}

type envelopeMeta struct {
	id                  json.RawMessage
	hasID               bool
	method              string
	protocolVersion     string
	metaProtocolVersion string
}

func inspectEnvelope(raw []byte) envelopeMeta {
	var msg struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params struct {
			ProtocolVersion string         `json:"protocolVersion"`
			Meta            map[string]any `json:"_meta"`
		} `json:"params"`
	}
	if err := json.Unmarshal(raw, &msg); err != nil {
		return envelopeMeta{}
	}
	id := bytes.TrimSpace(msg.ID)
	hasID := len(id) > 0 && !bytes.Equal(id, []byte("null"))
	metaProto, _ := msg.Params.Meta["io.modelcontextprotocol/protocolVersion"].(string)
	return envelopeMeta{
		id:                  id,
		hasID:               hasID,
		method:              msg.Method,
		protocolVersion:     strings.TrimSpace(msg.Params.ProtocolVersion),
		metaProtocolVersion: strings.TrimSpace(metaProto),
	}
}

func (p *proxy) getCreds() (Credentials, error) {
	p.mu.Lock()
	c := p.creds
	res := p.res
	p.mu.Unlock()
	if (c.ServerURL == "" || c.APIKey == "") && res != nil {
		nc, err := res()
		if err != nil {
			return c, err
		}
		p.mu.Lock()
		p.creds = nc
		c = nc
		p.mu.Unlock()
	}
	return c, nil
}

func (p *proxy) endpoint(serverURL string) string {
	u := strings.TrimRight(strings.TrimSpace(serverURL), "/")
	if strings.HasSuffix(u, "/mcp") {
		return u
	}
	return u + "/mcp"
}

func (p *proxy) handle(ctx context.Context, raw []byte, meta envelopeMeta) {
	creds, err := p.getCreds()
	if err != nil {
		p.logf("config error: %v", err)
		if meta.hasID {
			p.writeRPCError(meta.id, -32000, fmt.Sprintf("quipu client configuration error: %v", err))
		}
		return
	}
	if strings.TrimSpace(creds.ServerURL) == "" {
		msg := "no Quipu server URL configured; run `quipu init` or `quipu login <server-url>`"
		p.logf("%s", msg)
		if meta.hasID {
			p.writeRPCError(meta.id, -32000, msg)
		}
		return
	}
	if meta.method == "initialize" && meta.protocolVersion != "" {
		p.mu.Lock()
		p.protoVer = meta.protocolVersion
		p.mu.Unlock()
	}

	p.mu.Lock()
	protoVer := p.protoVer
	sessionID := p.sessionID
	p.mu.Unlock()
	if meta.metaProtocolVersion != "" {
		protoVer = meta.metaProtocolVersion
	}

	ep := p.endpoint(creds.ServerURL)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ep, bytes.NewReader(raw))
	if err != nil {
		p.logf("request error: %v", err)
		if meta.hasID {
			p.writeRPCError(meta.id, -32000, fmt.Sprintf("invalid request: %v", err))
		}
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("User-Agent", p.ua)
	if creds.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+creds.APIKey)
	}
	if protoVer != "" {
		req.Header.Set("MCP-Protocol-Version", protoVer)
	}
	if sessionID != "" {
		req.Header.Set("Mcp-Session-Id", sessionID)
	}

	resp, err := p.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		msg := fmt.Sprintf("quipu server unreachable at %s (start it with `quipu service install` or `quipu serve`): %v", creds.ServerURL, err)
		p.logf("%s", msg)
		if meta.hasID {
			p.writeRPCError(meta.id, -32000, msg)
		}
		return
	}
	defer resp.Body.Close()

	if sid := strings.TrimSpace(resp.Header.Get("Mcp-Session-Id")); sid != "" {
		p.mu.Lock()
		p.sessionID = sid
		p.mu.Unlock()
	}

	if resp.StatusCode == http.StatusAccepted || resp.StatusCode == http.StatusNoContent {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64*1024))
		return
	}

	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
		detail := extractHTTPError(body)
		var msg string
		switch resp.StatusCode {
		case http.StatusUnauthorized:
			if creds.APIKey == "" {
				msg = "quipu authentication failed (401 Unauthorized): no API key in client.toml; run `quipu install` or `quipu login`"
			} else if creds.Profile != "" {
				msg = fmt.Sprintf("quipu authentication failed (401 Unauthorized) for profile %q: run `quipu login %s --profile %s` again", creds.Profile, creds.ServerURL, creds.Profile)
			} else {
				msg = "quipu authentication failed (401 Unauthorized): check ~/.quipu/client.toml or run `quipu doctor`"
			}
			if detail != "" {
				msg += " (" + detail + ")"
			}
		default:
			msg = fmt.Sprintf("quipu server returned %s", resp.Status)
			if detail != "" {
				msg += ": " + detail
			}
		}
		p.logf("%s", msg)
		if meta.hasID {
			p.writeRPCError(meta.id, -32000, msg)
		}
		return
	}

	if strings.HasPrefix(ct, "text/event-stream") {
		p.forwardSSE(resp.Body, meta.method == "initialize")
		return
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxMessageSize))
	if err != nil {
		p.logf("read response: %v", err)
		if meta.hasID {
			p.writeRPCError(meta.id, -32000, fmt.Sprintf("read server response: %v", err))
		}
		return
	}
	p.emitJSON(body, meta.method == "initialize")
}

func (p *proxy) forwardSSE(r io.Reader, isInit bool) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), maxMessageSize)
	var dataLines []string
	flush := func() {
		if len(dataLines) == 0 {
			return
		}
		payload := strings.Join(dataLines, "\n")
		dataLines = dataLines[:0]
		p.emitJSON([]byte(payload), isInit)
	}
	for sc.Scan() {
		line := strings.TrimSuffix(sc.Text(), "\r")
		if line == "" {
			flush()
			continue
		}
		if strings.HasPrefix(line, "data:") {
			v := strings.TrimPrefix(line, "data:")
			v = strings.TrimPrefix(v, " ")
			dataLines = append(dataLines, v)
		}
	}
	flush()
	if err := sc.Err(); err != nil {
		p.logf("sse read error: %v", err)
	}
}

func (p *proxy) emitJSON(raw []byte, isInit bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return
	}
	if isInit {
		var resp struct {
			Result struct {
				ProtocolVersion string `json:"protocolVersion"`
			} `json:"result"`
		}
		if json.Unmarshal(trimmed, &resp) == nil && resp.Result.ProtocolVersion != "" {
			p.mu.Lock()
			p.protoVer = resp.Result.ProtocolVersion
			p.mu.Unlock()
		}
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, trimmed); err == nil {
		trimmed = compact.Bytes()
	}
	p.stdoutMu.Lock()
	defer p.stdoutMu.Unlock()
	_, _ = p.stdout.Write(trimmed)
	_, _ = p.stdout.Write([]byte("\n"))
}

func (p *proxy) writeRPCError(id json.RawMessage, code int, message string) {
	type rpcErr struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
	type rpcResp struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Error   rpcErr          `json:"error"`
	}
	b, err := json.Marshal(rpcResp{
		JSONRPC: "2.0",
		ID:      id,
		Error:   rpcErr{Code: code, Message: message},
	})
	if err != nil {
		return
	}
	p.stdoutMu.Lock()
	defer p.stdoutMu.Unlock()
	_, _ = p.stdout.Write(b)
	_, _ = p.stdout.Write([]byte("\n"))
}

func (p *proxy) logf(format string, args ...any) {
	p.stderrMu.Lock()
	defer p.stderrMu.Unlock()
	fmt.Fprintf(p.stderr, "quipu mcp stdio: "+format+"\n", args...)
}

func extractHTTPError(body []byte) string {
	var e struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &e) == nil && strings.TrimSpace(e.Error.Message) != "" {
		return domain.TruncateRunes(strings.TrimSpace(e.Error.Message), 300)
	}
	s := strings.TrimSpace(string(body))
	if s == "" {
		return ""
	}
	return domain.TruncateRunes(s, 300)
}

// readLine reads a single '\n'-terminated line up to limit bytes.
func readLine(r *bufio.Reader, limit int) ([]byte, error) {
	var buf []byte
	for {
		chunk, err := r.ReadSlice('\n')
		if len(buf)+len(chunk) > limit {
			return nil, fmt.Errorf("mcpproxy: incoming JSON-RPC line exceeds %d bytes", limit)
		}
		buf = append(buf, chunk...)
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return buf, err
	}
}
