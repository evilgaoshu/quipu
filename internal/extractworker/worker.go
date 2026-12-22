package extractworker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/evilgaoshu/quipu/internal/buildinfo"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/extract"
	"github.com/evilgaoshu/quipu/internal/harness"
	"github.com/evilgaoshu/quipu/internal/hook"
	"github.com/evilgaoshu/quipu/internal/store"
)

// Default worker limits.
const (
	DefaultMaxChunks    = 10
	DefaultChunkTimeout = 3 * time.Minute
	defaultHTTPTimeout  = 30 * time.Second
	// submitMargin is kept free at the end of a lease to submit the results.
	submitMargin = 30 * time.Second
	// minSummaryTime is the least time worth starting the summary call with.
	minSummaryTime = 20 * time.Second
)

// Options configure Run.
type Options struct {
	Home       string
	ServerURL  string
	APIKey     string
	Harness    harness.Name
	Model      string
	SessionID  string
	Bin        string
	Once       bool
	MaxChunks  int
	Timeout    time.Duration
	HTTPClient *http.Client
	Runner     Runner
	Getenv     func(string) string
}

// ChunkReport records the outcome of one claimed chunk.
type ChunkReport struct {
	LeaseID   string `json:"lease_id"`
	SessionID string `json:"session_id"`
	FromSeq   int64  `json:"from_seq"`
	ToSeq     int64  `json:"to_seq"`
	Status    string `json:"status"`
	Model     string `json:"model,omitempty"`
	Proposed  int    `json:"proposed"`
	Advanced  bool   `json:"advanced"`
	Error     string `json:"error,omitempty"`
}

// Summary is returned by Run.
type Summary struct {
	Claimed int           `json:"claimed"`
	OK      int           `json:"ok"`
	Failed  int           `json:"failed"`
	Chunks  []ChunkReport `json:"chunks"`
}

type claimResponse struct {
	Work *extract.ClaimResult `json:"work"`
}

type submitResponse struct {
	Run      *store.ExtractionRun `json:"run"`
	Advanced bool                 `json:"advanced"`
}

// Run claims pending extraction chunks from the server, executes each with the
// local harness CLI, and submits the raw output back to the server.
func Run(ctx context.Context, o Options) (*Summary, error) {
	if o.Getenv == nil {
		o.Getenv = os.Getenv
	}
	home := hook.ResolveHome(o.Home, o.Getenv)

	h := o.Harness
	if h == "" {
		if raw := strings.TrimSpace(o.Getenv(hook.EnvExtractHarness)); raw != "" {
			parsed, err := harness.Parse(raw)
			if err != nil {
				return nil, err
			}
			h = parsed
		}
	}
	st, err := hook.LoadSettingsFor(home, o.Getenv, h)
	if err != nil {
		return nil, err
	}
	if h == "" && st.ExtractHarness != "" {
		parsed, err := harness.Parse(st.ExtractHarness)
		if err != nil {
			return nil, err
		}
		h = parsed
		// Reload settings so per-harness key is selected.
		if st2, err := hook.LoadSettingsFor(home, o.Getenv, h); err == nil {
			st = st2
		}
	}
	if h == "" {
		h = defaultLocalHarness()
	}

	serverURL := strings.TrimRight(strings.TrimSpace(o.ServerURL), "/")
	if serverURL == "" {
		serverURL = st.URL
	}
	apiKey := strings.TrimSpace(o.APIKey)
	if apiKey == "" {
		apiKey = st.Key
	}
	if apiKey == "" {
		return nil, errors.New("no API key: set QUIPU_API_KEY or api_key in " + filepath.Join(home, hook.ClientFile))
	}

	model := strings.TrimSpace(o.Model)
	if model == "" {
		model = st.ExtractModel
	}
	if model == "" && h == harness.ClaudeCode {
		model = DefaultClaudeModel
	}

	runner := o.Runner
	if runner == nil {
		bin := strings.TrimSpace(o.Bin)
		if bin == "" {
			bin = strings.TrimSpace(o.Getenv("QUIPU_EXTRACT_BIN"))
		}
		runner, err = NewRunner(h, bin)
		if err != nil {
			return nil, err
		}
	}

	client := o.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: defaultHTTPTimeout}
	}
	chunkTimeout := o.Timeout
	if chunkTimeout <= 0 {
		chunkTimeout = DefaultChunkTimeout
	}
	maxChunks := o.MaxChunks
	if o.Once {
		maxChunks = 1
	} else if maxChunks <= 0 {
		maxChunks = DefaultMaxChunks
	}

	summary := &Summary{Chunks: []ChunkReport{}}
	sessionID := strings.TrimSpace(o.SessionID)

	for i := 0; i < maxChunks; i++ {
		if ctx.Err() != nil {
			break
		}
		work, err := claim(ctx, client, serverURL, apiKey, extract.ClaimInput{
			SessionID: sessionID,
			Harness:   string(h),
		})
		if err != nil {
			return summary, err
		}
		if work == nil {
			break
		}
		summary.Claimed++

		leaseEnd := work.ExpiresAt
		if !leaseEnd.After(time.Now()) { // the clocks disagree
			leaseEnd = time.Now().Add(extract.DefaultClientLease)
		}
		runCtx, cancel := context.WithTimeout(ctx, chunkTimeout)
		res, runErr := runner.Run(runCtx, RunRequest{
			SystemPrompt: work.SystemPrompt,
			UserPrompt:   work.UserPrompt,
			Model:        model,
		})
		cancel()

		sub := extract.SubmitInput{
			LeaseToken: work.LeaseToken,
			Harness:    string(runner.Harness()),
			Model:      model,
		}
		if runErr != nil {
			sub.Error = runErr.Error()
		} else {
			sub.RawOutput = res.RawOutput
			if res.Model != "" {
				sub.Model = res.Model
			}
			sub.InputTokens = res.InputTokens
			sub.OutputTokens = res.OutputTokens
			sub.DurationMS = res.DurationMS
			addSummary(ctx, runner, work, model, min(chunkTimeout, time.Until(leaseEnd)-submitMargin), &sub)
		}

		sres, subErr := submit(ctx, client, serverURL, apiKey, work.LeaseID, sub)
		if subErr != nil {
			summary.Failed++
			summary.Chunks = append(summary.Chunks, ChunkReport{
				LeaseID:   work.LeaseID,
				SessionID: work.SessionID,
				FromSeq:   work.FromSeq,
				ToSeq:     work.ToSeq,
				Status:    extract.RunFailed,
				Error:     subErr.Error(),
			})
			return summary, subErr
		}
		cr := ChunkReport{
			LeaseID:   work.LeaseID,
			SessionID: work.SessionID,
			FromSeq:   work.FromSeq,
			ToSeq:     work.ToSeq,
			Advanced:  sres.Advanced,
		}
		if sres.Run != nil {
			cr.Status = sres.Run.Status
			cr.Model = sres.Run.Model
			cr.Proposed = sres.Run.Proposed
			cr.Error = sres.Run.Error
		}
		if cr.Status == extract.RunOK || cr.Status == extract.RunSkipped {
			summary.OK++
		} else {
			summary.Failed++
		}
		summary.Chunks = append(summary.Chunks, cr)

		// Stop targeting a specific session once it has no more chunks or failed.
		if sessionID != "" && (!work.MoreChunks || !sres.Advanced) {
			break
		}
	}
	return summary, nil
}

