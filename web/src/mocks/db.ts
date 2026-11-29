// In-memory fake backend state for development (`npm run dev:mock`) and
// tests. Shapes follow docs/api.md and internal/domain. Never bundled into a
// production build (see vite.config.ts and scripts/check-dist.mjs).

import type {
  Agent,
  APIKey,
  Binding,
  GrantEntry,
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
  user: User
  projects: ProjectWithPerms[]
  settings: Record<string, ProjectSettings>
  bindings: Record<string, (Binding & { id: string })[]>
  memories: Memory[]
  versions: MemoryVersion[]
  reviews: Review[]
  agents: Agent[]
  keys: APIKey[]
  grants: Record<string, GrantEntry[]>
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
    project: 0, kind: 'fact', mode: 'auto', trust: 'agent', status: 'pending', agent: 2, repo: REPO, branch: 'main', uses: 0, ago: 40,
    history: [{ content: 'The Web UI is embedded with go:embed from internal/webui/dist.', by: 2, ago: 40 }],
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
      llm: { provider: 'openai', base_url: 'https://gateway.example.com/v1', model: 'gemini-4-hydrogen', api_key_set: true },
      embedding: { provider: 'gemini', base_url: 'https://gateway.example.com', model: 'gemini-embedding-2', dim: 768, api_key_set: true },
    },
    index: { provider: 'gemini', model: 'gemini-embedding-2', dim: 768, total: 0, indexed: 0, pending: 0, failed: 0, rebuilding: false },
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
      id, kind: 'personal', owner_user_id: userId, name, description, perms: [...ALL],
      created_at: isoAgo(db, 60 * 24 * 28), updated_at: isoAgo(db, 60 * 24 * 2),
      ...(archivedAgo ? { archived_at: isoAgo(db, archivedAgo) } : {}),
    })
  }
  const [p0, p1, p2] = db.projects.map((p) => p.id) as [string, string, string]
  db.settings[p0] = { inject_budget_tokens: 1500, auto_inject_limit: 8, extraction: 'review', inject_trust: 'any' }
  db.settings[p1] = { inject_budget_tokens: 1200, auto_inject_limit: 6, extraction: 'on', inject_trust: 'any' }
  db.settings[p2] = { inject_budget_tokens: 1500, auto_inject_limit: 8, extraction: 'off', inject_trust: 'human' }
  db.bindings[p0] = [
    { id: nextId(db), type: 'repo', value: REPO },
    { id: nextId(db), type: 'path', value: '~/src/quipu/**' },
  ]
  db.bindings[p1] = [
    { id: nextId(db), type: 'repo', value: 'github.com/example/dotfiles' },
    { id: nextId(db), type: 'default', value: '' },
  ]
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
  db.grants[a0] = [
    { project_id: p0, perms: [...ALL] },
    { project_id: p1, perms: ['read', 'inject'] },
  ]
  db.grants[a1] = [{ project_id: p0, perms: ['read', 'inject', 'write'] }]
  db.grants[a2] = [{ project_id: p0, perms: ['read'] }]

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
  db.reviews.push(
    {
      id: nextId(db), memory_id: m(0).id, project_id: p0, action: 'update',
      proposed: { content: 'Heavy work (builds, tests, benchmarks, npm install, docker build) runs on the remote build machine over SSH; the laptop only edits code and runs git.' },
      current: m(0), proposed_by: { type: 'agent', id: a1 }, reason: 'The user said benchmarks also go to the remote machine.', status: 'pending', created_at: isoAgo(db, 25),
    },
    {
      id: nextId(db), project_id: p0, action: 'add',
      proposed: { content: 'Run `make web` to build the UI and copy it into internal/webui/dist before go build.', kind: 'procedure', mode: 'auto' },
      current: null, proposed_by: { type: 'agent', id: a0 }, reason: 'Extracted from session', status: 'pending', created_at: isoAgo(db, 50),
    },
    {
      id: nextId(db), memory_id: m(6).id, project_id: p0, action: 'update',
      proposed: { mode: 'auto' },
      current: m(6), proposed_by: { type: 'agent', id: a0 }, reason: 'Only relevant when writing docs, no need to pin it.', status: 'pending', created_at: isoAgo(db, 60 * 4),
    },
    {
      id: nextId(db), memory_id: m(3).id, project_id: p0, action: 'archive',
      proposed: {}, current: m(3), proposed_by: { type: 'agent', id: a1 }, reason: 'Superseded by the package docs in internal/api.', status: 'pending', created_at: isoAgo(db, 60 * 9),
    },
  )

  refreshIndex(db)
  db.index.indexed = Math.max(0, db.index.total - 2)
  db.index.pending = 1
  db.index.failed = 1
  return db
}

export function refreshIndex(db: MockDB): void {
  const total = db.memories.filter((m) => m.status === 'active').length
  db.index.total = total
  if (!db.index.rebuilding) {
    db.index.indexed = Math.min(total, Math.max(db.index.indexed, total - db.index.pending - db.index.failed))
  }
  if (db.providers.embedding.provider === 'none') {
    db.index = { ...db.index, provider: 'none', model: '', dim: 0, indexed: 0, pending: 0, failed: 0 }
  } else {
    db.index.provider = db.providers.embedding.provider
    db.index.model = db.providers.embedding.model
    db.index.dim = db.providers.embedding.dim
  }
}

export function hash(content: string): string {
  let h = 2166136261
  for (const ch of content.toLowerCase().replace(/\s+/g, ' ')) {
    h ^= ch.codePointAt(0)!
    h = Math.imul(h, 16777619) >>> 0
  }
  return h.toString(16).padStart(8, '0').repeat(8)
}
