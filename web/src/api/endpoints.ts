// One function per REST endpoint in docs/api.md. Components never call fetch
// directly; they use these (usually through the hooks in queries.ts).

import { buildURL, getPage, request, requestBlob, requestRaw, setCsrfToken, toPage } from './client'
import type {
  Agent,
  APIKey,
  ApproveReviewRequest,
  AuditEntry,
  AuditFilters,
  CreatedInvite,
  CreateInviteRequest,
  CreateTeamRequest,
  CreateUserRequest,
  ExportParams,
  ImportOptions,
  ImportReport,
  InvitePreview,
  PromoteRequest,
  PromoteResult,
  ReviewCount,
  Role,
  Injection,
  SessionDetail,
  SessionView,
  SignupRequest,
  SignupResponse,
  Team,
  TeamInvite,
  TeamMember,
  UpdateTeamRequest,
  UpdateUserRequest,
  User,
  Binding,
  BindingRequest,
  CreateAgentRequest,
  CreatedKey,
  CreateMemoryRequest,
  CreateProjectRequest,
  DemoStatus,
  DomainReview,
  Grant,
  GrantEntry,
  HealthStatus,
  IndexStatus,
  LoginChallenge,
  LoginRequest,
  LoginResponse,
  MeResponse,
  ReauthRequest,
  ReauthResponse,
  RevokeSessionsResponse,
  SecuritySettings,
  TwoFactorSetup,
  TwoFactorStatus,
  WebSession,
  Memory,
  MemoryFilters,
  MemoryVersion,
  MemoryWriteResult,
  Page,
  PageParams,
  ProjectAccess,
  ProjectSettings,
  ProjectWithPerms,
  ProviderKind,
  ProviderSettings,
  ProviderSettingsUpdate,
  ProviderTestResult,
  RebuildResponse,
  RejectReviewRequest,
  Review,
  ReviewDecision,
  ReviewStatus,
  SearchRequest,
  SearchResponse,
  UpdateAgentRequest,
  UpdateMemoryRequest,
  UpdateProjectRequest,
  AddRelationRequest,
  MemoryRelation,
  RemoveRelationRequest,
  StatsInjections,
  StatsOverview,
  StatsParams,
  StatsUsage,
} from './types'

const enc = encodeURIComponent

async function list<T>(path: string): Promise<T[]> {
  return toPage<T>(await request<unknown>('GET', path)).items
}

// ---- auth -----------------------------------------------------------------

export const auth = {
  /** Signs in, or returns a challenge when the user has two-factor authentication. */
  async login(body: LoginRequest): Promise<LoginResponse | LoginChallenge> {
    const res = await request<LoginResponse | LoginChallenge>('POST', '/v1/auth/login', { body, skipAuthRedirect: true, skipReauth: true })
    if (!('mfa_required' in res)) setCsrfToken(res.csrf_token)
    return res
  },
  /** Completes a sign-in with a TOTP or recovery code. */
  async loginSecondFactor(body: { mfa_token: string; code: string }): Promise<LoginResponse> {
    const res = await request<LoginResponse>('POST', '/v1/auth/login/2fa', { body, skipAuthRedirect: true, skipReauth: true })
    setCsrfToken(res.csrf_token)
    return res
  },
  /** Signs in directly as the demo account when demo mode is enabled. */
  async demoLogin(): Promise<LoginResponse> {
    const res = await request<LoginResponse>('POST', '/v1/auth/demo', { body: {}, skipAuthRedirect: true, skipReauth: true })
    setCsrfToken(res.csrf_token)
    return res
  },
  /** Exchanges a one-time loopback ticket (from `quipu open`) for a Web session. */
  async localTicket(ticket: string): Promise<LoginResponse> {
    const res = await request<LoginResponse>('POST', '/v1/auth/local-ticket', { body: { ticket }, skipAuthRedirect: true, skipReauth: true })
    setCsrfToken(res.csrf_token)
    return res
  },
  async logout(): Promise<void> {
    try {
      await request<void>('POST', '/v1/auth/logout', { skipAuthRedirect: true, skipReauth: true })
    } finally {
      setCsrfToken(null)
    }
  },
  /** Returns null when there is no session (401) instead of throwing. */
  async me(): Promise<MeResponse | null> {
    try {
      const res = await request<MeResponse>('GET', '/v1/auth/me', { skipAuthRedirect: true, skipReauth: true })
      setCsrfToken(res.csrf_token)
      return res
    } catch (e) {
      if (e && typeof e === 'object' && 'status' in e && (e as { status: number }).status === 401) return null
      throw e
    }
  },
  changePassword(body: { old_password: string; new_password: string }): Promise<void> {
    return request('POST', '/v1/auth/password', { body })
  },
  /** Step-up re-authentication for sensitive operations (password or TOTP/recovery code). */
  reauth(body: ReauthRequest): Promise<ReauthResponse> {
    return request('POST', '/v1/auth/reauth', { body, skipReauth: true })
  },
  /** Active Web sessions of the signed-in user. */
  listSessions: () => list<WebSession>('/v1/auth/sessions'),
  revokeSession(id: string): Promise<void> {
    return request('DELETE', `/v1/auth/sessions/${enc(id)}`)
  },
  /** Revokes all other Web sessions of the signed-in user, keeping the current one. */
  revokeOtherSessions(): Promise<RevokeSessionsResponse> {
    return request('DELETE', '/v1/auth/sessions')
  },
}

