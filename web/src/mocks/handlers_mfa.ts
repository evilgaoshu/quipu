// MSW handlers for v1.1 account security: password change, two-factor
// authentication (TOTP) and the security settings. The mock accepts the
// code 123456 as the authenticator's current code.

import { http, HttpResponse, type HttpResponseResolver } from 'msw'
import type { RequiredAction } from '../api/types'
import { nowISO, type MockDB } from './db'
import { openMockWebSession, requireReauth } from './handlers_sessions'
import { body, conflict, err, invalid, noContent, notFound } from './respond'

type Route = (resolver: HttpResponseResolver, opts?: { public?: boolean }) => HttpResponseResolver

export const MOCK_TOTP = '123456'
const MOCK_SECRET = 'JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP'

/** What the signed-in mock user must do first. */
export function requiredActions(db: MockDB): RequiredAction[] {
  const out: RequiredAction[] = []
  if (db.user.must_change_password) out.push('change_password')
  if (db.require2fa && !db.mfa[db.user.id]?.enabled) out.push('enroll_2fa')
  return out
}

function recoveryCodes(): string[] {
  return Array.from({ length: 10 }, (_, i) => `abcd-efgh-ijkl-${String(i).padStart(4, 'm')}`)
}

export function createMFAHandlers({ db, route }: { db: MockDB; route: Route }) {
  const pwOf = (id: string) => (id === db.users[0]?.id ? db.password : db.passwords[id])
  const setUserFlag = (id: string, patch: { totp_enabled?: boolean; must_change_password?: boolean }) => {
    for (const u of [db.user, ...db.users]) if (u.id === id) Object.assign(u, patch)
  }
  const checkCode = (id: string, code: string) => {
    const st = db.mfa[id]
    if (!st?.enabled) return false
    const c = code.trim().toLowerCase()
    if (c === MOCK_TOTP) return true
    const i = st.recovery.indexOf(c)
    if (i < 0) return false
    st.recovery.splice(i, 1)
    return true
  }

  return [
    http.post(
      '/v1/auth/login/2fa',
      route(async ({ request }) => {
        const b = await body<{ mfa_token?: string; code?: string }>(request)
        const ch = db.mfaChallenge
        if (!ch || ch.token !== b.mfa_token) return err(401, 'mfa_challenge_expired', 'the sign-in expired; enter your password again')
        if (!checkCode(ch.userId, b.code ?? '')) return err(401, 'unauthenticated', 'invalid authentication code')
        db.mfaChallenge = null
        db.user = db.users.find((u) => u.id === ch.userId) ?? db.user
        db.session.loggedIn = true
        openMockWebSession(db, db.user.id, true, request.headers.get('User-Agent') ?? '')
        const required_actions = requiredActions(db)
        return HttpResponse.json({
          user: db.user,
          csrf_token: db.session.csrf,
          expires_at: new Date(Date.now() + 30 * 864e5).toISOString(),
          ...(required_actions.length ? { required_actions } : {}),
        })
      }, { public: true }),
    ),
    http.post(
      '/v1/auth/password',
      route(async ({ request }) => {
        const b = await body<{ old_password?: string; new_password?: string }>(request)
        if (b.old_password !== pwOf(db.user.id)) return err(403, 'forbidden', 'old password is incorrect')
        const pw = b.new_password ?? ''
        if (pw.length < 8) return invalid('password must be at least 8 characters', 'new_password')
        if (pw === b.old_password) return invalid('the new password must differ from the current one', 'new_password')
        if (db.user.id === db.users[0]?.id) db.password = pw
        else db.passwords[db.user.id] = pw
        setUserFlag(db.user.id, { must_change_password: false })
        // Password change revokes all other sessions of this user.
        db.webSessions = db.webSessions.filter((s) => s.user_id !== db.user.id || s.id === db.currentWebSessionId)
        return noContent()
      }),
    ),
    http.get(
      '/v1/auth/2fa',
      route(() => {
        const st = db.mfa[db.user.id]
        return HttpResponse.json({
          enabled: Boolean(st?.enabled),
          ...(st?.enabled ? { enabled_at: st.enabled_at } : {}),
          ...(st && !st.enabled ? { pending: true } : {}),
          recovery_codes_remaining: st?.enabled ? st.recovery.length : 0,
          required: db.require2fa,
        })
      }),
    ),
    http.post(
      '/v1/auth/2fa/setup',
      route(async ({ request }) => {
        const b = await body<{ password?: string }>(request)
        if (b.password !== pwOf(db.user.id)) return invalid('password is incorrect', 'password')
        if (db.mfa[db.user.id]?.enabled) return conflict('two-factor authentication is already enabled')
        db.mfa[db.user.id] = { enabled: false, recovery: [] }
        const issuer = 'Quipu (mock)'
        return HttpResponse.json({
          secret: MOCK_SECRET,
          otpauth_uri: `otpauth://totp/${encodeURIComponent(issuer)}:${encodeURIComponent(db.user.username)}?secret=${MOCK_SECRET}&issuer=${encodeURIComponent(issuer)}&algorithm=SHA1&digits=6&period=30`,
          issuer,
          account: db.user.username,
          algorithm: 'SHA1',
          digits: 6,
          period: 30,
        })
      }),
    ),
    http.post(
      '/v1/auth/2fa/confirm',
      route(async ({ request }) => {
        const b = await body<{ code?: string }>(request)
        const st = db.mfa[db.user.id]
        if (!st) return conflict('start the setup first')
        if (st.enabled) return conflict('two-factor authentication is already enabled')
        if ((b.code ?? '').trim() !== MOCK_TOTP) return invalid('invalid code; try the current code', 'code')
        st.enabled = true
        st.enabled_at = nowISO()
        st.recovery = recoveryCodes()
        setUserFlag(db.user.id, { totp_enabled: true })
        return HttpResponse.json({ recovery_codes: [...st.recovery] })
      }),
    ),
    http.post(
      '/v1/auth/2fa/disable',
      route(async ({ request }) => {
        const b = await body<{ password?: string; code?: string }>(request)
        if (db.require2fa) return conflict('two-factor authentication is required on this server')
        if (b.password !== pwOf(db.user.id)) return invalid('password is incorrect', 'password')
        if (!checkCode(db.user.id, b.code ?? '')) return err(401, 'unauthenticated', 'invalid authentication code')
        delete db.mfa[db.user.id]
        setUserFlag(db.user.id, { totp_enabled: false })
        return noContent()
      }),
    ),
    http.post(
      '/v1/auth/2fa/recovery-codes',
      route(async ({ request }) => {
        const b = await body<{ password?: string; code?: string }>(request)
        if (b.password !== pwOf(db.user.id)) return invalid('password is incorrect', 'password')
        if (!checkCode(db.user.id, b.code ?? '')) return err(401, 'unauthenticated', 'invalid authentication code')
        db.mfa[db.user.id]!.recovery = recoveryCodes()
        return HttpResponse.json({ recovery_codes: [...db.mfa[db.user.id]!.recovery] })
      }),
    ),
    http.delete(
      '/v1/users/:id/2fa',
      route(({ params }) => {
        const id = String(params.id)
        if (!db.user.is_admin) return err(403, 'forbidden', 'only an administrator can reset two-factor authentication')
        const stepUp = requireReauth(db)
        if (stepUp) return stepUp
        if (id === db.user.id) return conflict('administrators cannot reset their own two-factor authentication')
        if (!db.users.some((u) => u.id === id)) return notFound('user')
        delete db.mfa[id]
        setUserFlag(id, { totp_enabled: false })
        db.webSessions = db.webSessions.filter((s) => s.user_id !== id)
        return noContent()
      }),
    ),
    http.get(
      '/v1/settings/security',
      route(() => {
        if (!db.user.is_admin) return err(403, 'forbidden', 'administrators only')
        const stepUp = requireReauth(db)
        if (stepUp) return stepUp
        return HttpResponse.json({ require_2fa: db.require2fa })
      }),
    ),
    http.put(
      '/v1/settings/security',
      route(async ({ request }) => {
        if (!db.user.is_admin) return err(403, 'forbidden', 'administrators only')
        const stepUp = requireReauth(db)
        if (stepUp) return stepUp
        const b = await body<{ require_2fa?: boolean }>(request)
        if (typeof b.require_2fa !== 'boolean') return invalid('require_2fa is required', 'require_2fa')
        if (b.require_2fa && !db.mfa[db.user.id]?.enabled) {
          return conflict('enable two-factor authentication for your own account before requiring it for everyone')
        }
        db.require2fa = b.require_2fa
        return HttpResponse.json({ require_2fa: db.require2fa })
      }),
    ),
  ]
}
