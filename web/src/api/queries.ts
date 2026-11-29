// TanStack Query keys and hooks. Mutations live next to the pages that use
// them; shared reads live here.

import { useInfiniteQuery, useQuery } from '@tanstack/react-query'
import { agents, auth, index, memories, projects, reviews, settings } from './endpoints'
import type { MemoryFilters, ReviewStatus } from './types'

export const qk = {
  me: ['me'] as const,
  projects: ['projects'] as const,
  project: (id: string) => ['project', id] as const,
  projectSettings: (id: string) => ['project', id, 'settings'] as const,
  bindings: (id: string) => ['project', id, 'bindings'] as const,
  memoriesAll: ['memories'] as const,
  memories: (projectId: string, f: MemoryFilters) => ['memories', projectId, f] as const,
  search: (projectId: string, q: string, kind?: string) => ['search', projectId, q, kind ?? ''] as const,
  memory: (id: string) => ['memory', id] as const,
  versions: (id: string) => ['memory', id, 'versions'] as const,
  reviewsAll: ['reviews'] as const,
  reviews: (status: ReviewStatus, projectId?: string) => ['reviews', status, projectId ?? ''] as const,
  agents: ['agents'] as const,
  agent: (id: string) => ['agent', id] as const,
  keys: (id: string) => ['agent', id, 'keys'] as const,
  grants: (id: string) => ['agent', id, 'grants'] as const,
  providers: ['providers'] as const,
  indexStatus: ['index', 'status'] as const,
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

export function useReviews(status: ReviewStatus, projectId?: string) {
  return useInfiniteQuery({
    queryKey: qk.reviews(status, projectId),
    initialPageParam: undefined as string | undefined,
    queryFn: ({ pageParam }) =>
      reviews.list({ status, ...(projectId ? { project_id: projectId } : {}), limit: 50, ...(pageParam ? { cursor: pageParam } : {}) }),
    getNextPageParam: (last) => last.next_cursor || undefined,
  })
}

export function usePendingReviewCount() {
  return useQuery({
    queryKey: [...qk.reviewsAll, 'count'],
    queryFn: async () => {
      const page = await reviews.list({ status: 'pending', limit: 100 })
      return { count: page.items.length, more: Boolean(page.next_cursor) }
    },
    staleTime: 30_000,
    refetchInterval: 60_000,
  })
}

export function useProviders() {
  return useQuery({ queryKey: qk.providers, queryFn: settings.getProviders })
}

export function useIndexStatus() {
  return useQuery({
    queryKey: qk.indexStatus,
    queryFn: index.status,
    refetchInterval: (q) => (q.state.data && (q.state.data.rebuilding || q.state.data.pending > 0) ? 3000 : false),
  })
}
