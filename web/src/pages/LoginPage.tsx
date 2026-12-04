import { useQueryClient } from '@tanstack/react-query'
import { useCallback, useEffect, useRef, useState, type FormEvent } from 'react'
import { Navigate, useNavigate, useSearchParams } from 'react-router'
import { isApiError } from '../api/client'
import { auth } from '../api/endpoints'
import { qk, useDemo, useMe } from '../api/queries'
import { Logo, Preferences } from '../components/Layout'
import { Loading } from '../components/ui'
import { useI18n } from '../i18n'
import { clearDemoSignedOut, isDemoSignedOut } from '../lib/demoAuth'
import { errorMessage } from '../lib/util'

function safeNext(next: string | null): string {
  // Only allow same-origin paths, never protocol-relative or absolute URLs.
  if (next && next.startsWith('/') && !next.startsWith('//') && !next.startsWith('/login')) return next
  return '/memories'
}

function extractLocalTicket(hash: string): string | null {
  const raw = hash.startsWith('#') ? hash.slice(1) : hash
  if (!raw) return null
  const params = new URLSearchParams(raw)
  const ticket = params.get('local_ticket')?.trim()
  return ticket || null
}

function stripLocationHash(): void {
  if (window.location.hash) {
    window.history.replaceState(null, '', window.location.pathname + window.location.search)
  }
}

export function isLoopbackHostname(hostname: string): boolean {
  const h = hostname.trim().toLowerCase().replace(/^\[|\]$/g, '')
  return (
    h === 'localhost' ||
    h === '::1' ||
    h === '0:0:0:0:0:0:0:1' ||
    /^127(?:\.(?:25[0-5]|2[0-4]\d|1?\d?\d)){3}$/.test(h)
  )
}

