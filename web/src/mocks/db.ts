// In-memory fake backend state for development (`npm run dev:mock`) and
// tests. Shapes follow docs/api.md and internal/domain. Never bundled into a
// production build (see vite.config.ts and scripts/check-dist.mjs).

import type {
  Agent,
  APIKey,
  AuditEntry,
  ExtractionRun,
  Injection,
  SessionView,
  Team,
  TeamInvite,
  TeamMember,
  Binding,
  DemoStatus,
  Grant,
  IndexStatus,
  Memory,
  MemoryKind,
  MemoryMode,
  MemoryStatus,
  MemoryVersion,
  ProjectSettings,
  ProjectWithPerms,
  ProviderSettings,
  Review,
  Trust,
  User,
  VersionOp,
  Actor,
  RelationType,
} from '../api/types'

export const QUIPU_MOCK_DB = 'QUIPU_MOCK_DB'

export interface MockDB {
  now: number
  seq: number
  session: { loggedIn: boolean; csrf: string }
  password: string
  failedLogins: number
  /** v1.1 two-factor state per user id (mock TOTP code: 123456). */
  mfa: Record<string, { enabled: boolean; enabled_at?: string; recovery: string[] }>
  require2fa: boolean
  /** Pending second-factor sign-in. */
  mfaChallenge: { token: string; userId: string } | null
  /** v1.1 active Web sessions and step-up re-authentication state. */
  webSessions: MockWebSession[]
  currentWebSessionId: string
  reauthWindowMs: number
  failedReauths: number
  /** Set to make /v1/search report a keyword fallback notice. */
  searchNotice?: string
  /** Demo mode configuration served by GET /v1/demo. */
  demo: DemoStatus
  /** One-time local tickets for POST /v1/auth/local-ticket (from `quipu open`). */
  localTickets: Record<string, { userId: string; expiresAt: number; used?: boolean }>
  /** When true, POST /v1/auth/local-ticket simulates a non-loopback/proxied 403. */
  localTicketForbidden?: boolean
  /** Server version served by GET /healthz (same normalized form as buildinfo.Version). */
  version: string
  user: User
  projects: ProjectWithPerms[]
  settings: Record<string, ProjectSettings>
  bindings: Record<string, Binding[]>
  memories: Memory[]
  versions: MemoryVersion[]
  reviews: Review[]
  agents: Agent[]
  keys: APIKey[]
  grants: Record<string, Grant[]>
  providers: ProviderSettings
  index: IndexStatus
  /** Every account; `user` is the one signed in. */
  users: User[]
  passwords: Record<string, string>
  teams: MockTeam[]
  members: TeamMember[]
  /** Mock keeps the plaintext code to resolve previews (the server stores a hash). */
  invites: (TeamInvite & { code: string })[]
  sessions: MockSession[]
  injections: Injection[]
  runs: ExtractionRun[]
  audit: AuditEntry[]
  /** v0.3 memory relations. */
  relations: MockRelation[]
  /** v0.3 injection hits: injection id -> memory id -> hit. */
  hits: Record<string, Record<string, { at: string; via: 'transcript' | 'mcp' }>>
}

export interface MockRelation {
  from_id: string
  to_id: string
  type: RelationType
  created_by: Actor
  note?: string
  created_at: string
}

/** Team without the caller-dependent fields (role, member_count, can_manage). */
export type MockTeam = Omit<Team, 'role' | 'member_count' | 'can_manage'>
export type MockSession = Omit<SessionView, 'agent_name' | 'injections'>
export interface MockWebSession {
  id: string
  user_id: string
  ip: string
  user_agent: string
  mfa_used: boolean
  created_at: string
  last_used_at: string
  expires_at: string
  hard_expires_at: string
  reauthenticated_at?: string
}

/** A valid invitation code in the seed data (for the invite page in mock mode). */
export const DEMO_INVITE = 'qi_demo-invite-code'

const ALL = ['read', 'inject', 'write', 'update', 'delete'] as const

function fakeULID(n: number): string {
  const alphabet = '0123456789ABCDEFGHJKMNPQRSTVWXYZ'
  let s = ''
  let x = n * 7919 + 104729
  for (let i = 0; i < 16; i++) {
    s += alphabet[x % 32]
    x = Math.floor(x / 32) + ((n * (i + 3)) % 97)
  }
  return '01JQ8Z' + n.toString(32).toUpperCase().padStart(4, '0') + s
}

export function nextId(db: MockDB): string {
  db.seq += 1
  return fakeULID(db.seq)
}

export function isoAgo(db: MockDB, minutes: number): string {
  return new Date(db.now - minutes * 60_000).toISOString()
}

export function nowISO(): string {
  return new Date().toISOString()
}

interface SeedMemory {
  project: number
  kind: MemoryKind
  mode: MemoryMode
  trust: Trust
  status?: MemoryStatus
  agent?: number
  repo?: string
  branch?: string
  commit?: string
  uses: number
  ago: number
  history: { content: string; by: 'user' | number; op?: VersionOp; reason?: string; ago: number; kind?: MemoryKind; mode?: MemoryMode }[]
  excerpt?: string
  excerptStatus?: 'available' | 'expired' | 'restricted'
}

const REPO = 'github.com/evilgaoshu/quipu'

