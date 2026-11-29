// One function per REST endpoint in docs/api.md. Components never call fetch
// directly; they use these (usually through the hooks in queries.ts).

import { getPage, request, requestRaw, setCsrfToken, toPage } from './client'
import type {
  Agent,
  APIKey,
  ApproveReviewRequest,
  Binding,
  BindingRequest,
  CreateAgentRequest,
  CreatedKey,
  CreateMemoryRequest,
  CreateProjectRequest,
  DomainReview,
  Grant,
  GrantEntry,
  IndexStatus,
  LoginRequest,
  LoginResponse,
  MeResponse,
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
} from './types'

const enc = encodeURIComponent

async function list<T>(path: string): Promise<T[]> {
  return toPage<T>(await request<unknown>('GET', path)).items
}

// ---- auth -----------------------------------------------------------------

export const auth = {
  async login(body: LoginRequest): Promise<LoginResponse> {
    const res = await request<LoginResponse>('POST', '/v1/auth/login', { body, skipAuthRedirect: true })
    setCsrfToken(res.csrf_token)
    return res
  },
  async logout(): Promise<void> {
    try {
      await request<void>('POST', '/v1/auth/logout', { skipAuthRedirect: true })
    } finally {
      setCsrfToken(null)
    }
  },
  /** Returns null when there is no session (401) instead of throwing. */
  async me(): Promise<MeResponse | null> {
    try {
      const res = await request<MeResponse>('GET', '/v1/auth/me', { skipAuthRedirect: true })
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
  create: (projectId: string, body: CreateMemoryRequest) => memoryWrite('POST', `/v1/projects/${enc(projectId)}/memories`, body),
  get(id: string): Promise<Memory> {
    return request('GET', `/v1/memories/${enc(id)}`)
  },
  update: (id: string, body: UpdateMemoryRequest) => memoryWrite('PATCH', `/v1/memories/${enc(id)}`, body),
  archive: (id: string, reason?: string) => memoryWrite('POST', `/v1/memories/${enc(id)}/archive`, reason ? { reason } : {}),
  /** Soft delete; undo with restore(id, 0). */
  softDelete: (id: string, reason?: string) => memoryWrite('POST', `/v1/memories/${enc(id)}/delete`, reason ? { reason } : {}),
  /** Hard delete (users only): removes versions and reviews too. */
  hardDelete(id: string): Promise<void> {
    return request('DELETE', `/v1/memories/${enc(id)}`)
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
}

// ---- reviews --------------------------------------------------------------

export const reviews = {
  list(params: { status?: ReviewStatus | 'all'; project_id?: string; memory_id?: string } & PageParams = {}): Promise<Page<Review>> {
    return getPage<Review>('/v1/reviews', { status: 'pending', ...params })
  },
  get(id: string): Promise<Review> {
    return request('GET', `/v1/reviews/${enc(id)}`)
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
