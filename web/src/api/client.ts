// The single HTTP entry point for the UI. Every request goes through
// `request`, which:
//   - sends cookies (session auth) and JSON bodies,
//   - adds X-CSRF-Token to non-GET requests once a token is known,
//   - turns {"error":{code,message}} into ApiError,
//   - calls the registered unauthenticated handler on 401 (redirect to login).

import type { ErrorBody, ErrorCode, Page, PageParams } from './types'

export class ApiError extends Error {
  readonly status: number
  readonly code: ErrorCode
  /** Parsed response body, when there was one. */
  readonly body: unknown

  constructor(status: number, code: ErrorCode, message: string, body?: unknown) {
    super(message)
    this.name = 'ApiError'
    this.status = status
    this.code = code
    this.body = body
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
  get isUnauthenticated(): boolean {
    return this.status === 401 || this.code === 'unauthenticated'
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

/** Sends a request and returns status + parsed body. Throws ApiError on non-2xx. */
export async function requestRaw<T>(method: string, path: string, opts: RequestOptions = {}): Promise<RawResponse<T>> {
  const headers: Record<string, string> = { Accept: 'application/json' }
  const init: RequestInit = { method, headers, credentials: 'same-origin', signal: opts.signal ?? null }
  if (opts.body !== undefined) {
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
    const err = new ApiError(res.status, code, message, body)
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
    default:
      return status >= 500 ? 'internal' : 'invalid'
  }
}

/** Normalises a list response to Page<T>. Accepts {items}, a bare array, or {<key>: [...]}. */
export function toPage<T>(data: unknown, legacyKey?: string): Page<T> {
  if (Array.isArray(data)) return { items: data as T[] }
  if (data && typeof data === 'object') {
    const o = data as Record<string, unknown>
    const items = Array.isArray(o.items) ? o.items : legacyKey && Array.isArray(o[legacyKey]) ? o[legacyKey] : []
    const next = typeof o.next_cursor === 'string' && o.next_cursor ? o.next_cursor : undefined
    return next ? { items: items as T[], next_cursor: next } : { items: items as T[] }
  }
  return { items: [] }
}

export async function getPage<T>(path: string, params: PageParams & Query = {}, legacyKey?: string): Promise<Page<T>> {
  const data = await request<unknown>('GET', path, { query: params })
  return toPage<T>(data, legacyKey)
}

/** Follows next_cursor until exhausted (bounded, for small collections). */
export async function getAll<T>(path: string, params: Query = {}, legacyKey?: string, maxPages = 20): Promise<T[]> {
  const out: T[] = []
  let cursor: string | undefined
  for (let i = 0; i < maxPages; i++) {
    const page: Page<T> = await getPage<T>(path, { ...params, limit: 200, cursor }, legacyKey)
    out.push(...page.items)
    if (!page.next_cursor) break
    cursor = page.next_cursor
  }
  return out
}
