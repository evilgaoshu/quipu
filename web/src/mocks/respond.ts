// Response helpers shared by the MSW handlers.
import { HttpResponse } from 'msw'
import type { ProjectAccess, ProjectWithPerms } from '../api/types'

export function err(status: number, code: string, message: string, headers?: Record<string, string>, field?: string) {
  return HttpResponse.json({ error: { code, message, ...(field ? { field } : {}) } }, { status, ...(headers ? { headers } : {}) })
}
export const notFound = (what: string) => err(404, 'not_found', `${what} not found`)
/** 400 invalid_argument; field names the request field (ApiError.field). */
export const invalid = (msg: string, field?: string) => err(400, 'invalid_argument', msg, undefined, field)
export const conflict = (msg: string, field?: string) => err(409, 'conflict', msg, undefined, field)
export const noContent = () => new HttpResponse(null, { status: 204 })

export function page<T>(items: T[], url: URL) {
  const limit = Math.min(Math.max(Number(url.searchParams.get('limit')) || 50, 1), 200)
  const offset = Number(url.searchParams.get('cursor') || 0) || 0
  const next = offset + limit < items.length ? String(offset + limit) : ''
  return { items: items.slice(offset, offset + limit), ...(next ? { next_cursor: next } : {}) }
}

export async function body<T>(req: Request): Promise<T> {
  const text = await req.text()
  return (text ? JSON.parse(text) : {}) as T
}

export function access(p: ProjectWithPerms): ProjectAccess {
  const { perms, can_manage, ...project } = p
  return { project, perms, can_manage }
}

