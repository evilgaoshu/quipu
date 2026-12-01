import { useQueryClient } from '@tanstack/react-query'
import { useEffect, useRef, useState, type FormEvent } from 'react'
import { Navigate, useNavigate, useSearchParams } from 'react-router'
import { isApiError } from '../api/client'
import { auth } from '../api/endpoints'
import { qk, useDemo, useMe } from '../api/queries'
import { Logo, Preferences } from '../components/Layout'
import { useI18n } from '../i18n'
import { errorMessage } from '../lib/util'

function safeNext(next: string | null): string {
  // Only allow same-origin paths, never protocol-relative or absolute URLs.
  if (next && next.startsWith('/') && !next.startsWith('//') && !next.startsWith('/login')) return next
  return '/memories'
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
  const [error, setError] = useState<string | null>(null)
  const userRef = useRef<HTMLInputElement>(null)
  const codeRef = useRef<HTMLInputElement>(null)

  useEffect(() => {
    document.title = `${t('login.title')}`
  }, [t])
  useEffect(() => {
    if (mfaToken) codeRef.current?.focus()
  }, [mfaToken])

  if (me.data) return <Navigate to={next} replace />

  async function signedIn() {
    // Re-read the session so the principal (and CSRF token) are current.
    await qc.fetchQuery({ queryKey: qk.me, queryFn: auth.me, staleTime: 0 })
    navigate(next, { replace: true })
  }

  function rateLimitMessage(retryAfter: number | undefined) {
    return retryAfter ? t('login.rateLimited', { s: retryAfter }) : t('login.rateLimitedLater')
  }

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

  const demoCreds = demo.data?.enabled && demo.data.credentials?.username ? demo.data.credentials : undefined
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
        {mfaToken ? (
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
            {demoCreds ? (
              <div className="demo-login-box" data-testid="demo-login-box">
                <p className="demo-login-hint">{t('demo.loginHint')}</p>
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
                  <button type="button" className="btn btn-sm" onClick={fillDemoCredentials}>
                    {t('demo.fillCredentials')}
                  </button>
                </div>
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
            <button type="submit" className="btn btn-primary btn-block" disabled={busy || !username || !password}>
              {busy ? t('login.submitting') : t('login.submit')}
            </button>
            </form>
          </>
        )}
        <p className="muted small">{import.meta.env.MODE === 'mock' ? t('login.mockHint') : t('login.hint')}</p>
        <Preferences />
      </main>
    </div>
  )
}