// ---- demo -----------------------------------------------------------------

export const demo = {
  /** Public: returns demo mode state, banner copy and optional display credentials. */
  async status(): Promise<DemoStatus> {
    try {
      return await request<DemoStatus>('GET', '/v1/demo', { skipAuthRedirect: true, skipReauth: true })
    } catch (e) {
      if (e && typeof e === 'object' && 'status' in e && (e as { status: number }).status === 404) {
        return { enabled: false }
      }
      throw e
    }
  },
}

// ---- health ---------------------------------------------------------------

export const health = {
  /** Public: returns server health and build version from GET /healthz. */
  async get(): Promise<HealthStatus | null> {
    try {
      return await request<HealthStatus>('GET', '/healthz', { skipAuthRedirect: true, skipReauth: true })
    } catch (e) {
      // 503 degraded still returns the HealthStatus JSON body (including version).
      if (e && typeof e === 'object' && 'body' in e) {
        const b = (e as { body?: unknown }).body
        if (b && typeof b === 'object' && typeof (b as { version?: unknown }).version === 'string') {
          return b as HealthStatus
        }
      }
      return null
    }
  },
}

// ---- two-factor authentication (v1.1) ---------------------------------------

export const twoFactor = {
  status(): Promise<TwoFactorStatus> {
    return request('GET', '/v1/auth/2fa')
  },
  setup(password: string): Promise<TwoFactorSetup> {
    return request('POST', '/v1/auth/2fa/setup', { body: { password } })
  },
  async confirm(code: string): Promise<string[]> {
    return (await request<{ recovery_codes: string[] }>('POST', '/v1/auth/2fa/confirm', { body: { code } })).recovery_codes
  },
  disable(password: string, code: string): Promise<void> {
    return request('POST', '/v1/auth/2fa/disable', { body: { password, code } })
  },
  async regenerate(password: string, code: string): Promise<string[]> {
    return (await request<{ recovery_codes: string[] }>('POST', '/v1/auth/2fa/recovery-codes', { body: { password, code } })).recovery_codes
  },
  /** Administrators: another user's lost device. */
  reset(userId: string): Promise<void> {
    return request('DELETE', `/v1/users/${enc(userId)}/2fa`)
  },
  securitySettings(): Promise<SecuritySettings> {
    return request('GET', '/v1/settings/security')
  },
  updateSecuritySettings(body: SecuritySettings): Promise<SecuritySettings> {
    return request('PUT', '/v1/settings/security', { body })
  },
}

// ---- projects -------------------------------------------------------------

/** Flattens ProjectAccess {project, perms, can_manage} for the UI. */
export function normalizeProject(raw: ProjectAccess): ProjectWithPerms {
  return { ...raw.project, perms: raw.perms ?? [], can_manage: Boolean(raw.can_manage) }
}

async function projectCall(method: string, path: string, body?: unknown): Promise<ProjectWithPerms> {
  return normalizeProject(await request<ProjectAccess>(method, path, body === undefined ? {} : { body }))
}

