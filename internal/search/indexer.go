package search

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/index"
	"github.com/evilgaoshu/quipu/internal/jobs"
	"github.com/evilgaoshu/quipu/internal/provider"
)

// memRow is the part of a memory the indexer needs.
type memRow struct {
	ID, ProjectID, Content, Hash string
	Status                       domain.MemoryStatus
}

// handleIndex is the batch handler of index_memory jobs.
func (e *Engine) handleIndex(ctx context.Context, js []*jobs.Job) ([]error, error) {
	errs := make([]error, len(js))
	byID := map[string][]int{}
	var ids []string
	for i, j := range js {
		var p indexPayload
		if err := json.Unmarshal(j.Payload, &p); err != nil || p.MemoryID == "" {
			errs[i] = jobs.Permanent(fmt.Errorf("bad index payload %s", j.Payload))
			continue
		}
		if _, seen := byID[p.MemoryID]; !seen {
			ids = append(ids, p.MemoryID)
		}
		byID[p.MemoryID] = append(byID[p.MemoryID], i)
	}
	if len(ids) == 0 {
		return errs, nil
	}
	rows, err := e.loadMemories(ctx, ids)
	if err != nil {
		return nil, err
	}
	var gone []string
	var active []memRow
	for _, id := range ids {
		r, ok := rows[id]
		if !ok || r.Status != domain.StatusActive {
			gone = append(gone, id)
			continue
		}
		active = append(active, r)
	}
	if err := e.idx.Delete(ctx, gone); err != nil {
		return nil, err
	}
	activeIDs := make([]string, len(active))
	for i, r := range active {
		activeIDs[i] = r.ID
	}
	for _, b := range e.writeBindings() {
		// Changes that keep the content (kind, mode, trust, project) only
		// refresh the metadata stored with the vector.
		if err := e.idx.SyncMetadata(ctx, b.space.ID, activeIDs); err != nil {
			return nil, err
		}
		failed, err := e.embedInto(ctx, b, active, false)
		if err != nil {
			return nil, err
		}
		for id, ferr := range failed {
			for _, i := range byID[id] {
				errs[i] = ferr
			}
		}
	}
	return errs, nil
}

// embedInto embeds rows that are missing or stale in b's space (all rows
// when force) and stores them. It returns per-memory permanent failures; a
// retryable provider error aborts with err.
func (e *Engine) embedInto(ctx context.Context, b *binding, rows []memRow, force bool) (failed map[string]error, err error) {
	if len(rows) == 0 {
		return nil, nil
	}
	todo := rows
	if !force {
		ids := make([]string, len(rows))
		for i, r := range rows {
			ids[i] = r.ID
		}
		have, err := e.idx.Hashes(ctx, b.space.ID, ids)
		if err != nil {
			return nil, err
		}
		todo = todo[:0:0]
		for _, r := range rows {
			if have[r.ID] != r.Hash {
				todo = append(todo, r)
			}
		}
	}
	failed = map[string]error{}
	for start := 0; start < len(todo); start += e.opts.EmbedBatch {
		chunk := todo[start:min(start+e.opts.EmbedBatch, len(todo))]
		items, perr, err := e.embedChunk(ctx, b.emb, chunk)
		if err != nil {
			return nil, err
		}
		for id, ferr := range perr {
			failed[id] = ferr
		}
		if _, err := e.idx.Upsert(ctx, b.space.ID, items); err != nil {
			return nil, err
		}
		e.progress.embedded.Add(int64(len(items)))
	}
	return failed, nil
}

// embedChunk embeds one batch. When the provider rejects the batch with a
// non-retryable error (e.g. a content filter on one text), texts are
// embedded one by one so that only the offending memories fail.
func (e *Engine) embedChunk(ctx context.Context, emb provider.Embedder, chunk []memRow) ([]index.Item, map[string]error, error) {
	texts := make([]string, len(chunk))
	for i, r := range chunk {
		texts[i] = r.Content
	}
	vecs, err := emb.Embed(provider.WithPurpose(ctx, provider.PurposeIndex), texts)
	if err == nil {
		items := make([]index.Item, len(chunk))
		for i, r := range chunk {
			items[i] = index.Item{MemoryID: r.ID, ContentHash: r.Hash, Vector: vecs[i]}
		}
		return items, nil, nil
	}
	if provider.IsRetryable(err) || ctx.Err() != nil {
		return nil, nil, err
	}
	if len(chunk) == 1 || provider.KindOf(err) == provider.ErrAuth || provider.KindOf(err) == provider.ErrConfig {
		if len(chunk) == 1 {
			return nil, map[string]error{chunk[0].ID: jobs.Permanent(err)}, nil
		}
		return nil, nil, err
	}
	var items []index.Item
	failed := map[string]error{}
	for _, r := range chunk {
		v, err := emb.Embed(provider.WithPurpose(ctx, provider.PurposeIndex), []string{r.Content})
		switch {
		case err == nil:
			items = append(items, index.Item{MemoryID: r.ID, ContentHash: r.Hash, Vector: v[0]})
		case provider.IsRetryable(err) || ctx.Err() != nil:
			return nil, nil, err
		default:
			e.log.Warn("memory cannot be embedded", "memory", r.ID, "err", err)
			failed[r.ID] = jobs.Permanent(err)
		}
	}
	return items, failed, nil
}

