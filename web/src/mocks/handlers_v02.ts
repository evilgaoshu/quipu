// MSW handlers for the v0.2 endpoints (docs/api.md): teams, members,
// invitations, users, audit log, import/export, harness sessions and the
// injection log. Same conventions as handlers.ts.

import { http, HttpResponse, type HttpResponseResolver } from 'msw'
import type {
  Actor,
  AuditEntry,
  ImportItem,
  ImportReport,
  Memory,
  MemoryKind,
  ProjectWithPerms,
  Role,
  Team,
  TeamMember,
  User,
} from '../api/types'
import { hash, nextId, nowISO, refreshIndex, type MockDB, type MockTeam } from './db'
import { requireReauth } from './handlers_sessions'
import { access, body, conflict, err, invalid, noContent, notFound, page } from './respond'

type Route = (resolver: HttpResponseResolver, opts?: { public?: boolean }) => HttpResponseResolver

const ROLE_ORDER: Role[] = ['owner', 'admin', 'member', 'viewer']
const forbidden = (msg: string) => err(403, 'forbidden', msg)

/** Mock secret scanner: enough to exercise the redaction UI. */
function redact(text: string): { text: string; types: string[] } {
  const types: string[] = []
  let out = text.replace(/AKIA[0-9A-Z]{16}/g, () => {
    types.push('aws_access_key')
    return '[REDACTED:aws_access_key]'
  })
  out = out.replace(/\bsk-[A-Za-z0-9_-]{20,}/g, () => {
    types.push('openai_key')
    return '[REDACTED:openai_key]'
  })
  return { text: out, types: [...new Set(types)] }
}

const HEADING_KIND: [RegExp, MemoryKind][] = [
  [/^(facts?|事实)$/i, 'fact'],
  [/^(preferences?|偏好)$/i, 'preference'],
  [/^(decisions?|决策)$/i, 'decision'],
  [/^(procedures?|步骤)$/i, 'procedure'],
]

interface ParsedRecord {
  line: number
  content?: string
  kind?: MemoryKind
  error?: string
  externalId?: string
  group?: string
  skip?: string
}

function parseImport(format: string, text: string, projectBy: string): ParsedRecord[] {
  const out: ParsedRecord[] = []
  if (format === 'markdown') {
    let kind: MemoryKind = 'note'
    text.split('\n').forEach((raw, i) => {
      const line = raw.trimEnd()
      const h = /^##\s+(.+)$/.exec(line)
      if (h) {
        kind = HEADING_KIND.find(([re]) => re.test(h[1]!.trim()))?.[1] ?? 'note'
        return
      }
      const li = /^[-*]\s+(.+?)(\s*<!--.*-->)?$/.exec(line)
      if (li) out.push({ line: i + 1, content: li[1]!.trim(), kind })
    })
    return out
  }
  if (format === 'mem0') {
    let data: unknown
    try {
      data = JSON.parse(text)
    } catch {
      return [{ line: 1, error: 'not valid JSON' }]
    }
    const list = Array.isArray(data) ? data : ((data as { results?: unknown[]; items?: unknown[] }).results ?? (data as { items?: unknown[] }).items ?? [])
    list.forEach((r, i) => {
      const o = r as Record<string, unknown>
      const content = (o.memory ?? o.content ?? o.text) as string | undefined
      const group = String((projectBy === 'user' ? o.user_id : projectBy === 'agent' ? o.agent_id : (o.app ?? o.agent_id ?? o.user_id)) ?? 'default')
      if (o.state === 'deleted') out.push({ line: i + 1, skip: 'deleted in Mem0', externalId: String(o.id ?? '') })
      else if (!content) out.push({ line: i + 1, error: 'record has no memory text', externalId: String(o.id ?? '') })
      else out.push({ line: i + 1, content, kind: 'note', externalId: String(o.id ?? ''), group })
    })
    return out
  }
  // quipu-jsonl
  text.split('\n').forEach((raw, i) => {
    const line = raw.trim()
    if (!line) return
    let o: Record<string, unknown>
    try {
      o = JSON.parse(line) as Record<string, unknown>
    } catch {
      out.push({ line: i + 1, error: 'not valid JSON' })
      return
    }
    if (o.type !== 'memory') return
    const m = (o.memory ?? o) as Record<string, unknown>
    if (typeof m.content !== 'string' || !m.content) out.push({ line: i + 1, error: 'memory has no content' })
    else out.push({ line: i + 1, content: m.content, kind: (m.kind as MemoryKind) ?? 'note' })
  })
  return out
}

