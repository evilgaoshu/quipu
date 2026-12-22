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
  /** The password was set by someone else and must be changed at the next sign-in. */
  must_change_password?: boolean
  /** Two-factor authentication is enabled. */
  totp_enabled?: boolean
}

// ---- auth -----------------------------------------------------------------

/** What a session must do before anything else. */
export type RequiredAction = 'change_password' | 'enroll_2fa'

export interface LoginRequest {
  username: string
  password: string
}
export interface LoginResponse {
  user: User
  csrf_token: string
  expires_at?: ISODate
  required_actions?: RequiredAction[]
}
/** 202 from POST /v1/auth/login: the user has two-factor authentication. */
export interface LoginChallenge {
  mfa_required: true
  mfa_token: string
  expires_at: ISODate
  methods: ('totp' | 'recovery_code')[]
}
export interface TwoFactorStatus {
  enabled: boolean
  enabled_at?: ISODate
  pending?: boolean
  recovery_codes_remaining: number
  required: boolean
}
export interface TwoFactorSetup {
  secret: string
  otpauth_uri: string
  issuer: string
  account: string
  algorithm: string
  digits: number
  period: number
}
export interface SecuritySettings {
  require_2fa: boolean
}
export type ReauthMethod = 'password' | 'totp' | 'recovery_code'
export interface ReauthRequest {
  password?: string
  code?: string
}
export interface ReauthResponse {
  reauthenticated_at: ISODate
  expires_at: ISODate
  method: ReauthMethod
}
export interface WebSession {
  id: string
  user_id: string
  ip: string
  user_agent: string
  mfa_used: boolean
  created_at: ISODate
  last_used_at: ISODate
  expires_at: ISODate
  hard_expires_at: ISODate
  reauthenticated_at?: ISODate
  current: boolean
}
export interface RevokeSessionsResponse {
  revoked: number
}
export interface MeResponse {
  principal: Principal
  user?: User
  agent?: Agent
  csrf_token?: string
  session_id?: string
  session_expires_at?: ISODate
  reauth_expires_at?: ISODate
  required_actions?: RequiredAction[]
}

// ---- demo -----------------------------------------------------------------

export interface DemoBanner {
  en?: string
  zh?: string
}
export interface DemoCredentials {
  username: string
  password?: string
}
export interface DemoTour {
  injection_session_id?: string
  review_id?: string
  memory_id?: string
}
export interface DemoStatus {
  enabled: boolean
  banner?: DemoBanner
  credentials?: DemoCredentials
  tour?: DemoTour
}

// ---- health ---------------------------------------------------------------

export interface HealthStatus {
  status: string
  version: string
  api_version: string
  db: string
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
  | 'demo_restricted'
  | 'reauth_required'
  | 'invalid'
  | 'invalid_argument'
  | 'invalid_json'
  | 'conflict'
  | 'csrf_failed'
  | 'rate_limited'
  | 'method_not_allowed'
  | 'payload_too_large'
  | 'request_timeout'
  | 'api_key_required'
  | 'internal'
  | 'network'
  | (string & {})

export interface ErrorBody {
  /** field: the request field a validation error is about (JSON name). */
  error: { code: ErrorCode; message: string; field?: string; methods?: ReauthMethod[] }
}

// ---- permissions & projects ----------------------------------------------

export const PERMS = ['read', 'inject', 'write', 'update', 'delete'] as const
/** Opt-in permissions: never part of "all", granted one by one. */
export const OPT_IN_PERMS = ['sessions'] as const
export type Perm = (typeof PERMS)[number] | (typeof OPT_IN_PERMS)[number]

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
  /** team requires team_id and the owner/admin role in that team. */
  kind?: ProjectKind
  team_id?: string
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
  /** v0.3 memory decay: off | flag (mark stale) | demote (also switch stale agent memories to manual daily). */
  decay: DecayMode
  /** Days without use or change after which an auto memory is stale (1–3650). */
  decay_days: number
}
export type DecayMode = 'off' | 'flag' | 'demote'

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

export type ExcerptStatus = 'available' | 'expired' | 'restricted'

export interface Source {
  agent_id?: string
  /** Backend-resolved display name of the writing agent. */
  agent_name?: string
  session_id?: string
  /** True when the caller can open /v1/sessions/{session_id}. */
  session_accessible?: boolean
  harness?: string
  repo?: string
  branch?: string
  /** Git commit SHA at capture/write time (lowercase hex). */
  commit?: string
  cwd?: string
  /** Redacted verbatim excerpt (omitted when absent, expired, or caller lacks session access). */
  excerpt?: string
  /** Lifecycle/visibility state of the verbatim excerpt (omitted when none was ever recorded). */
  excerpt_status?: ExcerptStatus
}