func (e *Engine) loadMemories(ctx context.Context, ids []string) (map[string]memRow, error) {
	out := map[string]memRow{}
	for start := 0; start < len(ids); start += 500 {
		chunk := ids[start:min(start+500, len(ids))]
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		rows, err := e.st.Query(ctx, `SELECT id, project_id, content, content_hash, status FROM memories WHERE id IN (`+
			placeholders(len(chunk))+`)`, args...)
		if err != nil {
			return nil, fmt.Errorf("search: load memories: %w", err)
		}
		for rows.Next() {
			var r memRow
			var status string
			if err := rows.Scan(&r.ID, &r.ProjectID, &r.Content, &r.Hash, &status); err != nil {
				rows.Close()
				return nil, err
			}
			r.Status = domain.MemoryStatus(status)
			out[r.ID] = r
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// progress tracks the running reindex for status reporting.
type progress struct {
	running  atomic.Bool
	total    atomic.Int64
	done     atomic.Int64
	embedded atomic.Int64
}

func (e *Engine) handleReindex(ctx context.Context, j *jobs.Job) error {
	var p reindexPayload
	_ = json.Unmarshal(j.Payload, &p)
	_, err := e.reindexTarget(ctx, p.Force, nil)
	return err
}

// ReindexReport summarises a reindex pass.
type ReindexReport struct {
	Space     index.Space `json:"space"`
	Scanned   int         `json:"scanned"`
	Embedded  int         `json:"embedded"`
	Removed   int         `json:"removed"`
	Failed    int         `json:"failed"`
	Activated bool        `json:"activated"`
	Took      string      `json:"took"`
}

// ErrNoEmbedder is returned by reindexing when no embedding provider is
// configured.
var ErrNoEmbedder = domain.Invalidf("no embedding provider is configured")

// reindexTarget rebuilds the current target space and activates it. If the
// target changes while it runs (settings update), it starts over on the new
// target.
func (e *Engine) reindexTarget(ctx context.Context, force bool, onProgress func(done, total int)) (*ReindexReport, error) {
	for {
		t, _ := e.bindings()
		if t == nil {
			return nil, nil // nothing to build; not an error for queued jobs
		}
		rep, err := e.reindexSpace(ctx, t, force, onProgress)
		if err != nil {
			return nil, err
		}
		if cur, _ := e.bindings(); cur == nil || cur.space.ID == t.space.ID {
			return rep, nil
		}
		e.log.Info("embedding target changed during reindex; starting over")
	}
}

func (e *Engine) reindexSpace(ctx context.Context, b *binding, force bool, onProgress func(done, total int)) (*ReindexReport, error) {
	start := time.Now()
	e.progress.running.Store(true)
	defer e.progress.running.Store(false)
	// Reconcile the space with its storage first (Qdrant: missing
	// collection or points, outdated payloads; vectors left in the other
	// backend are moved instead of re-embedded).
	if _, err := e.idx.EnsureSpace(ctx, b.model()); err != nil {
		return nil, err
	}
	var total int64
	if err := e.st.QueryRow(ctx, `SELECT count(*) FROM memories`).Scan(&total); err != nil {
		return nil, err
	}
	e.progress.total.Store(total)
	e.progress.done.Store(0)
	rep := &ReindexReport{Space: b.space}
	embeddedBefore := e.progress.embedded.Load()

	var after int64
	const page = 256
	for {
		rows, err := e.st.Query(ctx, `SELECT seq, id, project_id, content, content_hash, status FROM memories
			WHERE seq > ? ORDER BY seq LIMIT ?`, after, page)
		if err != nil {
			return nil, fmt.Errorf("search: scan memories: %w", err)
		}
		var active []memRow
		var gone []string
		n := 0
		for rows.Next() {
			var (
				r      memRow
				status string
			)
			if err := rows.Scan(&after, &r.ID, &r.ProjectID, &r.Content, &r.Hash, &status); err != nil {
				rows.Close()
				return nil, err
			}
			n++
			r.Status = domain.MemoryStatus(status)
			if r.Status == domain.StatusActive {
				active = append(active, r)
			} else {
				gone = append(gone, r.ID)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
		if n == 0 {
			break
		}
		rep.Scanned += n
		if len(gone) > 0 {
			// Only memories that still have vectors count as removed.
			have, err := e.idx.Hashes(ctx, b.space.ID, gone)
			if err != nil {
				return nil, err
			}
			if err := e.idx.Delete(ctx, gone); err != nil {
				return nil, err
			}
			rep.Removed += len(have)
		}
		failed, err := e.embedInto(ctx, b, active, force)
		if err != nil {
			return nil, err
		}
		rep.Failed += len(failed)
		e.progress.done.Add(int64(n))
		if onProgress != nil {
			onProgress(int(e.progress.done.Load()), int(total))
		}
	}
	rep.Embedded = int(e.progress.embedded.Load() - embeddedBefore)

	if b.space.Status != index.SpaceActive {
		if err := e.activate(ctx, b); err != nil {
			return nil, err
		}
		rep.Activated = true
	}
	rep.Took = time.Since(start).Round(time.Millisecond).String()
	e.log.Info("reindex complete", "space", b.space.ID, "model", b.model().String(), "scanned", rep.Scanned,
		"embedded", rep.Embedded, "removed", rep.Removed, "failed", rep.Failed, "activated", rep.Activated, "took", rep.Took)
	return rep, nil
}

// activate switches queries to b's space.
func (e *Engine) activate(ctx context.Context, b *binding) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.target == nil || e.target.space.ID != b.space.ID {
		return nil // superseded; the caller starts over
	}
	if err := e.idx.Activate(ctx, b.space.ID); err != nil {
		return err
	}
	nb := &binding{emb: b.emb, space: b.space}
	nb.space.Status = index.SpaceActive
	now := domain.Now()
	nb.space.ActivatedAt = &now
	e.target, e.serving = nb, nb
	e.cache.clear()
	e.log.Info("embedding space activated", "space", nb.space.ID, "model", nb.model().String())
	return nil
}

// Rebuild queues a background reindex of the target space (force: re-embed
// everything) and returns the job id.
func (e *Engine) Rebuild(ctx context.Context, force bool) (int64, error) {
	if t, _ := e.bindings(); t == nil {
		return 0, ErrNoEmbedder
	}
	return e.enqueueReindex(ctx, nil, force)
}

// ActiveRebuildJob returns the id of the queued or running reindex job, or
// 0 when there is none.
func (e *Engine) ActiveRebuildJob(ctx context.Context) (int64, error) {
	for _, key := range []string{"reindex", "reindex:force"} {
		info, err := e.q.FindActive(ctx, key)
		if err != nil {
			return 0, err
		}
		if info != nil {
			return info.ID, nil
		}
	}
	return 0, nil
}

// EnqueueRebuild queues a reindex without requiring a local embedder (used
// by the CLI to hand the work to a running server).
func (e *Engine) EnqueueRebuild(ctx context.Context, force bool) (int64, error) {
	return e.enqueueReindex(ctx, nil, force)
}

// ReindexNow rebuilds the configured embedder's space synchronously and
// activates it (CLI, when no server is running).
func (e *Engine) ReindexNow(ctx context.Context, force bool, onProgress func(done, total int)) (*ReindexReport, error) {
	if e.reg.Embedder() == nil {
		return nil, ErrNoEmbedder
	}
	if err := e.retarget(ctx, e.reg.Embedder(), false, false); err != nil {
		return nil, err
	}
	rep, err := e.reindexTarget(ctx, force, onProgress)
	if err == nil && rep == nil {
		err = errors.New("no embedding target")
	}
	return rep, err
}

// Prune deletes retired spaces and their vectors.
func (e *Engine) Prune(ctx context.Context) (spaces, vectors int, err error) {
	return e.idx.Prune(ctx)
}

func placeholders(n int) string {
	if n <= 0 {
		return ""
	}
	b := make([]byte, 0, 2*n)
	for i := 0; i < n; i++ {
		if i > 0 {
			b = append(b, ',')
		}
		b = append(b, '?')
	}
	return string(b)
}
