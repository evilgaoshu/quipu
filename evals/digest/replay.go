// Package digestreplay replays internal/digest over the reviews of a copy of
// a Quipu database and reports aggregate numbers only: no memory text, ids or
// project names. See README.md for what it cannot measure.
package digestreplay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/evilgaoshu/quipu/internal/digest"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/extract"
)

// Options configure a replay.
type Options struct {
	DBPath     string
	ExpireDays int // 0 = never
	Thresholds digest.Thresholds
	// At is the daily run time, as an offset from 00:00 UTC.
	At time.Duration
	// Since is when the digest is turned on; zero means before the first review.
	Since time.Time
	// AssumeSignals guesses the structured signals of reviews written
	// without them, from their reason text.
	AssumeSignals bool
	// KeywordOnly ignores stored vectors.
	KeywordOnly bool
}

// Count is the number of items with one action and rule.
type Count struct {
	Action digest.Action `json:"action"`
	Rule   digest.Rule   `json:"rule"`
	Held   digest.Rule   `json:"held,omitempty"` // expired items
	Count  int           `json:"count"`
}

// Day is the state after one daily run.
type Day struct {
	Day           int `json:"day"`
	New           int `json:"new"`
	WithExpiry    int `json:"pending_with_expiry"`
	WithoutExpiry int `json:"pending_without_expiry"`
}

// Agreement compares the first verdict with decisions people made.
type Agreement struct {
	Compared       int `json:"compared"`
	AcceptApproved int `json:"accept_approved"`
	AcceptRejected int `json:"accept_rejected"`
	RejectApproved int `json:"reject_approved"`
	RejectRejected int `json:"reject_rejected"`
	PersonApproved int `json:"person_approved"`
	PersonRejected int `json:"person_rejected"`
	// AgreementShare is agreement among the automatic verdicts.
	AgreementShare float64 `json:"agreement_share"`
	// ApprovedAfterExpiry were approved by a person after the digest had
	// expired them.
	ApprovedAfterExpiry int `json:"approved_after_expiry"`
}

// Report is the result of a replay.
type Report struct {
	Reviews       int               `json:"reviews"`
	ByOp          map[string]int    `json:"by_op"`
	Days          int               `json:"days"`
	ExpireDays    int               `json:"expire_days"`
	Thresholds    digest.Thresholds `json:"vector_thresholds"`
	AssumeSignals bool              `json:"assumed_signals"`
	KeywordOnly   bool              `json:"keyword_only"`
	// Signalled counts reviews that carried structured signals as stored.
	Signalled int `json:"signalled_reviews"`

	// FirstRun is each item's verdict at the first run after it was created.
	FirstRun  []Count `json:"first_run"`
	AutoCount int     `json:"first_run_automatic"`
	AutoShare float64 `json:"first_run_automatic_share"`
	// LaterRuns are items held at first and closed by a later run.
	LaterRuns []Count `json:"later_runs"`
	// Similarity counts the adds that reached the similarity rules.
	Similarity map[digest.Mode]int `json:"similarity_mode"`

	Held             int `json:"held_for_person"`
	HeldOldEnough    int `json:"held_old_enough_to_expire"`
	HeldExpired      int `json:"held_expired"`
	DecidedBeforeRun int `json:"decided_by_person_before_first_run"`
	// ExpiredShare is expired items among held ones; OfOldEnough among those
	// old enough to have expired within the data.
	ExpiredShare            float64 `json:"expired_share"`
	ExpiredShareOfOldEnough float64 `json:"expired_share_of_old_enough"`

	Agreement Agreement `json:"agreement"`
	Queue     []Day     `json:"queue"`
}

const day = 24 * time.Hour

