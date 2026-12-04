// TanStack Query keys and hooks. Mutations live next to the pages that use
// them; shared reads live here.

import { keepPreviousData, useInfiniteQuery, useQuery } from '@tanstack/react-query'
import { agents, auth, demo, health, index, injections, memories, projects, reviews, sessions, settings, stats, teams, users } from './endpoints'
import type { MemoryFilters, ReviewStatus, StatsParams } from './types'

export const qk = {
  demo: ['demo'] as const,
  health: ['health'] as const,
  me: ['me'] as const,
  projects: ['projects'] as const,
  project: (id: string) => ['project', id] as const,
  projectSettings: (id: string) => ['project', id, 'settings'] as const,
  bindings: (id: string) => ['project', id, 'bindings'] as const,
  memoriesAll: ['memories'] as const,
  memories: (projectId: string, f: MemoryFilters) => ['memories', projectId, f] as const,
  search: (projectId: string, q: string, f: MemoryFilters) => ['search', projectId, q, f] as const,
  memory: (id: string) => ['memory', id] as const,
  versions: (id: string) => ['memory', id, 'versions'] as const,
  reviewsAll: ['reviews'] as const,
  reviews: (status: ReviewStatus | 'all', projectId?: string) => ['reviews', status, projectId ?? ''] as const,
  agents: ['agents'] as const,
  agent: (id: string) => ['agent', id] as const,
  keys: (id: string) => ['agent', id, 'keys'] as const,
  grants: (id: string) => ['agent', id, 'grants'] as const,
  providers: ['providers'] as const,
  indexStatus: ['index', 'status'] as const,
  reviewCount: ['reviews', 'count'] as const,
  teamsAll: ['teams'] as const,
  teams: (all: boolean) => ['teams', all ? 'all' : 'mine'] as const,
  team: (id: string) => ['team', id] as const,
  members: (id: string) => ['team', id, 'members'] as const,
  invites: (id: string) => ['team', id, 'invites'] as const,
  users: ['users'] as const,
  webSessions: ['auth', 'sessions'] as const,
  userSessions: (id: string) => ['users', id, 'sessions'] as const,
  sessionsAll: ['sessions'] as const,
  sessions: (agentId: string) => ['sessions', agentId] as const,
  session: (id: string) => ['session', id] as const,
  recentInjections: (limit: number) => ['injections', 'recent', limit] as const,
  audit: (f: Record<string, string>) => ['audit', f] as const,
  stats: (kind: 'overview' | 'injections' | 'usage', p: StatsParams) => ['stats', kind, p.project_id?.join(',') ?? '', p.days ?? 30] as const,
  relations: (id: string) => ['memory', id, 'relations'] as const,
  memoryInjections: (id: string) => ['memory', id, 'injections'] as const,
  memoriesByIds: (ids: string[]) => ['memories', 'ids', ids.join(',')] as const,
}

export function useDemo() {
  return useQuery({ queryKey: qk.demo, queryFn: demo.status, staleTime: 5 * 60_000, retry: false })
}

export function useHealth() {
  return useQuery({ queryKey: qk.health, queryFn: health.get, staleTime: 5 * 60_000, retry: false })
}

export function useMe() {
  return useQuery({ queryKey: qk.me, queryFn: auth.me, staleTime: 5 * 60_000, retry: false })
}

export function useProjects() {
  return useQuery({ queryKey: qk.projects, queryFn: projects.list, staleTime: 30_000 })
}

export function useAgents() {
  return useQuery({ queryKey: qk.agents, queryFn: agents.list, staleTime: 30_000 })
}

export const MEMORY_PAGE = 50

export function useMemoryList(projectId: string | undefined, filters: MemoryFilters) {
  return useInfiniteQuery({
    queryKey: qk.memories(projectId ?? '', filters),
    enabled: Boolean(projectId),
    initialPageParam: undefined as string | undefined,
    queryFn: ({ pageParam }) =>
      memories.list(projectId!, { ...filters, limit: MEMORY_PAGE, ...(pageParam ? { cursor: pageParam } : {}) }),
    getNextPageParam: (last) => last.next_cursor || undefined,
  })
}

