// Turns the ranking signals of an injection log entry into sentences a person
// can read ("why was this memory injected?"). The scoring rules mirror
// internal/inject (docs/design.md 8.2):
//
//   session start, pinned: always injected when the scope matches; projects
//     bound to the repository come first.
//   session start, auto:   scope names the repo +1.0, project bound to the repo
//     +0.5, learned in the repo +0.3, session-context search hit +0.8/rank,
//     trust=human +0.2, use count (log, at most +0.3), recency (at most +0.3);
//     the top auto_inject_limit by score are injected.
//   prompt:                hybrid search with the prompt; vector hits need a
//     cosine similarity above the threshold, keyword-only hits must match
//     every word.

import type { InjectionDetails, InjectionEvent, InjectionItem, InjectionSignals } from '../api/types'
import type { MessageKey, Vars } from '../i18n'

export type ReasonTone = 'strong' | 'normal' | 'minor'

export interface ReasonLine {
  key: MessageKey
  vars?: Vars
  /** Score contribution shown next to the sentence ("+0.5"), when known. */
  points?: string
  tone: ReasonTone
}

const KNOWN = new Set(['bound_project', 'scope_repo', 'source_repo', 'context_rank', 'use_count', 'human', 'score', 'rank', 'vector_score', 'fts_rank'])

function num(v: unknown): number | undefined {
  return typeof v === 'number' && Number.isFinite(v) ? v : undefined
}

function fmt(n: number, digits = 2): string {
  return n.toFixed(digits).replace(/\.?0+$/, '') || '0'
}

/** The reasons an item was injected, most important first. */
export function explainItem(event: InjectionEvent, item: InjectionItem): ReasonLine[] {
  const s: InjectionSignals = item.signals ?? {}
  const out: ReasonLine[] = []
  if (event === 'session-start') {
    if (item.mode === 'pinned') {
      out.push({ key: 'why.pinned', tone: 'strong' })
      out.push(s.bound_project ? { key: 'why.pinnedBound', tone: 'normal' } : { key: 'why.pinnedGlobal', tone: 'minor' })
      return out
    }
    if (s.scope_repo) out.push({ key: 'why.scopeRepo', points: '+1', tone: 'strong' })
    const ctx = num(s.context_rank)
    if (ctx !== undefined && ctx > 0) out.push({ key: 'why.contextRank', vars: { rank: ctx }, points: `+${fmt(0.8 / ctx)}`, tone: ctx <= 3 ? 'strong' : 'normal' })
    if (s.bound_project) out.push({ key: 'why.boundProject', points: '+0.5', tone: 'normal' })
    if (s.source_repo) out.push({ key: 'why.sourceRepo', points: '+0.3', tone: 'normal' })
    if (s.human) out.push({ key: 'why.human', points: '+0.2', tone: 'minor' })
    const uses = num(s.use_count)
    if (uses !== undefined && uses > 0) out.push({ key: 'why.useCount', vars: { n: uses }, tone: 'minor' })
    if (!s.scope_repo && !s.bound_project && !s.source_repo && ctx === undefined) out.push({ key: 'why.recent', tone: 'minor' })
    return out
  }
  // prompt
  const cos = num(s.vector_score)
  const fts = num(s.fts_rank)
  if (cos !== undefined) out.push({ key: 'why.vector', vars: { pct: Math.round(cos * 100), score: fmt(cos) }, tone: cos >= 0.8 ? 'strong' : 'normal' })
  if (fts !== undefined) out.push({ key: cos !== undefined ? 'why.ftsToo' : 'why.ftsAll', vars: { rank: fts }, tone: cos !== undefined ? 'normal' : 'strong' })
  const rank = num(s.rank)
  if (rank !== undefined) out.push({ key: 'why.rank', vars: { rank }, tone: 'minor' })
  return out
}

/** Signals the explainer does not know about, shown raw so nothing is hidden. */
export function extraSignals(item: InjectionItem): [string, string][] {
  return Object.entries(item.signals ?? {})
    .filter(([k]) => !KNOWN.has(k))
    .map(([k, v]) => [k, typeof v === 'object' ? JSON.stringify(v) : String(v)])
}

export interface BudgetSegment {
  id: string
  tokens: number
  /** Percentage of the budget (0–100). */
  pct: number
  mode: InjectionItem['mode'] | 'overhead'
}

/**
 * Splits the budget bar: one segment per injected memory plus the block's
 * framing (header and footer lines also count against the budget).
 */
export function budgetSegments(d: InjectionDetails): { segments: BudgetSegment[]; usedPct: number; overhead: number } {
  const budget = d.budget > 0 ? d.budget : Math.max(d.tokens, 1)
  const items = d.items ?? []
  const sum = items.reduce((n, it) => n + (it.tokens || 0), 0)
  const overhead = Math.max(0, (d.tokens || 0) - sum)
  const pct = (t: number) => Math.min(100, (t / budget) * 100)
  const segments: BudgetSegment[] = items.map((it) => ({ id: it.id, tokens: it.tokens, pct: pct(it.tokens), mode: it.mode }))
  if (overhead > 0) segments.push({ id: 'overhead', tokens: overhead, pct: pct(overhead), mode: 'overhead' })
  return { segments, usedPct: Math.round(pct(d.tokens || sum + overhead)), overhead }
}
