// MSW handlers for the v0.3 endpoints (docs/api.md): cross-project and batch
// memory lists, relations, the injection log's memory summaries and dropped
// candidates, session last_extraction and the three statistics endpoints.
// Same conventions as handlers.ts; the statistics are computed from the mock
// data with the documented definitions, roughly.

import { http, HttpResponse, type HttpResponseResolver } from 'msw'
import type {
  Actor,
  AddRelationRequest,
  ExtractionAction,
  ExtractionStats,
  Injection,
  InjectionSummary,
  Memory,
  MemoryRelation,
  ProviderUsage,
  RelationType,
  RemoveRelationRequest,
  StatsInjections,
  StatsOverview,
  StatsUsage,
  StatsWindow,
} from '../api/types'
import { nowISO, type MockDB, type MockRelation } from './db'
import { body, conflict, err, invalid, noContent, notFound, page } from './respond'

type Route = (resolver: HttpResponseResolver, opts?: { public?: boolean }) => HttpResponseResolver

const DAY = 864e5
const TYPES: RelationType[] = ['supersedes', 'related', 'contradicts']

export function createV03Handlers({ db, route, me }: { db: MockDB; route: Route; me: () => Actor }) {
  const findMemory = (id: string) => db.memories.find((m) => m.id === id)
  const projectOf = (id: string) => db.projects.find((p) => p.id === id)
  const canUpdate = (m: Memory) => {
    const p = projectOf(m.project_id)
    return Boolean(p && !p.archived_at && p.perms.includes('update'))
  }
  const actorName = (a: Actor) =>
    a.type === 'user' ? db.users.find((u) => u.id === a.id)?.username : a.type === 'agent' ? db.agents.find((x) => x.id === a.id)?.name : undefined

  function relationView(r: MockRelation, self: string): MemoryRelation | null {
    const outgoing = r.from_id === self
    const other = findMemory(outgoing ? r.to_id : r.from_id)
    if (!other) return null
    const from = findMemory(r.from_id)
    const name = actorName(r.created_by)
    return {
      from_id: r.from_id, to_id: r.to_id, type: r.type, direction: outgoing ? 'outgoing' : 'incoming',
      other: { id: other.id, project_id: other.project_id, kind: other.kind, mode: other.mode, status: other.status, trust: other.trust, content: other.content.slice(0, 200) },
      effective: r.type === 'supersedes' && Boolean(from && (from.status === 'active' || from.status === 'archived')),
      created_by: r.created_by, ...(name ? { created_by_name: name } : {}), ...(r.note ? { note: r.note } : {}), created_at: r.created_at,
    }
  }

  /** The injection log entry with summaries of its injected and dropped memories (memories, v0.3). */
  function injectionView(inj: Injection): Injection {
    const memories: NonNullable<Injection['memories']> = {}
    for (const id of [...inj.memory_ids, ...(inj.details.dropped ?? []).map((d) => d.id)]) {
      const m = findMemory(id)
      if (!m) continue
      const hit = db.hits[inj.id]?.[id]
      memories[id] = { kind: m.kind, mode: m.mode, status: m.status, project_id: m.project_id, content: m.content.slice(0, 200), ...(hit ? { hit } : {}) }
    }
    return { ...inj, memories }
  }

  function lastExtraction(sessionId: string) {
    const run = db.runs.filter((r) => r.session_id === sessionId).sort((a, b) => b.created_at.localeCompare(a.created_at))[0]
    return run ? { id: run.id, status: run.status, proposed: run.proposed, ...(run.error ? { error: run.error } : {}), created_at: run.created_at } : undefined
  }

  function sessionView(s: MockDB['sessions'][number]) {
    const last = lastExtraction(s.id)
    return {
      ...s,
      agent_name: db.agents.find((a) => a.id === s.agent_id)?.name ?? '',
      injections: db.injections.filter((i) => i.session_id === s.id).length,
      ...(last ? { last_extraction: last } : {}),
    }
  }

  // ---- statistics helpers ---------------------------------------------------------

  /** project_id and days, or an error response. */
  function scope(url: URL): { ids: string[]; days: number; window: StatsWindow; since: number } | Response {
    const q = url.searchParams
    const raw = q.getAll('project_id').flatMap((v) => v.split(',')).filter(Boolean)
    for (const id of raw) if (!projectOf(id)) return notFound('project')
    const ids = raw.length ? raw : db.projects.map((p) => p.id)
    const days = q.get('days') ? Number(q.get('days')) : 30
    if (!Number.isInteger(days) || days < 1 || days > 365) return invalid('days must be 1..365', 'days')
    const today = new Date()
    today.setUTCHours(0, 0, 0, 0)
    const since = today.getTime() - (days - 1) * DAY
    return { ids, days, since, window: { days, since: new Date(since).toISOString(), until: nowISO(), project_ids: ids } }
  }
  const dayList = (since: number, days: number) => Array.from({ length: days }, (_, i) => new Date(since + i * DAY).toISOString().slice(0, 10))
  const dayOf = (iso: string) => iso.slice(0, 10)

  return [
    // ---- memories ----------------------------------------------------------------
    http.get('/v1/memories', route(({ request }) => {
      const url = new URL(request.url)
      const f = url.searchParams
      const multi = (k: string) => f.getAll(k).flatMap((v) => v.split(',')).filter(Boolean)
      const ids = multi('ids')
      if (ids.length > 200) return invalid('at most 200 ids', 'ids')
      const projects = multi('project_id')
      for (const id of projects) if (!projectOf(id)) return notFound('project')
      const status = multi('status').length ? multi('status') : ids.length ? ['all'] : ['active']
      const match = (k: string, v: string) => !multi(k).length || multi(k).includes(v)
      const items = db.memories
        .filter((m) => (!ids.length || ids.includes(m.id)) && (!projects.length || projects.includes(m.project_id)))
        .filter((m) => status.includes('all') || status.includes(m.status))
        .filter((m) => match('kind', m.kind) && match('mode', m.mode) && match('trust', m.trust))
        .filter((m) => !f.get('stale') || Boolean(m.stale) === (f.get('stale') === 'true'))
        .sort((a, b) => b.updated_at.localeCompare(a.updated_at))
      return HttpResponse.json(page(items, url))
    })),

    // ---- relations ---------------------------------------------------------------
    http.get('/v1/memories/:id/relations', route(({ params }) => {
      const id = String(params.id)
      if (!findMemory(id)) return notFound('memory')
      const items = db.relations
        .filter((r) => r.from_id === id || r.to_id === id)
        .sort((a, b) => a.created_at.localeCompare(b.created_at))
        .map((r) => relationView(r, id))
        .filter(Boolean)
      return HttpResponse.json({ items })
    })),
    http.post('/v1/memories/:id/relations', route(async ({ params, request }) => {
      const from = findMemory(String(params.id))
      if (!from) return notFound('memory')
      const b = await body<AddRelationRequest>(request)
      if (!TYPES.includes(b.type)) return invalid('type: want supersedes|related|contradicts', 'type')
      if (!b.to_id || b.to_id === from.id) return invalid('to_id must name another memory', 'to_id')
      const to = findMemory(b.to_id)
      if (!to) return notFound('memory')
      if (!canUpdate(from) || (b.type === 'supersedes' && !canUpdate(to))) return err(403, 'forbidden', 'needs update permission')
      if (db.relations.some((r) => r.from_id === from.id && r.to_id === to.id && r.type === b.type)) return conflict('relation already exists')
      if (b.type === 'supersedes' && db.relations.some((r) => r.type === 'supersedes' && r.from_id === to.id && r.to_id === from.id)) {
        return conflict('the other memory already supersedes this one')
      }
      const r: MockRelation = { from_id: from.id, to_id: to.id, type: b.type, created_by: me(), ...(b.note ? { note: b.note } : {}), created_at: nowISO() }
      db.relations.push(r)
      return HttpResponse.json(relationView(r, from.id), { status: 201 })
    })),
    http.delete('/v1/memories/:id/relations', route(async ({ params, request }) => {
      const id = String(params.id)
      if (!findMemory(id)) return notFound('memory')
      const q = new URL(request.url).searchParams
      const b = { ...Object.fromEntries(q), ...(await body<RemoveRelationRequest>(request)) } as RemoveRelationRequest
      const from = b.from_id ?? id
      const to = b.to_id ?? id
      const i = db.relations.findIndex((r) => r.from_id === from && r.to_id === to && r.type === b.type)
      if (i < 0) return notFound('relation')
      db.relations.splice(i, 1)
      return noContent()
    })),

    // ---- injection log & sessions --------------------------------------------------
    http.get('/v1/injections', route(({ request }) => {
      const q = new URL(request.url).searchParams
      const sid = q.get('session_id')
      const mid = q.get('memory_id')
      if (sid && !db.sessions.some((s) => s.id === sid)) return notFound('session')
      if (mid && !findMemory(mid)) return notFound('memory')
      const limit = Math.min(Math.max(Number(q.get('limit')) || 100, 1), 500)
      const items = db.injections
        .filter((i) => (!sid || i.session_id === sid) && (!mid || i.memory_ids.includes(mid)))
        .sort((a, b) => b.created_at.localeCompare(a.created_at))
        .slice(0, limit)
        .map(injectionView)
      return HttpResponse.json({ items })
    })),
    http.get('/v1/sessions', route(({ request }) => {
      const url = new URL(request.url)
      const agent = url.searchParams.get('agent_id')
      if (agent && !db.agents.some((a) => a.id === agent)) return notFound('agent')
      const items = db.sessions
        .filter((s) => !agent || s.agent_id === agent)
        .sort((a, b) => b.last_seen_at.localeCompare(a.last_seen_at))
        .map(sessionView)
      return HttpResponse.json(page(items, url))
    })),
    http.get('/v1/sessions/:id', route(({ params, request }) => {
      const s = db.sessions.find((x) => x.id === String(params.id))
      if (!s) return notFound('session')
      const log = db.injections.filter((i) => i.session_id === s.id).sort((a, b) => b.created_at.localeCompare(a.created_at))
      const events = new URL(request.url).searchParams.get('events') === 'true'
      return HttpResponse.json({
        ...sessionView(s),
        injection_log: log.map(injectionView),
        extraction_runs: db.runs.filter((r) => r.session_id === s.id).sort((a, b) => b.created_at.localeCompare(a.created_at)),
        ...(events ? { fragments: [] } : {}),
      })
    })),

    // ---- statistics ------------------------------------------------------------------
    http.get('/v1/stats/overview', route(({ request }) => {
      const sc = scope(new URL(request.url))
      if (sc instanceof Response) return sc
      const inScope = db.memories.filter((m) => sc.ids.includes(m.project_id))
      const count = <K extends string>(list: Memory[], key: (m: Memory) => K) => list.reduce<Partial<Record<K, number>>>((o, m) => ((o[key(m)] = (o[key(m)] ?? 0) + 1), o), {})
      const active = inScope.filter((m) => m.status === 'active')
      const stale = inScope.filter((m) => m.stale)
      const trend = dayList(sc.since, sc.days).map((day) => ({ day, created: 0, modified: 0, archived: 0, deleted: 0 }))
      const byDay = new Map(trend.map((t) => [t.day, t]))
      const ids = new Set(inScope.map((m) => m.id))
      for (const v of db.versions) {
        const t = ids.has(v.memory_id) ? byDay.get(dayOf(v.created_at)) : undefined
        if (!t) continue
        if (v.op === 'create') t.created++
        else if (v.op === 'archive') t.archived++
        else if (v.op === 'delete') t.deleted++
        else if (v.op !== 'reject') t.modified++
      }
      const writers = new Map<string, StatsOverview['writers'][number]>()
      for (const m of inScope) {
        if (Date.parse(m.created_at) < sc.since) continue
        const agent = m.source.agent_id ? db.agents.find((a) => a.id === m.source.agent_id) : undefined
        const key = agent ? agent.id : m.created_by.type === 'system' ? 'system' : 'user'
        const w = writers.get(key) ?? (agent ? { type: 'agent' as const, agent_id: agent.id, agent_name: agent.name, harness: agent.harness, count: 0 } : { type: m.created_by.type === 'system' ? ('system' as const) : ('user' as const), count: 0 })
        w.count++
        writers.set(key, w)
      }
      const pendingReviews = (pid: string) => db.reviews.filter((r) => r.status === 'pending' && r.project_id === pid && projectOf(pid)?.can_manage).length
      const out: StatsOverview = {
        ...sc.window,
        memories: { total: inScope.filter((m) => m.status !== 'deleted').length, by_status: count(inScope, (m) => m.status) },
        active: { total: active.length, by_kind: count(active, (m) => m.kind), by_mode: count(active, (m) => m.mode), by_trust: count(active, (m) => m.trust) },
        stale: {
          total: stale.length,
          human: stale.filter((m) => m.trust === 'human').length,
          demotable: stale.filter((m) => m.trust !== 'human' && db.settings[m.project_id]?.decay === 'demote').length,
        },
        pending_reviews: sc.ids.reduce((n, id) => n + pendingReviews(id), 0),
        trend,
        writers: [...writers.values()].sort((a, b) => b.count - a.count),
        projects: sc.ids.map((id) => {
          const p = projectOf(id)!
          const mine = inScope.filter((m) => m.project_id === id)
          const s = db.settings[id]
          return {
            id, name: p.name, kind: p.kind, archived: Boolean(p.archived_at),
            memories: mine.filter((m) => m.status !== 'deleted').length, active: mine.filter((m) => m.status === 'active').length,
            pending: mine.filter((m) => m.status === 'pending').length, stale: mine.filter((m) => m.stale).length,
            pending_reviews: pendingReviews(id), decay: s?.decay ?? 'flag', decay_days: s?.decay_days ?? 90,
          }
        }),
      }
      return HttpResponse.json(out)
    })),

    http.get('/v1/stats/injections', route(({ request }) => {
      const url = new URL(request.url)
      const sc = scope(url)
      if (sc instanceof Response) return sc
      const top = Math.min(Math.max(Number(url.searchParams.get('top')) || 10, 1), 50)
      type Row = { inj: Injection; items: { id: string; tokens: number; hit?: { at: string; via: 'transcript' | 'mcp' } }[] }
      const rows: Row[] = db.injections
        .filter((i) => Date.parse(i.created_at) >= sc.since)
        .map((inj) => ({
          inj,
          items: (inj.details.items ?? []).filter((it) => sc.ids.includes(it.project_id)).map((it) => ({ id: it.id, tokens: it.tokens, hit: db.hits[inj.id]?.[it.id] })),
        }))
        .filter((r) => r.items.length > 0)
      const summarize = (list: Row[]): InjectionSummary => {
        const items = list.flatMap((r) => r.items)
        const hitItems = items.filter((i) => i.hit).length
        const withHit = list.filter((r) => r.items.some((i) => i.hit)).length
        const budgeted = list.filter((r) => r.inj.details.budget > 0)
        return {
          injections: list.length, items: items.length, tokens: items.reduce((n, i) => n + i.tokens, 0),
          avg_tokens: list.length ? list.reduce((n, r) => n + r.inj.tokens, 0) / list.length : 0,
          avg_budget_utilization: budgeted.length ? budgeted.reduce((n, r) => n + r.inj.tokens / r.inj.details.budget, 0) / budgeted.length : 0,
          hit_items: hitItems, hit_rate: items.length ? hitItems / items.length : 0,
          injections_with_hit: withHit, injection_hit_rate: list.length ? withHit / list.length : 0,
        }
      }
      const series = dayList(sc.since, sc.days).map((day) => {
        const list = rows.filter((r) => dayOf(r.inj.created_at) === day)
        const items = list.flatMap((r) => r.items)
        return { day, injections: list.length, items: items.length, hits: items.filter((i) => i.hit).length, tokens: items.reduce((n, i) => n + i.tokens, 0) }
      })
      const per = new Map<string, { injections: number; hits: number; tokens: number; last: string }>()
      for (const r of rows) {
        for (const it of r.items) {
          const e = per.get(it.id) ?? { injections: 0, hits: 0, tokens: 0, last: '' }
          e.injections++
          if (it.hit) e.hits++
          e.tokens += it.tokens
          if (r.inj.created_at > e.last) e.last = r.inj.created_at
          per.set(it.id, e)
        }
      }
      const injectedEver = new Set(db.injections.flatMap((i) => i.memory_ids))
      const activeAuto = db.memories.filter((m) => sc.ids.includes(m.project_id) && m.status === 'active' && m.mode === 'auto')
      const hitsVia = { transcript: 0, mcp: 0 }
      for (const r of rows) for (const it of r.items) if (it.hit) hitsVia[it.hit.via]++
      const out: StatsInjections = {
        ...sc.window,
        ...summarize(rows),
        by_event: { 'session-start': summarize(rows.filter((r) => r.inj.event === 'session-start')), prompt: summarize(rows.filter((r) => r.inj.event === 'prompt')) },
        hits_via: hitsVia,
        series,
        top: [...per.entries()]
          .sort((a, b) => b[1].injections - a[1].injections)
          .slice(0, top)
          .flatMap(([id, e]) => {
            const m = findMemory(id)
            return m
              ? [{ memory: { id: m.id, project_id: m.project_id, kind: m.kind, mode: m.mode, status: m.status, trust: m.trust, content: m.content.slice(0, 200) }, injections: e.injections, hits: e.hits, tokens: e.tokens, last_injected_at: e.last }]
              : []
          }),
        never_injected_auto: activeAuto.filter((m) => !injectedEver.has(m.id)).length,
        active_auto: activeAuto.length,
        hit_window_minutes: 120,
      }
      return HttpResponse.json(out)
    })),

    http.get('/v1/stats/usage', route(({ request }) => {
      const sc = scope(new URL(request.url))
      if (sc instanceof Response) return sc
      const filtered = new URL(request.url).searchParams.has('project_id')
      const sessions = new Set(db.sessions.filter((s) => sc.ids.includes(s.project_id ?? '') || sc.ids.includes(s.personal_project_id ?? '')).map((s) => s.id))
      const runs = db.runs.filter((r) => sessions.has(r.session_id ?? '') && Date.parse(r.created_at) >= sc.since)
      const agg = (list: typeof runs, model?: string): ExtractionStats => {
        const timed = list.filter((r) => r.status !== 'skipped')
        const dur = timed.reduce((n, r) => n + r.duration_ms, 0)
        return {
          ...(model ? { provider: 'gemini', model } : {}),
          runs: list.length, ok: list.filter((r) => r.status === 'ok').length, failed: list.filter((r) => r.status === 'failed').length,
          skipped: list.filter((r) => r.status === 'skipped').length, llm_calls: list.reduce((n, r) => n + r.llm_calls, 0),
          input_tokens: list.reduce((n, r) => n + r.input_tokens, 0), output_tokens: list.reduce((n, r) => n + r.output_tokens, 0),
          duration_ms: dur, avg_duration_ms: timed.length ? dur / timed.length : 0, proposed: list.reduce((n, r) => n + r.proposed, 0),
        }
      }
      const outcomes: Partial<Record<ExtractionAction, number>> = {}
      for (const r of runs) for (const o of r.results ?? []) outcomes[o.action] = (outcomes[o.action] ?? 0) + 1
      const models = [...new Set(runs.map((r) => r.model ?? ''))]
      const days = dayList(sc.since, sc.days)
      const out: StatsUsage = {
        ...sc.window,
        extraction: agg(runs),
        outcomes,
        extraction_by_model: models.map((m) => agg(runs.filter((r) => (r.model ?? '') === m), m)),
        extraction_series: days.map((day) => {
          const list = runs.filter((r) => dayOf(r.created_at) === day)
          return {
            day, runs: list.length, failed: list.filter((r) => r.status === 'failed').length,
            input_tokens: list.reduce((n, r) => n + r.input_tokens, 0), output_tokens: list.reduce((n, r) => n + r.output_tokens, 0),
            duration_ms: list.reduce((n, r) => n + r.duration_ms, 0),
          }
        }),
      }
      if (db.user.is_admin && !filtered) {
        const llm: ProviderUsage[] = [
          { kind: 'llm', provider: 'gemini', model: 'gemini-4-hydrogen', purpose: 'extract', calls: 3, errors: 1, items: 0, input_tokens: 24940, output_tokens: 2210, duration_ms: 38430 },
          { kind: 'llm', provider: 'gemini', model: 'gemini-4-hydrogen', purpose: 'test', calls: 2, errors: 0, items: 0, input_tokens: 24, output_tokens: 8, duration_ms: 610 },
        ]
        const embedding: ProviderUsage[] = [
          { kind: 'embedding', provider: 'gemini', model: 'gemini-embedding-2', purpose: 'index', calls: 6, errors: 0, items: 18, input_tokens: 1420, output_tokens: 0, duration_ms: 2100 },
          { kind: 'embedding', provider: 'gemini', model: 'gemini-embedding-2', purpose: 'query', calls: 41, errors: 2, items: 41, input_tokens: 820, output_tokens: 0, duration_ms: 6150 },
        ]
        out.providers = {
          scope: 'instance', llm, embedding,
          series: days.map((day, i) => {
            const k = i >= days.length - 3 ? days.length - i : 0
            return { day, llm_calls: k, llm_input_tokens: k * 8000, llm_output_tokens: k * 700, embedding_calls: k * 15, embedding_items: k * 19, embedding_est_tokens: k * 740 }
          }),
        }
      }
      return HttpResponse.json(out)
    })),
  ]
}
