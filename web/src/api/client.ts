// The single HTTP entry point for the UI. Every request goes through
// `request`, which:
//   - sends cookies (session auth) and JSON bodies,
//   - adds X-CSRF-Token to non-GET requests once a token is known,
//   - turns {"error":{code,message}} into ApiError (with Retry-After on 429),
//   - on 403 csrf_failed refreshes the token from /v1/auth/me and retries once,
//   - calls the registered unauthenticated handler on 401 (redirect to login).

import type { ErrorBody, ErrorCode, Page, PageParams } from './types'

export class ApiError extends Error {
  readonly status: number
  readonly code: ErrorCode
  /** Parsed response body, when there was one. */
  readonly body: unknown
  /** Seconds from Retry-After (429 rate_limited). */
  readonly retryAfter: number | undefined

  constructor(status: number, code: ErrorCode, message: string, body?: unknown, retryAfter?: number) {
    super(message)
    this.name = 'ApiError'
    this.status = status
    this.code = code
    this.body = body
    this.retryAfter = retryAfter
  }

  get isConflict(): boolean {
    return this.status === 409 || this.code === 'conflict'
  }
  get isNotFound(): boolean {
    return this.status === 404 || this.code === 'not_found'
  }
  get isForbidden(): boolean {
    return this.status === 403 || this.code === 'forbidden'
  }
  get isRateLimited(): boolean {
    return this.status === 429 || this.code === 'rate_limited'
  }
  get isUnauthenticated(): boolean {
    return this.status === 401 || this.code === 'unauthenticated'
  }
  /** The request field a validation error is about (error.field), if any. */
  get field(): string | undefined {
    const b = this.body
    if (b && typeof b === 'object' && 'error' in b) {
      const f = (b as ErrorBody).error.field
      return typeof f === 'string' && f ? f : undefined
    }
    return undefined
  }
}

export function isApiError(e: unknown): e is ApiError {
  return e instanceof ApiError
}

let csrfToken: string | null = null
let onUnauthenticated: (() => void) | null = null

export function setCsrfToken(token: string | null | undefined): void {
  csrfToken = token || null
}
export function getCsrfToken(): string | null {
  return csrfToken
}
/** Registers what to do when any request answers 401 (usually: go to login). */
export function setUnauthenticatedHandler(fn: (() => void) | null): void {
  onUnauthenticated = fn
}

export type Query = Record<string, string | number | boolean | undefined | null>

export interface RequestOptions {
  query?: Query
  body?: unknown
  /** A raw (non-JSON) body such as an uploaded file, with its Content-Type. */
  raw?: { data: BodyInit; type: string }
  signal?: AbortSignal
  /** Do not trigger the global 401 handler (login, initial session probe). */
  skipAuthRedirect?: boolean
}

export interface RawResponse<T> {
  status: number
  data: T
}

export function buildURL(path: string, query?: Query): string {
  if (!query) return path
  const qs = new URLSearchParams()
  for (const [k, v] of Object.entries(query)) {
    if (v === undefined || v === null || v === '') continue
    qs.set(k, String(v))
  }
  const s = qs.toString()
  return s ? `${path}?${s}` : path
}

