// Command digest-replay runs the review digest rules over a copy of a Quipu
// database and prints aggregate numbers: JSON on stdout, a summary on stderr.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"time"

	digestreplay "github.com/evilgaoshu/quipu/evals/digest"
	"github.com/evilgaoshu/quipu/internal/digest"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "digest-replay: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	def := digest.DefaultThresholds()
	db := flag.String("db", "", "copy of quipu.db (only read)")
	expire := flag.Int("expire-days", 30, "days an item waits for a person (0 = forever)")
	at := flag.String("at", "03:00", "daily run time, UTC")
	since := flag.String("since", "", "turn the digest on at this RFC3339 time (default: before the first review)")
	dedupe := flag.Float64("dedupe", def.Dedupe, "vector duplicate threshold")
	conflict := flag.Float64("conflict", def.Conflict, "vector conflict threshold")
	assume := flag.Bool("assume-signals", false, "guess signals of reviews written without them (what-if only)")
	keyword := flag.Bool("keyword-only", false, "ignore stored vectors")
	flag.Parse()
	if *db == "" || flag.NArg() > 0 {
		return fmt.Errorf("usage: digest-replay -db <copy of quipu.db> [flags]")
	}
	o := digestreplay.Options{
		DBPath: *db, ExpireDays: *expire, Thresholds: digest.Thresholds{Dedupe: *dedupe, Conflict: *conflict},
		AssumeSignals: *assume, KeywordOnly: *keyword,
	}
	t, err := time.Parse("15:04", *at)
	if err != nil {
		return fmt.Errorf("-at: %w", err)
	}
	o.At = time.Duration(t.Hour())*time.Hour + time.Duration(t.Minute())*time.Minute
	if *since != "" {
		if o.Since, err = time.Parse(time.RFC3339, *since); err != nil {
			return fmt.Errorf("-since: %w", err)
		}
	}
	rep, err := digestreplay.Run(context.Background(), o)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(rep); err != nil {
		return err
	}
	rep.WriteText(os.Stderr)
	return nil
}