// Run replays the database at o.DBPath, which it only reads.
func Run(ctx context.Context, o Options) (*Report, error) {
	if o.At < 0 || o.At >= day {
		return nil, errors.New("run time must be within a day")
	}
	if o.ExpireDays < 0 {
		return nil, errors.New("expire days must not be negative")
	}
	d, err := load(ctx, o)
	if err != nil {
		return nil, err
	}
	rep := &Report{
		Reviews: len(d.reviews), ByOp: map[string]int{}, ExpireDays: o.ExpireDays, Thresholds: o.Thresholds,
		AssumeSignals: o.AssumeSignals, KeywordOnly: o.KeywordOnly, Signalled: d.signalled,
		Similarity: map[digest.Mode]int{}, FirstRun: []Count{}, LaterRuns: []Count{}, Queue: []Day{},
	}
	if len(d.reviews) == 0 {
		return rep, nil
	}
	for _, r := range d.reviews {
		rep.ByOp[r.Op]++
		if r.person() && !d.nextRun(r.CreatedAt).Before(*r.DecidedAt) {
			rep.DecidedBeforeRun++
		}
	}
	if o.Since.IsZero() {
		o.Since = d.reviews[0].CreatedAt
	}

	with, err := d.simulate(ctx, o, o.ExpireDays)
	if err != nil {
		return nil, err
	}
	without, err := d.simulate(ctx, o, 0)
	if err != nil {
		return nil, err
	}

	rep.Days = len(with.queue)
	for i, q := range with.queue {
		rep.Queue = append(rep.Queue, Day{Day: i + 1, New: q.added, WithExpiry: q.pending, WithoutExpiry: without.queue[i].pending})
	}
	first, later := map[Count]int{}, map[Count]int{}
	lastRun := d.nextRun(d.end)
	a := &rep.Agreement
	for i, r := range d.reviews {
		v := with.first[i]
		first[Count{Action: v.Action, Rule: v.Rule, Held: v.Details.Held}]++
		if v.Details.Mode != "" {
			rep.Similarity[v.Details.Mode]++
		}
		if v.Action != digest.Person {
			rep.AutoCount++
		}
		l, closed := with.later[i]
		if closed {
			later[Count{Action: l.Action, Rule: l.Rule, Held: l.Details.Held}]++
		}
		// Expiry takes days, so never happens at the first run.
		expired := closed && l.Rule == digest.RuleExpired
		if v.Action == digest.Person {
			rep.Held++
			if o.ExpireDays > 0 && lastRun.Sub(r.CreatedAt) > time.Duration(o.ExpireDays)*day {
				rep.HeldOldEnough++
			}
			if expired {
				rep.HeldExpired++
			}
		}
		if !r.person() {
			continue
		}
		approved := r.Status == domain.ReviewApproved
		if expired && approved {
			a.ApprovedAfterExpiry++
		}
		a.Compared++
		switch v.Action {
		case digest.Accept:
			add(approved, &a.AcceptApproved, &a.AcceptRejected)
		case digest.Reject, digest.Supersede:
			add(approved, &a.RejectApproved, &a.RejectRejected)
		default:
			add(approved, &a.PersonApproved, &a.PersonRejected)
		}
	}
	rep.FirstRun, rep.LaterRuns = counts(first), counts(later)
	rep.AutoShare = share(rep.AutoCount, rep.Reviews)
	rep.ExpiredShare = share(rep.HeldExpired, rep.Held)
	rep.ExpiredShareOfOldEnough = share(rep.HeldExpired, rep.HeldOldEnough)
	a.AgreementShare = share(a.AcceptApproved+a.RejectRejected,
		a.AcceptApproved+a.AcceptRejected+a.RejectApproved+a.RejectRejected)
	return rep, nil
}

func add(approved bool, yes, no *int) {
	if approved {
		*yes++
	} else {
		*no++
	}
}

func share(n, total int) float64 {
	if total == 0 {
		return 0
	}
	return math.Round(float64(n)/float64(total)*1000) / 1000
}

func counts(m map[Count]int) []Count {
	out := []Count{}
	for c, n := range m {
		c.Count = n
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b Count) int {
		return strings.Compare(string(a.Action)+"/"+string(a.Rule)+"/"+string(a.Held),
			string(b.Action)+"/"+string(b.Rule)+"/"+string(b.Held))
	})
	return out
}

// person reports whether a person approved or rejected the review.
func (r *review) person() bool {
	return r.DecidedBy != "" && r.DecidedAt != nil &&
		(r.Status == domain.ReviewApproved || r.Status == domain.ReviewRejected)
}

// nextRun is the first daily run at or after t.
func (d *data) nextRun(t time.Time) time.Time {
	run := t.UTC().Truncate(day).Add(d.at)
	if run.Before(t) {
		run = run.Add(day)
	}
	return run
}

type queueDay struct{ added, pending int }