async function parseBody(res: Response): Promise<unknown> {
  if (res.status === 204) return undefined
  const text = await res.text()
  if (!text) return undefined
  const type = res.headers.get('Content-Type') ?? ''
  if (type.includes('json') || /^[[{]/.test(text.trim())) {
    try {
      return JSON.parse(text)
    } catch {
      return text
    }
  }
  return text
}

function isErrorBody(v: unknown): v is ErrorBody {
  return (
    typeof v === 'object' &&
    v !== null &&
    'error' in v &&
    typeof (v as ErrorBody).error === 'object' &&
    (v as ErrorBody).error !== null
  )
}

async function refreshCsrf(): Promise<boolean> {
  try {
    const res = await fetch(new URL('/v1/auth/me', window.location.href).toString(), {
      credentials: 'same-origin',
      headers: { Accept: 'application/json' },
    })
    if (!res.ok) return false
    const me = (await res.json()) as { csrf_token?: string }
    setCsrfToken(me.csrf_token)
    return Boolean(me.csrf_token)
  } catch {
    return false
  }
}

/** Sends a request and returns status + parsed body. Throws ApiError on non-2xx. */
export async function requestRaw<T>(method: string, path: string, opts: RequestOptions = {}): Promise<RawResponse<T>> {
  try {
    return await send<T>(method, path, opts)
  } catch (e) {
    // The session's CSRF token is per-session; after a re-login in another tab
    // ours may be stale. Refresh it once and retry.
    if (e instanceof ApiError && e.code === 'csrf_failed' && (await refreshCsrf())) return send<T>(method, path, opts)
    throw e
  }
}

async function send<T>(method: string, path: string, opts: RequestOptions): Promise<RawResponse<T>> {
  const headers: Record<string, string> = { Accept: 'application/json' }
  const init: RequestInit = { method, headers, credentials: 'same-origin', signal: opts.signal ?? null }
  if (opts.raw !== undefined) {
    headers['Content-Type'] = opts.raw.type
    init.body = opts.raw.data
  } else if (opts.body !== undefined) {
    headers['Content-Type'] = 'application/json'
    init.body = JSON.stringify(opts.body)
  }
  if (method !== 'GET' && method !== 'HEAD' && csrfToken) {
    headers['X-CSRF-Token'] = csrfToken
  }

  let res: Response
  try {
    // Absolute against the page origin (same thing in browsers; needed by
    // fetch implementations without a document base URL, e.g. in tests).
    res = await fetch(new URL(buildURL(path, opts.query), window.location.href).toString(), init)
  } catch (e) {
    if (e instanceof DOMException && e.name === 'AbortError') throw e
    throw new ApiError(0, 'network', e instanceof Error ? e.message : 'network error')
  }

  const body = await parseBody(res)
  if (!res.ok) {
    const code: ErrorCode = isErrorBody(body) ? body.error.code : statusCode(res.status)
    const message = isErrorBody(body) ? body.error.message : res.statusText || `HTTP ${res.status}`
    const ra = Number(res.headers.get('Retry-After'))
    const err = new ApiError(res.status, code, message, body, Number.isFinite(ra) && ra > 0 ? ra : undefined)
    if (res.status === 401 && !opts.skipAuthRedirect) {
      setCsrfToken(null)
      onUnauthenticated?.()
    }
    throw err
  }
  return { status: res.status, data: body as T }
}

export async function request<T>(method: string, path: string, opts?: RequestOptions): Promise<T> {
  return (await requestRaw<T>(method, path, opts)).data
}

function statusCode(status: number): ErrorCode {
  switch (status) {
    case 400:
      return 'invalid'
    case 401:
      return 'unauthenticated'
    case 403:
      return 'forbidden'
    case 404:
      return 'not_found'
    case 409:
      return 'conflict'
    case 429:
      return 'rate_limited'
    default:
      return status >= 500 ? 'internal' : 'invalid'
  }
}

/** Normalises a list response ({"items":[...],"next_cursor?"}) to Page<T>. */
export function toPage<T>(data: unknown): Page<T> {
  if (Array.isArray(data)) return { items: data as T[] }
  if (data && typeof data === 'object') {
    const o = data as Record<string, unknown>
    const items = Array.isArray(o.items) ? o.items : []
    const next = typeof o.next_cursor === 'string' && o.next_cursor ? o.next_cursor : undefined
    return next ? { items: items as T[], next_cursor: next } : { items: items as T[] }
  }
  return { items: [] }
}

export async function getPage<T>(path: string, params: PageParams & Query = {}): Promise<Page<T>> {
  return toPage<T>(await request<unknown>('GET', path, { query: params }))
}

/** Follows next_cursor until exhausted (bounded, for small collections). */
export async function getAll<T>(path: string, params: Query = {}, maxPages = 20): Promise<T[]> {
  const out: T[] = []
  let cursor: string | undefined
  for (let i = 0; i < maxPages; i++) {
    const page: Page<T> = await getPage<T>(path, { ...params, limit: 200, cursor })
    out.push(...page.items)
    if (!page.next_cursor) break
    cursor = page.next_cursor
  }
  return out
}

/** Filename from a Content-Disposition header (filename* or filename). */
export function dispositionFilename(header: string | null): string | undefined {
  if (!header) return undefined
  const star = /filename\*\s*=\s*(?:UTF-8'')?([^;]+)/i.exec(header)
  if (star?.[1]) {
    try {
      return decodeURIComponent(star[1].trim().replace(/^"|"$/g, ''))
    } catch {
      /* fall through */
    }
  }
  const plain = /filename\s*=\s*("?)([^";]+)\1/i.exec(header)
  return plain?.[2]?.trim() || undefined
}

/** GETs a file (export) as a Blob. Errors become ApiError like everywhere else. */
export async function requestBlob(path: string, query?: Query): Promise<{ blob: Blob; filename: string }> {
  let res: Response
  try {
    res = await fetch(new URL(buildURL(path, query), window.location.href).toString(), {
      credentials: 'same-origin',
      headers: { Accept: '*/*' },
    })
  } catch (e) {
    throw new ApiError(0, 'network', e instanceof Error ? e.message : 'network error')
  }
  if (!res.ok) {
    const body = await parseBody(res)
    const code: ErrorCode = isErrorBody(body) ? body.error.code : statusCode(res.status)
    const message = isErrorBody(body) ? body.error.message : res.statusText || `HTTP ${res.status}`
    if (res.status === 401) {
      setCsrfToken(null)
      onUnauthenticated?.()
    }
    throw new ApiError(res.status, code, message, body)
  }
  const blob = await res.blob()
  return { blob, filename: dispositionFilename(res.headers.get('Content-Disposition')) ?? 'quipu-export' }
}
