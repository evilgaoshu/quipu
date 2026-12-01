// MSW handlers for v1.1 Web session management and step-up re-authentication.

import { http, HttpResponse, type HttpResponseResolver } from 'msw'
import type { ReauthMethod, WebSession } from '../api/types'
import { nextId, nowISO, type MockDB, type MockWebSession } from './db'
import { MOCK_TOTP } from './handlers_mfa'
import { body, err, invalid, noContent, notFound } from './respond'

type Route = (resolver: HttpResponseResolver, opts?: { public?: boolean }) => HttpResponseResolver

export function currentWebSession(db: MockDB): MockWebSession | undefined {
  return db.webSessions.find((s) => s.id === db.currentWebSessionId && s.user_id === db.user.id)
}

/** Creates or refreshes the current Web session when a mock user signs in. */
export function openMockWebSession(db: MockDB, userId: string, mfaUsed: boolean, userAgent = ''): MockWebSession {
  const now = nowISO()
  const s: MockWebSession = {
    id: nextId(db),
    user_id: userId,
    ip: '127.0.0.1',
    user_agent: userAgent || 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36',
    mfa_used: mfaUsed,
    created_at: now,
    last_used_at: now,
    expires_at: new Date(Date.now() + 7 * 864e5).toISOString(),
    hard_expires_at: new Date(Date.now() + 30 * 864e5).toISOString(),
    reauthenticated_at: now,
  }
  db.webSessions.unshift(s)
  db.currentWebSessionId = s.id
  return s
}

/** Returns the reauth expiration ISO timestamp when the current session is within the window. */
export function reauthExpiresAt(db: MockDB): string | undefined {
  const s = currentWebSession(db)
  if (!s?.reauthenticated_at) return undefined
  const exp = Date.parse(s.reauthenticated_at) + db.reauthWindowMs
  if (Number.isNaN(exp) || exp <= Date.now()) return undefined
  return new Date(exp).toISOString()
}

export function isReauthFresh(db: MockDB): boolean {
  return Boolean(reauthExpiresAt(db))
}

export function reauthMethods(db: MockDB): ReauthMethod[] {
  return db.mfa[db.user.id]?.enabled ? ['totp', 'recovery_code'] : ['password']
}

/** Returns a 403 reauth_required response if step-up verification has expired, or null if fresh. */
export function requireReauth(db: MockDB): Response | null {
  if (isReauthFresh(db)) return null
  return HttpResponse.json(
    {
      error: {
        code: 'reauth_required',
        message: 're-authentication required for this operation (POST /v1/auth/reauth)',
        methods: reauthMethods(db),
      },
    },
    { status: 403 },
  )
}

function sessionView(db: MockDB, s: MockWebSession): WebSession {
  return { ...s, current: s.id === db.currentWebSessionId }
}

function sortedSessions(db: MockDB, userId: string): WebSession[] {
  return db.webSessions
    .filter((s) => s.user_id === userId)
    .sort((a, b) => b.last_used_at.localeCompare(a.last_used_at) || b.created_at.localeCompare(a.created_at))
    .map((s) => sessionView(db, s))
}

