// MSW handlers implementing docs/api.md against the in-memory MockDB.

import { delay, http, HttpResponse, type HttpResponseResolver, type JsonBodyType } from 'msw'
import type {
  ApproveReviewRequest,
  Binding,
  CreateAgentRequest,
  CreateMemoryRequest,
  CreateProjectRequest,
  GrantEntry,
  Memory,
  MemoryVersion,
  ProjectSettings,
  ProviderSettingsUpdate,
  SearchHit,
  SearchRequest,
  UpdateAgentRequest,
  UpdateMemoryRequest,
  UpdateProjectRequest,
  VersionOp,
  Actor,
} from '../api/types'
import { hash, nextId, nowISO, refreshIndex, type MockDB } from './db'

type Ctx = { db: MockDB; latency: number }

function err(status: number, code: string, message: string) {
  return HttpResponse.json({ error: { code, message } }, { status })
}
const notFound = (what: string) => err(404, 'not_found', `${what} not found`)
const invalid = (msg: string) => err(400, 'invalid_argument', msg)

function page<T>(items: T[], url: URL) {
  const limit = Math.min(Math.max(Number(url.searchParams.get('limit')) || 50, 1), 200)
  const offset = Number(url.searchParams.get('cursor') || 0) || 0
  const slice = items.slice(offset, offset + limit)
  const next = offset + limit < items.length ? String(offset + limit) : ''
  return { items: slice, ...(next ? { next_cursor: next } : {}) }
}

async function body<T>(req: Request): Promise<T> {
  const text = await req.text()
  return (text ? JSON.parse(text) : {}) as T
}