type simulation struct {
	first []digest.Decision       // by review index
	later map[int]digest.Decision // held items closed by a later run
	queue []queueDay
}

// state is what earlier simulated runs changed.
type state struct{ accepted, rejected map[string]bool }

// simulate runs the daily job from the first review to the end of the data.
// Every run looks at all items still waiting. A decision a person really made
// takes the item out of the queue at the time they made it.
func (d *data) simulate(ctx context.Context, o Options, expireDays int) (*simulation, error) {
	sim := &simulation{first: make([]digest.Decision, len(d.reviews)), later: map[int]digest.Decision{}}
	st := state{accepted: map[string]bool{}, rejected: map[string]bool{}}
	var waiting []int
	next := 0
	for run := d.nextRun(d.reviews[0].CreatedAt); !run.After(d.nextRun(d.end)); run = run.Add(day) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		batch := map[string][]*domain.Memory{} // by project
		added := 0
		for next < len(d.reviews) && !d.reviews[next].CreatedAt.After(run) {
			waiting = append(waiting, next)
			next++
			added++
		}
		kept := waiting[:0]
		for _, i := range waiting {
			r := d.reviews[i]
			isNew := i >= next-added
			decided := r.DecidedAt != nil && !r.DecidedAt.After(run)
			if decided && !isNew {
				continue // a person got there between runs
			}
			// The state just before a person's decision, so that the verdict
			// does not see its effect.
			asOf, before := run, false
			if decided {
				asOf, before = *r.DecidedAt, true
			}
			dec, m := d.decide(o, expireDays, r, run, asOf, before, st, batch[r.ProjectID])
			if isNew {
				sim.first[i] = dec
			}
			if decided {
				continue // judged for the statistics only
			}
			if dec.Action == digest.Person {
				kept = append(kept, i)
				continue
			}
			if !isNew {
				sim.later[i] = dec
			}
			switch {
			case dec.Action == digest.Accept:
				st.accepted[r.MemoryID] = true
				batch[r.ProjectID] = append(batch[r.ProjectID], m)
			case dec.Action == digest.Reject && r.Op == "add":
				st.rejected[r.MemoryID] = true
			}
		}
		waiting = kept
		sim.queue = append(sim.queue, queueDay{added: added, pending: len(waiting)})
	}
	return sim, nil
}

// decide builds the input of one item as of a moment and runs the rules. It
// also returns the memory under review.
func (d *data) decide(o Options, expireDays int, r *review, now, asOf time.Time, before bool,
	st state, batch []*domain.Memory) (digest.Decision, *domain.Memory) {
	in := digest.Input{
		Review: r.Review, Thresholds: o.Thresholds, Now: now, ExpireDays: expireDays, Since: o.Since,
	}
	in.Review.Status, in.Review.DecidedAt, in.Review.DecidedBy = domain.ReviewPending, nil, ""
	m := d.memoryAt(r.MemoryID, asOf, before)
	if m != nil && st.accepted[m.ID] {
		c := *m
		c.Status = domain.StatusActive
		m = &c
	}
	if m != nil && st.rejected[m.ID] {
		c := *m
		c.Status = domain.StatusDeleted
		m = &c
	}
	in.Memory = m
	// Without similarity results first: if the verdict does not depend on
	// them, the neighbours need not be compared.
	if dec := digest.Decide(in); dec.Rule != digest.RuleSimilarityUnknown && dec.Details.Held != digest.RuleSimilarityUnknown {
		return dec, m
	}

	inBatch := map[string]bool{}
	terms := d.terms(m.Content)
	for _, b := range batch {
		inBatch[b.ID] = true
		in.Batch = append(in.Batch, d.neighbor(m, b, extract.Jaccard(terms, d.terms(b.Content))))
	}
	var active []*domain.Memory
	for _, id := range d.byProject[m.ProjectID] {
		if id == m.ID || inBatch[id] || st.rejected[id] {
			continue
		}
		n := d.memoryAt(id, asOf, before)
		if n == nil || n.ProjectID != m.ProjectID || n.ExpiresAt != nil && !n.ExpiresAt.After(now) {
			continue
		}
		if n.Status != domain.StatusActive && !st.accepted[id] {
			continue
		}
		active = append(active, n)
	}
	in.Similar.Mode = digest.ModeKeyword
	vec := d.vector(m)
	if vec != nil && !o.KeywordOnly {
		in.Similar.Mode = digest.ModeVector
	}
	for _, n := range active {
		if in.Similar.Mode == digest.ModeVector {
			other := d.vector(n)
			if other == nil {
				// No vector to compare with: by term overlap, like the
				// not yet indexed memories of a batch.
				in.Batch = append(in.Batch, d.neighbor(m, n, extract.Jaccard(terms, d.terms(n.Content))))
				continue
			}
			in.Similar.Neighbors = append(in.Similar.Neighbors, d.neighbor(m, n, dot(vec, other)))
		} else {
			in.Similar.Neighbors = append(in.Similar.Neighbors, d.neighbor(m, n, extract.Jaccard(terms, d.terms(n.Content))))
		}
	}
	return digest.Decide(in), m
}

