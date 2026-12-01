package service

import (
	"context"
	"time"

	"github.com/evilgaoshu/quipu/internal/authz"
	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/secrets"
	"github.com/evilgaoshu/quipu/internal/store"
)

// ConfigureRetention tells MemoryService the active capture retention policy
// so session-backed excerpts enforce expiry on write and read (even between
// background sweep ticks).
func (s *MemoryService) ConfigureRetention(cfg config.CaptureConfig) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.retain = cfg.Retain
	s.retainDays = cfg.RetainDays
}

// SetClock overrides the clock used for excerpt expiry checks (tests).
func (s *MemoryService) SetClock(now func() time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.now = now
}

func (s *MemoryService) retentionConfig() (retain string, retainDays int, now time.Time) {
	s.mu.RLock()
	retain, retainDays, fn := s.retain, s.retainDays, s.now
	s.mu.RUnlock()
	if fn != nil {
		return retain, retainDays, fn().UTC().Truncate(time.Millisecond)
	}
	return retain, retainDays, domain.Now()
}

// DecorateProvenance enriches memories with derived provenance fields
// (agent_name, session_accessible, excerpt_status) and enforces session read
// permission and retention expiry on session-backed excerpts. Runs in at most
// two batch queries (no N+1).
func (s *MemoryService) DecorateProvenance(ctx context.Context, p *domain.Principal, ms ...*domain.Memory) error {
	retain, retainDays, now := s.retentionConfig()
	return DecorateMemories(ctx, s.st, s.az, retain, retainDays, now, p, ms...)
}

// DecorateMemories applies batch provenance enrichment and session-excerpt
// gating to ms for principal p.
func DecorateMemories(ctx context.Context, st *store.Store, az *authz.Authorizer,
	retain string, retainDays int, now time.Time, p *domain.Principal, ms ...*domain.Memory) error {
	if len(ms) == 0 {
		return nil
	}
	var agentIDs, sessionIDs []string
	seenA := map[string]bool{}
	seenS := map[string]bool{}
	for _, m := range ms {
		if m == nil {
			continue
		}
		if id := m.Source.AgentID; id != "" && !seenA[id] {
			seenA[id] = true
			agentIDs = append(agentIDs, id)
		}
		if id := m.Source.SessionID; id != "" && !seenS[id] {
			seenS[id] = true
			sessionIDs = append(sessionIDs, id)
		}
	}
	var agentNames map[string][2]string
	if len(agentIDs) > 0 {
		var err error
		if agentNames, err = st.AgentNames(ctx, agentIDs); err != nil {
			return err
		}
	}
	var readable map[string]bool
	if len(sessionIDs) > 0 {
		var err error
		if readable, err = az.ReadableSessions(ctx, p, sessionIDs); err != nil {
			return err
		}
	}
	var cutoff time.Time
	if retainDays > 0 {
		cutoff = now.AddDate(0, 0, -retainDays)
	}
	for _, m := range ms {
		if m == nil {
			continue
		}
		m.Source.AgentName = ""
		m.Source.SessionAccessible = false
		m.Source.ExcerptStatus = ""

		if m.Source.AgentID != "" {
			if info, ok := agentNames[m.Source.AgentID]; ok {
				m.Source.AgentName = info[0]
			}
		}

		explicitExpired := m.Source.ExcerptExpiresAt != nil && !now.Before(*m.Source.ExcerptExpiresAt)
		hadExcerpt := m.Source.Excerpt != "" || m.Source.ExcerptExpiresAt != nil

		if m.Source.SessionID != "" {
			canRead := readable[m.Source.SessionID]
			m.Source.SessionAccessible = canRead
			policyExpired := retain == config.RetainNone || (!cutoff.IsZero() && !m.CreatedAt.IsZero() && m.CreatedAt.Before(cutoff))
			switch {
			case hadExcerpt && (explicitExpired || policyExpired):
				m.Source.Excerpt = ""
				m.Source.ExcerptStatus = domain.ExcerptExpired
			case m.Source.Excerpt != "":
				if canRead {
					m.Source.ExcerptStatus = domain.ExcerptAvailable
				} else {
					m.Source.Excerpt = ""
					m.Source.ExcerptStatus = domain.ExcerptRestricted
				}
			}
		} else {
			switch {
			case hadExcerpt && explicitExpired:
				m.Source.Excerpt = ""
				m.Source.ExcerptStatus = domain.ExcerptExpired
			case m.Source.Excerpt != "":
				m.Source.ExcerptStatus = domain.ExcerptAvailable
			}
		}
		m.Redactions = secrets.Markers(m.Content, m.Source.Excerpt)
	}
	return nil
}
