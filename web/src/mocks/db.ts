// In-memory fake backend state for development (`npm run dev:mock`) and
// tests. Shapes follow docs/api.md and internal/domain. Never bundled into a
// production build (see vite.config.ts and scripts/check-dist.mjs).

import type {
  Agent,
  APIKey,
  Binding,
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
} from '../api/types'

export const QUIPU_MOCK_DB = 'QUIPU_MOCK_DB'

export interface MockDB {
  now: number
  seq: number
  session: { loggedIn: boolean; csrf: string }
  password: string
  failedLogins: number
  /** Set to make /v1/search report a keyword fallback notice. */
  searchNotice?: string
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
}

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
  uses: number
  ago: number
  history: { content: string; by: 'user' | number; op?: VersionOp; reason?: string; ago: number; kind?: MemoryKind; mode?: MemoryMode }[]
  excerpt?: string
}

const REPO = 'github.com/evilgaoshu/quipu'

const SEED: SeedMemory[] = [
  {
    project: 0, kind: 'fact', mode: 'pinned', trust: 'human', agent: 0, repo: REPO, branch: 'main', uses: 41, ago: 60 * 3,
    excerpt: 'user: never run the build on this laptop, everything heavy goes to the build box',
    history: [
      { content: 'Builds and tests run on the remote build machine, not locally.', by: 0, ago: 60 * 24 * 9 },
      { content: 'Heavy work (builds, tests, npm install) runs on the remote build machine; the laptop only edits code and runs git.', by: 'user', reason: 'Be explicit about which tasks', ago: 60 * 24 * 4 },
      { content: 'Heavy work (builds, tests, npm install, docker build) runs on the remote build machine; the laptop only edits code and runs git.', by: 'user', reason: 'docker build too', ago: 60 * 3 },
    ],
  },
  {
    project: 0, kind: 'decision', mode: 'auto', trust: 'human', agent: 1, repo: REPO, branch: 'main', uses: 17, ago: 60 * 26,
    history: [
      { content: 'SQLite (modernc.org/sqlite, pure Go) is the primary store so the binary builds with CGO_ENABLED=0. Qdrant stays optional behind internal/index.', by: 1, ago: 60 * 24 * 6 },
      { content: 'SQLite (modernc.org/sqlite, pure Go) is the primary store so the binary builds with CGO_ENABLED=0. Qdrant stays optional behind internal/index.', by: 'user', op: 'approve', reason: 'confirmed', ago: 60 * 26 },
    ],
  },
  {
    project: 0, kind: 'preference', mode: 'auto', trust: 'agent', agent: 1, repo: REPO, branch: 'feat/web-ui', uses: 9, ago: 60 * 5,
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
]

export function createDB(opts: { loggedIn?: boolean } = {}): MockDB {
  const db: MockDB = {
    now: Date.now(),
    seq: 0,
    session: { loggedIn: opts.loggedIn ?? false, csrf: 'csrf-mock-token' },
    password: 'quipu',
    failedLogins: 0,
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
        ? { agent_id: agentIds[s.agent], harness: db.agents[s.agent]!.harness, repo: s.repo, branch: s.branch, session_id: 'sess_' + id.slice(-6).toLowerCase(), cwd: '~/src/quipu', ...(s.excerpt ? { excerpt: s.excerpt } : {}) }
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
      proposed: { content: pending.content, kind: pending.kind, mode: pending.mode, scope: {} },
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

  refreshIndex(db)
  db.index.indexed = Math.max(0, db.index.total - 2)
  db.index.pending = 1
  db.index.failed = 1
  return db
}

export function defaultSettings(): ProjectSettings {
  return { inject_budget_tokens: 1500, prompt_budget_tokens: 800, auto_inject_limit: 8, extraction: 'on', agent_write_review: false, inject_trust: 'any' }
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
