// Wire types for the v1 REST API. Shapes follow docs/api.md; field names of
// domain objects follow the json tags in internal/domain.

export type ISODate = string

export type ActorType = 'user' | 'agent' | 'system'
export interface Actor {
  type: ActorType
  id: string
}

export interface Principal {
  type: ActorType
  user_id: string
  username?: string
  is_admin?: boolean
  agent_id?: string
  agent_name?: string
  key_id?: string
}

export interface User {
  id: string
  username: string
  display_name: string
  email?: string
  is_admin: boolean
  has_password: boolean
  created_at: ISODate
  updated_at: ISODate
  disabled_at?: ISODate
}

// ---- auth -----------------------------------------------------------------

export interface LoginRequest {
  username: string
  password: string
}
export interface LoginResponse {
  user: User
  csrf_token: string
}
export interface MeResponse {
  principal: Principal
  csrf_token?: string
}

// ---- common ---------------------------------------------------------------

export interface Page<T> {
  items: T[]
  next_cursor?: string
}
export interface PageParams {
  limit?: number
  cursor?: string
}

export type ErrorCode =
  | 'not_found'
  | 'unauthenticated'
  | 'forbidden'
  | 'invalid'
  | 'invalid_argument'
  | 'invalid_json'
  | 'conflict'
  | 'internal'
  | 'network'
  | (string & {})

export interface ErrorBody {
  error: { code: ErrorCode; message: string }
}

// ---- permissions & projects ----------------------------------------------

export const PERMS = ['read', 'inject', 'write', 'update', 'delete'] as const
export type Perm = (typeof PERMS)[number]

export type ProjectKind = 'personal' | 'team'

export interface Project {
  id: string
  kind: ProjectKind
  owner_user_id?: string
  team_id?: string
  name: string
  description: string
  created_at: ISODate
  updated_at: ISODate
  archived_at?: ISODate
}

/** A project as listed for the current principal, with its effective perms. */
export interface ProjectWithPerms extends Project {
  perms: Perm[]
}

export interface CreateProjectRequest {
  name: string
  kind: 'personal'
  description?: string
}
export interface UpdateProjectRequest {
  name?: string
  description?: string
}

export type ExtractionMode = 'on' | 'review' | 'off'
export type InjectTrust = 'any' | 'human'
export interface ProjectSettings {
  inject_budget_tokens: number
  auto_inject_limit: number
  extraction: ExtractionMode
  inject_trust: InjectTrust
}

export type BindingType = 'repo' | 'path' | 'default'
export interface Binding {
  type: BindingType
  value: string
  /** Not in docs/api.md; used for keys when the server provides it. */
  id?: string
}

// ---- memories -------------------------------------------------------------

export const KINDS = ['fact', 'preference', 'decision', 'procedure', 'note'] as const
export type MemoryKind = (typeof KINDS)[number]
export const MODES = ['pinned', 'auto', 'manual'] as const
export type MemoryMode = (typeof MODES)[number]
export const STATUSES = ['active', 'pending', 'archived', 'deleted'] as const
export type MemoryStatus = (typeof STATUSES)[number]
export const TRUSTS = ['human', 'agent'] as const
export type Trust = (typeof TRUSTS)[number]

export interface Scope {
  repos?: string[]
  paths?: string[]
  tags?: string[]
}

export interface Source {
  agent_id?: string
  session_id?: string
  harness?: string
  repo?: string
  branch?: string
  cwd?: string
  excerpt?: string
}

export interface Memory {
  id: string
  project_id: string
  content: string
  content_hash: string
  kind: MemoryKind
  mode: MemoryMode
  status: MemoryStatus
  trust: Trust
  scope: Scope
  source: Source
  created_by: Actor
  version: number
  use_count: number
  last_used_at?: ISODate
  expires_at?: ISODate
  created_at: ISODate
  updated_at: ISODate
  deleted_at?: ISODate
}

