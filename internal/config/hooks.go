package config

import (
	"errors"
	"fmt"
	"time"
)

// Retention modes of [capture] retain.
const (
	RetainDays = "days" // keep raw session fragments for retain_days
	RetainNone = "none" // delete raw fragments as soon as they are extracted
)

// Extractor modes of [capture] extractor (Experimental, may change in 1.x).
const (
	ExtractorServer = "server" // extract using the platform LLM configured on the server
	ExtractorClient = "client" // extract using the local harness CLI via client worker
	ExtractorAuto   = "auto"   // use server when a platform LLM is configured, otherwise client
)

// Tool capture modes of [capture] tools.
const (
	CaptureToolsTruncated = "truncated" // keep truncated tool calls and results (default)
	CaptureToolsEssential = "essential" // keep calls and failed results; drop successful results
	CaptureToolsNone      = "none"      // do not record tool messages
)

// CaptureConfig controls session capture and automatic extraction
// (internal/capture, internal/extract).
type CaptureConfig struct {
	// Retain is "days" (keep raw session fragments and session excerpts for
	// RetainDays) or "none" (delete raw fragments right after extraction and
	// do not keep verbatim session excerpts, leaving only the provenance
	// reference).
	Retain string `toml:"retain" env:"QUIPU_CAPTURE_RETAIN"`
	// RetainDays is how long raw (redacted) session fragments are kept.
	RetainDays int `toml:"retain_days" env:"QUIPU_CAPTURE_RETAIN_DAYS"`
	// Tools controls how tool messages are recorded: "truncated" (default),
	// "essential" (keep calls and failed/unknown results, drop successful
	// results), or "none" (drop all tool messages). Experimental (may change
	// in 1.x).
	Tools string `toml:"tools" env:"QUIPU_CAPTURE_TOOLS"`
	// Summaries keeps a rolling summary of each session, updated by a second
	// LLM call per extracted chunk. Off by default until its quality
	// evaluation passes. Experimental (may change in 1.x).
	Summaries bool `toml:"summaries" env:"QUIPU_CAPTURE_SUMMARIES"`
	// Extractor selects where extraction LLM calls run: "server" (default),
	// "auto" (server if a platform LLM is configured, otherwise client), or
	// "client" (always local harness worker). Experimental (may change in 1.x).
	Extractor string `toml:"extractor" env:"QUIPU_CAPTURE_EXTRACTOR"`
	// ClientLease is how long a client extraction lease stays valid before
	// another worker may reclaim the chunk. Experimental (may change in 1.x).
	ClientLease Duration `toml:"client_lease" env:"QUIPU_CAPTURE_CLIENT_LEASE"`
	// ExtractTokens triggers extraction at a turn end once this many
	// unextracted tokens have accumulated (PreCompact and SessionEnd always
	// trigger it).
	ExtractTokens int `toml:"extract_tokens" env:"QUIPU_CAPTURE_EXTRACT_TOKENS"`
	// IdleTimeout closes and extracts sessions that stopped reporting
	// (harnesses without SessionEnd, crashed clients).
	IdleTimeout Duration `toml:"idle_timeout" env:"QUIPU_CAPTURE_IDLE_TIMEOUT"`
	// ChunkTokens is the size of one extraction LLM call's transcript.
	ChunkTokens int `toml:"chunk_tokens" env:"QUIPU_CAPTURE_CHUNK_TOKENS"`
	// ExtractMaxTokens is the LLM output budget per call (thinking models
	// spend part of it on reasoning).
	ExtractMaxTokens int `toml:"extract_max_tokens" env:"QUIPU_CAPTURE_EXTRACT_MAX_TOKENS"`
	// DedupeThreshold is the cosine similarity above which an extracted
	// memory counts as a near-duplicate of an existing one.
	DedupeThreshold float64 `toml:"dedupe_threshold" env:"QUIPU_CAPTURE_DEDUPE_THRESHOLD"`
	// ConflictThreshold is the similarity above which an existing memory is
	// a suspected conflict of an extracted one (both go to review).
	ConflictThreshold float64 `toml:"conflict_threshold" env:"QUIPU_CAPTURE_CONFLICT_THRESHOLD"`
}