export function LoginPage() {
  const { t } = useI18n()
  const me = useMe()
  const demo = useDemo()
  const qc = useQueryClient()
  const navigate = useNavigate()
  const [params] = useSearchParams()
  const next = safeNext(params.get('next'))
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  // Set when the password was right and a second factor is needed.
  const [mfaToken, setMfaToken] = useState<string | null>(null)
  const [code, setCode] = useState('')
  const [busy, setBusy] = useState(false)
  const [demoBusy, setDemoBusy] = useState(false)
  const [localTicketBusy, setLocalTicketBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const userRef = useRef<HTMLInputElement>(null)
  const codeRef = useRef<HTMLInputElement>(null)
  const aliveRef = useRef(true)

  // Capture any `#local_ticket=` once on initial render so StrictMode remounts
  // still know a ticket was supplied even after the hash has been stripped.
  const initialTicketRef = useRef<string | null | undefined>(undefined)
  if (initialTicketRef.current === undefined) {
    initialTicketRef.current = extractLocalTicket(window.location.hash)
  }
  const ticketHandledRef = useRef(false)
  const demoAutoAttemptedRef = useRef(false)

  useEffect(() => {
    aliveRef.current = true
    return () => {
      aliveRef.current = false
    }
  }, [])

  useEffect(() => {
    document.title = `${t('login.title')}`
  }, [t])
  useEffect(() => {
    if (mfaToken) codeRef.current?.focus()
  }, [mfaToken])

  const signedIn = useCallback(async () => {
    clearDemoSignedOut()
    // Re-read the session so the principal (and CSRF token) are current.
    await qc.fetchQuery({ queryKey: qk.me, queryFn: auth.me, staleTime: 0 })
    if (aliveRef.current) navigate(next, { replace: true })
  }, [qc, navigate, next])

  const rateLimitMessage = useCallback(
    (retryAfter: number | undefined) => (retryAfter ? t('login.rateLimited', { s: retryAfter }) : t('login.rateLimitedLater')),
    [t],
  )

  const enterDemo = useCallback(async () => {
    setDemoBusy(true)
    setError(null)
    try {
      await auth.demoLogin()
      await signedIn()
    } catch (err) {
      if (!aliveRef.current) return
      if (isApiError(err) && err.isRateLimited) {
        setError(rateLimitMessage(err.retryAfter))
      } else {
        setError(errorMessage(t, err))
      }
      setDemoBusy(false)
    }
  }, [signedIn, rateLimitMessage, t])

  // Consume `#local_ticket=<raw>` from `quipu open` immediately on mount.
  useEffect(() => {
    const ticket = initialTicketRef.current
    if (!ticket || ticketHandledRef.current) return
    ticketHandledRef.current = true
    stripLocationHash()
    if (me.data) return
    setLocalTicketBusy(true)
    setError(null)
    void (async () => {
      try {
        await auth.localTicket(ticket)
        await signedIn()
      } catch (err) {
        if (!aliveRef.current) return
        if (isApiError(err) && err.isRateLimited) {
          setError(rateLimitMessage(err.retryAfter))
        } else if (isApiError(err) && err.status === 403) {
          setError(t('login.localTicketForbidden'))
        } else if (isApiError(err) && (err.status === 401 || err.status === 400)) {
          setError(t('login.localTicketInvalid'))
        } else {
          setError(errorMessage(t, err))
        }
        setLocalTicketBusy(false)
      }
    })()
  }, [me.data, signedIn, rateLimitMessage, t])

  // Seamless first-visit auto-entry into Demo mode unless the visitor signed out.
  useEffect(() => {
    if (!demo.data?.enabled) return
    if (me.isPending || me.data) return
    if (initialTicketRef.current || mfaToken) return
    if (isDemoSignedOut()) return
    if (demoAutoAttemptedRef.current) return
    demoAutoAttemptedRef.current = true
    void enterDemo()
  }, [demo.data?.enabled, me.isPending, me.data, mfaToken, enterDemo])

  if (me.data) return <Navigate to={next} replace />

  async function submit(e: FormEvent) {
    e.preventDefault()
    setBusy(true)
    setError(null)
    try {
      const res = await auth.login({ username: username.trim(), password })
      if ('mfa_required' in res) {
        setMfaToken(res.mfa_token)
        setCode('')
        return
      }
      await signedIn()
    } catch (err) {
      if (isApiError(err) && err.isRateLimited) {
        setError(rateLimitMessage(err.retryAfter))
      } else if (isApiError(err) && (err.status === 401 || err.status === 400)) {
        setError(t('login.failed'))
      } else {
        setError(errorMessage(t, err))
      }
      setPassword('')
      userRef.current?.focus()
    } finally {
      setBusy(false)
    }
  }

  async function submitCode(e: FormEvent) {
    e.preventDefault()
    if (!mfaToken) return
    setBusy(true)
    setError(null)
    try {
      await auth.loginSecondFactor({ mfa_token: mfaToken, code: code.trim() })
      await signedIn()
    } catch (err) {
      if (isApiError(err) && err.code === 'mfa_challenge_expired') {
        // Back to the password step.
        setMfaToken(null)
        setPassword('')
        setError(t('login.mfaExpired'))
      } else if (isApiError(err) && err.isRateLimited) {
        setError(rateLimitMessage(err.retryAfter))
      } else if (isApiError(err) && err.status === 401) {
        setError(t('login.mfaFailed'))
      } else {
        setError(errorMessage(t, err))
      }
      setCode('')
      codeRef.current?.focus()
    } finally {
      setBusy(false)
    }
  }

  const demoEnabled = Boolean(demo.data?.enabled)
  const isLoopback = isLoopbackHostname(window.location.hostname)
  const demoCreds = demoEnabled && demo.data?.credentials?.username ? demo.data.credentials : undefined
  function fillDemoCredentials() {
    if (!demoCreds) return
    setUsername(demoCreds.username)
    setPassword(demoCreds.password ?? '')
    setError(null)
  }

  const errorLine = error ? (
    <p id="login-error" className="field-error" role="alert">
      {error}
    </p>
  ) : null

  return (
    <div className="login-page">
      <main className="login-card" id="main">
        <div className="login-brand">
          <Logo />
          <span>{t('app.name')}</span>
        </div>
        <h1>{mfaToken ? t('login.mfaTitle') : t('login.title')}</h1>
        <p className="muted">{mfaToken ? t('login.mfaIntro') : t('app.tagline')}</p>
        {localTicketBusy ? (
          <div className="login-status" data-testid="local-ticket-status">
            <Loading label={t('login.localTicketSigningIn')} />
          </div>
        ) : mfaToken ? (
          <form onSubmit={submitCode} noValidate>
            <div className="field">
              <label htmlFor="login-code">{t('login.mfaCode')}</label>
              <input
                id="login-code"
                ref={codeRef}
                name="code"
                autoComplete="one-time-code"
                autoCapitalize="none"
                spellCheck={false}
                required
                maxLength={32}
                value={code}
                onChange={(e) => setCode(e.target.value)}
                aria-invalid={error ? true : undefined}
                aria-describedby={error ? 'login-error' : 'login-code-help'}
              />
              <p id="login-code-help" className="help">
                {t('login.mfaHelp')}
              </p>
            </div>
            {errorLine}
            <button type="submit" className="btn btn-primary btn-block" disabled={busy || !code.trim()}>
              {busy ? t('login.submitting') : t('login.mfaSubmit')}
            </button>
            <button
              type="button"
              className="btn btn-ghost btn-block"
              onClick={() => {
                setMfaToken(null)
                setPassword('')
                setError(null)
              }}
            >
              {t('login.mfaBack')}
            </button>
          </form>
        ) : (
          <>
            {demoEnabled ? (
              <div className="demo-login-box" data-testid="demo-login-box">
                <p className="demo-login-hint">{t('demo.loginHint')}</p>
                <button
                  type="button"
                  className="btn btn-primary btn-block"
                  onClick={() => void enterDemo()}
                  disabled={demoBusy || busy}
                  data-testid="demo-enter-btn"
                >
                  {demoBusy ? t('demo.entering') : t('demo.enterLiveDemo')}
                </button>
                {demoCreds ? (
                  <div className="demo-login-row">
                    <span className="demo-login-creds">
                      <code className="mono">{demoCreds.username}</code>
                      {demoCreds.password ? (
                        <>
                          {' / '}
                          <code className="mono">{demoCreds.password}</code>
                        </>
                      ) : null}
                    </span>
                    <button type="button" className="btn btn-sm" onClick={fillDemoCredentials} disabled={demoBusy || busy}>
                      {t('demo.fillCredentials')}
                    </button>
                  </div>
                ) : null}
              </div>
            ) : null}
            <form onSubmit={submit} noValidate>
              <div className="field">
                <label htmlFor="login-username">{t('login.username')}</label>
                <input
                  id="login-username"
                  ref={userRef}
                  name="username"
                  autoComplete="username"
                  autoCapitalize="none"
                  spellCheck={false}
                  required
                  value={username}
                  onChange={(e) => setUsername(e.target.value)}
                  aria-invalid={error ? true : undefined}
                  aria-describedby={error ? 'login-error' : undefined}
                  autoFocus
                />
              </div>
              <div className="field">
                <label htmlFor="login-password">{t('login.password')}</label>
                <input
                  id="login-password"
                  name="password"
                  type="password"
                  autoComplete="current-password"
                  required
                  value={password}
                  onChange={(e) => setPassword(e.target.value)}
                  aria-invalid={error ? true : undefined}
                  aria-describedby={error ? 'login-error' : undefined}
                />
              </div>
              {errorLine}
              <button type="submit" className="btn btn-primary btn-block" disabled={busy || demoBusy || !username || !password}>
                {busy ? t('login.submitting') : t('login.submit')}
              </button>
            </form>
          </>
        )}
        {isLoopback && !mfaToken && !localTicketBusy && !demoEnabled ? (
          <p className="muted small" data-testid="login-loopback-hint">
            {t('login.loopbackHint')}
          </p>
        ) : null}
        <p className="muted small">{import.meta.env.MODE === 'mock' ? t('login.mockHint') : t('login.hint')}</p>
        <Preferences />
      </main>
    </div>
  )
}
