import { useQueryClient } from '@tanstack/react-query'
import { useEffect, useRef, useState, type FormEvent } from 'react'
import { Navigate, useNavigate, useSearchParams } from 'react-router'
import { isApiError } from '../api/client'
import { auth } from '../api/endpoints'
import { qk, useMe } from '../api/queries'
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
  const qc = useQueryClient()
  const navigate = useNavigate()
  const [params] = useSearchParams()
  const next = safeNext(params.get('next'))
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const userRef = useRef<HTMLInputElement>(null)

  useEffect(() => {
    document.title = `${t('login.title')}`
  }, [t])

  if (me.data) return <Navigate to={next} replace />

  async function submit(e: FormEvent) {
    e.preventDefault()
    setBusy(true)
    setError(null)
    try {
      await auth.login({ username: username.trim(), password })
      // Re-read the session so the principal (and CSRF token) are current.
      await qc.fetchQuery({ queryKey: qk.me, queryFn: auth.me, staleTime: 0 })
      navigate(next, { replace: true })
    } catch (err) {
      if (isApiError(err) && err.isRateLimited) {
        setError(err.retryAfter ? t('login.rateLimited', { s: err.retryAfter }) : t('login.rateLimitedLater'))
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

  return (
    <div className="login-page">
      <main className="login-card" id="main">
        <div className="login-brand">
          <Logo />
          <span>{t('app.name')}</span>
        </div>
        <h1>{t('login.title')}</h1>
        <p className="muted">{t('app.tagline')}</p>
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
          {error ? (
            <p id="login-error" className="field-error" role="alert">
              {error}
            </p>
          ) : null}
          <button type="submit" className="btn btn-primary btn-block" disabled={busy || !username || !password}>
            {busy ? t('login.submitting') : t('login.submit')}
          </button>
        </form>
        <p className="muted small">{import.meta.env.MODE === 'mock' ? t('login.mockHint') : t('login.hint')}</p>
        <Preferences />
      </main>
    </div>
  )
}