function detectFormat(name: string, text: string): string | undefined {
  if (/\.(md|markdown)$/i.test(name)) return 'markdown'
  const head = text.trimStart()
  if (head.startsWith('{"type":"header"') || /"format"\s*:\s*"quipu-jsonl"/.test(head.slice(0, 200))) return 'quipu-jsonl'
  if (head.startsWith('[') || head.startsWith('{')) return 'mem0'
  if (head.startsWith('#') || head.startsWith('- ')) return 'markdown'
  return undefined
}

export function createV02Handlers({ db, route, me }: { db: MockDB; route: Route; me: () => Actor }) {
  const project = (id: string) => db.projects.find((p) => p.id === id)
  const roleOf = (teamId: string, userId = db.user.id) => db.members.find((m) => m.team_id === teamId && m.user_id === userId)?.role
  function teamView(t: MockTeam, userId = db.user.id): Team {
    const role = roleOf(t.id, userId)
    const admin = db.users.find((u) => u.id === userId)?.is_admin ?? false
    return { ...t, ...(role ? { role } : {}), member_count: db.members.filter((m) => m.team_id === t.id).length, can_manage: role === 'owner' || role === 'admin' || admin }
  }
  const visibleTeam = (id: string) => {
    const t = db.teams.find((x) => x.id === id)
    return t && (roleOf(t.id) || db.user.is_admin) ? t : undefined
  }
  const manages = (t: MockTeam) => teamView(t).can_manage
  const ownerRights = (t: MockTeam) => roleOf(t.id) === 'owner' || (db.user.is_admin && !roleOf(t.id))
  const owners = (teamId: string) => db.members.filter((m) => m.team_id === teamId && m.role === 'owner').length
  const userName = (id: string) => db.users.find((u) => u.id === id)?.username
  function audit(action: string, target_type: string, target_id: string, project_id: string | undefined, meta: Record<string, unknown>) {
    const actor = me()
    const e: AuditEntry = {
      id: (db.audit[0]?.id ?? 0) + 1, actor, actor_name: userName(actor.id) ?? '', action, target_type, target_id,
      ...(project_id ? { project_id } : {}), meta: { ...meta, ip: '127.0.0.1', request_id: `req-${db.seq}` }, created_at: nowISO(),
    }
    db.audit.unshift(e)
  }
  function inviteState(i: MockDB['invites'][number]) {
    if (i.state === 'pending' && Date.parse(i.expires_at) < Date.now()) i.state = 'expired'
    return i.state
  }
  const publicInvite = ({ code: _code, ...rest }: MockDB['invites'][number]) => ({ ...rest, state: inviteState({ code: _code, ...rest }) })
  function addMember(teamId: string, u: User, role: Role): TeamMember {
    const now = nowISO()
    const m: TeamMember = { team_id: teamId, user_id: u.id, username: u.username, display_name: u.display_name, role, created_at: now, updated_at: now }
    db.members.push(m)
    // A member sees the team's projects (mock: full role perms).
    return m
  }
  function validInvite(code: string) {
    const i = db.invites.find((x) => x.code === code)
    return i && inviteState(i) === 'pending' && !db.teams.find((t) => t.id === i.team_id)?.archived_at ? i : undefined
  }

  return [
    // ---- teams --------------------------------------------------------------
    http.get('/v1/teams', route(({ request }) => {
      const all = new URL(request.url).searchParams.get('all') === 'true' && db.user.is_admin
      return HttpResponse.json({ items: db.teams.filter((t) => all || roleOf(t.id)).map((t) => teamView(t)) })
    })),
    http.post('/v1/teams', route(async ({ request }) => {
      const b = await body<{ name?: string; description?: string }>(request)
      const name = (b.name ?? '').trim()
      if (!name) return invalid('team name must not be empty', 'name')
      if (db.teams.some((t) => t.name.toLowerCase() === name.toLowerCase())) return conflict(`team "${name}" already exists`, 'name')
      const now = nowISO()
      const t: MockTeam = { id: nextId(db), name, description: b.description ?? '', created_at: now, updated_at: now }
      db.teams.push(t)
      addMember(t.id, db.user, 'owner')
      audit('team.create', 'team', t.id, undefined, { name })
      return HttpResponse.json(teamView(t), { status: 201 })
    })),
    http.get('/v1/teams/:id', route(({ params }) => {
      const t = visibleTeam(String(params.id))
      return t ? HttpResponse.json(teamView(t)) : notFound('team')
    })),
    http.patch('/v1/teams/:id', route(async ({ params, request }) => {
      const t = visibleTeam(String(params.id))
      if (!t) return notFound('team')
      if (!manages(t)) return forbidden('only owners and admins can change the team')
      const b = await body<{ name?: string; description?: string }>(request)
      if (b.name !== undefined) {
        if (!b.name.trim()) return invalid('team name must not be empty', 'name')
        if (db.teams.some((x) => x.id !== t.id && x.name.toLowerCase() === b.name!.trim().toLowerCase())) return conflict(`team "${b.name}" already exists`, 'name')
        t.name = b.name.trim()
      }
      if (b.description !== undefined) t.description = b.description
      t.updated_at = nowISO()
      audit('team.update', 'team', t.id, undefined, {})
      return HttpResponse.json(teamView(t))
    })),
    http.post('/v1/teams/:id/archive', route(({ params }) => {
      const t = visibleTeam(String(params.id))
      if (!t) return notFound('team')
      if (!ownerRights(t)) return forbidden('only owners can archive the team')
      t.archived_at = nowISO()
      audit('team.archive', 'team', t.id, undefined, {})
      return HttpResponse.json(teamView(t))
    })),
    http.post('/v1/teams/:id/unarchive', route(({ params }) => {
      const t = visibleTeam(String(params.id))
      if (!t) return notFound('team')
      if (!ownerRights(t)) return forbidden('only owners can unarchive the team')
      delete t.archived_at
      audit('team.unarchive', 'team', t.id, undefined, {})
      return HttpResponse.json(teamView(t))
    })),
    http.delete('/v1/teams/:id', route(({ params }) => {
      const t = visibleTeam(String(params.id))
      if (!t) return notFound('team')
      if (!ownerRights(t)) return forbidden('only owners can delete the team')
      if (db.projects.some((p) => p.team_id === t.id)) return conflict('the team has projects; archive it instead')
      db.teams = db.teams.filter((x) => x.id !== t.id)
      db.members = db.members.filter((m) => m.team_id !== t.id)
      audit('team.delete', 'team', t.id, undefined, { name: t.name })
      return noContent()
    })),

    // ---- members ------------------------------------------------------------
    http.get('/v1/teams/:id/members', route(({ params }) => {
      const t = visibleTeam(String(params.id))
      if (!t) return notFound('team')
      const items = db.members
        .filter((m) => m.team_id === t.id)
        .map((m) => ({ ...m, ...(db.users.find((u) => u.id === m.user_id)?.disabled_at ? { disabled: true } : {}) }))
        .sort((a, b) => ROLE_ORDER.indexOf(a.role) - ROLE_ORDER.indexOf(b.role) || a.username.localeCompare(b.username))
      return HttpResponse.json({ items })
    })),
    http.post('/v1/teams/:id/members', route(async ({ params, request }) => {
      const t = visibleTeam(String(params.id))
      if (!t) return notFound('team')
      if (!manages(t)) return forbidden('only owners and admins can add members')
      const stepUp = requireReauth(db)
      if (stepUp) return stepUp
      const b = await body<{ user?: string; role?: Role }>(request)
      const role = b.role ?? 'member'
      if (!ROLE_ORDER.includes(role)) return invalid(`role "${role}": want owner|admin|member|viewer`, 'role')
      if (role === 'owner' && !ownerRights(t)) return forbidden('only owners can grant the owner role')
      const u = db.users.find((x) => x.id === b.user || x.username === b.user?.trim().toLowerCase())
      if (!u) return invalid(`no user "${b.user ?? ''}"`, 'user')
      if (u.disabled_at) return invalid(`user ${u.username} is disabled`, 'user')
      if (roleOf(t.id, u.id)) return conflict(`${u.username} is already a member`, 'user')
      const m = addMember(t.id, u, role)
      audit('team.member.add', 'team', t.id, undefined, { user: u.username, role })
      return HttpResponse.json(m, { status: 201 })
    })),
    http.patch('/v1/teams/:id/members/:uid', route(async ({ params, request }) => {
      const t = visibleTeam(String(params.id))
      if (!t) return notFound('team')
      if (!manages(t)) return forbidden('only owners and admins can change roles')
      const stepUp = requireReauth(db)
      if (stepUp) return stepUp
      const m = db.members.find((x) => x.team_id === t.id && x.user_id === String(params.uid))
      if (!m) return notFound('member')
      const { role } = await body<{ role: Role }>(request)
      if (!ROLE_ORDER.includes(role)) return invalid(`role "${role}": want owner|admin|member|viewer`, 'role')
      if ((role === 'owner' || m.role === 'owner') && !ownerRights(t)) return forbidden('only owners can change the owner role')
      if (m.role === 'owner' && role !== 'owner' && owners(t.id) <= 1) return conflict('the last owner cannot be demoted')
      const before = m.role
      m.role = role
      m.updated_at = nowISO()
      audit('team.member.role', 'team', t.id, undefined, { user: m.username, role: [before, role] })
      return HttpResponse.json(m)
    })),
    http.delete('/v1/teams/:id/members/:uid', route(({ params }) => {
      const t = visibleTeam(String(params.id))
      if (!t) return notFound('team')
      const uid = String(params.uid)
      const m = db.members.find((x) => x.team_id === t.id && x.user_id === uid)
      if (!m) return notFound('member')
      const self = uid === db.user.id
      if (!self && !manages(t)) return forbidden('only owners and admins can remove members')
      if (!self && m.role === 'owner' && !ownerRights(t)) return forbidden('only owners can remove owners')
      const stepUp = requireReauth(db)
      if (stepUp) return stepUp
      if (m.role === 'owner' && owners(t.id) <= 1) return conflict(self ? 'the last owner cannot leave' : 'the last owner cannot be removed')
      db.members = db.members.filter((x) => x !== m)
      audit(self ? 'team.member.leave' : 'team.member.remove', 'team', t.id, undefined, { user: m.username })
      if (self) {
        // Mock: the team's projects disappear for the user who left.
        db.projects = db.projects.filter((p) => p.team_id !== t.id)
      }
      return noContent()
    })),

    // ---- invitations ----------------------------------------------------------
    http.get('/v1/teams/:id/invites', route(({ params }) => {
      const t = visibleTeam(String(params.id))
      if (!t) return notFound('team')
      if (!manages(t)) return forbidden('only owners and admins can see invitations')
      const items = db.invites.filter((i) => i.team_id === t.id).sort((a, b) => b.created_at.localeCompare(a.created_at)).map(publicInvite)
      return HttpResponse.json({ items })
    })),
    http.post('/v1/teams/:id/invites', route(async ({ params, request }) => {
      const t = visibleTeam(String(params.id))
      if (!t) return notFound('team')
      if (!manages(t)) return forbidden('only owners and admins can invite')
      const stepUp = requireReauth(db)
      if (stepUp) return stepUp
      if (t.archived_at) return conflict('the team is archived')
      const b = await body<{ role?: Role; expires_in_hours?: number; note?: string }>(request)
      const role = b.role ?? 'member'
      if (!ROLE_ORDER.includes(role)) return invalid(`role "${role}": want owner|admin|member|viewer`, 'role')
      if (role === 'owner' && !ownerRights(t)) return forbidden('only owners can invite owners')
      const hours = b.expires_in_hours ?? 168
      if (!(hours > 0 && hours <= 720)) return invalid('expires_in_hours must be between 1 minute and 720 hours', 'expires_in_hours')
      const alphabet = 'abcdefghijkmnopqrstuvwxyz23456789'
      let secret = ''
      for (let i = 0; i < 24; i++) secret += alphabet[Math.floor(Math.random() * alphabet.length)]
      const code = `qi_${secret}`
      const now = nowISO()
      const inv = {
        id: nextId(db), team_id: t.id, prefix: code.slice(0, 7), code, role, ...(b.note ? { note: b.note } : {}), created_by: db.user.id,
        created_at: now, expires_at: new Date(Date.now() + hours * 3600_000).toISOString(), state: 'pending' as const,
      }
      db.invites.push(inv)
      audit('team.invite.create', 'team', t.id, undefined, { role, prefix: inv.prefix })
      return HttpResponse.json({ ...publicInvite(inv), code, url: `${new URL(request.url).origin}/invite/${code}` }, { status: 201 })
    })),
    http.delete('/v1/teams/:id/invites/:iid', route(({ params }) => {
      const t = visibleTeam(String(params.id))
      if (!t) return notFound('team')
      if (!manages(t)) return forbidden('only owners and admins can revoke invitations')
      const stepUp = requireReauth(db)
      if (stepUp) return stepUp
      const inv = db.invites.find((i) => i.id === String(params.iid) && i.team_id === t.id)
      if (!inv) return notFound('invitation')
      if (inviteState(inv) !== 'pending') return conflict(`invitation is ${inv.state}`)
      inv.state = 'revoked'
      inv.revoked_at = nowISO()
      audit('team.invite.revoke', 'team', t.id, undefined, { prefix: inv.prefix })
      return noContent()
    })),
    http.post('/v1/invites/accept', route(async ({ request }) => {
      const { code } = await body<{ code?: string }>(request)
      const inv = code ? validInvite(code) : undefined
      if (!inv) return notFound('invitation')
      if (roleOf(inv.team_id)) return conflict('you are already a member of this team')
      addMember(inv.team_id, db.user, inv.role)
      Object.assign(inv, { state: 'accepted', accepted_by: db.user.id, accepted_at: nowISO() })
      audit('team.invite.accept', 'team', inv.team_id, undefined, { role: inv.role, prefix: inv.prefix })
      return HttpResponse.json(teamView(db.teams.find((t) => t.id === inv.team_id)!))
    })),
    http.post('/v1/invites/signup', route(async ({ request }) => {
      const b = await body<{ code?: string; username?: string; password?: string; display_name?: string; email?: string }>(request)
      const inv = b.code ? validInvite(b.code) : undefined
      if (!inv) return notFound('invitation')
      const username = (b.username ?? '').trim().toLowerCase()
      if (!/^[a-z0-9][a-z0-9._-]{0,63}$/.test(username)) return invalid('username: use letters, digits, dot, dash or underscore', 'username')
      if (db.users.some((u) => u.username === username)) return invalid(`username "${username}" is taken`, 'username')
      if ((b.password ?? '').length < 8) return invalid('password must be at least 8 characters', 'password')
      const now = nowISO()
      const u: User = { id: nextId(db), username, display_name: b.display_name || username, ...(b.email ? { email: b.email } : {}), is_admin: false, has_password: true, created_at: now, updated_at: now }
      db.users.push(u)
      db.passwords[u.id] = b.password!
      addMember(inv.team_id, u, inv.role)
      Object.assign(inv, { state: 'accepted', accepted_by: u.id, accepted_at: now })
      return HttpResponse.json({ user: u, team: teamView(db.teams.find((t) => t.id === inv.team_id)!, u.id) }, { status: 201 })
    }, { public: true })),
    http.get('/v1/invites/:code', route(({ params }) => {
      const inv = validInvite(String(params.code))
      if (!inv) return notFound('invitation')
      const t = db.teams.find((x) => x.id === inv.team_id)!
      return HttpResponse.json({ team_id: t.id, team_name: t.name, role: inv.role, expires_at: inv.expires_at, ...(inv.created_by ? { invited_by: userName(inv.created_by) } : {}) })
    }, { public: true })),

    // ---- users ----------------------------------------------------------------
    http.get('/v1/users', route(({ request }) => {
      const ids = (new URL(request.url).searchParams.get('ids') ?? '').split(',').filter(Boolean)
      const mates = new Set(db.members.filter((m) => roleOf(m.team_id)).map((m) => m.user_id))
      const items = db.users
        .filter((u) => db.user.is_admin || u.id === db.user.id || mates.has(u.id))
        .filter((u) => !ids.length || ids.includes(u.id))
        .map((u) => {
          if (db.user.is_admin || u.id === db.user.id) return u
          const { email: _e, ...rest } = u
          return rest
        })
      return HttpResponse.json({ items })
    })),
    http.post('/v1/users', route(async ({ request }) => {
      if (!db.user.is_admin) return forbidden('administrators only')
      const stepUp = requireReauth(db)
      if (stepUp) return stepUp
      const b = await body<{ username?: string; display_name?: string; email?: string; is_admin?: boolean; password?: string }>(request)
      const username = (b.username ?? '').trim().toLowerCase()
      if (!/^[a-z0-9][a-z0-9._-]{0,63}$/.test(username)) return invalid('username: use letters, digits, dot, dash or underscore', 'username')
      if (db.users.some((u) => u.username === username)) return conflict(`user "${username}" already exists`, 'username')
      if (b.password !== undefined && b.password.length < 8) return invalid('password must be at least 8 characters', 'password')
      const now = nowISO()
      const u: User = {
        id: nextId(db), username, display_name: b.display_name || username, ...(b.email ? { email: b.email } : {}),
        is_admin: Boolean(b.is_admin), has_password: Boolean(b.password), created_at: now, updated_at: now,
      }
      db.users.push(u)
      if (b.password) db.passwords[u.id] = b.password
      audit('user.create', 'user', u.id, undefined, { username, is_admin: u.is_admin })
      return HttpResponse.json(u, { status: 201 })
    })),
    http.get('/v1/users/:id', route(({ params }) => {
      const u = db.users.find((x) => x.id === String(params.id))
      return u && (db.user.is_admin || u.id === db.user.id) ? HttpResponse.json(u) : notFound('user')
    })),
    http.patch('/v1/users/:id', route(async ({ params, request }) => {
      const u = db.users.find((x) => x.id === String(params.id))
      if (!u) return notFound('user')
      const self = u.id === db.user.id
      if (!self && !db.user.is_admin) return notFound('user')
      const b = await body<{ display_name?: string; email?: string; is_admin?: boolean; disabled?: boolean }>(request)
      if ((b.is_admin !== undefined || b.disabled !== undefined) && !db.user.is_admin) return forbidden('administrators only')
      const stepUp = requireReauth(db)
      if (stepUp) return stepUp
      if (self && (b.disabled === true || b.is_admin === false)) return conflict('you cannot disable or demote yourself')
      const admins = db.users.filter((x) => x.is_admin && !x.disabled_at)
      if (u.is_admin && (b.disabled === true || b.is_admin === false) && admins.length <= 1) return conflict('the last enabled administrator cannot be disabled or demoted')
      if (b.display_name !== undefined) u.display_name = b.display_name
      if (b.email !== undefined) u.email = b.email
      if (b.is_admin !== undefined) u.is_admin = b.is_admin
      if (b.disabled === true) u.disabled_at = nowISO()
      if (b.disabled === false) delete u.disabled_at
      u.updated_at = nowISO()
      audit(b.disabled === true ? 'user.disable' : b.disabled === false ? 'user.enable' : 'user.update', 'user', u.id, undefined, b.is_admin !== undefined ? { is_admin: [!b.is_admin, b.is_admin] } : {})
      return HttpResponse.json(u)
    })),
    http.post('/v1/users/:id/password', route(async ({ params, request }) => {
      if (!db.user.is_admin) return forbidden('administrators only')
      const stepUp = requireReauth(db)
      if (stepUp) return stepUp
      const u = db.users.find((x) => x.id === String(params.id))
      if (!u) return notFound('user')
      const { password } = await body<{ password?: string }>(request)
      if (!password || password.length < 8) return invalid('password must be at least 8 characters', 'password')
      if (u.id === db.users[0]?.id) db.password = password
      db.passwords[u.id] = password
      u.has_password = true
      db.webSessions = db.webSessions.filter((s) => s.user_id !== u.id)
      audit('user.password', 'user', u.id, undefined, {})
      return noContent()
    })),

    // ---- audit ----------------------------------------------------------------
    http.get('/v1/audit', route(({ request }) => {
      const url = new URL(request.url)
      const q = url.searchParams
      const pid = q.get('project_id')
      if (pid && !project(pid)) return notFound('project')
      const actions = q.getAll('action').flatMap((a) => a.split(',')).filter(Boolean)
      const day = (v: string) => (/^\d{4}-\d{2}-\d{2}$/.test(v) ? `${v}T00:00:00.000Z` : v)
      for (const k of ['since', 'until']) {
        const v = q.get(k)
        if (v && Number.isNaN(Date.parse(day(v)))) return invalid(`${k} must be an RFC 3339 time or a date (YYYY-MM-DD)`, k)
      }
      const since = q.get('since') ? Date.parse(day(q.get('since')!)) : -Infinity
      const until = q.get('until') ? Date.parse(day(q.get('until')!)) : Infinity
      const items = db.audit.filter((e) => {
        if (q.get('actor_type') && e.actor.type !== q.get('actor_type')) return false
        if (q.get('actor_id') && e.actor.id !== q.get('actor_id')) return false
        if (pid && e.project_id !== pid) return false
        if (q.get('target_type') && e.target_type !== q.get('target_type')) return false
        if (q.get('target_id') && e.target_id !== q.get('target_id')) return false
        if (actions.length && !actions.some((a) => (a.endsWith('.') || a.endsWith('*') ? e.action.startsWith(a.replace(/\*$/, '')) : e.action === a))) return false
        const t = Date.parse(e.created_at)
        return t >= since && t < until
      })
      return HttpResponse.json(page(items, url))
    })),

    // ---- harness sessions & injection log -------------------------------------
    http.get('/v1/sessions', route(({ request }) => {
      const url = new URL(request.url)
      const agent = url.searchParams.get('agent_id')
      if (agent && !db.agents.some((a) => a.id === agent)) return notFound('agent')
      const items = db.sessions
        .filter((s) => !agent || s.agent_id === agent)
        .sort((a, b) => b.last_seen_at.localeCompare(a.last_seen_at))
        .map((s) => ({ ...s, agent_name: db.agents.find((a) => a.id === s.agent_id)?.name ?? '', injections: db.injections.filter((i) => i.session_id === s.id).length }))
      return HttpResponse.json(page(items, url))
    })),
    http.get('/v1/sessions/:id', route(({ params, request }) => {
      const s = db.sessions.find((x) => x.id === String(params.id))
      if (!s) return notFound('session')
      const log = db.injections.filter((i) => i.session_id === s.id).sort((a, b) => b.created_at.localeCompare(a.created_at))
      const events = new URL(request.url).searchParams.get('events') === 'true'
      return HttpResponse.json({
        ...s,
        agent_name: db.agents.find((a) => a.id === s.agent_id)?.name ?? '',
        injections: log.length,
        injection_log: log,
        extraction_runs: db.runs.filter((r) => r.session_id === s.id).sort((a, b) => b.created_at.localeCompare(a.created_at)),
        ...(events ? { fragments: [] } : {}),
      })
    })),
    http.get('/v1/injections', route(({ request }) => {
      const q = new URL(request.url).searchParams
      const sid = q.get('session_id')
      if (sid && !db.sessions.some((s) => s.id === sid)) return notFound('session')
      const limit = Math.min(Math.max(Number(q.get('limit')) || 100, 1), 500)
      const items = db.injections.filter((i) => !sid || i.session_id === sid).sort((a, b) => b.created_at.localeCompare(a.created_at)).slice(0, limit)
      return HttpResponse.json({ items })
    })),

    // ---- import / export ------------------------------------------------------
    http.post('/v1/import', route(async ({ request }) => {
      const url = new URL(request.url)
      let text = ''
      let name = url.searchParams.get('filename') ?? ''
      const opts: Record<string, string> = Object.fromEntries(url.searchParams)
      if ((request.headers.get('Content-Type') ?? '').includes('multipart/form-data')) {
        const form = await request.formData()
        for (const [k, v] of form.entries()) {
          if (k === 'file' && typeof v !== 'string') {
            text = await v.text()
            name = name || v.name
          } else if (typeof v === 'string') opts[k] = v
        }
      } else text = await request.text()
      const format = opts.format || detectFormat(name, text)
      if (!format || !['quipu-jsonl', 'mem0', 'markdown'].includes(format)) return invalid('cannot detect the format; choose quipu-jsonl, mem0 or markdown', 'format')
      const dry = opts.dry_run === 'true'
      let target: ProjectWithPerms | undefined
      if (opts.project_id) {
        target = project(opts.project_id)
        if (!target) return notFound('project')
        if (!target.perms.includes('write') || target.archived_at) return forbidden('no write permission in the target project')
      }
      const records = parseImport(format, text, opts.project_by || 'app')
      const report: ImportReport = { format, dry_run: dry, total: records.length, created: 0, updated: 0, unchanged: 0, duplicates: 0, skipped: 0, errors: 0, redacted: 0, projects_created: [], items: [] }
      const seen = new Set<string>()
      const created: Memory[] = []
      const newProjects = new Map<string, ProjectWithPerms>()
      const fallback = db.projects.find((p) => p.kind === 'personal' && !p.archived_at)!
      for (const r of records) {
        const item: ImportItem = { line: r.line, status: 'created', ...(r.externalId ? { external_id: r.externalId } : {}) }
        if (r.error || r.skip) {
          item.status = r.error ? 'error' : 'skipped'
          item.reason = r.error ?? r.skip!
          if (r.error) report.errors++
          else report.skipped++
          report.items.push(item)
          continue
        }
        let p = target
        if (!p && format === 'mem0') {
          const pname = `mem0-${r.group}`
          p = db.projects.find((x) => x.name === pname) ?? newProjects.get(pname)
          if (!p) {
            const now = nowISO()
            p = { id: nextId(db), kind: 'personal', owner_user_id: db.user.id, name: pname, description: 'Imported from Mem0', perms: ['read', 'inject', 'write', 'update', 'delete'], can_manage: true, created_at: now, updated_at: now }
            newProjects.set(pname, p)
            report.projects_created.push({ ref: String(r.group), id: dry ? '' : p.id, name: pname, kind: 'personal' })
          }
        }
        p ??= fallback
        const { text: content, types } = redact(r.content!)
        const h = `${p.id}:${hash(content)}`
        if (seen.has(h) || db.memories.some((m) => m.project_id === p!.id && m.status !== 'deleted' && m.content_hash === hash(content))) {
          item.status = 'duplicate'
          item.reason = seen.has(h) ? 'repeated earlier in the file' : 'already in the project'
          report.duplicates++
          report.items.push(item)
          continue
        }
        seen.add(h)
        if (types.length) {
          item.redactions = types
          report.redacted++
        }
        const now = nowISO()
        const m: Memory = {
          id: nextId(db), project_id: p.id, content, content_hash: hash(content), kind: r.kind ?? 'note', mode: format === 'mem0' ? 'manual' : 'auto',
          status: 'active', trust: format === 'mem0' ? 'agent' : 'human', scope: {}, source: format === 'mem0' ? { harness: 'mem0' } : {}, created_by: me(),
          version: 1, use_count: 0, created_at: now, updated_at: now, ...(types.length ? { redactions: types } : {}),
        }
        created.push(m)
        item.memory_id = m.id
        item.project_id = p.id
        report.created++
        report.items.push(item)
      }
      if (!dry) {
        for (const p of newProjects.values()) {
          db.projects.push(p)
          db.settings[p.id] = { inject_budget_tokens: 1500, prompt_budget_tokens: 800, auto_inject_limit: 8, extraction: 'on', agent_write_review: false, inject_trust: 'any', decay: 'flag', decay_days: 90 }
          db.bindings[p.id] = []
        }
        for (const m of created) {
          db.memories.push(m)
          db.versions.push({ id: nextId(db), memory_id: m.id, version: 1, op: 'create', snapshot: { ...m }, actor: me(), reason: `import (${format})`, created_at: m.created_at })
        }
        refreshIndex(db)
        for (const pid of new Set(created.map((m) => m.project_id))) audit('import', 'project', pid, pid, { format, created: created.filter((m) => m.project_id === pid).length })
      }
      return HttpResponse.json(report)
    })),
    http.get('/v1/export', route(({ request }) => {
      const stepUp = requireReauth(db)
      if (stepUp) return stepUp
      const q = new URL(request.url).searchParams
      const format = q.get('format') || 'quipu-jsonl'
      if (format !== 'quipu-jsonl' && format !== 'markdown') return invalid('format: want quipu-jsonl|markdown', 'format')
      const ids = (q.get('project_id') ?? '').split(',').filter(Boolean)
      for (const id of ids) if (!project(id)) return notFound('project')
      const list = ids.length ? ids.map((id) => project(id)!) : db.projects.filter((p) => p.perms.includes('read'))
      const st = (q.get('status') ?? '').split(',').filter(Boolean)
      const keep = (m: Memory) => (st.includes('all') ? true : st.length ? st.includes(m.status) : format === 'markdown' ? m.status === 'active' : true)
      const day = new Date().toISOString().slice(0, 10).replaceAll('-', '')
      for (const p of list) audit('export', 'project', p.id, p.id, { format })
      if (format === 'markdown') {
        const text = list
          .map((p) => [`# ${p.name}`, `<!-- quipu:project id=${p.id} kind=${p.kind} -->`, '', ...db.memories.filter((m) => m.project_id === p.id && keep(m)).map((m) => `- ${m.content} <!-- quipu:id=${m.id} mode=${m.mode} trust=${m.trust} -->`), ''].join('\n'))
          .join('\n')
        return new HttpResponse(text, { headers: { 'Content-Type': 'text/markdown; charset=utf-8', 'Content-Disposition': `attachment; filename="quipu-export-${day}.md"` } })
      }
      const lines = [JSON.stringify({ type: 'header', format: 'quipu-jsonl', version: 1, exported_at: nowISO(), generator: 'quipu-mock' })]
      for (const p of list) {
        lines.push(JSON.stringify({ type: 'project', project: access(p).project }))
        for (const m of db.memories.filter((x) => x.project_id === p.id && keep(x))) lines.push(JSON.stringify({ type: 'memory', memory: m }))
      }
      lines.push(JSON.stringify({ type: 'end', memories: lines.length - 1 - list.length }))
      return new HttpResponse(lines.join('\n') + '\n', { headers: { 'Content-Type': 'application/x-ndjson', 'Content-Disposition': `attachment; filename="quipu-export-${day}.jsonl"` } })
    })),
  ]
}