export type VersionOp = 'create' | 'update' | 'archive' | 'restore' | 'delete' | 'approve'
export interface MemoryVersion {
  id: string
  memory_id: string
  version: number
  op: VersionOp
  snapshot: Memory
  actor: Actor
  reason: string
  created_at: ISODate
}

export interface MemoryFilters {
  kind?: MemoryKind
  mode?: MemoryMode
  trust?: Trust
  status?: MemoryStatus
  q?: string
}

export interface CreateMemoryRequest {
  content: string
  kind: MemoryKind
  mode: MemoryMode
  scope?: Scope
}

export interface UpdateMemoryRequest {
  content?: string
  kind?: MemoryKind
  mode?: MemoryMode
  scope?: Scope
  reason: string
  expected_version?: number
}

/** PATCH /v1/memories/{id} answers 200 Memory, or 202 {review} for agents. */
export type UpdateMemoryResult = { kind: 'updated'; memory: Memory } | { kind: 'review'; review: Review }

// ---- reviews --------------------------------------------------------------

export type ReviewAction = 'add' | 'update' | 'archive' | 'delete' | 'restore'
export type ReviewStatus = 'pending' | 'approved' | 'rejected' | 'superseded'

export interface ProposedChange {
  content?: string
  kind?: MemoryKind
  mode?: MemoryMode
  scope?: Scope
}

export interface Review {
  id: string
  memory_id?: string
  project_id: string
  action: ReviewAction
  proposed: ProposedChange
  current?: Memory | null
  proposed_by: Actor
  reason: string
  status: ReviewStatus
  created_at: ISODate
}

export interface ApproveReviewRequest {
  note?: string
  edited_content?: string
}
export interface RejectReviewRequest {
  note?: string
}

// ---- agents ---------------------------------------------------------------

export interface Agent {
  id: string
  user_id: string
  name: string
  harness: string
  description: string
  created_at: ISODate
  updated_at: ISODate
  disabled_at?: ISODate
}
export interface CreateAgentRequest {
  name: string
  description?: string
  harness?: string
}
export interface UpdateAgentRequest {
  name?: string
  description?: string
  disabled?: boolean
}

export interface APIKey {
  id: string
  agent_id: string
  name: string
  prefix: string
  created_at: ISODate
  last_used_at?: ISODate
  expires_at?: ISODate
  revoked_at?: ISODate
}
export interface CreatedKey {
  /** Plaintext, returned exactly once. */
  key: string
  id: string
  prefix: string
}

export interface GrantEntry {
  project_id: string
  perms: Perm[]
}

// ---- search & index -------------------------------------------------------

export type SearchMode = 'hybrid' | 'keyword'
export interface SearchRequest {
  query: string
  project_ids?: string[]
  kinds?: MemoryKind[]
  limit?: number
}
export interface SearchSignals {
  fts_rank?: number
  vector_rank?: number
  vector_score?: number
}
export interface SearchHit {
  memory: Memory
  score: number
  signals: SearchSignals
}
export interface SearchResponse {
  mode: SearchMode
  items: SearchHit[]
}

export interface IndexStatus {
  provider: string
  model: string
  dim: number
  total: number
  indexed: number
  pending: number
  failed: number
  rebuilding: boolean
}

// ---- provider settings ----------------------------------------------------

export const PROVIDERS = ['openai', 'gemini', 'none'] as const
export type ProviderName = (typeof PROVIDERS)[number]

export interface LLMProviderSettings {
  provider: ProviderName
  base_url: string
  model: string
  api_key_set: boolean
}
export interface EmbeddingProviderSettings extends LLMProviderSettings {
  dim: number
}
export interface ProviderSettings {
  llm: LLMProviderSettings
  embedding: EmbeddingProviderSettings
}

type Writable<T> = Omit<T, 'api_key_set'> & { api_key?: string }
export interface ProviderSettingsUpdate {
  llm: Writable<LLMProviderSettings>
  embedding: Writable<EmbeddingProviderSettings>
}

export type ProviderKind = 'llm' | 'embedding'
export interface ProviderTestResult {
  ok: boolean
  latency_ms: number
  detail: string
}
