import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useEffect, useState, type FormEvent } from 'react'
import { Link, useNavigate, useParams } from 'react-router'
import { isApiError } from '../api/client'
import { auth, invites } from '../api/endpoints'
import { qk, useDemo, useMe } from '../api/queries'
import type { InvitePreview } from '../api/types'
import { Logo, Preferences } from '../components/Layout'
import { useToast } from '../components/Toast'
import { Badge, ErrorState, Field, Loading } from '../components/ui'
import { useI18n } from '../i18n'
import { labelRole } from '../i18n/labels'
import { errorMessage, fieldError, isFieldError } from '../lib/util'
import { ROLE_TONE } from './TeamsPage'

/** /invite/:code — public: preview an invitation, then accept or sign up. */
export function InvitePage() {
  const { code = '' } = useParams()
  const { t } = useI18n()
  const me = useMe()
  const demo = useDemo()
  const demoMode = Boolean(demo.data?.enabled)
  const preview = useQuery({
    queryKey: ['invite', code],
    queryFn: () => invites.preview(code),
    enabled: !demo.isPending && !demoMode,
    retry: false,
    staleTime: 60_000,
  })

  useEffect(() => {
    document.title = `${t('invite.title')} · Quipu`
  }, [t])

  let body
  if (demo.isPending || me.isPending) body = <Loading />
  else if (demoMode) {
    body = (
      <>
        <h1>{t('demo.inviteDisabledTitle')}</h1>
        <p className="muted">{t('demo.inviteDisabledBody')}</p>
        <Link className="btn btn-block" to={me.data ? '/memories' : '/login'}>
          {me.data ? t('demo.goMemories') : t('demo.goLogin')}
        </Link>
      </>
    )
  } else if (preview.isPending) body = <Loading />
  else if (preview.isError) {
    body =
      isApiError(preview.error) && preview.error.isNotFound ? (
        <>
          <h1>{t('invite.invalidTitle')}</h1>
          <p className="muted">{t('invite.invalidBody')}</p>
          <Link className="btn btn-block" to={me.data ? '/teams' : '/login'}>
            {me.data ? t('invite.goTeams') : t('login.submit')}
          </Link>
        </>
      ) : (
        <ErrorState error={preview.error} onRetry={() => void preview.refetch()} />
      )
  } else {
    body = (
      <>
        <h1>{t('invite.heading', { team: preview.data.team_name })}</h1>
        <InviteSummary p={preview.data} />
        {me.data ? <AcceptAsUser code={code} p={preview.data} username={me.data.user?.username ?? me.data.principal.username ?? ''} /> : <SignupOrLogin code={code} p={preview.data} />}
      </>
    )
  }

  return (
    <div className="login-page">
      <main className="login-card invite-card" id="main">
        <div className="login-brand">
          <Logo />
          <span>{t('app.name')}</span>
        </div>
        {body}
        <Preferences />
      </main>
    </div>
  )
}

function InviteSummary({ p }: { p: InvitePreview }) {
  const { t, formatDate } = useI18n()
  return (
    <dl className="meta invite-meta">
      <dt>{t('invite.team')}</dt>
      <dd>
        <strong>{p.team_name}</strong>
      </dd>
      <dt>{t('member.role')}</dt>
      <dd>
        <Badge tone={ROLE_TONE[p.role] ?? 'muted'}>{labelRole(t, p.role)}</Badge> <span className="muted small">{t(`role.${p.role}.help`)}</span>
      </dd>
      {p.invited_by ? (
        <>
          <dt>{t('invite.by')}</dt>
          <dd>{p.invited_by}</dd>
        </>
      ) : null}
      <dt>{t('invite.expires')}</dt>
      <dd>{formatDate(p.expires_at)}</dd>
    </dl>
  )
}

function AcceptAsUser({ code, p, username }: { code: string; p: InvitePreview; username: string }) {
  const { t } = useI18n()
  const qc = useQueryClient()
  const toast = useToast()
  const navigate = useNavigate()
  const accept = useMutation({
    mutationFn: () => invites.accept(code),
    onSuccess: async (team) => {
      await Promise.all([qc.invalidateQueries({ queryKey: qk.teamsAll }), qc.invalidateQueries({ queryKey: qk.projects })])
      toast(t('invite.joined', { team: team.name }))
      navigate(`/teams/${team.id}`, { replace: true })
    },
  })
  async function switchAccount() {
    try {
      await auth.logout()
    } finally {
      qc.setQueryData(qk.me, null)
    }
  }
  const already = isApiError(accept.error) && accept.error.isConflict
  return (
    <div className="stack">
      <p>{t('invite.signedInAs', { name: username })}</p>
      {already ? (
        <p className="alert alert-info" role="alert">
          {t('invite.alreadyMember')} <Link to={`/teams/${p.team_id}`}>{t('invite.openTeam')}</Link>
        </p>
      ) : accept.isError ? (
        <p className="field-error" role="alert">
          {errorMessage(t, accept.error)}
        </p>
      ) : null}
      <button type="button" className="btn btn-primary btn-block" onClick={() => accept.mutate()} disabled={accept.isPending || already}>
        {accept.isPending ? t('invite.joining') : t('invite.accept', { team: p.team_name })}
      </button>
      <button type="button" className="btn btn-ghost btn-block" onClick={() => void switchAccount()}>
        {t('invite.notYou')}
      </button>
    </div>
  )
}

