package store

import (
	"context"
	"strings"

	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/textseg"
)

// KeywordHit is a full-text match. Score is FTS5 bm25 (lower is better).
type KeywordHit struct {
	MemoryID string
	Score    float64
}

// KeywordFilter restricts KeywordSearch. ProjectIDs is required: callers
// pass the projects the principal may read.
type KeywordFilter struct {
	ProjectIDs []string
	Statuses   []domain.MemoryStatus // default: active
	Limit      int                   // default 50
	// Any switches matching from AND (all terms must appear, the default) to
	// OR + bm25 (stopword-filtered terms and compound identifier phrases).
	Any bool
}

// KeywordSearch runs an FTS5 query over memories. The query is segmented
// like the indexed text (CJK bigrams). By default terms are AND-ed
// (textseg.MatchQuery); when f.Any is true, terms are OR-ed with stopword
// filtering and compound identifier phrases (textseg.MatchAnyQuery) and
// ranked by FTS5 bm25. A query without searchable terms, or an empty project
// list, returns no hits.
//
// This is the keyword leg of hybrid search; ranking fusion lives in
// internal/search.
func (q *Q) KeywordSearch(ctx context.Context, query string, f KeywordFilter) ([]KeywordHit, error) {
	var match string
	if f.Any {
		match = textseg.MatchAnyQuery(query)
	} else {
		match = textseg.MatchQuery(query)
	}
	if match == "" || len(f.ProjectIDs) == 0 {
		return nil, nil
	}
	statuses := f.Statuses
	if len(statuses) == 0 {
		statuses = []domain.MemoryStatus{domain.StatusActive}
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	args := []any{match}
	args = append(args, anySlice(f.ProjectIDs)...)
	for _, s := range statuses {
		args = append(args, string(s))
	}
	args = append(args, limit)
	rows, err := q.db.QueryContext(ctx, `SELECT m.id, bm25(memories_fts) AS score
		FROM memories_fts JOIN memories m ON m.seq = memories_fts.rowid
		WHERE memories_fts MATCH ?
		  AND m.project_id IN (`+placeholders(len(f.ProjectIDs))+`)
		  AND m.status IN (`+placeholders(len(statuses))+`)
		ORDER BY score, m.updated_at DESC
		LIMIT ?`, args...)
	if err != nil {
		if strings.Contains(err.Error(), "fts5") {
			return nil, domain.Invalidf("invalid search query")
		}
		return nil, mapErr(err, "memory search")
	}
	defer rows.Close()
	var out []KeywordHit
	for rows.Next() {
		var h KeywordHit
		if err := rows.Scan(&h.MemoryID, &h.Score); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}