export const projects = {
  async list(): Promise<ProjectWithPerms[]> {
    return (await list<ProjectAccess>('/v1/projects')).map(normalizeProject)
  },
  get: (id: string) => projectCall('GET', `/v1/projects/${enc(id)}`),
  create: (body: CreateProjectRequest) => projectCall('POST', '/v1/projects', body),
  update: (id: string, body: UpdateProjectRequest) => projectCall('PATCH', `/v1/projects/${enc(id)}`, body),
  archive: (id: string) => projectCall('POST', `/v1/projects/${enc(id)}/archive`),
  unarchive: (id: string) => projectCall('POST', `/v1/projects/${enc(id)}/unarchive`),
  getSettings(id: string): Promise<ProjectSettings> {
    return request('GET', `/v1/projects/${enc(id)}/settings`)
  },
  /** Whole replacement: send every field, or omitted ones reset to defaults. */
  putSettings(id: string, body: ProjectSettings): Promise<ProjectSettings> {
    return request('PUT', `/v1/projects/${enc(id)}/settings`, { body })
  },
  listBindings(id: string): Promise<Binding[]> {
    return list<Binding>(`/v1/projects/${enc(id)}/bindings`)
  },
  addBinding(id: string, body: BindingRequest): Promise<Binding> {
    return request('POST', `/v1/projects/${enc(id)}/bindings`, { body })
  },
  deleteBinding(id: string, bindingId: string): Promise<void> {
    return request('DELETE', `/v1/projects/${enc(id)}/bindings/${enc(bindingId)}`)
  },
}

// ---- memories -------------------------------------------------------------

/** Interprets 200/201 Memory vs 202 {memory, review}. */
async function memoryWrite(method: string, path: string, body?: unknown): Promise<MemoryWriteResult> {
  const res = await requestRaw<Memory | { memory: Memory; review: DomainReview }>(method, path, body === undefined ? {} : { body })
  if (res.status === 202 && res.data && 'review' in res.data) return { kind: 'review', memory: res.data.memory, review: res.data.review }
  return { kind: 'applied', memory: res.data as Memory }
}

export const memories = {
  list(projectId: string, filters: MemoryFilters & PageParams = {}): Promise<Page<Memory>> {
    return getPage<Memory>(`/v1/projects/${enc(projectId)}/memories`, { ...filters })
  },
  /** Across projects: projectIds omitted/empty means every readable project. */
  listAll(projectIds: string[] = [], filters: MemoryFilters & PageParams = {}): Promise<Page<Memory>> {
    return getPage<Memory>('/v1/memories', { ...filters, project_id: projectIds.length ? projectIds.join(',') : undefined })
  },
  create: (projectId: string, body: CreateMemoryRequest) => memoryWrite('POST', `/v1/projects/${enc(projectId)}/memories`, body),
  get(id: string): Promise<Memory> {
    return request('GET', `/v1/memories/${enc(id)}`)
  },
  update: (id: string, body: UpdateMemoryRequest) => memoryWrite('PATCH', `/v1/memories/${enc(id)}`, body),
  archive: (id: string, reason?: string) => memoryWrite('POST', `/v1/memories/${enc(id)}/archive`, reason ? { reason } : {}),
  /** Soft delete; undo with restore(id, 0). */
  softDelete: (id: string, reason?: string) => memoryWrite('POST', `/v1/memories/${enc(id)}/delete`, reason ? { reason } : {}),
  /** Hard delete (users only): removes versions and reviews too. */
  hardDelete(id: string, reason?: string): Promise<void> {
    return request('DELETE', `/v1/memories/${enc(id)}`, reason ? { body: { reason } } : {})
  },
  /** Undo an archive (restore(id, 0) only undoes soft deletes). */
  unarchive: (id: string, reason?: string) => memoryWrite('POST', `/v1/memories/${enc(id)}/unarchive`, reason ? { reason } : {}),
  /** Copy into a team project (users only). */
  promote(id: string, body: PromoteRequest): Promise<PromoteResult> {
    return request('POST', `/v1/memories/${enc(id)}/promote`, { body })
  },
  versions(id: string): Promise<MemoryVersion[]> {
    return list<MemoryVersion>(`/v1/memories/${enc(id)}/versions`)
  },
  /** version 0 restores the latest non-deleted version (undo archive / soft delete). */
  restore: (id: string, version: number, reason?: string) =>
    memoryWrite('POST', `/v1/memories/${enc(id)}/restore`, reason ? { version, reason } : { version }),
  confirm(id: string): Promise<Memory> {
    return request('POST', `/v1/memories/${enc(id)}/confirm`, { body: {} })
  },
  /** v0.3 batch lookup (any status, at most 200 ids; unreadable ids are left out). */
  byIds(ids: string[]): Promise<Memory[]> {
    if (!ids.length) return Promise.resolve([])
    return getPage<Memory>('/v1/memories', { ids: ids.join(','), limit: ids.length }).then((p) => p.items)
  },
  /** v0.3 relations of a memory (supersedes | related | contradicts). */
  relations(id: string): Promise<MemoryRelation[]> {
    return list<MemoryRelation>(`/v1/memories/${enc(id)}/relations`)
  },
  addRelation(id: string, body: AddRelationRequest): Promise<MemoryRelation> {
    return request('POST', `/v1/memories/${enc(id)}/relations`, { body })
  },
  removeRelation(id: string, body: RemoveRelationRequest): Promise<void> {
    return request('DELETE', `/v1/memories/${enc(id)}/relations`, { body })
  },
}