func (d *data) neighbor(m, n *domain.Memory, score float64) digest.Neighbor {
	nb := digest.Neighbor{MemoryID: n.ID, Status: domain.StatusActive, ContentHash: n.ContentHash, Score: score}
	// Only compared where it can matter: it is the expensive part.
	if score >= min(digest.KeywordDuplicate, d.dedupe) {
		nb.SameMaterial = !extract.MaterialChange(n.Content, m.Content)
	}
	return nb
}

func (d *data) terms(content string) map[string]bool {
	t, ok := d.termCache[content]
	if !ok {
		t = extract.TermSet(content)
		d.termCache[content] = t
	}
	return t
}

// assumeSignals adds the signals a review would have carried, as far as its
// reason text shows them. Imported memories stay without.
func assumeSignals(proposed json.RawMessage, reason string) json.RawMessage {
	var m map[string]any
	if json.Unmarshal(proposed, &m) != nil || m == nil || reason == "imported pending memory" {
		return proposed
	}
	if _, ok := m["signals"]; ok {
		return proposed
	}
	m["signals"] = 1
	if strings.Contains(reason, "suggested pinned") {
		m["suggested_pinned"] = true
	}
	if strings.Contains(reason, "conflicts with ") {
		m["conflict"] = []string{"assumed"}
	}
	b, err := json.Marshal(m)
	if err != nil {
		return proposed
	}
	return b
}

// WriteText writes the short human-readable form.
func (r *Report) WriteText(w io.Writer) {
	fmt.Fprintf(w, "reviews: %d over %d daily runs; with stored signals: %d\n", r.Reviews, r.Days, r.Signalled)
	if r.AssumeSignals {
		fmt.Fprintln(w, "signals were GUESSED from reason text where missing")
	}
	fmt.Fprintf(w, "handled automatically at first run: %d (%.1f%%)\n", r.AutoCount, 100*r.AutoShare)
	for _, c := range r.FirstRun {
		fmt.Fprintf(w, "  %-9s %-20s %d\n", c.Action, c.Rule, c.Count)
	}
	if len(r.LaterRuns) > 0 {
		fmt.Fprintln(w, "closed by a later run:")
		for _, c := range r.LaterRuns {
			fmt.Fprintf(w, "  %-9s %-20s %d %s\n", c.Action, c.Rule, c.Count, c.Held)
		}
	}
	fmt.Fprintf(w, "held for a person: %d; expired: %d (%.1f%%; %.1f%% of the %d old enough)\n",
		r.Held, r.HeldExpired, 100*r.ExpiredShare, 100*r.ExpiredShareOfOldEnough, r.HeldOldEnough)
	if n := len(r.Queue); n > 0 {
		fmt.Fprintf(w, "queue after the last run: %d with expiry, %d without\n",
			r.Queue[n-1].WithExpiry, r.Queue[n-1].WithoutExpiry)
	}
	a := r.Agreement
	fmt.Fprintf(w, "compared with %d decisions by people: agreement %.1f%% of automatic verdicts "+
		"(accept %d approved/%d rejected, reject %d approved/%d rejected, person %d/%d)\n",
		a.Compared, 100*a.AgreementShare, a.AcceptApproved, a.AcceptRejected, a.RejectApproved, a.RejectRejected,
		a.PersonApproved, a.PersonRejected)
	fmt.Fprintln(w, "not measured: quality of what is accepted or rejected (needs a judged run); historical state is approximate")
}
