// One function per REST endpoint in docs/api.md. Components never call fetch
// directly; they use these (usually through the hooks in queries.ts).

import { getAll, getPage, request, requestRaw, setCsrfToken, toPage } from './client'
import type {
  Agent,
  APIKey,
  ApproveReviewRequest,
  Binding,
  CreateAgentRequest,
  CreatedKey,
  CreateMemoryRequest,
  CreateProjectRequest,
  GrantEntry,
  IndexStatus,
  LoginRequest,
  LoginResponse,
  MeResponse,
  Memory,
  MemoryFilters,
  MemoryVersion,
  Page,
  PageParams,
  Perm,
  Project,
  ProjectSettings,
  ProjectWithPerms,
  ProviderKind,
  ProviderSettings,
  ProviderSettingsUpdate,
  ProviderTestResult,
  RejectReviewRequest,
  Review,
  ReviewStatus,
  SearchRequest,
  SearchResponse,
  UpdateAgentRequest,
  UpdateMemoryRequest,
  UpdateMemoryResult,
  UpdateProjectRequest,
} from './types'

const enc = encodeURIComponent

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

/**
 * docs/api.md says list items carry `perms`. The current server returns
 * {"projects":[{"project":{...},"perms":[...]}]}; both forms are accepted.
 */
export function normalizeProject(raw: unknown): ProjectWithPerms {
  const o = (raw ?? {}) as Record<string, unknown>
  if (o.project && typeof o.project === 'object') {
    return { ...(o.project as Project), perms: (o.perms as Perm[] | undefined) ?? [] }
  }
  return { ...(o as unknown as Project), perms: (o.perms as Perm[] | undefined) ?? [] }
}

export const projects = {
  async list(): Promise<ProjectWithPerms[]> {
    const items = await getAll<unknown>('/v1/projects', {}, 'projects')
    return items.map(normalizeProject)
  },
  async get(id: string): Promise<ProjectWithPerms> {
    return normalizeProject(await request<unknown>('GET', `/v1/projects/${enc(id)}`))
  },
  async create(body: CreateProjectRequest): Promise<ProjectWithPerms> {
    return normalizeProject(await request<unknown>('POST', '/v1/projects', { body }))
  },
  async update(id: string, body: UpdateProjectRequest): Promise<ProjectWithPerms> {
    return normalizeProject(await request<unknown>('PATCH', `/v1/projects/${enc(id)}`, { body }))
  },
  archive(id: string): Promise<unknown> {
    return request('POST', `/v1/projects/${enc(id)}/archive`)
  },
  unarchive(id: string): Promise<unknown> {
    return request('POST', `/v1/projects/${enc(id)}/unarchive`)
  },
  getSettings(id: string): Promise<ProjectSettings> {
    return request('GET', `/v1/projects/${enc(id)}/settings`)
  },
  putSettings(id: string, body: ProjectSettings): Promise<ProjectSettings> {
    return request('PUT', `/v1/projects/${enc(id)}/settings`, { body })
  },
  async listBindings(id: string): Promise<Binding[]> {
    return toPage<Binding>(await request<unknown>('GET', `/v1/projects/${enc(id)}/bindings`), 'bindings').items
  },
  addBinding(id: string, body: Binding): Promise<Binding> {
    return request('POST', `/v1/projects/${enc(id)}/bindings`, { body })
  },
  /** docs/api.md: DELETE on the collection, identified by {type, value}. */
  deleteBinding(id: string, body: Binding): Promise<void> {
    return request('DELETE', `/v1/projects/${enc(id)}/bindings`, { body: { type: body.type, value: body.value } })
  },
}

// ---- memories -------------------------------------------------------------

export const memories = {
  list(projectId: string, filters: MemoryFilters & PageParams = {}): Promise<Page<Memory>> {
    return getPage<Memory>(`/v1/projects/${enc(projectId)}/memories`, { ...filters })
  },
  create(projectId: string, body: CreateMemoryRequest): Promise<Memory> {
    return request('POST', `/v1/projects/${enc(projectId)}/memories`, { body })
  },
  get(id: string): Promise<Memory> {
    return request('GET', `/v1/memories/${enc(id)}`)
  },
  async update(id: string, body: UpdateMemoryRequest): Promise<UpdateMemoryResult> {
    const res = await requestRaw<Memory | { review: Review }>('PATCH', `/v1/memories/${enc(id)}`, { body })
    if (res.status === 202 && res.data && 'review' in res.data) return { kind: 'review', review: res.data.review }
    return { kind: 'updated', memory: res.data as Memory }
  },
  archive(id: string, reason: string): Promise<Memory> {
    return request('POST', `/v1/memories/${enc(id)}/archive`, { body: { reason } })
  },
  hardDelete(id: string): Promise<void> {
    return request('DELETE', `/v1/memories/${enc(id)}`)
  },
  async versions(id: string): Promise<MemoryVersion[]> {
    return toPage<MemoryVersion>(await request<unknown>('GET', `/v1/memories/${enc(id)}/versions`)).items
  },
  /** version 0 undoes a soft delete (archive). */
  restore(id: string, version: number): Promise<Memory> {
    return request('POST', `/v1/memories/${enc(id)}/restore`, { body: { version } })
  },
  confirm(id: string): Promise<Memory> {
    return request('POST', `/v1/memories/${enc(id)}/confirm`)
  },
}

// ---- reviews --------------------------------------------------------------

export const reviews = {
  list(params: { status?: ReviewStatus; project_id?: string } & PageParams = {}): Promise<Page<Review>> {
    return getPage<Review>('/v1/reviews', { status: 'pending', ...params })
  },
  approve(id: string, body: ApproveReviewRequest = {}): Promise<unknown> {
    return request('POST', `/v1/reviews/${enc(id)}/approve`, { body })
  },
  reject(id: string, body: RejectReviewRequest = {}): Promise<unknown> {
    return request('POST', `/v1/reviews/${enc(id)}/reject`, { body })
  },
}

// ---- agents ---------------------------------------------------------------

export const agents = {
  list(): Promise<Agent[]> {
    return getAll<Agent>('/v1/agents', {}, 'agents')
  },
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
  async listKeys(id: string): Promise<APIKey[]> {
    return toPage<APIKey>(await request<unknown>('GET', `/v1/agents/${enc(id)}/keys`), 'keys').items
  },
  createKey(id: string, name?: string): Promise<CreatedKey> {
    return request('POST', `/v1/agents/${enc(id)}/keys`, { body: name ? { name } : {} })
  },
  revokeKey(id: string, keyId: string): Promise<void> {
    return request('DELETE', `/v1/agents/${enc(id)}/keys/${enc(keyId)}`)
  },
  async getGrants(id: string): Promise<GrantEntry[]> {
    return toPage<GrantEntry>(await request<unknown>('GET', `/v1/agents/${enc(id)}/grants`), 'grants').items
  },
  /** PUT replaces the whole set; the body is a bare array per docs/api.md. */
  async putGrants(id: string, grants: GrantEntry[]): Promise<GrantEntry[]> {
    const data = await request<unknown>('PUT', `/v1/agents/${enc(id)}/grants`, { body: grants })
    return data === undefined ? grants : toPage<GrantEntry>(data, 'grants').items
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
  rebuild(): Promise<unknown> {
    return request('POST', '/v1/index/rebuild')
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
