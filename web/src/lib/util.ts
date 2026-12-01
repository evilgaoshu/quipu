import { isApiError } from '../api/client'
import type { Actor, Agent, Scope } from '../api/types'
import type { I18n } from '../i18n'

/** A user-facing message for any thrown value. Server messages are shown as-is. */
export function errorMessage(t: I18n['t'], err: unknown): string {
  if (isApiError(err)) {
    if (err.code === 'network') return t('error.network')
    if (err.isReauthRequired) return t('reauth.cancelled')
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

/** Short 7-character display form of a git commit SHA. */
export function shortCommit(sha: string | undefined): string {
  if (!sha) return ''
  return sha.length > 7 ? sha.slice(0, 7) : sha
}

/** Short display form of a long ULID or session identifier. */
export function shortId(s: string | undefined): string {
  if (!s) return ''
  return s.length > 12 ? `${s.slice(0, 8)}…` : s
}

export const SOFT_LIMIT = 1000
export const HARD_LIMIT = 4000

/** The server's message when `err` is a validation error about `field` (ApiError.field). */
export function fieldError(t: I18n['t'], err: unknown, field: string | string[]): string | undefined {
  if (!isApiError(err) || !err.field) return undefined
  const fields = Array.isArray(field) ? field : [field]
  return fields.includes(err.field) ? errorMessage(t, err) : undefined
}

/** True when `err` is about one of `fields`, i.e. already shown next to an input. */
export function isFieldError(err: unknown, fields: string[]): boolean {
  return isApiError(err) && Boolean(err.field) && fields.includes(err.field!)
}

/** Name for an actor: the server-provided name, "You", or a generic label. */
export function actorDisplay(t: I18n['t'], actor: Actor | undefined, name: string | undefined, agents: Agent[] | undefined, meId?: string): string {
  if (!actor) return name ?? ''
  if (meId && actor.type === 'user' && actor.id === meId) return t('actor.you')
  if (name) return name
  return actorLabel(t, actor, agents, meId)
}

/** Saves a Blob through a temporary object URL. */
export function saveBlob(blob: Blob, filename: string): void {
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = filename
  document.body.appendChild(a)
  a.click()
  a.remove()
  setTimeout(() => URL.revokeObjectURL(url), 1000)
}