export function createSessionHandlers({ db, route }: { db: MockDB; route: Route }) {
  const pwOf = (id: string) => (id === db.users[0]?.id ? db.password : db.passwords[id])

  const checkCode = (id: string, code: string): 'totp' | 'recovery_code' | null => {
    const st = db.mfa[id]
    if (!st?.enabled) return null
    const c = code.trim().toLowerCase()
    if (c === MOCK_TOTP) return 'totp'
    const i = st.recovery.indexOf(c)
    if (i < 0) return null
    st.recovery.splice(i, 1)
    return 'recovery_code'
  }

  return [
    http.post(
      '/v1/auth/reauth',
      route(async ({ request }) => {
        if (db.failedReauths >= 5) {
          return err(429, 'rate_limited', 'too many failed verification attempts', { 'Retry-After': '30' })
        }
        const b = await body<{ password?: string; code?: string }>(request)
        let method: ReauthMethod
        if (db.mfa[db.user.id]?.enabled) {
          const matched = checkCode(db.user.id, b.code ?? '')
          if (!matched) {
            db.failedReauths += 1
            return invalid('invalid authentication code', 'code')
          }
          method = matched
        } else {
          const want = pwOf(db.user.id)
          if (!want || b.password !== want) {
            db.failedReauths += 1
            return invalid('password is incorrect', 'password')
          }
          method = 'password'
        }
        db.failedReauths = 0
        const now = nowISO()
        let cur = currentWebSession(db)
        if (!cur) cur = openMockWebSession(db, db.user.id, method !== 'password', request.headers.get('User-Agent') ?? '')
        cur.reauthenticated_at = now
        cur.last_used_at = now
        return HttpResponse.json(
          {
            reauthenticated_at: now,
            expires_at: new Date(Date.parse(now) + db.reauthWindowMs).toISOString(),
            method,
          },
          { headers: { 'Cache-Control': 'no-store' } },
        )
      }),
    ),

    // ---- self session management --------------------------------------------
    http.get(
      '/v1/auth/sessions',
      route(() => HttpResponse.json({ items: sortedSessions(db, db.user.id) }, { headers: { 'Cache-Control': 'no-store' } })),
    ),
    http.delete(
      '/v1/auth/sessions/:id',
      route(({ params }) => {
        const id = String(params.id)
        const idx = db.webSessions.findIndex((s) => s.id === id && s.user_id === db.user.id)
        if (idx < 0) return notFound('session')
        db.webSessions.splice(idx, 1)
        if (id === db.currentWebSessionId) {
          db.session.loggedIn = false
          db.currentWebSessionId = ''
        }
        return noContent()
      }),
    ),
    http.delete(
      '/v1/auth/sessions',
      route(() => {
        const before = db.webSessions.length
        db.webSessions = db.webSessions.filter((s) => s.user_id !== db.user.id || s.id === db.currentWebSessionId)
        return HttpResponse.json({ revoked: before - db.webSessions.length })
      }),
    ),

    // ---- admin session management (step-up gated) ---------------------------
    http.get(
      '/v1/users/:id/sessions',
      route(({ params }) => {
        if (!db.user.is_admin) return err(403, 'forbidden', 'administrators only')
        const stepUp = requireReauth(db)
        if (stepUp) return stepUp
        const id = String(params.id)
        if (!db.users.some((u) => u.id === id)) return notFound('user')
        return HttpResponse.json({ items: sortedSessions(db, id) }, { headers: { 'Cache-Control': 'no-store' } })
      }),
    ),
    http.delete(
      '/v1/users/:id/sessions/:sessionId',
      route(({ params }) => {
        if (!db.user.is_admin) return err(403, 'forbidden', 'administrators only')
        const stepUp = requireReauth(db)
        if (stepUp) return stepUp
        const id = String(params.id)
        const sid = String(params.sessionId)
        if (!db.users.some((u) => u.id === id)) return notFound('user')
        const idx = db.webSessions.findIndex((s) => s.id === sid && s.user_id === id)
        if (idx < 0) return notFound('session')
        db.webSessions.splice(idx, 1)
        if (sid === db.currentWebSessionId) {
          db.session.loggedIn = false
          db.currentWebSessionId = ''
        }
        return noContent()
      }),
    ),
    http.delete(
      '/v1/users/:id/sessions',
      route(({ params }) => {
        if (!db.user.is_admin) return err(403, 'forbidden', 'administrators only')
        const stepUp = requireReauth(db)
        if (stepUp) return stepUp
        const id = String(params.id)
        if (!db.users.some((u) => u.id === id)) return notFound('user')
        const before = db.webSessions.length
        db.webSessions = db.webSessions.filter((s) => s.user_id !== id || (id === db.user.id && s.id === db.currentWebSessionId))
        return HttpResponse.json({ revoked: before - db.webSessions.length })
      }),
    ),
  ]
}