export interface SourceInput {
  harness?: string
  repo?: string
  branch?: string
  commit?: string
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
  /** Kinds of secrets replaced by [REDACTED:<type>] in content or source.excerpt. */
  redactions?: string[]
  /** Set on a copy made by promotion into a team project. */
  promoted_from?: PromotionRef
  /** Copies promoted from this memory. */
  promoted_to?: PromotionRef[]
  /** v0.3: active auto memory unused/unchanged for the project's decay_days (derived). */
  stale?: boolean
  /** v0.3: ids of memories that supersede this one (it is no longer injected). */
  superseded_by?: string[]
}

// ---- memory relations (v0.3) -------------------------------------------------

export type RelationType = 'supersedes' | 'related' | 'contradicts'
/** RelationView from GET/POST /v1/memories/{id}/relations. */
export interface MemoryRelation {
  from_id: string
  to_id: string
  type: RelationType
  /** outgoing: this memory is from_id. */
  direction: 'outgoing' | 'incoming'
  other: RelatedMemory
  /** supersedes only: the source is active or archived, so the target is hidden. */
  effective: boolean
  created_by: Actor
  created_by_name?: string
  note?: string
  created_at: ISODate
}
/** Short view of a memory (content truncated to 200 characters). */
export interface RelatedMemory {
  id: string
  project_id: string
  kind: MemoryKind
  mode: MemoryMode
  status: MemoryStatus
  trust: Trust
  content: string
}
export interface AddRelationRequest {
  to_id: string
  type: RelationType
  note?: string
}
/** Exactly one of to_id (outgoing) or from_id (incoming). */
export interface RemoveRelationRequest {
  to_id?: string
  from_id?: string
  type: RelationType
}

export interface PromotionRef {
  memory_id: string
  project_id: string
  at: ISODate
  actor: Actor
}

export type VersionOp = 'create' | 'update' | 'archive' | 'restore' | 'delete' | 'approve' | 'confirm' | 'reject'
export interface MemoryVersion {
  id: string
  memory_id: string
  version: number
  op: VersionOp
  snapshot: Memory
  actor: Actor
  /** Username or agent name of the actor (empty when it no longer exists). */
  actor_name?: string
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
  /** v0.3: only stale (true) or only non-stale (false) memories. */
  stale?: boolean
}