// addSummary makes the separate summary call the server asked for. Its failure
// is reported next to the memories, which are submitted either way.
func addSummary(ctx context.Context, runner Runner, work *extract.ClaimResult, model string, timeout time.Duration, sub *extract.SubmitInput) {
	if work.SummaryUserPrompt == "" {
		return
	}
	if timeout < minSummaryTime {
		sub.SummaryError = "no time left in the lease"
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	res, err := runner.Run(ctx, RunRequest{SystemPrompt: work.SummarySystemPrompt, UserPrompt: work.SummaryUserPrompt, Model: model})
	if err != nil {
		sub.SummaryError = err.Error()
		return
	}
	sub.SummaryOutput = res.RawOutput
	sub.InputTokens += res.InputTokens
	sub.OutputTokens += res.OutputTokens
	sub.DurationMS += res.DurationMS
}

func claim(ctx context.Context, client *http.Client, baseURL, apiKey string, in extract.ClaimInput) (*extract.ClaimResult, error) {
	var out claimResponse
	if err := doJSON(ctx, client, http.MethodPost, baseURL+"/v1/extract/claim", apiKey, in, &out); err != nil {
		return nil, err
	}
	return out.Work, nil
}

func submit(ctx context.Context, client *http.Client, baseURL, apiKey, leaseID string, in extract.SubmitInput) (*submitResponse, error) {
	var out submitResponse
	if err := doJSON(ctx, client, http.MethodPost, baseURL+"/v1/extract/leases/"+leaseID+"/submit", apiKey, in, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func doJSON(ctx context.Context, client *http.Client, method, url, apiKey string, reqBody, respOut any) error {
	b, err := json.Marshal(reqBody)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("User-Agent", "quipu-extract-worker/"+buildinfo.Get().Version)
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error struct {
				Code, Message string
			} `json:"error"`
		}
		_ = json.Unmarshal(data, &e)
		msg := e.Error.Message
		if msg == "" {
			msg = strings.TrimSpace(string(data))
		}
		return fmt.Errorf("server returned %s: %s", resp.Status, domain.TruncateRunes(msg, 300))
	}
	return json.Unmarshal(data, respOut)
}

var workerLookPath = exec.LookPath

func defaultLocalHarness() harness.Name {
	if _, err := workerLookPath("claude"); err == nil {
		return harness.ClaudeCode
	}
	if _, err := workerLookPath("codex"); err == nil {
		return harness.Codex
	}
	return harness.ClaudeCode
}