// ---- statistics (v0.3) ------------------------------------------------------

function statsQuery(p: StatsParams & { top?: number }) {
  return { query: { project_id: p.project_id?.length ? p.project_id.join(',') : undefined, days: p.days, top: p.top } }
}

export const stats = {
  overview(params: StatsParams = {}): Promise<StatsOverview> {
    return request('GET', '/v1/stats/overview', statsQuery(params))
  },
  /** top: length of the most-injected list (1–50, default 10). */
  injections(params: StatsParams & { top?: number } = {}): Promise<StatsInjections> {
    return request('GET', '/v1/stats/injections', statsQuery(params))
  },
  usage(params: StatsParams = {}): Promise<StatsUsage> {
    return request('GET', '/v1/stats/usage', statsQuery(params))
  },
}

// ---- reviews --------------------------------------------------------------

export const reviews = {
  list(
    params: { status?: ReviewStatus | 'all'; project_id?: string; memory_id?: string; session_id?: string } & PageParams = {},
  ): Promise<Page<Review>> {
    return getPage<Review>('/v1/reviews', { status: 'pending', ...params })
  },
  get(id: string): Promise<Review> {
    return request('GET', `/v1/reviews/${enc(id)}`)
  },
  /** Pending reviews the user can decide (for the nav badge). */
  count(projectId?: string): Promise<ReviewCount> {
    return request('GET', '/v1/reviews/count', projectId ? { query: { project_id: projectId } } : {})
  },
  approve(id: string, body: ApproveReviewRequest = {}): Promise<ReviewDecision> {
    return request('POST', `/v1/reviews/${enc(id)}/approve`, { body })
  },
  reject(id: string, body: RejectReviewRequest = {}): Promise<ReviewDecision> {
    return request('POST', `/v1/reviews/${enc(id)}/reject`, { body })
  },
}

// ---- agents ---------------------------------------------------------------

export const agents = {
  list: () => list<Agent>('/v1/agents'),
  get(id: string): Promise<Agent> {
    return request('GET', `/v1/agents/${enc(id)}`)
  },
  create(body: CreateAgentRequest): Promise<Agent> {
    return request('POST', '/v1/agents', { body })
  },
  update(id: string, body: UpdateAgentRequest): Promise<Agent> {
    return request('PATCH', `/v1/agents/${enc(id)}`, { body })
  },
  remove(id: string): Promise<void> {
    return request('DELETE', `/v1/agents/${enc(id)}`)
  },
  listKeys: (id: string) => list<APIKey>(`/v1/agents/${enc(id)}/keys`),
  createKey(id: string, name?: string): Promise<CreatedKey> {
    return request('POST', `/v1/agents/${enc(id)}/keys`, { body: name ? { name } : {} })
  },
  revokeKey(id: string, keyId: string): Promise<void> {
    return request('DELETE', `/v1/agents/${enc(id)}/keys/${enc(keyId)}`)
  },
  getGrants: (id: string) => list<Grant>(`/v1/agents/${enc(id)}/grants`),
  /** PUT replaces the whole set. */
  async putGrants(id: string, grants: GrantEntry[]): Promise<Grant[]> {
    return toPage<Grant>(await request<unknown>('PUT', `/v1/agents/${enc(id)}/grants`, { body: { grants } })).items
  },
}