export function createHandlers(ctx: Ctx) {
  const { db } = ctx
  const userActor = (): Actor => ({ type: 'user', id: db.user.id })

  // Wraps a resolver with latency, session and CSRF checks.
  function route(resolver: HttpResponseResolver, opts: { public?: boolean } = {}): HttpResponseResolver {
    return async (info) => {
      if (ctx.latency) await delay(ctx.latency)
      if (!opts.public) {
        if (!db.session.loggedIn) return err(401, 'unauthenticated', 'authentication required')
        const m = info.request.method
        if (m !== 'GET' && m !== 'HEAD' && info.request.headers.get('X-CSRF-Token') !== db.session.csrf) {
          return err(403, 'forbidden', 'missing or invalid CSRF token')
        }
      }
      return resolver(info)
    }
  }

  const findMemory = (id: string) => db.memories.find((m) => m.id === id)
  function pushVersion(m: Memory, op: VersionOp, actor: Actor, reason = '') {
    const v: MemoryVersion = { id: nextId(db), memory_id: m.id, version: m.version, op, snapshot: { ...m }, actor, reason, created_at: nowISO() }
    db.versions.push(v)
  }
  function bump(m: Memory) {
    m.version += 1
    m.updated_at = nowISO()
    m.content_hash = hash(m.content)
  }
  const withPerms = (id: string) => db.projects.find((p) => p.id === id)

  return [
    // ---- auth ---------------------------------------------------------------
    http.post(
      '/v1/auth/login',
      route(async ({ request }) => {
        const b = await body<{ username?: string; password?: string }>(request)
        if (b.username !== db.user.username || b.password !== db.password) return err(401, 'unauthenticated', 'invalid username or password')
        db.session.loggedIn = true
        return HttpResponse.json({ user: db.user, csrf_token: db.session.csrf })
      }, { public: true }),
    ),
    http.post(
      '/v1/auth/logout',
      route(() => {
        db.session.loggedIn = false
        return new HttpResponse(null, { status: 204 })
      }, { public: true }),
    ),
    http.get(
      '/v1/auth/me',
      route(() => {
        if (!db.session.loggedIn) return err(401, 'unauthenticated', 'authentication required')
        return HttpResponse.json({
          principal: { type: 'user', user_id: db.user.id, username: db.user.username, is_admin: true },
          csrf_token: db.session.csrf,
        })
      }, { public: true }),
    ),

    // ---- projects -----------------------------------------------------------
    http.get('/v1/projects', route(({ request }) => HttpResponse.json(page(db.projects, new URL(request.url))))),
    http.post(
      '/v1/projects',
      route(async ({ request }) => {
        const b = await body<CreateProjectRequest>(request)
        if (!b.name?.trim()) return invalid('project name must not be empty')
        if (db.projects.some((p) => p.name === b.name.trim())) return err(409, 'conflict', `project "${b.name}" already exists`)
        const p = {
          id: nextId(db), kind: 'personal' as const, owner_user_id: db.user.id, name: b.name.trim(), description: b.description ?? '',
          perms: ['read', 'inject', 'write', 'update', 'delete'] as GrantEntry['perms'], created_at: nowISO(), updated_at: nowISO(),
        }
        db.projects.push(p)
        db.settings[p.id] = { inject_budget_tokens: 1500, auto_inject_limit: 8, extraction: 'on', inject_trust: 'any' }
        db.bindings[p.id] = []
        return HttpResponse.json(p, { status: 201 })
      }),
    ),
    http.get('/v1/projects/:id', route(({ params }) => {
      const p = withPerms(String(params.id))
      return p ? HttpResponse.json(p) : notFound('project')
    })),
    http.patch('/v1/projects/:id', route(async ({ params, request }) => {
      const p = withPerms(String(params.id))
      if (!p) return notFound('project')
      if (p.archived_at) return err(409, 'conflict', 'project is archived')
      const b = await body<UpdateProjectRequest>(request)
      if (b.name !== undefined) {
        if (!b.name.trim()) return invalid('project name must not be empty')
        p.name = b.name.trim()
      }
      if (b.description !== undefined) p.description = b.description
      p.updated_at = nowISO()
      return HttpResponse.json(p)
    })),
    http.post('/v1/projects/:id/archive', route(({ params }) => {
      const p = withPerms(String(params.id))
      if (!p) return notFound('project')
      p.archived_at = nowISO()
      return HttpResponse.json(p)
    })),
    http.post('/v1/projects/:id/unarchive', route(({ params }) => {
      const p = withPerms(String(params.id))
      if (!p) return notFound('project')
      delete p.archived_at
      return HttpResponse.json(p)
    })),
    http.get('/v1/projects/:id/settings', route(({ params }) => {
      const s = db.settings[String(params.id)]
      return s ? HttpResponse.json(s) : notFound('project')
    })),
    http.put('/v1/projects/:id/settings', route(async ({ params, request }) => {
      const id = String(params.id)
      if (!db.settings[id]) return notFound('project')
      const b = await body<ProjectSettings>(request)
      if (!(b.inject_budget_tokens >= 0) || !(b.auto_inject_limit >= 0)) return invalid('budgets must be >= 0')
      if (!['on', 'review', 'off'].includes(b.extraction)) return invalid('extraction: want on|review|off')
      if (!['any', 'human'].includes(b.inject_trust)) return invalid('inject_trust: want any|human')
      db.settings[id] = { ...b }
      return HttpResponse.json(db.settings[id])
    })),
    http.get('/v1/projects/:id/bindings', route(({ params }) => {
      const list = db.bindings[String(params.id)]
      return list ? HttpResponse.json({ items: list }) : notFound('project')
    })),
    http.post('/v1/projects/:id/bindings', route(async ({ params, request }) => {
      const list = db.bindings[String(params.id)]
      if (!list) return notFound('project')
      const b = await body<Binding>(request)
      if (!['repo', 'path', 'default'].includes(b.type)) return invalid('binding type: want repo|path|default')
      if (b.type !== 'default' && !b.value?.trim()) return invalid('binding value must not be empty')
      const value = b.type === 'repo' ? b.value.trim().replace(/^(https?:\/\/|ssh:\/\/|git@)/, '').replace(':', '/').replace(/\.git$/, '') : (b.value ?? '').trim()
      if (list.some((x) => x.type === b.type && x.value === value)) return err(409, 'conflict', 'binding already exists')
      const nb = { id: nextId(db), type: b.type, value }
      list.push(nb)
      return HttpResponse.json(nb, { status: 201 })
    })),
    http.delete('/v1/projects/:id/bindings', route(async ({ params, request }) => {
      const id = String(params.id)
      const list = db.bindings[id]
      if (!list) return notFound('project')
      const b = await body<Binding>(request)
      const before = list.length
      db.bindings[id] = list.filter((x) => !(x.type === b.type && x.value === (b.value ?? '')))
      return db.bindings[id]!.length === before ? notFound('binding') : new HttpResponse(null, { status: 204 })
    })),

    // ---- memories -----------------------------------------------------------
    http.get('/v1/projects/:id/memories', route(({ params, request }) => {
      const url = new URL(request.url)
      const pid = String(params.id)
      if (!withPerms(pid)) return notFound('project')
      const f = url.searchParams
      const status = f.get('status') || 'active'
      const q = (f.get('q') || '').toLowerCase()
      const items = db.memories
        .filter((m) => m.project_id === pid && m.status === status)
        .filter((m) => !f.get('kind') || m.kind === f.get('kind'))
        .filter((m) => !f.get('mode') || m.mode === f.get('mode'))
        .filter((m) => !f.get('trust') || m.trust === f.get('trust'))
        .filter((m) => !q || m.content.toLowerCase().includes(q))
        .sort((a, b) => b.updated_at.localeCompare(a.updated_at))
      return HttpResponse.json(page(items, url))
    })),
    http.post('/v1/projects/:id/memories', route(async ({ params, request }) => {
      const pid = String(params.id)
      const p = withPerms(pid)
      if (!p) return notFound('project')
      if (p.archived_at) return err(409, 'conflict', 'project is archived')
      const b = await body<CreateMemoryRequest>(request)
      const content = (b.content ?? '').trim()
      if (!content) return invalid('content must not be empty')
      if (Array.from(content).length > 4000) return invalid(`content is ${Array.from(content).length} characters; the limit is 4000`)
      const now = nowISO()
      const m: Memory = {
        id: nextId(db), project_id: pid, content, content_hash: hash(content), kind: b.kind, mode: b.mode, status: 'active', trust: 'human',
        scope: b.scope ?? {}, source: {}, created_by: userActor(), version: 1, use_count: 0, created_at: now, updated_at: now,
      }
      db.memories.push(m)
      pushVersion(m, 'create', userActor())
      db.index.pending += 1
      refreshIndex(db)
      return HttpResponse.json(m, { status: 201 })
    })),
    http.get('/v1/memories/:id', route(({ params }) => {
      const m = findMemory(String(params.id))
      return m ? HttpResponse.json(m) : notFound('memory')
    })),
    http.patch('/v1/memories/:id', route(async ({ params, request }) => {
      const m = findMemory(String(params.id))
      if (!m) return notFound('memory')
      const b = await body<UpdateMemoryRequest>(request)
      if (b.expected_version !== undefined && b.expected_version !== m.version) {
        return err(409, 'conflict', `memory is at version ${m.version}, not ${b.expected_version}`)
      }
      if (b.content !== undefined) {
        const c = b.content.trim()
        if (!c) return invalid('content must not be empty')
        if (Array.from(c).length > 4000) return invalid('content exceeds 4000 characters')
        m.content = c
      }
      if (b.kind) m.kind = b.kind
      if (b.mode) m.mode = b.mode
      if (b.scope) m.scope = b.scope
      m.trust = 'human'
      bump(m)
      pushVersion(m, 'update', userActor(), b.reason ?? '')
      return HttpResponse.json(m)
    })),
    http.post('/v1/memories/:id/archive', route(async ({ params, request }) => {
      const m = findMemory(String(params.id))
      if (!m) return notFound('memory')
      const b = await body<{ reason?: string }>(request)
      m.status = 'archived'
      bump(m)
      pushVersion(m, 'archive', userActor(), b.reason ?? '')
      refreshIndex(db)
      return HttpResponse.json(m)
    })),
    http.delete('/v1/memories/:id', route(({ params }) => {
      const id = String(params.id)
      if (!findMemory(id)) return notFound('memory')
      db.memories = db.memories.filter((m) => m.id !== id)
      db.versions = db.versions.filter((v) => v.memory_id !== id)
      refreshIndex(db)
      return new HttpResponse(null, { status: 204 })
    })),
    http.get('/v1/memories/:id/versions', route(({ params }) => {
      const id = String(params.id)
      if (!findMemory(id)) return notFound('memory')
      const items = db.versions.filter((v) => v.memory_id === id).sort((a, b) => b.version - a.version)
      return HttpResponse.json({ items })
    })),
    http.post('/v1/memories/:id/restore', route(async ({ params, request }) => {
      const m = findMemory(String(params.id))
      if (!m) return notFound('memory')
      const { version } = await body<{ version: number }>(request)
      if (version === 0) {
        if (m.status !== 'archived' && m.status !== 'deleted') return err(409, 'conflict', 'memory is not archived')
        m.status = 'active'
      } else {
        const v = db.versions.find((x) => x.memory_id === m.id && x.version === version)
        if (!v) return notFound('version')
        m.content = v.snapshot.content
        m.kind = v.snapshot.kind
        m.mode = v.snapshot.mode
        m.scope = v.snapshot.scope
        m.status = 'active'
      }
      bump(m)
      pushVersion(m, 'restore', userActor(), version ? `restore v${version}` : '')
      refreshIndex(db)
      return HttpResponse.json(m)
    })),
    http.post('/v1/memories/:id/confirm', route(({ params }) => {
      const m = findMemory(String(params.id))
      if (!m) return notFound('memory')
      m.trust = 'human'
      bump(m)
      pushVersion(m, 'approve', userActor(), 'confirmed')
      return HttpResponse.json(m)
    })),

    // ---- reviews ------------------------------------------------------------
    http.get('/v1/reviews', route(({ request }) => {
      const url = new URL(request.url)
      const status = url.searchParams.get('status') || 'pending'
      const pid = url.searchParams.get('project_id')
      const items = db.reviews
        .filter((r) => r.status === status && (!pid || r.project_id === pid))
        .map((r) => ({ ...r, current: r.memory_id ? (findMemory(r.memory_id) ?? null) : null }))
        .sort((a, b) => b.created_at.localeCompare(a.created_at))
      return HttpResponse.json(page(items, url))
    })),
    http.post('/v1/reviews/:id/approve', route(async ({ params, request }) => {
      const r = db.reviews.find((x) => x.id === String(params.id))
      if (!r) return notFound('review')
      if (r.status !== 'pending') return err(409, 'conflict', `review is ${r.status}`)
      const b = await body<ApproveReviewRequest>(request)
      const content = b.edited_content ?? r.proposed.content
      if (r.action === 'add') {
        const now = nowISO()
        const m: Memory = {
          id: nextId(db), project_id: r.project_id, content: content ?? '', content_hash: hash(content ?? ''), kind: r.proposed.kind ?? 'note',
          mode: r.proposed.mode ?? 'auto', status: 'active', trust: 'human', scope: r.proposed.scope ?? {},
          source: r.proposed_by.type === 'agent' ? { agent_id: r.proposed_by.id } : {}, created_by: r.proposed_by, version: 1, use_count: 0, created_at: now, updated_at: now,
        }
        db.memories.push(m)
        pushVersion(m, 'approve', userActor(), b.note ?? '')
        r.memory_id = m.id
      } else {
        const m = r.memory_id ? findMemory(r.memory_id) : undefined
        if (!m) return notFound('memory')
        if (r.action === 'archive') m.status = 'archived'
        else if (r.action === 'delete') m.status = 'deleted'
        else {
          if (content !== undefined) m.content = content
          if (r.proposed.kind) m.kind = r.proposed.kind
          if (r.proposed.mode) m.mode = r.proposed.mode
          m.status = 'active'
        }
        m.trust = 'human'
        bump(m)
        pushVersion(m, 'approve', userActor(), b.note ?? r.reason)
      }
      r.status = 'approved'
      refreshIndex(db)
      return HttpResponse.json(r)
    })),
    http.post('/v1/reviews/:id/reject', route(({ params }) => {
      const r = db.reviews.find((x) => x.id === String(params.id))
      if (!r) return notFound('review')
      if (r.status !== 'pending') return err(409, 'conflict', `review is ${r.status}`)
      r.status = 'rejected'
      return HttpResponse.json(r)
    })),

    // ---- agents -------------------------------------------------------------
    http.get('/v1/agents', route(({ request }) => HttpResponse.json(page(db.agents, new URL(request.url))))),
    http.post('/v1/agents', route(async ({ request }) => {
      const b = await body<CreateAgentRequest>(request)
      if (!b.name?.trim()) return invalid('agent name must not be empty')
      if (db.agents.some((a) => a.name === b.name.trim())) return err(409, 'conflict', `agent "${b.name}" already exists`)
      const a = { id: nextId(db), user_id: db.user.id, name: b.name.trim(), harness: b.harness ?? '', description: b.description ?? '', created_at: nowISO(), updated_at: nowISO() }
      db.agents.push(a)
      db.grants[a.id] = []
      return HttpResponse.json(a, { status: 201 })
    })),
    http.get('/v1/agents/:id', route(({ params }) => {
      const a = db.agents.find((x) => x.id === String(params.id))
      return a ? HttpResponse.json(a) : notFound('agent')
    })),
    http.patch('/v1/agents/:id', route(async ({ params, request }) => {
      const a = db.agents.find((x) => x.id === String(params.id))
      if (!a) return notFound('agent')
      const b = await body<UpdateAgentRequest>(request)
      if (b.name !== undefined) {
        if (!b.name.trim()) return invalid('agent name must not be empty')
        a.name = b.name.trim()
      }
      if (b.description !== undefined) a.description = b.description
      if (b.disabled === true) a.disabled_at = nowISO()
      if (b.disabled === false) delete a.disabled_at
      a.updated_at = nowISO()
      return HttpResponse.json(a)
    })),
    http.delete('/v1/agents/:id', route(({ params }) => {
      const id = String(params.id)
      if (!db.agents.some((a) => a.id === id)) return notFound('agent')
      db.agents = db.agents.filter((a) => a.id !== id)
      db.keys = db.keys.filter((k) => k.agent_id !== id)
      delete db.grants[id]
      return new HttpResponse(null, { status: 204 })
    })),
    http.get('/v1/agents/:id/keys', route(({ params }) => {
      const id = String(params.id)
      if (!db.agents.some((a) => a.id === id)) return notFound('agent')
      return HttpResponse.json({ items: db.keys.filter((k) => k.agent_id === id) })
    })),
    http.post('/v1/agents/:id/keys', route(async ({ params, request }) => {
      const id = String(params.id)
      if (!db.agents.some((a) => a.id === id)) return notFound('agent')
      const b = await body<{ name?: string }>(request)
      const alphabet = 'ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789'
      let secret = ''
      for (let i = 0; i < 40; i++) secret += alphabet[Math.floor(Math.random() * alphabet.length)]
      const key = `qp_${secret}`
      const k = { id: nextId(db), agent_id: id, name: b.name ?? '', prefix: key.slice(0, 7), created_at: nowISO() }
      db.keys.push(k)
      return HttpResponse.json({ key, id: k.id, prefix: k.prefix }, { status: 201 })
    })),
    http.delete('/v1/agents/:id/keys/:keyId', route(({ params }) => {
      const k = db.keys.find((x) => x.id === String(params.keyId) && x.agent_id === String(params.id))
      if (!k) return notFound('key')
      k.revoked_at = nowISO()
      return new HttpResponse(null, { status: 204 })
    })),
    http.get('/v1/agents/:id/grants', route(({ params }) => {
      const g = db.grants[String(params.id)]
      return g ? HttpResponse.json(g as JsonBodyType) : notFound('agent')
    })),
    http.put('/v1/agents/:id/grants', route(async ({ params, request }) => {
      const id = String(params.id)
      if (!db.grants[id]) return notFound('agent')
      const b = await body<GrantEntry[]>(request)
      if (!Array.isArray(b)) return invalid('body must be an array of grants')
      for (const g of b) if (!withPerms(g.project_id)) return invalid(`unknown project ${g.project_id}`)
      db.grants[id] = b.filter((g) => g.perms.length > 0)
      return HttpResponse.json(db.grants[id] as JsonBodyType)
    })),

    // ---- search, index, providers ------------------------------------------
    http.post('/v1/search', route(async ({ request }) => {
      const b = await body<SearchRequest>(request)
      const q = (b.query ?? '').trim().toLowerCase()
      if (!q) return invalid('query must not be empty')
      const terms = q.split(/\s+/).filter(Boolean)
      const hybrid = db.providers.embedding.provider !== 'none'
      const scored = db.memories
        .filter((m) => m.status === 'active')
        .filter((m) => !b.project_ids?.length || b.project_ids.includes(m.project_id))
        .filter((m) => !b.kinds?.length || b.kinds.includes(m.kind))
        .map((m) => ({ m, hits: terms.filter((t) => m.content.toLowerCase().includes(t)).length }))
        .filter((x) => x.hits > 0)
        .sort((a, b) => b.hits - a.hits || b.m.use_count - a.m.use_count)
        .slice(0, b.limit ?? 10)
      const items: SearchHit[] = scored.map((x, i) => {
        const vr = hybrid ? ((i * 7 + 2) % scored.length) + 1 : undefined
        const score = 1 / (60 + i + 1) + (vr ? 1 / (60 + vr) : 0)
        return {
          memory: x.m,
          score: Number(score.toFixed(4)),
          signals: hybrid ? { fts_rank: i + 1, vector_rank: vr, vector_score: Number((0.9 - i * 0.04).toFixed(2)) } : { fts_rank: i + 1 },
        }
      })
      return HttpResponse.json({ mode: hybrid ? 'hybrid' : 'keyword', items })
    })),
    http.get('/v1/index/status', route(() => {
      const ix = db.index
      if (ix.rebuilding) {
        ix.indexed = Math.min(ix.total, ix.indexed + Math.max(1, Math.ceil(ix.total / 4)))
        ix.pending = ix.total - ix.indexed
        if (ix.indexed >= ix.total) {
          ix.rebuilding = false
          ix.failed = 0
        }
      }
      return HttpResponse.json(ix)
    })),
    http.post('/v1/index/rebuild', route(() => {
      if (db.providers.embedding.provider === 'none') return err(409, 'conflict', 'no embedding provider configured')
      refreshIndex(db)
      db.index = { ...db.index, rebuilding: true, indexed: 0, pending: db.index.total, failed: 0 }
      return HttpResponse.json({ ok: true }, { status: 202 })
    })),
    http.get('/v1/settings/providers', route(() => HttpResponse.json(db.providers))),
    http.put('/v1/settings/providers', route(async ({ request }) => {
      const b = await body<ProviderSettingsUpdate>(request)
      for (const kind of ['llm', 'embedding'] as const) {
        const s = b[kind]
        if (!s || !['openai', 'gemini', 'none'].includes(s.provider)) return invalid(`${kind}.provider: want openai|gemini|none`)
        if (s.provider !== 'none' && !s.model?.trim()) return invalid(`${kind}.model must not be empty`)
      }
      if (b.embedding.provider !== 'none' && !(b.embedding.dim > 0)) return invalid('embedding.dim must be > 0')
      const keySet = (kind: 'llm' | 'embedding') =>
        b[kind].provider === 'none' ? false : b[kind].api_key !== undefined ? b[kind].api_key !== '' : db.providers[kind].api_key_set
      db.providers = {
        llm: { provider: b.llm.provider, base_url: b.llm.base_url ?? '', model: b.llm.model ?? '', api_key_set: keySet('llm') },
        embedding: { provider: b.embedding.provider, base_url: b.embedding.base_url ?? '', model: b.embedding.model ?? '', dim: b.embedding.dim ?? 0, api_key_set: keySet('embedding') },
      }
      refreshIndex(db)
      return HttpResponse.json(db.providers)
    })),
    http.post('/v1/settings/providers/test', route(async ({ request }) => {
      const { kind } = await body<{ kind: 'llm' | 'embedding' }>(request)
      const s = db.providers[kind]
      if (!s) return invalid('kind: want llm|embedding')
      if (s.provider === 'none') return HttpResponse.json({ ok: false, latency_ms: 0, detail: 'provider is none' })
      if (!s.api_key_set) return HttpResponse.json({ ok: false, latency_ms: 0, detail: '401 from provider: missing API key' })
      return HttpResponse.json({ ok: true, latency_ms: 120 + Math.floor(Math.random() * 240), detail: `${s.provider} ${s.model}` })
    })),

    // Anything else under /v1 is a 404, like the real server.
    http.all('/v1/*', route(({ request }) => err(404, 'not_found', `no route for ${request.method} ${new URL(request.url).pathname}`), { public: true })),
  ]
}