const SEED: SeedMemory[] = [
  {
    project: 0, kind: 'fact', mode: 'pinned', trust: 'human', agent: 0, repo: REPO, branch: 'main',
    commit: 'a1b2c3d4e5f60718293a4b5c6d7e8f9012345678', uses: 41, ago: 60 * 3,
    excerpt: 'user: never run the build on this laptop, everything heavy goes to the build box (token [REDACTED:openai_key])',
    excerptStatus: 'available',
    history: [
      { content: 'Builds and tests run on the remote build machine, not locally.', by: 0, ago: 60 * 24 * 9 },
      { content: 'Heavy work (builds, tests, npm install) runs on the remote build machine; the laptop only edits code and runs git.', by: 'user', reason: 'Be explicit about which tasks', ago: 60 * 24 * 4 },
      { content: 'Heavy work (builds, tests, npm install, docker build) runs on the remote build machine; the laptop only edits code and runs git.', by: 'user', reason: 'docker build too', ago: 60 * 3 },
    ],
  },
  {
    project: 0, kind: 'decision', mode: 'auto', trust: 'human', agent: 1, repo: REPO, branch: 'main',
    commit: '9f8e7d6c5b4a39281706f5e4d3c2b1a098765432', excerptStatus: 'expired', uses: 17, ago: 60 * 26,
    history: [
      { content: 'SQLite (modernc.org/sqlite, pure Go) is the primary store so the binary builds with CGO_ENABLED=0. Qdrant stays optional behind internal/index.', by: 1, ago: 60 * 24 * 6 },
      { content: 'SQLite (modernc.org/sqlite, pure Go) is the primary store so the binary builds with CGO_ENABLED=0. Qdrant stays optional behind internal/index.', by: 'user', op: 'approve', reason: 'confirmed', ago: 60 * 26 },
    ],
  },
  {
    project: 0, kind: 'preference', mode: 'auto', trust: 'agent', agent: 1, repo: REPO, branch: 'feat/web-ui',
    commit: 'deadbeef1234567890abcdef1234567890abcdef', uses: 9, ago: 60 * 5,
    history: [
      { content: 'Commit messages follow Conventional Commits.', by: 1, ago: 60 * 24 * 2 },
      { content: 'Commit messages follow Conventional Commits and end with a Co-Authored-By trailer.', by: 1, reason: 'User corrected the trailer rule', ago: 60 * 5 },
    ],
  },
  {
    project: 0, kind: 'procedure', mode: 'auto', trust: 'human', uses: 6, ago: 60 * 50,
    history: [
      { content: 'To add a REST module: create internal/api/<feature>, register it from init with api.RegisterModule, and add a one-line module_<feature>.go blank import in internal/server.', by: 'user', ago: 60 * 50 },
    ],
  },
  {
    project: 0, kind: 'fact', mode: 'manual', trust: 'agent', agent: 0, repo: REPO, branch: 'main', uses: 2, ago: 60 * 30,
    history: [{ content: 'Gemini embeddings take outputDimensionality; Quipu defaults to 768 dimensions.', by: 0, ago: 60 * 30 }],
  },
  {
    project: 0, kind: 'decision', mode: 'auto', trust: 'agent', agent: 1, repo: REPO, branch: 'feat/search', uses: 4, ago: 60 * 8,
    history: [{ content: 'Hybrid search merges FTS5 and vector results with reciprocal rank fusion (k = 60).', by: 1, ago: 60 * 8 }],
  },
  {
    project: 0, kind: 'preference', mode: 'pinned', trust: 'human', uses: 33, ago: 60 * 24 * 3,
    history: [{ content: '代码注释和标识符用英文；docs/ 下的设计类文档用中文；README 和用户文档用英文。', by: 'user', ago: 60 * 24 * 3 }],
  },
  {
    project: 0, kind: 'note', mode: 'manual', trust: 'agent', agent: 0, repo: REPO, branch: 'main', uses: 1, ago: 60 * 70,
    history: [{ content: 'gemini-4-hydrogen is a thinking model: give it max_tokens of at least 4096 or answers get cut off.', by: 0, ago: 60 * 70 }],
  },
  {
    project: 0, kind: 'procedure', mode: 'auto', trust: 'agent', status: 'pending', agent: 0, repo: REPO, branch: 'main', uses: 0, ago: 50,
    history: [{ content: 'Run `make web` to build the UI and copy it into internal/webui/dist before go build.', by: 0, ago: 50 }],
  },
  {
    project: 0, kind: 'fact', mode: 'auto', trust: 'human', status: 'archived', uses: 12, ago: 60 * 24,
    history: [
      { content: 'The server listens on 0.0.0.0:8080 by default.', by: 'user', ago: 60 * 24 * 12 },
      { content: 'The server listens on 0.0.0.0:8080 by default.', by: 'user', op: 'archive', reason: 'Outdated: now loopback only', ago: 60 * 24 },
    ],
  },
  {
    project: 0, kind: 'procedure', mode: 'manual', trust: 'human', uses: 3, ago: 60 * 24 * 5,
    history: [{ content: 'Migrations are named NNNN_name.sql. Never edit one that is already on main; add a new file instead.', by: 'user', ago: 60 * 24 * 5 }],
  },
  {
    project: 0, kind: 'fact', mode: 'auto', trust: 'agent', agent: 1, repo: REPO, branch: 'main', uses: 7, ago: 60 * 12,
    history: [{ content: 'The default listen address is 127.0.0.1:7737; Quipu binds loopback only unless configured otherwise.', by: 1, ago: 60 * 12 }],
  },
  {
    project: 1, kind: 'preference', mode: 'pinned', trust: 'human', uses: 22, ago: 60 * 24 * 20,
    history: [{ content: 'Use ripgrep (rg) instead of grep in scripts.', by: 'user', ago: 60 * 24 * 20 }],
  },
  {
    project: 1, kind: 'fact', mode: 'auto', trust: 'agent', agent: 0, repo: 'github.com/example/dotfiles', branch: 'main', uses: 3, ago: 60 * 24 * 2,
    history: [{ content: 'The shell prompt is configured in .config/starship.toml.', by: 0, ago: 60 * 24 * 2 }],
  },
  // v0.3: two memories nobody used for months (stale under decay_days = 90).
  {
    project: 0, kind: 'procedure', mode: 'auto', trust: 'agent', agent: 0, repo: REPO, branch: 'main', uses: 0, ago: 60 * 24 * 100,
    history: [{ content: 'To embed the UI, run npm run build in web/ and copy web/dist into internal/webui/dist by hand.', by: 0, ago: 60 * 24 * 100 }],
  },
  {
    project: 0, kind: 'fact', mode: 'auto', trust: 'human', uses: 0, ago: 60 * 24 * 130,
    history: [{ content: 'The release checklist lives in docs/release.md.', by: 'user', ago: 60 * 24 * 130 }],
  },
]

