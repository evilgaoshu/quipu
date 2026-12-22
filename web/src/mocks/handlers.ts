// MSW handlers implementing docs/api.md (v1, finalized) against the in-memory
// MockDB. Only what the Web UI uses (user principal, cookie session).

import { delay, http, HttpResponse, type HttpResponseResolver } from 'msw'
import type {
  Actor,
  ApproveReviewRequest,
  BindingType,
  CreateAgentRequest,
  CreateMemoryRequest,
  CreateProjectRequest,
  Grant,
  GrantEntry,
  Memory,
  MemoryStatus,
  MemoryVersion,
  ProjectSettings,
  ProjectWithPerms,
  ProviderSettingsUpdate,
  Review,
  SearchHit,
  SearchRequest,
  UpdateAgentRequest,
  UpdateMemoryRequest,
  UpdateProjectRequest,
  VersionOp,
} from '../api/types'
import { defaultSettings, hash, nextId, nowISO, refreshDerived, refreshIndex, type MockDB } from './db'
import { createV02Handlers } from './handlers_v02'
import { createV03Handlers } from './handlers_v03'
import { createMFAHandlers, requiredActions } from './handlers_mfa'
import { createSessionHandlers, openMockWebSession, reauthExpiresAt, requireReauth } from './handlers_sessions'
import { access, body, conflict, err, invalid, noContent, notFound, page } from './respond'

export type Ctx = { db: MockDB; latency: number }

const ALL_PERMS = ['read', 'inject', 'write', 'update', 'delete'] as const

function normalizeRemote(r: string): string {
  return r
    .trim()
    .replace(/^(https?:\/\/|ssh:\/\/|git:\/\/)/i, '')
    .replace(/^[^@/]+@/, '')
    .replace(/^([^/:]+):(?!\d)/, '$1/')
    .replace(/\.git$/, '')
    .replace(/\/$/, '')
}