export function useMemory(id: string) {
  return useQuery({ queryKey: qk.memory(id), queryFn: () => memories.get(id) })
}

export function useVersions(id: string) {
  return useQuery({ queryKey: qk.versions(id), queryFn: () => memories.versions(id) })
}

export function useReviews(status: ReviewStatus | 'all', projectId?: string) {
  return useInfiniteQuery({
    queryKey: qk.reviews(status, projectId),
    initialPageParam: undefined as string | undefined,
    queryFn: ({ pageParam }) =>
      reviews.list({ status, ...(projectId ? { project_id: projectId } : {}), limit: 50, ...(pageParam ? { cursor: pageParam } : {}) }),
    getNextPageParam: (last) => last.next_cursor || undefined,
  })
}

/** Pending reviews the caller can decide (nav badge): GET /v1/reviews/count. */
export function useReviewCount() {
  return useQuery({ queryKey: qk.reviewCount, queryFn: () => reviews.count(), staleTime: 30_000, refetchInterval: 60_000 })
}

export function useTeams(all = false) {
  return useQuery({ queryKey: qk.teams(all), queryFn: () => teams.list(all), staleTime: 30_000 })
}

export function useTeam(id: string) {
  return useQuery({ queryKey: qk.team(id), queryFn: () => teams.get(id) })
}

/** Admins: every user; others: themselves and their team mates. */
export function useUsers(enabled = true) {
  return useQuery({ queryKey: qk.users, queryFn: () => users.list(), staleTime: 30_000, enabled })
}

export function useSessions(agentId: string) {
  return useInfiniteQuery({
    queryKey: qk.sessions(agentId),
    initialPageParam: undefined as string | undefined,
    queryFn: ({ pageParam }) => sessions.list({ ...(agentId ? { agent_id: agentId } : {}), limit: 50, ...(pageParam ? { cursor: pageParam } : {}) }),
    getNextPageParam: (last) => last.next_cursor || undefined,
  })
}

export function useSession(id: string) {
  return useQuery({ queryKey: qk.session(id), queryFn: () => sessions.get(id) })
}

export function useRecentInjections(limit = 1) {
  return useQuery({ queryKey: qk.recentInjections(limit), queryFn: () => injections.list({ limit }), staleTime: 30_000 })
}

export function useProviders(enabled = true) {
  return useQuery({ queryKey: qk.providers, queryFn: settings.getProviders, enabled })
}

export function useIndexStatus() {
  return useQuery({
    queryKey: qk.indexStatus,
    queryFn: index.status,
    refetchInterval: (q) => (q.state.data && (q.state.data.rebuilding || q.state.data.pending > 0) ? 3000 : false),
  })
}

// ---- statistics (v0.3) --------------------------------------------------------
// Refetches keep the previous numbers on screen (dimmed by the page) instead
// of flashing a spinner.

export function useStatsOverview(p: StatsParams) {
  return useQuery({ queryKey: qk.stats('overview', p), queryFn: () => stats.overview(p), placeholderData: keepPreviousData, staleTime: 30_000 })
}

export function useStatsInjections(p: StatsParams) {
  return useQuery({ queryKey: qk.stats('injections', p), queryFn: () => stats.injections(p), placeholderData: keepPreviousData, staleTime: 30_000 })
}

export function useStatsUsage(p: StatsParams) {
  return useQuery({ queryKey: qk.stats('usage', p), queryFn: () => stats.usage(p), placeholderData: keepPreviousData, staleTime: 30_000 })
}

/** One request for many memories (any status); unreadable ids are left out. */
export function useMemoriesByIds(ids: string[]) {
  const sorted = [...new Set(ids)].sort().slice(0, 200)
  return useQuery({ queryKey: qk.memoriesByIds(sorted), queryFn: () => memories.byIds(sorted), enabled: sorted.length > 0, staleTime: 60_000 })
}