// InjectConfig tunes automatic injection (internal/inject). Per-project
// budgets live in project settings.
type InjectConfig struct {
	// MaxChars hard-caps one injection, in characters, whatever the token
	// budget (Claude Code previews only 2000 characters of anything over
	// 10000; Codex truncates around 2500 tokens).
	MaxChars int `toml:"max_chars" env:"QUIPU_INJECT_MAX_CHARS"`
	// MinScore is the minimum cosine similarity between a prompt and an
	// auto memory for prompt-time injection (hybrid mode).
	MinScore float64 `toml:"min_score" env:"QUIPU_INJECT_MIN_SCORE"`
	// PromptTimeout bounds retrieval for a prompt injection; on timeout the
	// keyword index alone is used.
	PromptTimeout Duration `toml:"prompt_timeout" env:"QUIPU_INJECT_PROMPT_TIMEOUT"`
	// MinPromptChars skips prompt injection for very short prompts ("ok",
	// "yes", "继续").
	MinPromptChars int `toml:"min_prompt_chars" env:"QUIPU_INJECT_MIN_PROMPT_CHARS"`
}

func defaultCapture() CaptureConfig {
	return CaptureConfig{
		Retain:            RetainDays,
		RetainDays:        7,
		Tools:             CaptureToolsTruncated,
		Summaries:         false,
		Extractor:         ExtractorServer,
		ClientLease:       Duration(5 * time.Minute),
		ExtractTokens:     8000,
		IdleTimeout:       Duration(30 * time.Minute),
		ChunkTokens:       12000,
		ExtractMaxTokens:  8192,
		DedupeThreshold:   0.92,
		ConflictThreshold: 0.85,
	}
}

func defaultInject() InjectConfig {
	return InjectConfig{
		MaxChars:       6000,
		MinScore:       0.66,
		PromptTimeout:  Duration(1500 * time.Millisecond),
		MinPromptChars: 4,
	}
}

func (c CaptureConfig) validate() error {
	var errs []error
	switch c.Retain {
	case RetainDays, RetainNone:
	default:
		errs = append(errs, fmt.Errorf("capture.retain %q: want days|none", c.Retain))
	}
	switch c.Tools {
	case "", CaptureToolsTruncated, CaptureToolsEssential, CaptureToolsNone:
	default:
		errs = append(errs, fmt.Errorf("capture.tools %q: want truncated|essential|none", c.Tools))
	}
	switch c.Extractor {
	case "", ExtractorServer, ExtractorAuto, ExtractorClient:
	default:
		errs = append(errs, fmt.Errorf("capture.extractor %q: want server|auto|client", c.Extractor))
	}
	if c.ClientLease.D() < 0 {
		errs = append(errs, errors.New("capture.client_lease must be >= 0"))
	}
	if c.RetainDays < 0 {
		errs = append(errs, errors.New("capture.retain_days must be >= 0"))
	}
	if c.ExtractTokens < 0 || c.ChunkTokens < 0 || c.ExtractMaxTokens < 0 {
		errs = append(errs, errors.New("capture token limits must be >= 0"))
	}
	if c.DedupeThreshold < 0 || c.DedupeThreshold > 1 || c.ConflictThreshold < 0 || c.ConflictThreshold > 1 {
		errs = append(errs, errors.New("capture.dedupe_threshold and conflict_threshold must be between 0 and 1"))
	}
	return errors.Join(errs...)
}

func (c InjectConfig) validate() error {
	if c.MaxChars < 0 || c.MinPromptChars < 0 {
		return errors.New("inject.max_chars and min_prompt_chars must be >= 0")
	}
	if c.MinScore < 0 || c.MinScore > 1 {
		return errors.New("inject.min_score must be between 0 and 1")
	}
	return nil
}