export function createHandlers(ctx: Ctx) {
  const { db } = ctx
  const me = (): Actor => ({ type: 'user', id: db.user.id })

  // Wraps a resolver with latency, session and CSRF checks.
  function route(resolver: HttpResponseResolver, opts: { public?: boolean } = {}): HttpResponseResolver {
    return async (info) => {
      if (ctx.latency) await delay(ctx.latency)
      refreshDerived(db)
      if (!opts.public) {
        if (!db.session.loggedIn) return err(401, 'unauthenticated', 'authentication required')
        const m = info.request.method
        if (m !== 'GET' && m !== 'HEAD' && info.request.headers.get('X-CSRF-Token') !== db.session.csrf) {
          return err(403, 'csrf_failed', 'missing or invalid CSRF token')
        }
      }
      return resolver(info)
    }
  }

  const project = (id: string) => db.projects.find((p) => p.id === id)
  const findMemory = (id: string) => db.memories.find((m) => m.id === id)
  function pushVersion(m: Memory, op: VersionOp, reason = '') {
    const v: MemoryVersion = { id: nextId(db), memory_id: m.id, version: m.version, op, snapshot: { ...m }, actor: me(), reason, created_at: nowISO() }
    db.versions.push(v)
  }
  function bump(m: Memory) {
    m.version += 1
    m.updated_at = nowISO()
    m.content_hash = hash(m.content)
  }
  function view(r: Review): Review {
    const current = r.memory_id ? (findMemory(r.memory_id) ?? null) : null
    const decider = r.decided_by ? db.users.find((u) => u.id === r.decided_by)?.username : undefined
    return { ...r, current, stale: Boolean(current && r.action !== 'add' && r.base_version && current.version !== r.base_version), ...(decider ? { decided_by_name: decider } : {}) }
  }
  function setStatus(m: Memory, status: MemoryStatus, op: VersionOp, reason = '') {
    m.status = status
    if (status === 'deleted') m.deleted_at = nowISO()
    else delete m.deleted_at
    bump(m)
    pushVersion(m, op, reason)
    refreshIndex(db)
  }

  return [
    // v0.3 first: it refines a few v0.2 routes (injection log, sessions).
    ...createV03Handlers({ db, route, me }),
    ...createMFAHandlers({ db, route }),
    ...createSessionHandlers({ db, route }),

    // ---- health -------------------------------------------------------------
    http.get(
      '/healthz',
      route(() => HttpResponse.json({ status: 'ok', version: db.version, api_version: '1', db: 'ok' }), { public: true }),
    ),

    // ---- demo ---------------------------------------------------------------
    http.get(
      '/v1/demo',
      route(() => {
        if (!db.demo.enabled) return HttpResponse.json({ enabled: false })
        return HttpResponse.json({
          enabled: true,
          banner: {
            en: db.demo.banner?.en || 'This is a live demo — data resets every hour.',
            zh: db.demo.banner?.zh || '这是演示站，数据每小时清空',
          },
          ...(db.demo.credentials?.username
            ? {
                credentials: {
                  username: db.demo.credentials.username,
                  ...(db.demo.credentials.password ? { password: db.demo.credentials.password } : {}),
                },
              }
            : {}),
          ...(db.demo.tour ? { tour: db.demo.tour } : {}),
        })
      }, { public: true }),
    ),

    // ---- auth ---------------------------------------------------------------
    http.post(
      '/v1/auth/login',
      route(async ({ request }) => {
        if (db.failedLogins >= 5) return err(429, 'rate_limited', 'too many failed logins', { 'Retry-After': '30' })
        const b = await body<{ username?: string; password?: string }>(request)
        const u = db.users.find((x) => x.username === b.username?.toLowerCase())
        const want = u ? (u.id === db.users[0]?.id ? db.password : db.passwords[u.id]) : undefined
        if (!u || u.disabled_at || !want || b.password !== want) {
          db.failedLogins++
          return err(401, 'unauthenticated', 'invalid username or password')
        }
        db.failedLogins = 0
        if (db.mfa[u.id]?.enabled) {
          db.mfaChallenge = { token: `qm_${nextId(db)}`, userId: u.id }
          return HttpResponse.json(
            { mfa_required: true, mfa_token: db.mfaChallenge.token, expires_at: new Date(Date.now() + 5 * 60e3).toISOString(), methods: ['totp', 'recovery_code'] },
            { status: 202 },
          )
        }
        db.user = u
        db.session.loggedIn = true
        openMockWebSession(db, db.user.id, false, request.headers.get('User-Agent') ?? '')
        const required_actions = requiredActions(db)
        return HttpResponse.json({
          user: db.user,
          csrf_token: db.session.csrf,
          expires_at: new Date(Date.now() + 30 * 864e5).toISOString(),
          ...(required_actions.length ? { required_actions } : {}),
        })
      }, { public: true }),
    ),
    http.post(
      '/v1/auth/demo',
      route(({ request }) => {
        if (!db.demo.enabled) return err(404, 'not_found', 'demo mode is not enabled')
        const demoUsername = db.demo.credentials?.username?.toLowerCase()
        const u = (demoUsername ? db.users.find((x) => x.username === demoUsername) : undefined) ?? db.users[0]
        if (!u || u.disabled_at) return err(401, 'unauthenticated', 'demo account unavailable')
        db.user = u
        db.session.loggedIn = true
        openMockWebSession(db, db.user.id, false, request.headers.get('User-Agent') ?? '')
        return HttpResponse.json({
          user: db.user,
          csrf_token: db.session.csrf,
          expires_at: new Date(Date.now() + 30 * 864e5).toISOString(),
        })
      }, { public: true }),
    ),
    http.post(
      '/v1/auth/local-ticket',
      route(async ({ request }) => {
        if (db.localTicketForbidden) return err(403, 'forbidden', 'local ticket login requires direct loopback connection')
        const b = await body<{ ticket?: string }>(request)
        const raw = b.ticket?.trim()
        const entry = raw ? db.localTickets[raw] : undefined
        if (!entry || entry.used || entry.expiresAt <= Date.now()) {
          return err(401, 'unauthenticated', 'invalid or expired login ticket')
        }
        entry.used = true
        const u = db.users.find((x) => x.id === entry.userId) ?? db.users[0]
        if (!u || u.disabled_at) return err(401, 'unauthenticated', 'account disabled')
        db.user = u
        db.session.loggedIn = true
        openMockWebSession(db, db.user.id, false, request.headers.get('User-Agent') ?? '')
        const required_actions = requiredActions(db)
        return HttpResponse.json({
          user: db.user,
          csrf_token: db.session.csrf,
          expires_at: new Date(Date.now() + 30 * 864e5).toISOString(),
          ...(required_actions.length ? { required_actions } : {}),
        })
      }, { public: true }),
    ),
    http.post(
      '/v1/auth/logout',
      route(({ request }) => {
        if (db.session.loggedIn && request.headers.get('X-CSRF-Token') !== db.session.csrf) return err(403, 'csrf_failed', 'missing or invalid CSRF token')
        db.webSessions = db.webSessions.filter((s) => s.id !== db.currentWebSessionId)
        db.currentWebSessionId = ''
        db.session.loggedIn = false
        return noContent()
      }, { public: true }),
    ),
    http.get(
      '/v1/auth/me',
      route(() => {
        if (!db.session.loggedIn) return err(401, 'unauthenticated', 'authentication required')
        const reauthExp = reauthExpiresAt(db)
        return HttpResponse.json({
          principal: { type: 'user', user_id: db.user.id, username: db.user.username, is_admin: db.user.is_admin },
          user: db.user,
          csrf_token: db.session.csrf,
          ...(db.currentWebSessionId ? { session_id: db.currentWebSessionId } : {}),
          ...(reauthExp ? { reauth_expires_at: reauthExp } : {}),
          ...(requiredActions(db).length ? { required_actions: requiredActions(db) } : {}),
        })
      }, { public: true }),
    ),

    // ---- projects -----------------------------------------------------------
    http.get('/v1/projects', route(() => HttpResponse.json({ items: db.projects.map(access) }))),
    http.post(
      '/v1/projects',
      route(async ({ request }) => {
        const b = await body<CreateProjectRequest>(request)
        if (!b.name?.trim()) return invalid('project name must not be empty', 'name')
        const kind = b.kind ?? 'personal'
        if (kind === 'team') {
          if (!b.team_id) return invalid('team projects need team_id', 'team_id')
          const role = db.members.find((m) => m.team_id === b.team_id && m.user_id === db.user.id)?.role
          if (!db.teams.some((x) => x.id === b.team_id)) return notFound('team')
          if (role !== 'owner' && role !== 'admin') return err(403, 'forbidden', 'only team owners and admins can create team projects')
        }
        const owner = (p: ProjectWithPerms) => (kind === 'team' ? p.team_id === b.team_id : p.kind === 'personal')
        if (db.projects.some((p) => !p.archived_at && owner(p) && p.name.toLowerCase() === b.name.trim().toLowerCase())) return conflict(`project "${b.name}" already exists`, 'name')
        const p: ProjectWithPerms = {
          id: nextId(db), kind, ...(kind === 'team' ? { team_id: b.team_id! } : { owner_user_id: db.user.id }), name: b.name.trim(), description: b.description ?? '',
          perms: [...ALL_PERMS], can_manage: true, created_at: nowISO(), updated_at: nowISO(),
        }
        db.projects.push(p)
        db.settings[p.id] = kind === 'team' ? { ...defaultSettings(), extraction: 'review', agent_write_review: true, inject_trust: 'human' } : defaultSettings()
        db.bindings[p.id] = []
        return HttpResponse.json(access(p), { status: 201 })
      }),
    ),
    http.get('/v1/projects/:id', route(({ params }) => {
      const p = project(String(params.id))
      return p ? HttpResponse.json(access(p)) : notFound('project')
    })),
    http.patch('/v1/projects/:id', route(async ({ params, request }) => {
      const p = project(String(params.id))
      if (!p) return notFound('project')
      const b = await body<UpdateProjectRequest>(request)
      if (b.name !== undefined) {
        if (!b.name.trim()) return invalid('project name must not be empty', 'name')
        p.name = b.name.trim()
      }
      if (b.description !== undefined) p.description = b.description
      p.updated_at = nowISO()
      return HttpResponse.json(access(p))
    })),
    http.post('/v1/projects/:id/archive', route(({ params }) => {
      const p = project(String(params.id))
      if (!p) return notFound('project')
      p.archived_at = nowISO()
      p.perms = ['read']
      return HttpResponse.json(access(p))
    })),
    http.post('/v1/projects/:id/unarchive', route(({ params }) => {
      const p = project(String(params.id))
      if (!p) return notFound('project')
      delete p.archived_at
      p.perms = [...ALL_PERMS]
      return HttpResponse.json(access(p))
    })),
    http.get('/v1/projects/:id/settings', route(({ params }) => {
      const s = db.settings[String(params.id)]
      return s ? HttpResponse.json(s) : notFound('project')
    })),
    http.put('/v1/projects/:id/settings', route(async ({ params, request }) => {
      const id = String(params.id)
      if (!db.settings[id]) return notFound('project')
      // Whole replacement: omitted fields go back to defaults.
      const s: ProjectSettings = { ...defaultSettings(), ...(await body<Partial<ProjectSettings>>(request)) }
      const range = (v: number, min: number, max: number) => Number.isInteger(v) && v >= min && v <= max
      if (!range(s.inject_budget_tokens, 1, 100000) || !range(s.prompt_budget_tokens, 1, 100000)) return invalid('budgets must be 1..100000')
      if (!range(s.auto_inject_limit, 1, 100)) return invalid('auto_inject_limit must be 1..100')
      if (!['on', 'review', 'off'].includes(s.extraction)) return invalid('extraction: want on|review|off')
      if (!['any', 'human'].includes(s.inject_trust)) return invalid('inject_trust: want any|human')
      if (!['off', 'flag', 'demote'].includes(s.decay)) return invalid('decay: want off|flag|demote', 'decay')
      if (!range(s.decay_days, 1, 3650)) return invalid('decay_days must be 1..3650', 'decay_days')
      db.settings[id] = s
      return HttpResponse.json(s)
    })),
    http.get('/v1/projects/:id/bindings', route(({ params }) => {
      const list = db.bindings[String(params.id)]
      return list ? HttpResponse.json({ items: list }) : notFound('project')
    })),
    http.post('/v1/projects/:id/bindings', route(async ({ params, request }) => {
      const id = String(params.id)
      const list = db.bindings[id]
      if (!list) return notFound('project')
      const b = await body<{ type?: string; pattern?: string; value?: string }>(request)
      const type = (b.type === 'repo' ? 'git_remote' : b.type) as BindingType
      const raw = (b.pattern ?? b.value ?? '').trim()
      if (type !== 'git_remote' && type !== 'path') return invalid(`binding type "${b.type}": want git_remote|path`)
      if (!raw) return invalid('binding pattern must not be empty')
      if (type === 'path' && !raw.startsWith('/')) return invalid('path pattern must be absolute')
      const pattern = type === 'git_remote' ? normalizeRemote(raw) : raw
      if (list.some((x) => x.type === type && x.pattern === pattern)) return err(409, 'conflict', 'binding already exists')
      const nb = { id: nextId(db), project_id: id, type, pattern, created_at: nowISO() }
      list.push(nb)
      return HttpResponse.json(nb, { status: 201 })
    })),
    http.delete('/v1/projects/:id/bindings/:bid', route(({ params }) => {
      const id = String(params.id)
      const list = db.bindings[id]
      if (!list) return notFound('project')
      if (!list.some((b) => b.id === String(params.bid))) return notFound('binding')
      db.bindings[id] = list.filter((b) => b.id !== String(params.bid))
      return noContent()
    })),

    // ---- memories -----------------------------------------------------------
    http.get('/v1/projects/:id/memories', route(({ params, request }) => {
      const url = new URL(request.url)
      const pid = String(params.id)
      if (!project(pid)) return notFound('project')
      const f = url.searchParams
      const multi = (k: string) => (f.getAll(k).flatMap((v) => v.split(',')).filter(Boolean))
      const status = multi('status').length ? multi('status') : ['active']
      const q = (f.get('q') || '').toLowerCase()
      const match = (k: string, v: string) => !multi(k).length || multi(k).includes(v)
      const items = db.memories
        .filter((m) => m.project_id === pid && (status.includes('all') || status.includes(m.status)))
        .filter((m) => match('kind', m.kind) && match('mode', m.mode) && match('trust', m.trust))
        .filter((m) => !q || q.split(/\s+/).every((w) => m.content.toLowerCase().includes(w)))
        .filter((m) => !f.get('stale') || Boolean(m.stale) === (f.get('stale') === 'true'))
        .sort((a, b) => b.updated_at.localeCompare(a.updated_at))
      return HttpResponse.json(page(items, url))
    })),
    http.post('/v1/projects/:id/memories', route(async ({ params, request }) => {
      const pid = String(params.id)
      const p = project(pid)
      if (!p) return notFound('project')
      if (p.archived_at) return err(403, 'forbidden', 'project is archived')
      const b = await body<CreateMemoryRequest>(request)
      const content = (b.content ?? '').trim()
      if (!content) return invalid('content must not be empty', 'content')
      if (Array.from(content).length > 4000) return invalid(`content is ${Array.from(content).length} characters; the limit is 4000`, 'content')
      const now = nowISO()
      const src = b.source
        ? {
            ...(b.source.harness ? { harness: b.source.harness } : {}),
            ...(b.source.repo ? { repo: b.source.repo } : {}),
            ...(b.source.branch ? { branch: b.source.branch } : {}),
            ...(b.source.commit ? { commit: b.source.commit.toLowerCase() } : {}),
            ...(b.source.cwd ? { cwd: b.source.cwd } : {}),
            ...(b.source.excerpt ? { excerpt: b.source.excerpt, excerpt_status: 'available' as const } : {}),
          }
        : {}
      const m: Memory = {
        id: nextId(db), project_id: pid, content, content_hash: hash(content), kind: b.kind, mode: b.mode ?? 'auto', status: 'active', trust: 'human',
        scope: b.scope ?? {}, source: src, created_by: me(), version: 1, use_count: 0, created_at: now, updated_at: now,
      }
      db.memories.push(m)
      pushVersion(m, 'create', b.reason ?? '')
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
        if (!c) return invalid('content must not be empty', 'content')
        if (Array.from(c).length > 4000) return invalid('content exceeds 4000 characters', 'content')
        m.content = c
      }
      if (b.kind) m.kind = b.kind
      if (b.mode) m.mode = b.mode
      if (b.scope) m.scope = b.scope
      m.trust = 'human'
      bump(m)
      pushVersion(m, 'update', b.reason ?? '')
      return HttpResponse.json(m)
    })),
    http.post('/v1/memories/:id/archive', route(async ({ params, request }) => {
      const m = findMemory(String(params.id))
      if (!m) return notFound('memory')
      if (m.status === 'archived') return err(409, 'conflict', 'memory is already archived')
      setStatus(m, 'archived', 'archive', (await body<{ reason?: string }>(request)).reason)
      return HttpResponse.json(m)
    })),
    http.post('/v1/memories/:id/delete', route(async ({ params, request }) => {
      const m = findMemory(String(params.id))
      if (!m) return notFound('memory')
      if (m.status === 'deleted') return err(409, 'conflict', 'memory is already deleted')
      setStatus(m, 'deleted', 'delete', (await body<{ reason?: string }>(request)).reason)
      return HttpResponse.json(m)
    })),
    http.delete('/v1/memories/:id', route(({ params }) => {
      const id = String(params.id)
      if (!findMemory(id)) return notFound('memory')
      db.memories = db.memories.filter((m) => m.id !== id)
      db.versions = db.versions.filter((v) => v.memory_id !== id)
      db.reviews = db.reviews.filter((r) => r.memory_id !== id)
      db.relations = db.relations.filter((r) => r.from_id !== id && r.to_id !== id)
      refreshIndex(db)
      return noContent()
    })),
    http.get('/v1/memories/:id/versions', route(({ params }) => {
      const id = String(params.id)
      if (!findMemory(id)) return notFound('memory')
      const nameOf = (a: Actor) => (a.type === 'user' ? db.users.find((u) => u.id === a.id)?.username : a.type === 'agent' ? db.agents.find((x) => x.id === a.id)?.name : undefined) ?? ''
      return HttpResponse.json({ items: db.versions.filter((v) => v.memory_id === id).sort((a, b) => b.version - a.version).map((v) => ({ ...v, actor_name: nameOf(v.actor) })) })
    })),
    http.post('/v1/memories/:id/restore', route(async ({ params, request }) => {
      const m = findMemory(String(params.id))
      if (!m) return notFound('memory')
      const { version, reason } = await body<{ version: number; reason?: string }>(request)
      const history = db.versions.filter((x) => x.memory_id === m.id).sort((a, b) => b.version - a.version)
      // Same semantics as the server: the snapshot's status is restored too
      // (deleted becomes active); version 0 = latest non-deleted version.
      const v = version === 0 ? history.find((x) => x.snapshot.status !== 'deleted') : history.find((x) => x.version === version)
      if (!v) return notFound('version')
      m.content = v.snapshot.content
      m.kind = v.snapshot.kind
      m.mode = v.snapshot.mode
      m.scope = v.snapshot.scope
      m.status = v.snapshot.status === 'deleted' ? 'active' : v.snapshot.status
      delete m.deleted_at
      bump(m)
      pushVersion(m, 'restore', reason ?? (version ? `restore v${version}` : ''))
      refreshIndex(db)
      return HttpResponse.json(m)
    })),
    http.post('/v1/memories/:id/confirm', route(({ params }) => {
      const m = findMemory(String(params.id))
      if (!m) return notFound('memory')
      if (m.status === 'pending') return err(409, 'conflict', 'memory is pending review')
      if (m.trust === 'human') return HttpResponse.json(m)
      m.trust = 'human'
      bump(m)
      pushVersion(m, 'confirm')
      return HttpResponse.json(m)
    })),

    http.post('/v1/memories/:id/unarchive', route(async ({ params, request }) => {
      const m = findMemory(String(params.id))
      if (!m) return notFound('memory')
      if (m.status !== 'archived') return conflict(`memory is ${m.status}, not archived`)
      if (project(m.project_id)?.archived_at) return err(403, 'forbidden', 'project is archived')
      setStatus(m, 'active', 'restore', (await body<{ reason?: string }>(request)).reason)
      return HttpResponse.json(m)
    })),
    http.post('/v1/memories/:id/promote', route(async ({ params, request }) => {
      const m = findMemory(String(params.id))
      if (!m) return notFound('memory')
      const b = await body<{ project_id?: string; archive_source?: boolean; reason?: string }>(request)
      const target = b.project_id ? project(b.project_id) : undefined
      if (!target) return b.project_id ? notFound('project') : invalid('project_id is required', 'project_id')
      if (target.kind !== 'team' || target.id === m.project_id) return invalid('promote into a team project other than the source', 'project_id')
      if (!target.perms.includes('write') || target.archived_at) return err(403, 'forbidden', 'no write permission in the target project')
      if (m.status !== 'active') return conflict(`memory is ${m.status}; only active memories can be promoted`)
      if (db.memories.some((x) => x.project_id === target.id && (x.status === 'active' || x.status === 'pending') && x.content_hash === hash(m.content))) {
        return conflict('the target project already has a memory with this content')
      }
      const now = nowISO()
      const ref = { memory_id: m.id, project_id: m.project_id, at: now, actor: me() }
      const copy: Memory = {
        ...m, id: nextId(db), project_id: target.id, trust: 'human', status: 'active', version: 1, use_count: 0, created_by: me(),
        created_at: now, updated_at: now, promoted_from: ref,
      }
      delete copy.promoted_to
      delete copy.last_used_at
      db.memories.push(copy)
      pushVersion(copy, 'create', b.reason || `promoted from m:${m.id}`)
      m.promoted_to = [...(m.promoted_to ?? []), { memory_id: copy.id, project_id: target.id, at: now, actor: me() }]
      if (b.archive_source) setStatus(m, 'archived', 'archive', b.reason ?? 'promoted')
      refreshIndex(db)
      return HttpResponse.json({ memory: copy, source: m }, { status: 201 })
    })),

    // ---- reviews ------------------------------------------------------------
    http.get('/v1/reviews', route(({ request }) => {
      const url = new URL(request.url)
      const status = url.searchParams.get('status') || 'pending'
      const pid = url.searchParams.get('project_id')
      const mid = url.searchParams.get('memory_id')
      const items = db.reviews
        .filter((r) => (status === 'all' || r.status === status) && (!pid || r.project_id === pid) && (!mid || r.memory_id === mid))
        .sort((a, b) => b.created_at.localeCompare(a.created_at))
        .map(view)
      return HttpResponse.json(page(items, url))
    })),
    http.get('/v1/reviews/count', route(({ request }) => {
      const pid = new URL(request.url).searchParams.get('project_id')
      const by_project: Record<string, number> = {}
      for (const r of db.reviews) {
        if (r.status !== 'pending' || (pid && r.project_id !== pid)) continue
        if (!project(r.project_id)?.can_manage) continue
        by_project[r.project_id] = (by_project[r.project_id] ?? 0) + 1
      }
      return HttpResponse.json({ pending: Object.values(by_project).reduce((a, b) => a + b, 0), by_project })
    })),
    http.get('/v1/reviews/:id', route(({ params }) => {
      const r = db.reviews.find((x) => x.id === String(params.id))
      return r ? HttpResponse.json(view(r)) : notFound('review')
    })),
    http.post('/v1/reviews/:id/approve', route(async ({ params, request }) => {
      const r = db.reviews.find((x) => x.id === String(params.id))
      if (!r) return notFound('review')
      if (r.status !== 'pending') return err(409, 'conflict', `review is ${r.status}`)
      const m = r.memory_id ? findMemory(r.memory_id) : undefined
      if (!m) return notFound('memory')
      const b = await body<ApproveReviewRequest>(request)
      if (b.edited_content !== undefined && r.action !== 'add' && r.action !== 'update') return invalid('edited_content only applies to add and update')
      const content = b.edited_content ?? r.proposed.content
      if (r.action === 'archive') m.status = 'archived'
      else if (r.action === 'delete') m.status = 'deleted'
      else {
        if (content !== undefined) m.content = content
        if (r.proposed.kind) m.kind = r.proposed.kind
        if (r.proposed.mode) m.mode = r.proposed.mode
        if (r.proposed.scope) m.scope = r.proposed.scope
        m.status = 'active'
      }
      m.trust = 'human'
      bump(m)
      pushVersion(m, r.action === 'add' ? 'approve' : r.action === 'update' ? 'update' : r.action === 'unarchive' ? 'restore' : r.action, b.note ?? r.reason)
      Object.assign(r, { status: 'approved', decided_by: db.user.id, decided_at: nowISO(), ...(b.note ? { decision_note: b.note } : {}) })
      if (r.action === 'add') {
        // v0.3: proposed relations are recorded on approval; supersede:false links instead.
        const note = `approved in review ${r.id}`
        if (r.proposed.supersedes?.length) r.supersede = b.supersede !== false
        for (const to of r.proposed.supersedes ?? []) db.relations.push({ from_id: m.id, to_id: to, type: b.supersede === false ? 'related' : 'supersedes', created_by: me(), note, created_at: nowISO() })
        for (const to of r.proposed.related ?? []) db.relations.push({ from_id: m.id, to_id: to, type: 'related', created_by: me(), note, created_at: nowISO() })
      }
      refreshIndex(db)
      return HttpResponse.json({ review: view(r), memory: m })
    })),
    http.post('/v1/reviews/:id/reject', route(async ({ params, request }) => {
      const r = db.reviews.find((x) => x.id === String(params.id))
      if (!r) return notFound('review')
      if (r.status !== 'pending') return err(409, 'conflict', `review is ${r.status}`)
      const b = await body<{ note?: string }>(request)
      const m = r.memory_id ? findMemory(r.memory_id) : undefined
      if (m && r.action === 'add') setStatus(m, 'deleted', 'reject', b.note ?? '')
      Object.assign(r, { status: 'rejected', decided_by: db.user.id, decided_at: nowISO(), ...(b.note ? { decision_note: b.note } : {}) })
      return HttpResponse.json({ review: view(r), memory: m })
    })),

    // ---- agents -------------------------------------------------------------
    http.get('/v1/agents', route(() => HttpResponse.json({ items: db.agents }))),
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
      if (b.harness !== undefined) a.harness = b.harness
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
      return noContent()
    })),
    http.get('/v1/agents/:id/keys', route(({ params }) => {
      const id = String(params.id)
      if (!db.agents.some((a) => a.id === id)) return notFound('agent')
      return HttpResponse.json({ items: db.keys.filter((k) => k.agent_id === id) })
    })),
    http.post('/v1/agents/:id/keys', route(async ({ params, request }) => {
      const id = String(params.id)
      if (!db.agents.some((a) => a.id === id)) return notFound('agent')
      const stepUp = requireReauth(db)
      if (stepUp) return stepUp
      const b = await body<{ name?: string }>(request)
      const alphabet = 'ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789'
      let secret = ''
      for (let i = 0; i < 40; i++) secret += alphabet[Math.floor(Math.random() * alphabet.length)]
      const key = `qp_${secret}`
      const k = { id: nextId(db), agent_id: id, name: b.name ?? '', prefix: key.slice(0, 7), created_at: nowISO() }
      db.keys.push(k)
      return HttpResponse.json({ key, ...k }, { status: 201 })
    })),
    http.delete('/v1/agents/:id/keys/:keyId', route(({ params }) => {
      const k = db.keys.find((x) => x.id === String(params.keyId) && x.agent_id === String(params.id))
      if (!k) return notFound('key')
      k.revoked_at ??= nowISO()
      return noContent()
    })),
    http.get('/v1/agents/:id/grants', route(({ params }) => {
      const g = db.grants[String(params.id)]
      return g ? HttpResponse.json({ items: g }) : notFound('agent')
    })),
    http.put('/v1/agents/:id/grants', route(async ({ params, request }) => {
      const id = String(params.id)
      if (!db.grants[id]) return notFound('agent')
      const raw = await body<{ grants?: GrantEntry[] } | GrantEntry[]>(request)
      const list = Array.isArray(raw) ? raw : raw.grants
      if (!Array.isArray(list)) return invalid('want {"grants":[...]}')
      for (const g of list) if (!project(g.project_id)) return notFound(`project ${g.project_id}`)
      const now = nowISO()
      db.grants[id] = list
        .filter((g) => g.perms.length > 0)
        .map((g): Grant => {
          const role = project(g.project_id)!.perms
          return { agent_id: id, project_id: g.project_id, perms: g.perms, effective: g.perms.filter((p) => p === 'sessions' || role.includes(p)), created_at: now, updated_at: now }
        })
      return HttpResponse.json({ items: db.grants[id] })
    })),

    // ---- search, index, providers ------------------------------------------
    http.post('/v1/search', route(async ({ request }) => {
      const b = await body<SearchRequest>(request)
      const q = (b.query ?? '').trim().toLowerCase()
      if (!q) return invalid('query must not be empty')
      const terms = q.split(/\s+/).filter(Boolean)
      const hybrid = db.providers.embedding.provider !== 'none'
      const statuses = b.statuses?.length ? b.statuses : ['active']
      const scored = db.memories
        .filter((m) => statuses.includes(m.status))
        .filter((m) => !b.project_ids?.length || b.project_ids.includes(m.project_id))
        .filter((m) => !b.kinds?.length || b.kinds.includes(m.kind))
        .filter((m) => !b.modes?.length || b.modes.includes(m.mode))
        .filter((m) => !b.trusts?.length || b.trusts.includes(m.trust))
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
      if (!hybrid) {
        // Keyword mode: AND results first, then partial matches flagged fts_partial.
        for (const h of items) if (scored.find((x) => x.m.id === h.memory.id)!.hits < terms.length) h.signals.fts_partial = true
      }
      return HttpResponse.json({ mode: hybrid ? 'hybrid' : 'keyword', items, ...(db.searchNotice ? { notice: db.searchNotice } : {}) })
    })),
    http.get('/v1/index/status', route(() => {
      const ix = db.index
      if (ix.rebuilding) {
        ix.indexed = Math.min(ix.total, ix.indexed + Math.max(1, Math.ceil(ix.total / 4)))
        ix.pending = ix.total - ix.indexed
        if (ix.indexed >= ix.total) {
          ix.rebuilding = false
          ix.failed = 0
          // The finished space takes over; older ones retire.
          const spaces = ix.spaces ?? []
          const target = spaces.find((s) => s.model.provider === ix.provider && s.model.model === ix.model && s.model.dim === ix.dim)
          for (const s of spaces) s.status = s === target ? 'active' : 'retired'
          if (target) {
            target.vectors = ix.total
            ix.serving = `${ix.provider}/${ix.model}@${ix.dim}`
          }
        }
      }
      return HttpResponse.json({ ...ix, can_rebuild: db.user.is_admin })
    })),
    http.post('/v1/index/rebuild', route(async ({ request }) => {
      if (db.providers.embedding.provider === 'none') return err(409, 'conflict', 'no embedding provider configured')
      const { force } = await body<{ force?: boolean }>(request)
      refreshIndex(db)
      db.index = { ...db.index, rebuilding: true, indexed: force ? 0 : db.index.indexed, pending: db.index.total - (force ? 0 : db.index.indexed), failed: 0 }
      return HttpResponse.json({ job_id: ++db.seq, queued: true }, { status: 202 })
    })),
    http.get('/v1/settings/providers', route(() => {
      if (!db.user.is_admin) return err(403, 'forbidden', 'administrators only')
      const stepUp = requireReauth(db)
      if (stepUp) return stepUp
      return HttpResponse.json(db.providers)
    })),
    http.put('/v1/settings/providers', route(async ({ request }) => {
      if (!db.user.is_admin) return err(403, 'forbidden', 'administrators only')
      const stepUp = requireReauth(db)
      if (stepUp) return stepUp
      const b = await body<ProviderSettingsUpdate>(request)
      // Validate everything first: a 400 changes nothing.
      for (const kind of ['llm', 'embedding'] as const) {
        const s = b[kind]
        if (!s) continue
        if (!['openai', 'gemini', 'none'].includes(s.provider)) return invalid(`${kind}.provider: want openai|gemini|none`)
        if (s.provider !== 'none' && !s.model?.trim()) return invalid(`${kind}.model must not be empty`)
        if (s.dim !== undefined && !(s.dim > 0)) return invalid('dim must be > 0')
        // A saved key is never sent to a new endpoint (like the server).
        const prev = db.providers[kind]
        const norm = (u: string | undefined) => (u ?? '').trim().replace(/\/+$/, '')
        const moved = norm(s.base_url) !== norm(prev.base_url) || (norm(s.base_url) === '' && s.provider !== prev.provider)
        if (s.provider !== 'none' && prev.api_key_set && !s.api_key && moved)
          return err(400, 'api_key_required', `${kind}: changing the endpoint (base_url or provider) needs the api_key again`, undefined, `${kind}.api_key`)
      }
      const before = db.providers.embedding
      for (const kind of ['llm', 'embedding'] as const) {
        const s = b[kind]
        if (!s) continue
        const prev = db.providers[kind]
        // api_key: omitted keeps, "" clears (falls back to config, here: none), else replaces.
        const keySet = s.provider === 'none' ? false : s.api_key === undefined ? prev.api_key_set : s.api_key !== ''
        const next = { provider: s.provider, base_url: s.base_url ?? '', model: s.model ?? '', api_key_set: keySet, source: s.provider === 'none' ? 'none' : 'database' } as const
        if (kind === 'llm') db.providers.llm = { ...next, ...(s.max_tokens ? { max_tokens: s.max_tokens } : {}) }
        else db.providers.embedding = { ...next, dim: s.dim ?? 768 }
      }
      refreshIndex(db)
      const e = db.providers.embedding
      const changed = b.embedding && e.provider !== 'none' && (e.provider !== before.provider || e.model !== before.model || e.dim !== before.dim)
      return HttpResponse.json({ ...db.providers, ...(changed ? { reindex_job_id: ++db.seq } : {}) })
    })),
    http.post('/v1/settings/providers/test', route(async ({ request }) => {
      if (!db.user.is_admin) return err(403, 'forbidden', 'administrators only')
      const stepUp = requireReauth(db)
      if (stepUp) return stepUp
      const { kind } = await body<{ kind: 'llm' | 'embedding' }>(request)
      const s = db.providers[kind]
      if (!s) return invalid('kind: want llm|embedding')
      if (s.provider === 'none') return HttpResponse.json({ ok: false, latency_ms: 0, detail: 'provider is none' })
      if (!s.api_key_set) return HttpResponse.json({ ok: false, latency_ms: 0, detail: '401 from provider: missing API key' })
      return HttpResponse.json({ ok: true, latency_ms: 120 + Math.floor(Math.random() * 240), detail: `${s.provider} ${s.model}` })
    })),

    ...createV02Handlers({ db, route, me }),

    // Anything else under /v1 is a 404, like the real server.
    http.all('/v1/*', route(({ request }) => err(404, 'not_found', `no route for ${request.method} ${new URL(request.url).pathname}`), { public: true })),
  ]
}
