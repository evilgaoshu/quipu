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
  expires_at?: ISODate
}
export interface MeResponse {
  principal: Principal
  user?: User
  agent?: Agent
  csrf_token?: string
  session_expires_at?: ISODate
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
  | 'csrf_failed'
  | 'rate_limited'
  | 'method_not_allowed'
  | 'payload_too_large'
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

/** Wire shape of every project response: GET/POST/PATCH, archive, unarchive. */
export interface ProjectAccess {
  project: Project
  perms: Perm[]
  can_manage: boolean
}

/** ProjectAccess flattened for the UI. */
export interface ProjectWithPerms extends Project {
  perms: Perm[]
  can_manage: boolean
}

export interface CreateProjectRequest {
  name: string
  kind?: 'personal'
  description?: string
  bindings?: BindingRequest[]
}
export interface UpdateProjectRequest {
  name?: string
  description?: string
}

export type ExtractionMode = 'on' | 'review' | 'off'
export type InjectTrust = 'any' | 'human'
/** Effective settings. PUT replaces the whole object; omitted fields reset to defaults. */
export interface ProjectSettings {
  inject_budget_tokens: number
  prompt_budget_tokens: number
  auto_inject_limit: number
  extraction: ExtractionMode
  agent_write_review: boolean
  inject_trust: InjectTrust
}

export type BindingType = 'git_remote' | 'path'
export interface Binding {
  id: string
  project_id: string
  type: BindingType
  pattern: string
  created_at: ISODate
}
export interface BindingRequest {
  type: BindingType
  pattern: string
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

export type VersionOp = 'create' | 'update' | 'archive' | 'restore' | 'delete' | 'approve' | 'confirm' | 'reject'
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
  /** Server default is active; `all` lists every status. */
  status?: MemoryStatus | 'all'
  q?: string
}

export interface CreateMemoryRequest {
  content: string
  kind: MemoryKind
  mode: MemoryMode
  scope?: Scope
  reason?: string
}

export interface UpdateMemoryRequest {
  content?: string
  kind?: MemoryKind
  mode?: MemoryMode
  scope?: Scope
  reason?: string
  expected_version?: number
}

/** internal/domain.Review, as returned inside 202 responses. */
export interface DomainReview {
  id: string
  project_id: string
  memory_id?: string
  op: ReviewAction
  proposer: Actor
  reason: string
  status: ReviewStatus
  created_at: ISODate
}

/**
 * Memory writes answer 200/201 Memory, or 202 {memory, review} when the
 * change needs review (agent writes; agent_write_review projects).
 */
export type MemoryWriteResult = { kind: 'applied'; memory: Memory } | { kind: 'review'; memory: Memory; review: DomainReview }

// ---- reviews --------------------------------------------------------------

export type ReviewAction = 'add' | 'update' | 'archive' | 'delete' | 'restore'
export type ReviewStatus = 'pending' | 'approved' | 'rejected' | 'superseded'

export interface ProposedChange {
  content?: string
  kind?: MemoryKind
  mode?: MemoryMode
  scope?: Scope
  status?: MemoryStatus
  version?: number
}

/** ReviewView from GET /v1/reviews and /v1/reviews/{id}. */
export interface Review {
  id: string
  project_id: string
  memory_id?: string
  action: ReviewAction
  proposed: ProposedChange
  base_version?: number
  current?: Memory | null
  /** The memory changed after the proposal was made. */
  stale?: boolean
  proposed_by: Actor
  proposer_name?: string
  session_id?: string
  reason: string
  status: ReviewStatus
  decided_by?: string
  decided_at?: ISODate
  decision_note?: string
  created_at: ISODate
}

export interface ReviewDecision {
  review: Review
  memory: Memory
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
  harness?: string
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
/** POST /v1/agents/{id}/keys: the APIKey plus the plaintext, returned exactly once. */
export interface CreatedKey extends APIKey {
  key: string
}

/** A grant as sent in PUT {"grants":[...]}. */
export interface GrantEntry {
  project_id: string
  perms: Perm[]
}
/** A grant as returned by GET/PUT; effective = perms ∩ the owner's role. */
export interface Grant extends GrantEntry {
  agent_id: string
  effective: Perm[]
  created_at: ISODate
  updated_at: ISODate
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
  /** Keyword mode filled in results that match only some of the words. */
  fts_partial?: boolean
}
export interface SearchHit {
  memory: Memory
  score: number
  signals: SearchSignals
}
export interface SearchResponse {
  mode: SearchMode
  items: SearchHit[]
  /** Why the search fell back to keyword mode (e.g. embedding timed out). */
  notice?: string
}

export interface EmbeddingSpace {
  id: number | string
  model: { provider: string; model: string; dim: number }
  status: 'building' | 'active' | 'retired'
  vectors: number
}

export interface IndexStatus {
  /** Target embedding model; empty when none is configured. */
  provider: string
  model: string
  dim: number
  total: number
  indexed: number
  pending: number
  failed: number
  rebuilding: boolean
  /** Model answering vector queries, e.g. "gemini/gemini-embedding-2@768"; empty = keyword only. */
  serving?: string
  spaces?: EmbeddingSpace[]
}

export interface RebuildResponse {
  job_id: number
  queued: boolean
}

// ---- provider settings ----------------------------------------------------

export const PROVIDERS = ['openai', 'gemini', 'none'] as const
export type ProviderName = (typeof PROVIDERS)[number]

export type SettingsSource = 'config' | 'database' | 'none'

interface ProviderView {
  provider: ProviderName
  base_url: string
  model: string
  api_key_set: boolean
  /** Where the effective settings come from. */
  source: SettingsSource
  /** Why the configured provider cannot be used. */
  error?: string
}
export interface LLMProviderSettings extends ProviderView {
  max_tokens?: number
}
export interface EmbeddingProviderSettings extends ProviderView {
  dim?: number
}
export interface ProviderSettings {
  llm: LLMProviderSettings
  embedding: EmbeddingProviderSettings
}

export interface ProviderUpdate {
  provider: ProviderName
  base_url: string
  model: string
  dim?: number
  max_tokens?: number
  /** Omitted: keep the stored key. "": clear it (fall back to config). Otherwise: replace. */
  api_key?: string
}
/** PUT body: omitted kinds are unchanged. */
export interface ProviderSettingsUpdate {
  llm?: ProviderUpdate
  embedding?: ProviderUpdate
}

export type ProviderKind = 'llm' | 'embedding'
export interface ProviderTestResult {
  ok: boolean
  latency_ms: number
  detail: string
}