export function createDB(opts: { loggedIn?: boolean } = {}): MockDB {
  const db: MockDB = {
    now: Date.now(),
    seq: 0,
    session: { loggedIn: opts.loggedIn ?? false, csrf: 'csrf-mock-token' },
    password: 'quipu',
    failedLogins: 0,
    mfa: {},
    require2fa: false,
    mfaChallenge: null,
    webSessions: [],
    currentWebSessionId: '',
    reauthWindowMs: 10 * 60_000,
    failedReauths: 0,
    demo: { enabled: false },
    localTickets: {},
    localTicketForbidden: false,
    version: '1.0.0',
    user: undefined as unknown as User,
    projects: [],
    settings: {},
    bindings: {},
    memories: [],
    versions: [],
    reviews: [],
    agents: [],
    keys: [],
    grants: {},
    providers: {
      llm: { provider: 'openai', base_url: 'https://gateway.example.com/v1', model: 'gemini-4-hydrogen', max_tokens: 4096, api_key_set: true, source: 'database' },
      embedding: { provider: 'gemini', base_url: 'https://gateway.example.com', model: 'gemini-embedding-2', dim: 768, api_key_set: true, source: 'config' },
    },
    users: [],
    passwords: {},
    teams: [],
    members: [],
    invites: [],
    sessions: [],
    injections: [],
    runs: [],
    audit: [],
    relations: [],
    hits: {},
    index: {
      provider: 'gemini', model: 'gemini-embedding-2', dim: 768, total: 0, indexed: 0, pending: 0, failed: 0, rebuilding: false,
      serving: 'gemini/gemini-embedding-2@768',
      spaces: [{ id: 1, model: { provider: 'gemini', model: 'gemini-embedding-2', dim: 768 }, status: 'active', vectors: 0 }],
    },
  }

  const userId = nextId(db)
  db.user = {
    id: userId, username: 'admin', display_name: 'Admin', is_admin: true, has_password: true,
    created_at: isoAgo(db, 60 * 24 * 30), updated_at: isoAgo(db, 60 * 24 * 30),
  }

  const projectSeed: [string, string, number | null][] = [
    ['quipu', 'Memory server for coding agents', null],
    ['dotfiles', 'Shell, editor and git configuration', null],
    ['old-experiments', 'Prototypes from before the Go rewrite', 60 * 24 * 7],
  ]
  for (const [name, description, archivedAgo] of projectSeed) {
    const id = nextId(db)
    db.projects.push({
      id, kind: 'personal', owner_user_id: userId, name, description, perms: archivedAgo ? ['read'] : [...ALL], can_manage: true,
      created_at: isoAgo(db, 60 * 24 * 28), updated_at: isoAgo(db, 60 * 24 * 2),
      ...(archivedAgo ? { archived_at: isoAgo(db, archivedAgo) } : {}),
    })
  }
  const [p0, p1, p2] = db.projects.map((p) => p.id) as [string, string, string]
  db.settings[p0] = { ...defaultSettings(), extraction: 'review' }
  db.settings[p1] = { ...defaultSettings(), inject_budget_tokens: 1200, auto_inject_limit: 6 }
  db.settings[p2] = { ...defaultSettings(), extraction: 'off', inject_trust: 'human' }
  const binding = (project_id: string, type: Binding['type'], pattern: string): Binding => ({
    id: nextId(db), project_id, type, pattern, created_at: isoAgo(db, 60 * 24 * 20),
  })
  db.bindings[p0] = [binding(p0, 'git_remote', REPO), binding(p0, 'path', '/home/dev/src/quipu')]
  db.bindings[p1] = [binding(p1, 'git_remote', 'github.com/example/dotfiles')]
  db.bindings[p2] = []

  const agentSeed: [string, string, string, boolean][] = [
    ['claude-code@laptop', 'claude-code', 'Main laptop', false],
    ['codex@build-box', 'codex', 'Runs on the remote build machine', false],
    ['gemini-cli@laptop', 'gemini-cli', 'Trial', true],
  ]
  for (const [name, harness, description, disabled] of agentSeed) {
    db.agents.push({
      id: nextId(db), user_id: userId, name, harness, description,
      created_at: isoAgo(db, 60 * 24 * 21), updated_at: isoAgo(db, 60 * 24 * 3),
      ...(disabled ? { disabled_at: isoAgo(db, 60 * 24 * 3) } : {}),
    })
  }
  const [a0, a1, a2] = db.agents.map((a) => a.id) as [string, string, string]
  db.keys.push(
    { id: nextId(db), agent_id: a0, name: 'laptop', prefix: 'qp_7Hk2', created_at: isoAgo(db, 60 * 24 * 21), last_used_at: isoAgo(db, 9) },
    { id: nextId(db), agent_id: a0, name: 'old laptop', prefix: 'qp_c91x', created_at: isoAgo(db, 60 * 24 * 40), last_used_at: isoAgo(db, 60 * 24 * 22), revoked_at: isoAgo(db, 60 * 24 * 21) },
    { id: nextId(db), agent_id: a1, name: 'build-box', prefix: 'qp_Mz4q', created_at: isoAgo(db, 60 * 24 * 20), last_used_at: isoAgo(db, 60 * 2) },
  )
  const grant = (agent_id: string, project_id: string, perms: Grant['perms']): Grant => ({
    agent_id, project_id, perms, effective: perms, created_at: isoAgo(db, 60 * 24 * 20), updated_at: isoAgo(db, 60 * 24 * 20),
  })
  db.grants[a0] = [grant(a0, p0, [...ALL]), grant(a0, p1, ['read', 'inject'])]
  db.grants[a1] = [grant(a1, p0, ['read', 'inject', 'write'])]
  db.grants[a2] = [grant(a2, p0, ['read'])]

  const agentIds = [a0, a1, a2]
  const projectIds = [p0, p1, p2]
  for (const s of SEED) {
    const id = nextId(db)
    const actorOf = (by: 'user' | number): Actor => (by === 'user' ? { type: 'user', id: userId } : { type: 'agent', id: agentIds[by]! })
    const first = s.history[0]!
    const last = s.history[s.history.length - 1]!
    const memory: Memory = {
      id, project_id: projectIds[s.project]!, content: last.content, content_hash: hash(last.content),
      kind: s.kind, mode: s.mode, status: s.status ?? 'active', trust: s.trust, scope: {},
      source: s.agent !== undefined
        ? {
            agent_id: agentIds[s.agent],
            agent_name: db.agents[s.agent]!.name,
            harness: db.agents[s.agent]!.harness,
            repo: s.repo,
            branch: s.branch,
            ...(s.commit ? { commit: s.commit } : {}),
            cwd: '~/src/quipu',
            ...(s.excerpt ? { excerpt: s.excerpt } : {}),
            ...(s.excerptStatus ? { excerpt_status: s.excerptStatus } : {}),
          }
        : {},
      created_by: actorOf(first.by), version: s.history.length, use_count: s.uses,
      ...(s.uses ? { last_used_at: isoAgo(db, Math.max(5, s.ago / 3)) } : {}),
      created_at: isoAgo(db, first.ago), updated_at: isoAgo(db, s.ago),
    }
    if (memory.scope && s.project === 0 && s.kind === 'procedure' && s.mode === 'auto') memory.scope = { paths: ['internal/api/**', 'internal/server/**'] }
    db.memories.push(memory)
    s.history.forEach((h, i) => {
      db.versions.push({
        id: nextId(db), memory_id: id, version: i + 1, op: h.op ?? (i === 0 ? 'create' : 'update'),
        snapshot: {
          ...memory, content: h.content, version: i + 1, kind: h.kind ?? memory.kind, mode: h.mode ?? memory.mode,
          status: h.op === 'archive' ? 'archived' : s.status === 'pending' ? 'pending' : 'active',
          trust: i === 0 ? (h.by === 'user' ? 'human' : 'agent') : memory.trust, updated_at: isoAgo(db, h.ago),
        },
        actor: actorOf(h.by), reason: h.reason ?? '', created_at: isoAgo(db, h.ago),
      })
    })
  }

  const m = (i: number) => db.memories[i]!
  const names = (id: string) => db.agents.find((a) => a.id === id)!.name
  const review = (r: Omit<Review, 'id' | 'project_id' | 'status' | 'stale' | 'proposer_name' | 'base_version'>): Review => ({
    id: nextId(db), project_id: p0, status: 'pending', stale: false, proposer_name: names(r.proposed_by.id),
    base_version: r.memory_id ? db.memories.find((x) => x.id === r.memory_id)!.version : 0, ...r,
  })
  const pending = m(8)
  db.reviews.push(
    review({
      memory_id: m(0).id, action: 'update',
      proposed: { content: 'Heavy work (builds, tests, benchmarks, npm install, docker build) runs on the remote build machine over SSH; the laptop only edits code and runs git.' },
      proposed_by: { type: 'agent', id: a1 }, reason: 'The user said benchmarks also go to the remote machine.', created_at: isoAgo(db, 25),
    }),
    review({
      memory_id: pending.id, action: 'add',
      proposed: { content: pending.content, kind: pending.kind, mode: pending.mode, scope: {}, supersedes: [m(14).id], related: [m(3).id] },
      proposed_by: { type: 'agent', id: a0 }, reason: 'Extracted from session', created_at: isoAgo(db, 50),
    }),
    review({
      memory_id: m(6).id, action: 'update', proposed: { mode: 'auto' },
      proposed_by: { type: 'agent', id: a0 }, reason: 'Only relevant when writing docs, no need to pin it.', created_at: isoAgo(db, 60 * 4),
    }),
    review({
      memory_id: m(3).id, action: 'archive', proposed: { status: 'archived' },
      proposed_by: { type: 'agent', id: a1 }, reason: 'Superseded by the package docs in internal/api.', created_at: isoAgo(db, 60 * 9),
    }),
  )

  seedV02(db, { userId, p0, p1, agents: [a0, a1, a2] })
  seedV03(db, userId)

  refreshIndex(db)
  db.index.indexed = Math.max(0, db.index.total - 2)
  db.index.pending = 1
  db.index.failed = 1
  return db
}

