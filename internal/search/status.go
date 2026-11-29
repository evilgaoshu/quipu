package search

import (
	"context"

	"github.com/evilgaoshu/quipu/internal/index"
)

// Status describes the vector index (GET /v1/index/status).
type Status struct {
	// Provider, Model and Dim describe the configured (target) embedding
	// model; empty when none is configured.
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Dim      int    `json:"dim"`
	// Total is the number of active memories.
	Total int `json:"total"`
	// Indexed is the number of active memories with an up-to-date vector
	// in the target space.
	Indexed int `json:"indexed"`
	// Pending counts queued or running index jobs; Failed counts index and
	// reindex jobs that exhausted their retries.
	Pending int `json:"pending"`
	Failed  int `json:"failed"`
	// Rebuilding is true while the target space is being built or a
	// reindex is queued or running.
	Rebuilding bool `json:"rebuilding"`
	// Serving is the model answering vector queries ("" means keyword-only).
	Serving string `json:"serving"`
	// Spaces lists every embedding space.
	Spaces []index.Space `json:"spaces"`
}

// IndexStatus reports the index state.
func (e *Engine) IndexStatus(ctx context.Context) (*Status, error) {
	st := &Status{Spaces: []index.Space{}}
	t, s := e.bindings()
	if t != nil {
		m := t.model()
		st.Provider, st.Model, st.Dim = m.Provider, m.Model, m.Dim
		st.Rebuilding = t.space.Status != index.SpaceActive
	}
	if s != nil {
		st.Serving = s.model().String()
	}
	if err := e.st.QueryRow(ctx, `SELECT count(*) FROM memories WHERE status = 'active'`).Scan(&st.Total); err != nil {
		return nil, err
	}
	if t != nil {
		have, err := e.idx.Hashes(ctx, t.space.ID, nil)
		if err != nil {
			return nil, err
		}
		rows, err := e.st.Query(ctx, `SELECT id, content_hash FROM memories WHERE status = 'active'`)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id, h string
			if err := rows.Scan(&id, &h); err != nil {
				rows.Close()
				return nil, err
			}
			if have[id] == h {
				st.Indexed++
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	idx, err := e.q.Count(ctx, JobIndexMemory)
	if err != nil {
		return nil, err
	}
	re, err := e.q.Count(ctx, JobReindex)
	if err != nil {
		return nil, err
	}
	st.Pending = idx.Queued + idx.Running
	st.Failed = idx.Failed + re.Failed
	if re.Queued+re.Running > 0 || e.progress.running.Load() {
		st.Rebuilding = true
	}
	spaces, err := e.idx.Spaces(ctx)
	if err != nil {
		return nil, err
	}
	if spaces != nil {
		st.Spaces = spaces
	}
	return st, nil
}

// Serving reports the model answering vector queries, or "" in keyword mode.
func (e *Engine) Serving() string {
	_, s := e.bindings()
	if s == nil {
		return ""
	}
	return s.model().String()
}
