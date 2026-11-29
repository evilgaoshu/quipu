import { isApiError } from '../api/client'
import type { Actor, Agent, Scope } from '../api/types'
import type { I18n } from '../i18n'

/** A user-facing message for any thrown value. Server messages are shown as-is. */
export function errorMessage(t: I18n['t'], err: unknown): string {
  if (isApiError(err)) {
    if (err.code === 'network') return t('error.network')
    if (err.message) return err.message
    if (err.isNotFound) return t('error.notFound')
    if (err.isForbidden) return t('error.forbidden')
  }
  if (err instanceof Error && err.message) return err.message
  return t('error.title')
}

export function splitList(s: string): string[] {
  return s
    .split(/[,\n]/)
    .map((x) => x.trim())
    .filter(Boolean)
}

export function cleanScope(s: { repos: string; paths: string; tags: string }): Scope {
  const out: Scope = {}
  const repos = splitList(s.repos)
  const paths = splitList(s.paths)
  const tags = splitList(s.tags)
  if (repos.length) out.repos = repos
  if (paths.length) out.paths = paths
  if (tags.length) out.tags = tags
  return out
}

export function summary(content: string, n = 180): string {
  const one = content.replace(/\s+/g, ' ').trim()
  const chars = Array.from(one)
  return chars.length > n ? chars.slice(0, n - 1).join('') + '…' : one
}

export function charCount(s: string): number {
  return Array.from(s.trim()).length
}

export function actorLabel(t: I18n['t'], actor: Actor | undefined, agents: Agent[] | undefined, meId?: string): string {
  if (!actor) return ''
  if (actor.type === 'agent') return agents?.find((a) => a.id === actor.id)?.name ?? t('source.unknownAgent')
  if (actor.type === 'system') return t('actor.system')
  if (meId && actor.id === meId) return t('actor.you')
  return t('actor.user')
}

export function agentName(agents: Agent[] | undefined, id: string | undefined): string | undefined {
  if (!id) return undefined
  return agents?.find((a) => a.id === id)?.name
}

export const SOFT_LIMIT = 1000
export const HARD_LIMIT = 4000