function SignupOrLogin({ code, p }: { code: string; p: InvitePreview }) {
  const { t } = useI18n()
  const qc = useQueryClient()
  const toast = useToast()
  const navigate = useNavigate()
  const [username, setUsername] = useState('')
  const [displayName, setDisplayName] = useState('')
  const [email, setEmail] = useState('')
  const [password, setPassword] = useState('')
  const [confirm, setConfirm] = useState('')
  const [touched, setTouched] = useState(false)
  const mismatch = touched && confirm !== password ? t('invite.mismatch') : undefined
  const short = touched && password.length > 0 && password.length < 8 ? t('invite.shortPassword') : undefined

  const signup = useMutation({
    mutationFn: async () => {
      const res = await invites.signup({
        code,
        username: username.trim(),
        password,
        ...(displayName.trim() ? { display_name: displayName.trim() } : {}),
        ...(email.trim() ? { email: email.trim() } : {}),
      })
      await auth.login({ username: username.trim(), password })
      await qc.fetchQuery({ queryKey: qk.me, queryFn: auth.me, staleTime: 0 })
      return res
    },
    onSuccess: (res) => {
      toast(t('invite.welcome', { team: res.team.name }))
      navigate(`/teams/${res.team.id}`, { replace: true })
    },
  })
  function submit(e: FormEvent) {
    e.preventDefault()
    setTouched(true)
    if (!username.trim() || password.length < 8 || confirm !== password) return
    signup.mutate()
  }
  const next = encodeURIComponent(`/invite/${code}`)
  const fields = ['username', 'password', 'display_name', 'email']
  return (
    <>
      <p className="muted">{t('invite.signupIntro', { team: p.team_name })}</p>
      <form onSubmit={submit} noValidate>
        <Field label={t('login.username')} error={fieldError(t, signup.error, 'username') ?? (touched && !username.trim() ? t('invite.usernameRequired') : undefined)}>
          {({ id, describedBy, invalid }) => (
            <input
              id={id}
              autoComplete="username"
              autoCapitalize="none"
              spellCheck={false}
              value={username}
              onChange={(e) => setUsername(e.target.value)}
              aria-invalid={invalid || undefined}
              aria-describedby={describedBy}
              autoFocus
            />
          )}
        </Field>
        <Field label={t('users.displayName')} optional error={fieldError(t, signup.error, 'display_name')}>
          {({ id, describedBy, invalid }) => <input id={id} autoComplete="name" value={displayName} onChange={(e) => setDisplayName(e.target.value)} aria-invalid={invalid || undefined} aria-describedby={describedBy} />}
        </Field>
        <Field label={t('users.email')} optional error={fieldError(t, signup.error, 'email')}>
          {({ id, describedBy, invalid }) => <input id={id} type="email" autoComplete="email" value={email} onChange={(e) => setEmail(e.target.value)} aria-invalid={invalid || undefined} aria-describedby={describedBy} />}
        </Field>
        <Field label={t('login.password')} help={t('invite.passwordHelp')} error={fieldError(t, signup.error, 'password') ?? short}>
          {({ id, describedBy, invalid }) => (
            <input id={id} type="password" autoComplete="new-password" value={password} onChange={(e) => setPassword(e.target.value)} aria-invalid={invalid || undefined} aria-describedby={describedBy} />
          )}
        </Field>
        <Field label={t('invite.confirmPassword')} error={mismatch}>
          {({ id, describedBy, invalid }) => (
            <input id={id} type="password" autoComplete="new-password" value={confirm} onChange={(e) => setConfirm(e.target.value)} aria-invalid={invalid || undefined} aria-describedby={describedBy} />
          )}
        </Field>
        {signup.isError && !isFieldError(signup.error, fields) ? (
          <p className="field-error" role="alert">
            {errorMessage(t, signup.error)}
          </p>
        ) : null}
        <button type="submit" className="btn btn-primary btn-block" disabled={signup.isPending}>
          {signup.isPending ? t('common.creating') : t('invite.signup')}
        </button>
      </form>
      <p className="small center">
        {t('invite.haveAccount')} <Link to={`/login?next=${next}`}>{t('invite.signInToAccept')}</Link>
      </p>
    </>
  )
}