/** Users, teams, invitations, sessions, injection log, extraction runs and audit entries. */
function seedV02(db: MockDB, ids: { userId: string; p0: string; p1: string; agents: string[] }): void {
  const { userId, p0, agents } = ids
  const [a0, a1, a2] = agents as [string, string, string]
  db.users.push(db.user)
  db.passwords[userId] = db.password
  const mkUser = (username: string, display_name: string, extra: Partial<User> = {}): User => {
    const u: User = {
      id: nextId(db), username, display_name, email: `${username}@example.com`, is_admin: false, has_password: true,
      created_at: isoAgo(db, 60 * 24 * 25), updated_at: isoAgo(db, 60 * 24 * 5), ...extra,
    }
    db.users.push(u)
    db.passwords[u.id] = 'password123'
    return u
  }
  const alice = mkUser('alice', 'Alice Chen')
  const bob = mkUser('bob', 'Bob Li')
  mkUser('carol', 'Carol', { disabled_at: isoAgo(db, 60 * 24 * 2), has_password: false })

  // Seed active Web sessions for admin, alice, and bob.
  const mkWebSession = (user_id: string, ip: string, user_agent: string, mfa_used: boolean, createdAgo: number, usedAgo: number, reauthed = false): MockWebSession => {
    const created = isoAgo(db, createdAgo)
    const lastUsed = isoAgo(db, usedAgo)
    const s: MockWebSession = {
      id: nextId(db),
      user_id,
      ip,
      user_agent,
      mfa_used,
      created_at: created,
      last_used_at: lastUsed,
      expires_at: new Date(db.now - usedAgo * 60_000 + 7 * 864e5).toISOString(),
      hard_expires_at: new Date(db.now - createdAgo * 60_000 + 30 * 864e5).toISOString(),
      ...(reauthed ? { reauthenticated_at: nowISO() } : {}),
    }
    db.webSessions.push(s)
    return s
  }
  const currentSession = mkWebSession(
    userId,
    '127.0.0.1',
    'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36',
    false,
    120,
    1,
    true,
  )
  db.currentWebSessionId = currentSession.id
  mkWebSession(userId, '198.51.100.42', 'Mozilla/5.0 (X11; Linux x86_64; rv:133.0) Gecko/20100101 Firefox/133.0', true, 60 * 24 * 2, 45)
  mkWebSession(userId, '203.0.113.19', 'Mozilla/5.0 (iPhone; CPU iPhone OS 17_6 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.6 Mobile/15E148 Safari/604.1', true, 60 * 24 * 5, 60 * 6)
  mkWebSession(alice.id, '198.51.100.12', 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36', true, 60 * 24 * 3, 18)
  mkWebSession(alice.id, '203.0.113.8', 'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0.0.0 Safari/537.36 Edg/130.0.0.0', false, 60 * 24 * 6, 60 * 14)
  mkWebSession(bob.id, '198.51.100.77', 'Mozilla/5.0 (X11; Ubuntu; Linux x86_64; rv:132.0) Gecko/20100101 Firefox/132.0', false, 60 * 18, 90)

  const team = (name: string, description: string, ago: number): MockTeam => {
    const t: MockTeam = { id: nextId(db), name, description, created_at: isoAgo(db, ago), updated_at: isoAgo(db, ago) }
    db.teams.push(t)
    return t
  }
  const platform = team('platform', 'Backend platform team', 60 * 24 * 14)
  const guild = team('design-guild', 'UI and docs', 60 * 24 * 9)
  const member = (t: MockTeam, u: User, role: TeamMember['role'], ago: number) =>
    db.members.push({ team_id: t.id, user_id: u.id, username: u.username, display_name: u.display_name, role, created_at: isoAgo(db, ago), updated_at: isoAgo(db, ago) })
  member(platform, db.user, 'owner', 60 * 24 * 14)
  member(platform, alice, 'admin', 60 * 24 * 12)
  member(platform, bob, 'member', 60 * 24 * 6)
  member(guild, alice, 'owner', 60 * 24 * 9)

  db.invites.push(
    {
      id: nextId(db), team_id: platform.id, prefix: 'qi_demo', code: DEMO_INVITE, role: 'member', note: 'for dana',
      created_by: userId, created_at: isoAgo(db, 60 * 3), expires_at: new Date(db.now + 6 * 864e5).toISOString(), state: 'pending',
    },
    {
      id: nextId(db), team_id: platform.id, prefix: 'qi_8bx2', code: 'qi_8bx2-used', role: 'member', created_by: userId,
      created_at: isoAgo(db, 60 * 24 * 7), expires_at: isoAgo(db, -60 * 24), accepted_by: bob.id, accepted_at: isoAgo(db, 60 * 24 * 6), state: 'accepted',
    },
    {
      id: nextId(db), team_id: platform.id, prefix: 'qi_k3m9', code: 'qi_k3m9-revoked', role: 'admin', created_by: userId,
      created_at: isoAgo(db, 60 * 24 * 5), expires_at: isoAgo(db, -60 * 24 * 2), revoked_at: isoAgo(db, 60 * 24 * 4), state: 'revoked',
    },
  )

  // A team project with a memory promoted from the personal "quipu" project.
  const handbook: ProjectWithPerms = {
    id: nextId(db), kind: 'team', team_id: platform.id, name: 'platform-handbook', description: 'Conventions shared by the platform team',
    perms: ['read', 'inject', 'write', 'update', 'delete'], can_manage: true, created_at: isoAgo(db, 60 * 24 * 13), updated_at: isoAgo(db, 60 * 24),
  }
  db.projects.push(handbook)
  db.settings[handbook.id] = { ...defaultSettings(), extraction: 'review', agent_write_review: true, inject_trust: 'human' }
  db.bindings[handbook.id] = []
  const src = db.memories[3]!
  const copy: Memory = {
    ...src, id: nextId(db), project_id: handbook.id, trust: 'human', version: 1, use_count: 2, created_by: { type: 'user', id: userId },
    created_at: isoAgo(db, 60 * 24), updated_at: isoAgo(db, 60 * 24),
    promoted_from: { memory_id: src.id, project_id: src.project_id, at: isoAgo(db, 60 * 24), actor: { type: 'user', id: userId } },
  }
  src.promoted_to = [{ memory_id: copy.id, project_id: handbook.id, at: isoAgo(db, 60 * 24), actor: { type: 'user', id: userId } }]
  db.memories.push(copy)
  db.versions.push({ id: nextId(db), memory_id: copy.id, version: 1, op: 'create', snapshot: { ...copy }, actor: { type: 'user', id: userId }, reason: `promoted from m:${src.id}`, created_at: copy.created_at })
  const teamMem: Memory = {
    id: nextId(db), project_id: handbook.id, content: 'Every public endpoint needs an entry in docs/api.md before it is merged.', content_hash: hash('x'),
    kind: 'decision', mode: 'pinned', status: 'active', trust: 'human', scope: {},
    source: {
      agent_id: '01JQ8ZALICEAGENT0000000001',
      agent_name: 'claude-code@alice',
      harness: 'claude-code',
      session_id: '01JQ8ZALICESESS00000000001',
      repo: 'github.com/evilgaoshu/quipu',
      branch: 'feat/api-docs',
      commit: '7c6b5a4938271605f4e3d2c1b0a9f8e7d6c5b4a3',
      excerpt_status: 'restricted',
    },
    created_by: { type: 'user', id: alice.id },
    version: 1, use_count: 5, created_at: isoAgo(db, 60 * 24 * 10), updated_at: isoAgo(db, 60 * 24 * 10),
  }
  db.memories.push(teamMem)
  db.versions.push({ id: nextId(db), memory_id: teamMem.id, version: 1, op: 'create', snapshot: { ...teamMem }, actor: { type: 'user', id: alice.id }, reason: '', created_at: teamMem.created_at })

  // ---- harness sessions & injection log -------------------------------------
  const m = (i: number) => db.memories[i]!
  const REPO = 'github.com/evilgaoshu/quipu'
  const session = (agent_id: string, harness: string, s: Partial<MockSession> & { started: number; seen: number }): MockSession => {
    const { started, seen, ...rest } = s
    const v: MockSession = {
      id: nextId(db), agent_id, harness, external_id: `5f0c${nextId(db).slice(-12).toLowerCase()}`, repo: REPO, branch: 'main', cwd: '/home/dev/src/quipu',
      project_id: p0, personal_project_id: p0, meta: { model: 'claude-opus' }, started_at: isoAgo(db, started), last_seen_at: isoAgo(db, seen),
      last_event_offset: 0, extracted_seq: 0,
      events: { count: 0, max_seq: 0, tokens: 0, unextracted_count: 0, unextracted_tokens: 0, unextracted_user_messages: 0 }, ...rest,
    }
    db.sessions.push(v)
    return v
  }
  const s1 = session(a0, 'claude-code', {
    branch: 'feat/web-ui', commit: 'a1b2c3d4e5f60718293a4b5c6d7e8f9012345678', started: 180, seen: 20, extracted_seq: 36, last_extracted_at: isoAgo(db, 70), last_event_offset: 48211,
    events: { count: 42, max_seq: 42, tokens: 18240, unextracted_count: 6, unextracted_tokens: 2310, unextracted_user_messages: 2 },
  })
  const s2 = session(a1, 'codex', {
    commit: '9f8e7d6c5b4a39281706f5e4d3c2b1a098765432', started: 60 * 26, seen: 60 * 24, ended_at: isoAgo(db, 60 * 24), extracted_seq: 18, last_extracted_at: isoAgo(db, 60 * 24 - 5), cwd: '/root/work/quipu',
    events: { count: 18, max_seq: 18, tokens: 9120, unextracted_count: 0, unextracted_tokens: 0, unextracted_user_messages: 0 },
  })
  session(a2, 'gemini-cli', { repo: '', branch: '', cwd: '/home/dev', project_id: ids.p1, personal_project_id: ids.p1, started: 60 * 50, seen: 60 * 49, ended_at: isoAgo(db, 60 * 49) })

  // Wire seeded agent memories to real seeded sessions so provenance links work end-to-end.
  const sessionByAgent: Record<string, string> = { [a0]: s1.id, [a1]: s2.id }
  for (const mem of db.memories) {
    if (mem.source.agent_id && !mem.source.session_id && sessionByAgent[mem.source.agent_id]) {
      mem.source.session_id = sessionByAgent[mem.source.agent_id]
      mem.source.session_accessible = true
    }
  }

  const item = (mi: number, tokens: number, score: number, reason: string, signals: Record<string, unknown>) => ({
    id: m(mi).id, project_id: m(mi).project_id, mode: m(mi).mode, tokens, score, reason, signals,
  })
  db.injections.push(
    {
      id: nextId(db), session_id: s1.id, agent_id: a0, event: 'session-start', memory_ids: [m(0).id, m(6).id, m(1).id, m(11).id], tokens: 214, created_at: isoAgo(db, 180),
      details: {
        budget: 1500, tokens: 214, chars: 812, skipped: 2,
        items: [
          item(0, 34, 0, 'pinned', { bound_project: true }),
          item(6, 41, 0, 'pinned', { bound_project: true }),
          item(1, 42, 2.31, 'project bound to this repository, learned in this repository, matches session context', { bound_project: true, source_repo: true, context_rank: 1, human: true, use_count: 17, score: 2.31 }),
          item(11, 31, 1.27, 'project bound to this repository, learned in this repository', { bound_project: true, source_repo: true, use_count: 7, score: 1.27 }),
        ],
      },
    },
    {
      id: nextId(db), session_id: s1.id, agent_id: a0, event: 'prompt', query: 'how do I add a new REST endpoint for teams?', memory_ids: [m(3).id, m(5).id], tokens: 118,
      created_at: isoAgo(db, 150),
      details: {
        budget: 800, tokens: 118, chars: 402, mode: 'hybrid',
        items: [
          item(3, 48, 0.0325, 'semantically similar to the prompt and matches its keywords', { rank: 1, vector_score: 0.83, fts_rank: 1 }),
          item(5, 29, 0.0161, 'semantically similar to the prompt', { rank: 3, vector_score: 0.71 }),
        ],
      },
    },
    {
      id: nextId(db), session_id: s1.id, agent_id: a0, event: 'prompt', query: 'which commit messages format do we use', memory_ids: [m(2).id], tokens: 62, created_at: isoAgo(db, 40),
      details: { budget: 800, tokens: 62, chars: 230, mode: 'keyword', items: [item(2, 30, 0.0164, 'matches all prompt keywords', { rank: 1, fts_rank: 1 })] },
    },
    {
      id: nextId(db), session_id: s2.id, agent_id: a1, event: 'session-start', memory_ids: [m(0).id], tokens: 1480, created_at: isoAgo(db, 60 * 26),
      details: { budget: 1500, tokens: 1480, chars: 5900, pinned_over_budget: 1, items: [item(0, 34, 0, 'pinned', { bound_project: false })] },
    },
  )
  db.runs.push(
    {
      id: nextId(db), session_id: s1.id, agent_id: a0, status: 'ok', from_seq: 1, to_seq: 36, chunks: 2, llm_calls: 2, model: 'gemini-4-hydrogen',
      input_tokens: 15820, output_tokens: 2210, duration_ms: 8420, proposed: 4, created_at: isoAgo(db, 70),
      results: [
        { op: 'add', action: 'pending_review', memory_id: m(8).id, review_id: db.reviews[1]?.id, project_id: p0, kind: 'procedure', mode: 'auto', content: m(8).content, reason: 'The user explained how the UI is embedded', note: 'project reviews extracted memories' },
        { op: 'update', action: 'update_proposed', memory_id: m(0).id, review_id: db.reviews[0]?.id, project_id: p0, kind: 'fact', content: 'Heavy work (builds, tests, benchmarks, npm install, docker build) runs on the remote build machine over SSH.', reason: 'The user said benchmarks also go to the remote machine.' },
        { op: 'add', action: 'duplicate', memory_id: m(2).id, project_id: p0, kind: 'preference', content: 'Use Conventional Commits.', reason: 'Commit style', note: `possible duplicate of m:${m(2).id} (similarity 0.91)` },
        { op: 'add', action: 'skipped', kind: 'note', content: 'The test gateway key is [REDACTED:openai_key].', reason: 'credentials', note: 'contains a secret', redactions: ['openai_key'] },
      ],
    },
    {
      id: nextId(db), session_id: s2.id, agent_id: a1, status: 'failed', from_seq: 1, to_seq: 18, chunks: 1, llm_calls: 1, model: 'gemini-4-hydrogen',
      input_tokens: 9120, output_tokens: 0, duration_ms: 30010, proposed: 0, results: [], error: 'llm: context deadline exceeded (retrying)', created_at: isoAgo(db, 60 * 24 - 5),
    },
  )

  // ---- audit log --------------------------------------------------------------
  const entry = (ago: number, actor: AuditEntry['actor'], action: string, target_type: string, target_id: string, project_id: string | undefined, meta: Record<string, unknown>) => {
    const name = actor.type === 'user' ? db.users.find((u) => u.id === actor.id)?.username : db.agents.find((a) => a.id === actor.id)?.name
    db.audit.push({ id: db.audit.length + 1, actor, ...(name ? { actor_name: name } : {}), action, target_type, target_id, ...(project_id ? { project_id } : {}), meta, created_at: isoAgo(db, ago) })
  }
  const req = { ip: '127.0.0.1', user_agent: 'Mozilla/5.0', request_id: 'req-7f3a' }
  const me: AuditEntry['actor'] = { type: 'user', id: userId }
  entry(60 * 24 * 14, me, 'team.create', 'team', platform.id, undefined, { name: platform.name, ...req })
  entry(60 * 24 * 12, me, 'team.member.add', 'team', platform.id, undefined, { user: 'alice', role: 'admin', ...req })
  entry(60 * 24 * 6, { type: 'user', id: bob.id }, 'team.invite.accept', 'team', platform.id, undefined, { role: 'member', prefix: 'qi_8bx2' })
  entry(60 * 24 * 4, me, 'memory.update', 'memory', m(0).id, p0, { content_hash: ['3f2a…', '9c1d…'], content_len: [96, 118], reason: 'Be explicit about which tasks', ...req })
  entry(60 * 24 * 2, { type: 'agent', id: a1 }, 'memory.update', 'memory', m(2).id, p0, { content_len: [44, 81], reason: 'User corrected the trailer rule' })
  entry(60 * 24, me, 'memory.archive', 'memory', m(9).id, p0, { status: ['active', 'archived'], reason: 'Outdated: now loopback only', ...req })
  entry(60 * 24, me, 'memory.promote', 'memory', copy.id, handbook.id, { source: src.id, source_project: src.project_id, archive_source: false, ...req })
  entry(60 * 20, me, 'project.settings', 'project', p0, p0, { settings: { extraction: ['on', 'review'] }, ...req })
  entry(60 * 8, { type: 'agent', id: a1 }, 'review.create', 'memory', m(0).id, p0, { op: 'update' })
  entry(60 * 5, me, 'settings.provider.update', 'settings', 'embedding', undefined, { provider: ['openai', 'gemini'], model: ['text-embedding-3-small', 'gemini-embedding-2'], api_key_changed: true, ...req })
  entry(60 * 3, me, 'auth.login', 'user', userId, undefined, req)
  entry(60 * 2, { type: 'system', id: '' }, 'memory.create', 'memory', m(8).id, p0, { kind: 'procedure', mode: 'auto', trust: 'agent', content_len: 87, status: 'pending' })
  entry(30, me, 'export', 'project', p0, p0, { format: 'quipu-jsonl', memories: 12, ...req })
  db.audit.reverse()
}

/** Relations and injection hits (v0.3). */
function seedV03(db: MockDB, userId: string): void {
  const m = (i: number) => db.memories[i]!
  // The loopback fact replaced the archived 0.0.0.0:8080 one.
  db.relations.push(
    { from_id: m(11).id, to_id: m(9).id, type: 'supersedes', created_by: { type: 'user', id: userId }, note: 'listen address changed', created_at: isoAgo(db, 60 * 24) },
    { from_id: m(1).id, to_id: m(4).id, type: 'related', created_by: { type: 'agent', id: db.agents[1]!.id }, created_at: isoAgo(db, 60 * 20) },
  )
  const [start, prompt1] = db.injections
  if (start) {
    start.details.dropped = [
      { id: m(5).id, mode: 'auto', tokens: 29, score: 0.62, reason: 'limit' },
      { id: m(14).id, mode: 'auto', tokens: 1240, score: 0.31, reason: 'budget' },
    ]
    db.hits[start.id] = { [m(1).id]: { at: isoAgo(db, 170), via: 'mcp' } }
  }
  for (const inj of db.injections) if (inj.event === 'prompt') inj.details.min_score = 0.55
  if (prompt1) db.hits[prompt1.id] = { [m(3).id]: { at: isoAgo(db, 140), via: 'transcript' } }
  refreshDerived(db)
}

/** Recomputes the derived memory fields (stale, superseded_by) like the server. */
export function refreshDerived(db: MockDB): void {
  const byId = new Map(db.memories.map((x) => [x.id, x]))
  for (const mem of db.memories) {
    const s = db.settings[mem.project_id]
    const last = Math.max(Date.parse(mem.updated_at), mem.last_used_at ? Date.parse(mem.last_used_at) : 0)
    const stale = Boolean(s && s.decay !== 'off' && mem.status === 'active' && mem.mode === 'auto' && last < Date.now() - s.decay_days * 864e5)
    if (stale) mem.stale = true
    else delete mem.stale
    const by = db.relations
      .filter((r) => r.type === 'supersedes' && r.to_id === mem.id)
      .map((r) => byId.get(r.from_id))
      .filter((x) => x && (x.status === 'active' || x.status === 'archived'))
      .map((x) => x!.id)
    if (by.length) mem.superseded_by = by
    else delete mem.superseded_by
  }
}

export function defaultSettings(): ProjectSettings {
  return { inject_budget_tokens: 1500, prompt_budget_tokens: 800, auto_inject_limit: 8, extraction: 'on', agent_write_review: false, inject_trust: 'any', decay: 'flag', decay_days: 90 }
}

export function refreshIndex(db: MockDB): void {
  const total = db.memories.filter((m) => m.status === 'active').length
  db.index.total = total
  if (!db.index.rebuilding) {
    db.index.indexed = Math.min(total, Math.max(db.index.indexed, total - db.index.pending - db.index.failed))
  }
  const e = db.providers.embedding
  if (e.provider === 'none') {
    db.index = { ...db.index, provider: '', model: '', dim: 0, indexed: 0, pending: 0, failed: 0, serving: '' }
    return
  }
  db.index.provider = e.provider
  db.index.model = e.model
  db.index.dim = e.dim ?? 768
  const spaces = db.index.spaces ?? []
  const target = spaces.find((s) => s.model.provider === e.provider && s.model.model === e.model && s.model.dim === db.index.dim)
  if (!target) {
    // A new model builds a new space; the old one keeps serving.
    spaces.push({ id: spaces.length + 1, model: { provider: e.provider, model: e.model, dim: db.index.dim }, status: 'building', vectors: 0 })
    db.index.rebuilding = true
    db.index.indexed = 0
    db.index.pending = total
  } else if (target.status === 'active') {
    target.vectors = db.index.indexed
  }
  db.index.spaces = spaces
}

export function hash(content: string): string {
  let h = 2166136261
  for (const ch of content.toLowerCase().replace(/\s+/g, ' ')) {
    h ^= ch.codePointAt(0)!
    h = Math.imul(h, 16777619) >>> 0
  }
  return h.toString(16).padStart(8, '0').repeat(8)
}