export interface CreateMemoryRequest {
  content: string
  kind: MemoryKind
  mode: MemoryMode
  scope?: Scope
  source?: SourceInput
  reason?: string
  /** v0.3: ids of memories the new one replaces. */
  supersedes?: string[]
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

export type ReviewAction = 'add' | 'update' | 'archive' | 'unarchive' | 'delete' | 'restore'
export type ReviewStatus = 'pending' | 'approved' | 'rejected' | 'superseded'

export interface ProposedChange {
  content?: string
  kind?: MemoryKind
  mode?: MemoryMode
  scope?: Scope
  status?: MemoryStatus
  version?: number
  /** v0.3, add reviews: relations recorded when approved. */
  supersedes?: string[]
  related?: string[]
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
  /** Username of the reviewer. */
  decided_by_name?: string
  decided_at?: ISODate
  decision_note?: string
  created_at: ISODate
  /**
   * How an approved `add` review with proposed supersedes was decided:
   * true = recorded as supersedes, false = approved with `supersede: false`
   * (recorded as related). Absent otherwise and for older approvals.
   */
  supersede?: boolean
}

/** GET /v1/reviews/count */
export interface ReviewCount {
  pending: number
  by_project: Record<string, number>
}

export interface ReviewDecision {
  review: Review
  memory: Memory
}

export interface ApproveReviewRequest {
  note?: string
  edited_content?: string
  /** v0.3: false records proposed supersedes relations as related instead. */
  supersede?: boolean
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
  /** Filters applied before the limit (no client-side filtering needed). */
  modes?: MemoryMode[]
  trusts?: Trust[]
  /** Default ["active"]; non-active statuses are matched by keywords only. */
  statuses?: MemoryStatus[]
  limit?: number
}
export interface SearchSignals {
  fts_rank?: number
  vector_rank?: number
  vector_score?: number
  /** Keyword mode filled in results that match only some of the words. */
  fts_partial?: boolean
  /** v0.3: the memory is superseded; its score was halved. */
  superseded?: boolean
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
  /** Whether the caller may POST /v1/index/rebuild (administrators). */
  can_rebuild?: boolean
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
  /** PUT only: set when the embedding change queued a background rebuild. */
  reindex_job_id?: number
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

// ---- promotion (v0.2) ------------------------------------------------------

export interface PromoteRequest {
  /** Target team project. */
  project_id: string
  archive_source?: boolean
  reason?: string
}
export interface PromoteResult {
  /** The new trust=human memory in the team project (promoted_from set). */
  memory: Memory
  /** The original memory (promoted_to lists its copies; archived if requested). */
  source: Memory
}

// ---- users (v0.2) -----------------------------------------------------------

export interface CreateUserRequest {
  username: string
  display_name?: string
  email?: string
  is_admin?: boolean
  password?: string
  /** Default true when a password is given. */
  must_change_password?: boolean
}
export interface UpdateUserRequest {
  display_name?: string
  email?: string
  is_admin?: boolean
  disabled?: boolean
}

// ---- teams & invitations (v0.2) ---------------------------------------------

export const ROLES = ['owner', 'admin', 'member', 'viewer'] as const
export type Role = (typeof ROLES)[number]

export interface Team {
  id: string
  name: string
  description: string
  created_at: ISODate
  updated_at: ISODate
  archived_at?: ISODate
  /** The caller's role (absent for an instance admin who is not a member). */
  role?: Role
  member_count: number
  can_manage: boolean
}
export interface CreateTeamRequest {
  name: string
  description?: string
}
export interface UpdateTeamRequest {
  name?: string
  description?: string
}

export interface TeamMember {
  team_id: string
  user_id: string
  username: string
  display_name: string
  role: Role
  disabled?: boolean
  created_at: ISODate
  updated_at: ISODate
}

export type InviteState = 'pending' | 'accepted' | 'revoked' | 'expired'
export interface TeamInvite {
  id: string
  team_id: string
  /** Non-secret display prefix of the code. */
  prefix: string
  role: Role
  note?: string
  created_by?: string
  created_at: ISODate
  expires_at: ISODate
  accepted_by?: string
  accepted_at?: ISODate
  revoked_at?: ISODate
  state: InviteState
}
export interface CreateInviteRequest {
  role?: Role
  /** Default 168 (7 days), at most 720. */
  expires_in_hours?: number
  note?: string
}
/** POST /v1/teams/{id}/invites: the code and link are returned exactly once. */
export interface CreatedInvite extends TeamInvite {
  code: string
  url: string
}
/** GET /v1/invites/{code} (public). */
export interface InvitePreview {
  team_id: string
  team_name: string
  role: Role
  expires_at: ISODate
  invited_by?: string
}
export interface SignupRequest {
  code: string
  username: string
  password: string
  display_name?: string
  email?: string
}
export interface SignupResponse {
  user: User
  team: Team
}

// ---- audit log (v0.2) -------------------------------------------------------

export interface AuditEntry {
  id: number
  actor: Actor
  actor_name?: string
  /** e.g. memory.update, team.member.add, auth.login_failed (see docs/api.md). */
  action: string
  target_type: string
  target_id: string
  /** v0.3: display name of the target (memory: first 80 characters, if readable). */
  target_name?: string
  project_id?: string
  /** Diff summary (hashes and [before, after] pairs) plus ip / user_agent / request_id. */
  meta: Record<string, unknown>
  created_at: ISODate
}
export interface AuditFilters {
  actor_type?: ActorType
  actor_id?: string
  project_id?: string
  /** Exact action, or a prefix ending in "." (memory.). Comma-separated for several. */
  action?: string
  target_type?: string
  target_id?: string
  /** RFC 3339 time or YYYY-MM-DD; since inclusive, until exclusive. */
  since?: string
  until?: string
}

// ---- import / export (v0.2) -------------------------------------------------

export type ImportFormat = 'quipu-jsonl' | 'mem0' | 'markdown'
export type ExportFormat = 'quipu-jsonl' | 'markdown'
export interface ImportOptions {
  /** Omitted: detected from the file. */
  format?: ImportFormat
  project_id?: string
  dry_run?: boolean
  /** mem0 without project_id: group by app (default), agent or user. */
  project_by?: 'app' | 'agent' | 'user'
}
export type ImportItemStatus = 'created' | 'updated' | 'unchanged' | 'duplicate' | 'skipped' | 'error'
export interface ImportItem {
  line: number
  status: ImportItemStatus
  memory_id?: string
  project_id?: string
  external_id?: string
  reason?: string
  /** Kinds of secrets redacted before the record was stored. */
  redactions?: string[]
}
export interface ImportReport {
  format: string
  dry_run: boolean
  total: number
  created: number
  updated: number
  unchanged: number
  duplicates: number
  skipped: number
  errors: number
  /** Records stored with secrets redacted. */
  redacted: number
  projects_created: { ref?: string; id: string; name: string; kind: ProjectKind }[]
  items: ImportItem[]
  items_truncated?: boolean
}
export interface ExportParams {
  format?: ExportFormat
  /** Omitted: every readable project. */
  project_ids?: string[]
  /** Statuses or 'all'. */
  status?: (MemoryStatus | 'all')[]
}

// ---- harness sessions & injection log (M4, shown by the v0.2 UI) -------------

export interface SessionEventStats {
  count: number
  max_seq: number
  tokens: number
  unextracted_count: number
  unextracted_tokens: number
  unextracted_user_messages: number
}

/** GET /v1/sessions items. */
export interface SessionView {
  id: string
  agent_id: string
  agent_name: string
  harness: string
  /** The harness's own session id. */
  external_id: string
  repo: string
  branch: string
  /** Git commit SHA captured during the session (lowercase hex). */
  commit?: string
  cwd: string
  /** Receives repository knowledge. */
  project_id?: string
  /** Receives user preferences (may equal project_id). */
  personal_project_id?: string
  meta: Record<string, unknown>
  started_at: ISODate
  last_seen_at: ISODate
  ended_at?: ISODate
  last_event_offset: number
  extracted_seq: number
  last_extracted_at?: ISODate
  events: SessionEventStats
  /** Number of logged injections. */
  injections: number
  /** v0.3: latest extraction run (failed ones included), without results. */
  last_extraction?: LastExtraction
}
export interface LastExtraction {
  id: string
  status: 'ok' | 'failed' | 'skipped'
  proposed: number
  error?: string
  created_at: ISODate
}

export type InjectionEvent = 'session-start' | 'prompt'

/**
 * Ranking signals of one injected memory. Session start: bound_project,
 * scope_repo, source_repo, context_rank, use_count, human, score.
 * Prompt: rank, vector_score, fts_rank. Unknown keys may appear.
 */
export interface InjectionSignals {
  bound_project?: boolean
  scope_repo?: boolean
  source_repo?: boolean
  context_rank?: number
  use_count?: number
  human?: boolean
  score?: number
  rank?: number
  vector_score?: number
  fts_rank?: number
  [key: string]: unknown
}

export interface InjectionItem {
  /** Memory id. */
  id: string
  project_id: string
  mode: MemoryMode
  tokens: number
  score: number
  /** Server's English summary of the reasons, e.g. "scoped to this repository, matches session context". */
  reason: string
  signals?: InjectionSignals
}

export interface InjectionDetails {
  budget: number
  /** Tokens used, including the block's header and footer. */
  tokens: number
  chars: number
  /** Retrieval mode for prompt injections (hybrid | keyword). */
  mode?: SearchMode
  /** Candidates dropped by the budget, the auto-inject limit, the character cap, or synced rule files. */
  skipped?: number
  /** Pinned memories that did not fit the budget. */
  pinned_over_budget?: number
  items: InjectionItem[]
  /** v0.3: candidates left out (at most 20) and why. */
  dropped?: DroppedCandidate[]
  /** Memories excluded because they are already present in repository rule files. */
  excluded_by_rules?: number
  /** v0.3, prompt injections: the vector similarity threshold ([inject] min_score). */
  min_score?: number
}
export interface DroppedCandidate {
  id: string
  mode: MemoryMode
  tokens: number
  score: number
  reason: 'budget' | 'limit' | 'char_cap' | 'in_rules_file'
}
/** v0.3: current summary of an injected memory the caller can read. */
export interface InjectedMemory {
  kind: MemoryKind
  mode: MemoryMode
  status: MemoryStatus
  project_id: string
  /** Current content, truncated to 200 characters. */
  content: string
  /** Used after this injection (see docs/api.md "injection hit"). */
  hit?: { at: ISODate; via: 'transcript' | 'mcp' }
}

export interface Injection {
  id: string
  session_id?: string
  agent_id?: string
  event: InjectionEvent
  /** Redacted prompt (prompt injections). */
  query?: string
  memory_ids: string[]
  tokens: number
  created_at: ISODate
  details: InjectionDetails
  /** v0.3: memory id -> summary; unreadable or purged memories are absent. */
  memories?: Record<string, InjectedMemory>
}

export type ExtractionAction = 'created' | 'pending_review' | 'update_proposed' | 'archive_proposed' | 'duplicate' | 'skipped'
export interface ExtractionOutcome {
  op: 'add' | 'update' | 'archive'
  action: ExtractionAction
  memory_id?: string
  review_id?: string
  project_id?: string
  kind?: MemoryKind
  mode?: MemoryMode
  content: string
  reason: string
  /** Why it was skipped, a duplicate or forced into review. */
  note?: string
  redactions?: string[]
}

export interface ExtractionRun {
  id: string
  session_id?: string
  agent_id?: string
  status: 'ok' | 'failed' | 'skipped'
  from_seq: number
  to_seq: number
  chunks: number
  llm_calls: number
  model?: string
  input_tokens: number
  output_tokens: number
  duration_ms: number
  proposed: number
  results: ExtractionOutcome[] | null
  error?: string
  created_at: ISODate
}

export interface SessionFragment {
  seq: number
  role: string
  content: string
  tokens: number
  created_at: ISODate
}

/** GET /v1/sessions/{id}. */
export interface SessionDetail extends SessionView {
  injection_log: Injection[]
  /** Newest first. */
  extraction_runs: ExtractionRun[]
  /** Only with ?events=true. */
  fragments?: SessionFragment[]
}

// ---- statistics (v0.3, GET /v1/stats/*; see docs/api.md "统计") ---------------

export interface StatsParams {
  /** Default: every readable project. */
  project_id?: string[]
  /** Window in days, today included (1–365, default 30). */
  days?: number
}
export interface StatsWindow {
  days: number
  since: ISODate
  until: ISODate
  project_ids: string[]
}
export interface MemoryBreakdown {
  total: number
  by_kind: Partial<Record<MemoryKind, number>>
  by_mode: Partial<Record<MemoryMode, number>>
  by_trust: Partial<Record<Trust, number>>
}
export interface StatsTrendDay {
  day: string
  created: number
  modified: number
  archived: number
  deleted: number
}
export interface StatsWriter {
  type: ActorType
  agent_id?: string
  agent_name?: string
  harness?: string
  count: number
}
export interface StatsProject {
  id: string
  name: string
  kind: ProjectKind
  archived: boolean
  memories: number
  active: number
  pending: number
  stale: number
  pending_reviews: number
  decay: DecayMode
  decay_days: number
}
export interface StatsOverview extends StatsWindow {
  /** Non-deleted memories; by_status includes deleted. */
  memories: { total: number; by_status: Partial<Record<MemoryStatus, number>> }
  active: MemoryBreakdown
  stale: { total: number; human: number; demotable: number }
  pending_reviews: number
  trend: StatsTrendDay[]
  writers: StatsWriter[]
  projects: StatsProject[]
}
export interface InjectionSummary {
  injections: number
  items: number
  tokens: number
  avg_tokens: number
  /** 0–1 */
  avg_budget_utilization: number
  hit_items: number
  hit_rate: number
  injections_with_hit: number
  injection_hit_rate: number
}
export interface StatsInjections extends StatsWindow, InjectionSummary {
  by_event: Record<InjectionEvent, InjectionSummary>
  hits_via: { transcript: number; mcp: number }
  series: { day: string; injections: number; items: number; hits: number; tokens: number }[]
  top: { memory: RelatedMemory; injections: number; hits: number; tokens: number; last_injected_at: ISODate }[]
  never_injected_auto: number
  active_auto: number
  hit_window_minutes: number
}
export interface ExtractionStats {
  provider?: string
  model?: string
  runs: number
  ok: number
  failed: number
  skipped: number
  llm_calls: number
  input_tokens: number
  output_tokens: number
  duration_ms: number
  avg_duration_ms: number
  proposed: number
}
export interface ProviderUsage {
  day?: string
  kind: ProviderKind
  provider: string
  model: string
  /** extract | query | index | test | other */
  purpose?: string
  calls: number
  errors: number
  /** Texts embedded (embedding). */
  items: number
  /** Reported by the LLM; estimated for embeddings. */
  input_tokens: number
  output_tokens: number
  duration_ms: number
}
export interface StatsUsage extends StatsWindow {
  extraction: ExtractionStats
  outcomes: Partial<Record<ExtractionAction, number>>
  extraction_by_model: ExtractionStats[]
  extraction_series: { day: string; runs: number; failed: number; input_tokens: number; output_tokens: number; duration_ms: number }[]
  /** Instance admins without a project filter only. */
  providers?: {
    scope: 'instance'
    llm: ProviderUsage[]
    embedding: ProviderUsage[]
    series: {
      day: string
      llm_calls: number
      llm_input_tokens: number
      llm_output_tokens: number
      embedding_calls: number
      embedding_items: number
      embedding_est_tokens: number
    }[]
  }
}