// ---- search, index, provider settings ------------------------------------

export const search = {
  query(body: SearchRequest, signal?: AbortSignal): Promise<SearchResponse> {
    return request('POST', '/v1/search', signal ? { body, signal } : { body })
  },
}

export const index = {
  status(): Promise<IndexStatus> {
    return request('GET', '/v1/index/status')
  },
  /** 202 {job_id, queued}. force recomputes every vector instead of only missing/stale ones. */
  rebuild(force = false): Promise<RebuildResponse> {
    return request('POST', '/v1/index/rebuild', force ? { body: { force: true } } : {})
  },
}

export const settings = {
  getProviders(): Promise<ProviderSettings> {
    return request('GET', '/v1/settings/providers')
  },
  putProviders(body: ProviderSettingsUpdate): Promise<ProviderSettings> {
    return request('PUT', '/v1/settings/providers', { body })
  },
  testProvider(kind: ProviderKind): Promise<ProviderTestResult> {
    return request('POST', '/v1/settings/providers/test', { body: { kind } })
  },
}

// ---- users (v0.2) -----------------------------------------------------------

export const users = {
  /** Admins: every user. Others: themselves and their team mates. ids resolves names. */
  list(ids?: string[]): Promise<User[]> {
    return list<User>(ids && ids.length ? `/v1/users?ids=${ids.map(enc).join(',')}` : '/v1/users')
  },
  /** v0.3: username / display name contains q (pickers). */
  search(q: string): Promise<User[]> {
    return list<User>(buildURL('/v1/users', { q }))
  },
  get(id: string): Promise<User> {
    return request('GET', `/v1/users/${enc(id)}`)
  },
  create(body: CreateUserRequest): Promise<User> {
    return request('POST', '/v1/users', { body })
  },
  update(id: string, body: UpdateUserRequest): Promise<User> {
    return request('PATCH', `/v1/users/${enc(id)}`, { body })
  },
  /** Admins only; signs the user out everywhere. The user must change it at their next sign-in. */
  setPassword(id: string, password: string): Promise<void> {
    return request('POST', `/v1/users/${enc(id)}/password`, { body: { password } })
  },
  /** Admins only (step-up gated): active Web sessions of a user. */
  listSessions: (id: string) => list<WebSession>(`/v1/users/${enc(id)}/sessions`),
  revokeSession(id: string, sessionId: string): Promise<void> {
    return request('DELETE', `/v1/users/${enc(id)}/sessions/${enc(sessionId)}`)
  },
  revokeAllSessions(id: string): Promise<RevokeSessionsResponse> {
    return request('DELETE', `/v1/users/${enc(id)}/sessions`)
  },
}

// ---- teams & invitations (v0.2) ---------------------------------------------

export const teams = {
  /** all=true: every team (instance admins). */
  list: (all = false) => list<Team>(all ? '/v1/teams?all=true' : '/v1/teams'),
  get(id: string): Promise<Team> {
    return request('GET', `/v1/teams/${enc(id)}`)
  },
  create(body: CreateTeamRequest): Promise<Team> {
    return request('POST', '/v1/teams', { body })
  },
  update(id: string, body: UpdateTeamRequest): Promise<Team> {
    return request('PATCH', `/v1/teams/${enc(id)}`, { body })
  },
  archive(id: string): Promise<Team> {
    return request('POST', `/v1/teams/${enc(id)}/archive`)
  },
  unarchive(id: string): Promise<Team> {
    return request('POST', `/v1/teams/${enc(id)}/unarchive`)
  },
  /** Only teams without projects; otherwise 409 (archive instead). */
  remove(id: string): Promise<void> {
    return request('DELETE', `/v1/teams/${enc(id)}`)
  },
  members: (id: string) => list<TeamMember>(`/v1/teams/${enc(id)}/members`),
  /** user: id or username. */
  addMember(id: string, user: string, role: Role = 'member'): Promise<TeamMember> {
    return request('POST', `/v1/teams/${enc(id)}/members`, { body: { user, role } })
  },
  setRole(id: string, userId: string, role: Role): Promise<TeamMember> {
    return request('PATCH', `/v1/teams/${enc(id)}/members/${enc(userId)}`, { body: { role } })
  },
  /** Also used to leave a team (userId = yourself). */
  removeMember(id: string, userId: string): Promise<void> {
    return request('DELETE', `/v1/teams/${enc(id)}/members/${enc(userId)}`)
  },
  invites: (id: string) => list<TeamInvite>(`/v1/teams/${enc(id)}/invites`),
  createInvite(id: string, body: CreateInviteRequest = {}): Promise<CreatedInvite> {
    return request('POST', `/v1/teams/${enc(id)}/invites`, { body })
  },
  revokeInvite(id: string, inviteId: string): Promise<void> {
    return request('DELETE', `/v1/teams/${enc(id)}/invites/${enc(inviteId)}`)
  },
}

export const invites = {
  /** Public; 404 for invalid, expired, used or revoked codes. */
  preview(code: string): Promise<InvitePreview> {
    return request('GET', `/v1/invites/${enc(code)}`, { skipAuthRedirect: true })
  },
  accept(code: string): Promise<Team> {
    return request('POST', '/v1/invites/accept', { body: { code } })
  },
  /** Public: register a new account with an invitation, then log in. */
  signup(body: SignupRequest): Promise<SignupResponse> {
    return request('POST', '/v1/invites/signup', { body, skipAuthRedirect: true })
  },
}

// ---- audit log (v0.2) -------------------------------------------------------

export const audit = {
  list(filters: AuditFilters & PageParams = {}): Promise<Page<AuditEntry>> {
    return getPage<AuditEntry>('/v1/audit', { ...filters })
  },
}

// ---- import / export (v0.2) -------------------------------------------------

export const importExport = {
  /**
   * Uploads a file and returns the report; dry_run previews. The file is the
   * request body and the options are query parameters (docs/api.md); filename
   * helps format detection and names Markdown projects.
   */
  async importFile(file: Blob, opts: ImportOptions = {}, fileName?: string): Promise<ImportReport> {
    const filename = fileName ?? (file instanceof File ? file.name : undefined)
    const data = await readBlob(file)
    return request('POST', '/v1/import', {
      query: { ...opts, ...(filename ? { filename } : {}) },
      raw: { data, type: file.type || 'application/octet-stream' },
    })
  },
  /** URL for a download link or window.location (cookie auth, GET). */
  exportURL(params: ExportParams = {}): string {
    return buildURL('/v1/export', exportQuery(params))
  },
  /** Fetches an export as a file (so errors can be shown instead of a broken download). */
  download(params: ExportParams = {}): Promise<{ blob: Blob; filename: string }> {
    return requestBlob('/v1/export', exportQuery(params))
  },
}

/** Blob bytes (FileReader fallback for environments without Blob.arrayBuffer). */
function readBlob(blob: Blob): Promise<ArrayBuffer> {
  if (typeof blob.arrayBuffer === 'function') return blob.arrayBuffer()
  return new Promise((resolve, reject) => {
    const r = new FileReader()
    r.onload = () => resolve(r.result as ArrayBuffer)
    r.onerror = () => reject(r.error ?? new Error('cannot read file'))
    r.readAsArrayBuffer(blob)
  })
}

function exportQuery(params: ExportParams) {
  return {
    format: params.format,
    project_id: params.project_ids?.length ? params.project_ids.join(',') : undefined,
    status: params.status?.length ? params.status.join(',') : undefined,
  }
}

// ---- harness sessions & injection log -------------------------------------

export const sessions = {
  /** Sessions of the caller's agents, most recently active first. */
  list(params: { agent_id?: string } & PageParams = {}): Promise<Page<SessionView>> {
    return getPage<SessionView>('/v1/sessions', { ...params })
  },
  get(id: string, events = false): Promise<SessionDetail> {
    return request('GET', `/v1/sessions/${enc(id)}`, events ? { query: { events: true } } : {})
  },
}

export const injections = {
  /** Newest first; without session_id: every visible agent's injections (limit ≤ 500). */
  /** memory_id (v0.3): the injection history of one memory (the caller's own sessions). */
  list(params: { session_id?: string; memory_id?: string; limit?: number } = {}): Promise<Injection[]> {
    return getPage<Injection>('/v1/injections', { ...params }).then((p) => p.items)
  },
}
