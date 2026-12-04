// Account security: password change, two-factor authentication (TOTP)
// enrolment and management, the administrators' "require 2FA" setting, and
// the page shown while a session has required actions (forced password
// change, forced enrolment).

import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState, type FormEvent } from 'react'
import { useNavigate } from 'react-router'
import { setCsrfToken } from '../api/client'
import { auth, twoFactor } from '../api/endpoints'
import { qk, useDemo, useMe } from '../api/queries'
import type { TwoFactorSetup as Setup, WebSession } from '../api/types'
import { ConfirmDialog, Modal } from '../components/Dialog'
import { Logo, Preferences } from '../components/Layout'
import { QrCode } from '../components/QrCode'
import { useToast } from '../components/Toast'
import { Badge, CopyButton, ErrorState, Field, Loading, Section, Time } from '../components/ui'
import { WebSessionsTable } from '../components/WebSessionsTable'
import { useI18n } from '../i18n'
import { markDemoSignedOut } from '../lib/demoAuth'
import { errorMessage, fieldError } from '../lib/util'

const twoFactorKey = ['auth', '2fa'] as const
const securityKey = ['settings', 'security'] as const

/** Changes the signed-in user's password. */
export function ChangePasswordForm({ onDone }: { onDone?: () => void }) {
  const { t } = useI18n()
  const toast = useToast()
  const qc = useQueryClient()
  const [oldPw, setOldPw] = useState('')
  const [newPw, setNewPw] = useState('')
  const [confirm, setConfirm] = useState('')
  const mismatch = confirm.length > 0 && confirm !== newPw ? t('invite.mismatch') : undefined
  const change = useMutation({
    mutationFn: () => auth.changePassword({ old_password: oldPw, new_password: newPw }),
    onSuccess: async () => {
      setOldPw('')
      setNewPw('')
      setConfirm('')
      toast(t('account.passwordChanged'))
      await qc.invalidateQueries({ queryKey: qk.me })
      void qc.invalidateQueries({ queryKey: qk.webSessions })
      onDone?.()
    },
  })
  function submit(e: FormEvent) {
    e.preventDefault()
    if (!oldPw || newPw.length < 8 || confirm !== newPw) return
    change.mutate()
  }
  const generic = change.error && !fieldError(t, change.error, ['new_password']) ? errorMessage(t, change.error) : null
  return (
    <form onSubmit={submit} noValidate>
      <Field label={t('account.currentPassword')}>
        {({ id }) => <input id={id} type="password" autoComplete="current-password" value={oldPw} onChange={(e) => setOldPw(e.target.value)} />}
      </Field>
      <Field label={t('users.newPassword')} help={t('account.passwordRules')} error={fieldError(t, change.error, ['new_password'])}>
        {({ id, describedBy, invalid }) => (
          <input id={id} type="password" autoComplete="new-password" value={newPw} onChange={(e) => setNewPw(e.target.value)} aria-invalid={invalid || undefined} aria-describedby={describedBy} />
        )}
      </Field>
      <Field label={t('account.confirmPassword')} error={mismatch}>
        {({ id, describedBy, invalid }) => (
          <input id={id} type="password" autoComplete="new-password" value={confirm} onChange={(e) => setConfirm(e.target.value)} aria-invalid={invalid || undefined} aria-describedby={describedBy} />
        )}
      </Field>
      {generic ? (
        <p className="field-error" role="alert">
          {generic}
        </p>
      ) : null}
      <div className="btn-row">
        <button type="submit" className="btn btn-primary" disabled={change.isPending || !oldPw || newPw.length < 8 || confirm !== newPw}>
          {t('account.changePassword')}
        </button>
      </div>
    </form>
  )
}

/** Shows freshly issued recovery codes once. */
function RecoveryCodes({ codes, onDone }: { codes: string[]; onDone: () => void }) {
  const { t } = useI18n()
  const [saved, setSaved] = useState(false)
  return (
    <div className="stack">
      <p className="alert alert-warn">{t('mfa.recoveryHelp')}</p>
      <ul className="recovery-codes mono" aria-label={t('mfa.recoveryCodes')}>
        {codes.map((c) => (
          <li key={c}>{c}</li>
        ))}
      </ul>
      <div className="btn-row">
        <CopyButton text={codes.join('\n')} label={t('mfa.copyCodes')} />
      </div>
      <label className="check">
        <input type="checkbox" checked={saved} onChange={(e) => setSaved(e.target.checked)} />
        <span>{t('mfa.savedCodes')}</span>
      </label>
      <div className="btn-row">
        <button type="button" className="btn btn-primary" disabled={!saved} onClick={onDone}>
          {t('mfa.done')}
        </button>
      </div>
    </div>
  )
}

/** Enrolment: password -> QR code and secret -> first code -> recovery codes. */
export function TwoFactorEnrol({ onDone }: { onDone: () => void }) {
  const { t } = useI18n()
  const qc = useQueryClient()
  const [password, setPassword] = useState('')
  const [setup, setSetup] = useState<Setup | null>(null)
  const [code, setCode] = useState('')
  const [codes, setCodes] = useState<string[] | null>(null)
  const start = useMutation({ mutationFn: () => twoFactor.setup(password), onSuccess: (s) => setSetup(s) })
  const confirm = useMutation({
    mutationFn: () => twoFactor.confirm(code.trim()),
    onSuccess: (c) => {
      setCodes(c)
      void qc.invalidateQueries({ queryKey: twoFactorKey })
    },
  })

  if (codes) {
    return (
      <RecoveryCodes
        codes={codes}
        onDone={() => {
          void qc.invalidateQueries({ queryKey: qk.me })
          onDone()
        }}
      />
    )
  }
  if (!setup) {
    return (
      <form
        onSubmit={(e) => {
          e.preventDefault()
          if (password) start.mutate()
        }}
        noValidate
      >
        <p className="muted">{t('mfa.intro')}</p>
        <Field label={t('account.currentPassword')} error={fieldError(t, start.error, ['password'])}>
          {({ id, describedBy, invalid }) => (
            <input id={id} type="password" autoComplete="current-password" value={password} onChange={(e) => setPassword(e.target.value)} aria-invalid={invalid || undefined} aria-describedby={describedBy} />
          )}
        </Field>
        {start.error && !fieldError(t, start.error, ['password']) ? (
          <p className="field-error" role="alert">
            {errorMessage(t, start.error)}
          </p>
        ) : null}
        <div className="btn-row">
          <button type="submit" className="btn btn-primary" disabled={!password || start.isPending}>
            {t('mfa.continue')}
          </button>
        </div>
      </form>
    )
  }
  return (
    <form
      onSubmit={(e) => {
        e.preventDefault()
        if (code.trim()) confirm.mutate()
      }}
      noValidate
    >
      <p>{t('mfa.scan')}</p>
      <div className="mfa-setup">
        <QrCode text={setup.otpauth_uri} label={t('mfa.qrLabel')} />
        <div className="stack">
          <p className="muted small">{t('mfa.manual')}</p>
          <p className="mono secret-key" data-testid="totp-secret">
            {setup.secret.replace(/(.{4})/g, '$1 ').trim()}
          </p>
          <CopyButton text={setup.secret} label={t('mfa.copySecret')} />
        </div>
      </div>
      <Field label={t('mfa.code')} help={t('mfa.codeHelp')} error={fieldError(t, confirm.error, ['code'])}>
        {({ id, describedBy, invalid }) => (
          <input
            id={id}
            inputMode="numeric"
            autoComplete="one-time-code"
            maxLength={8}
            value={code}
            onChange={(e) => setCode(e.target.value)}
            aria-invalid={invalid || undefined}
            aria-describedby={describedBy}
          />
        )}
      </Field>
      {confirm.error && !fieldError(t, confirm.error, ['code']) ? (
        <p className="field-error" role="alert">
          {errorMessage(t, confirm.error)}
        </p>
      ) : null}
      <div className="btn-row">
        <button type="submit" className="btn btn-primary" disabled={!code.trim() || confirm.isPending}>
          {t('mfa.enable')}
        </button>
      </div>
    </form>
  )
}

/** Password + code dialog for turning 2FA off or replacing recovery codes. */
function VerifyDialog({ mode, onClose }: { mode: 'disable' | 'regenerate' | null; onClose: () => void }) {
  const { t } = useI18n()
  const qc = useQueryClient()
  const toast = useToast()
  const [password, setPassword] = useState('')
  const [code, setCode] = useState('')
  const [codes, setCodes] = useState<string[] | null>(null)
  const run = useMutation({
    mutationFn: async () => {
      if (mode === 'disable') {
        await twoFactor.disable(password, code.trim())
        return null
      }
      return twoFactor.regenerate(password, code.trim())
    },
    onSuccess: (c) => {
      void qc.invalidateQueries({ queryKey: twoFactorKey })
      void qc.invalidateQueries({ queryKey: qk.me })
      if (c) setCodes(c)
      else {
        toast(t('mfa.disabled'))
        close()
      }
    },
  })
  function close() {
    setPassword('')
    setCode('')
    setCodes(null)
    run.reset()
    onClose()
  }
  return (
    <Modal open={mode !== null} onOpenChange={(o) => !o && close()} title={mode === 'disable' ? t('mfa.disableTitle') : t('mfa.regenerateTitle')} locked={codes !== null}>
      {codes ? (
        <RecoveryCodes codes={codes} onDone={close} />
      ) : (
        <form
          onSubmit={(e) => {
            e.preventDefault()
            if (password && code.trim()) run.mutate()
          }}
          noValidate
        >
          <Field label={t('account.currentPassword')} error={fieldError(t, run.error, ['password'])}>
            {({ id }) => <input id={id} type="password" autoComplete="current-password" value={password} onChange={(e) => setPassword(e.target.value)} />}
          </Field>
          <Field label={t('mfa.codeOrRecovery')}>
            {({ id }) => <input id={id} autoComplete="one-time-code" value={code} onChange={(e) => setCode(e.target.value)} />}
          </Field>
          {run.error && !fieldError(t, run.error, ['password']) ? (
            <p className="field-error" role="alert">
              {errorMessage(t, run.error)}
            </p>
          ) : null}
          <div className="btn-row">
            <button type="submit" className={mode === 'disable' ? 'btn btn-danger' : 'btn btn-primary'} disabled={!password || !code.trim() || run.isPending}>
              {mode === 'disable' ? t('mfa.disable') : t('mfa.regenerate')}
            </button>
            <button type="button" className="btn" onClick={close}>
              {t('common.cancel')}
            </button>
          </div>
        </form>
      )}
    </Modal>
  )
}

/** Settings card: the signed-in user's two-factor authentication. */
export function TwoFactorCard() {
  const { t } = useI18n()
  const status = useQuery({ queryKey: twoFactorKey, queryFn: twoFactor.status })
  const [enrolling, setEnrolling] = useState(false)
  const [verify, setVerify] = useState<'disable' | 'regenerate' | null>(null)
  const st = status.data
  return (
    <Section
      title={t('mfa.title')}
      description={t('mfa.description')}
      actions={st ? st.enabled ? <Badge tone="green">{t('mfa.on')}</Badge> : <Badge tone="muted">{t('mfa.off')}</Badge> : null}
    >
      {status.isPending ? (
        <Loading />
      ) : status.isError ? (
        <ErrorState error={status.error} onRetry={() => void status.refetch()} />
      ) : enrolling ? (
        <TwoFactorEnrol onDone={() => setEnrolling(false)} />
      ) : st!.enabled ? (
        <div className="stack">
          <p className="muted small">
            {t('mfa.enabledSince')} <Time iso={st!.enabled_at} /> · {t('mfa.codesLeft', { n: st!.recovery_codes_remaining })}
          </p>
          {st!.recovery_codes_remaining <= 3 ? <p className="alert alert-warn">{t('mfa.fewCodes')}</p> : null}
          <div className="btn-row">
            <button type="button" className="btn" onClick={() => setVerify('regenerate')}>
              {t('mfa.regenerate')}
            </button>
            <button type="button" className="btn btn-danger-outline" onClick={() => setVerify('disable')} disabled={st!.required} title={st!.required ? t('mfa.requiredHint') : undefined}>
              {t('mfa.disable')}
            </button>
          </div>
        </div>
      ) : (
        <div className="btn-row">
          <button type="button" className="btn btn-primary" onClick={() => setEnrolling(true)}>
            {t('mfa.setUp')}
          </button>
        </div>
      )}
      <VerifyDialog mode={verify} onClose={() => setVerify(null)} />
    </Section>
  )
}

/** Settings card: change your password. */
export function PasswordCard() {
  const { t } = useI18n()
  return (
    <Section title={t('account.changePassword')} description={t('account.passwordDescription')}>
      <ChangePasswordForm />
    </Section>
  )
}

/** Settings card: active Web sessions of the signed-in user. */
export function ActiveSessionsCard() {
  const { t } = useI18n()
  const qc = useQueryClient()
  const toast = useToast()
  const navigate = useNavigate()
  const list = useQuery({ queryKey: qk.webSessions, queryFn: auth.listSessions })
  const demo = useDemo()
  // Demo mode: one shared account, so only the caller's own session may be revoked.
  const onlyCurrent = demo.isPending || Boolean(demo.data?.enabled)
  const [revoking, setRevoking] = useState<WebSession | null>(null)
  const [confirmOthers, setConfirmOthers] = useState(false)
  const items = list.data ?? []
  const otherCount = items.filter((s) => !s.current).length

  return (
    <Section
      title={t('webSessions.title')}
      description={onlyCurrent && demo.data?.enabled ? t('demo.sessionsLimited') : t('webSessions.description')}
      actions={
        onlyCurrent ? undefined : (
          <button
            type="button"
            className="btn btn-danger-outline"
            onClick={() => setConfirmOthers(true)}
            disabled={list.isPending || otherCount === 0}
          >
            {t('webSessions.revokeOthers')}
          </button>
        )
      }
    >
      {list.isPending ? (
        <Loading />
      ) : list.isError ? (
        <ErrorState error={list.error} onRetry={() => void list.refetch()} />
      ) : (
        <WebSessionsTable sessions={items} onRevoke={setRevoking} {...(onlyCurrent ? { canRevoke: (s: WebSession) => s.current } : {})} />
      )}

      <ConfirmDialog
        open={revoking !== null}
        onOpenChange={(o) => !o && setRevoking(null)}
        title={revoking?.current ? t('webSessions.revokeCurrentTitle') : t('webSessions.revokeTitle')}
        body={revoking?.current ? t('webSessions.revokeCurrentBody') : t('webSessions.revokeBody')}
        confirmLabel={revoking?.current ? t('webSessions.signOutCurrent') : t('webSessions.revoke')}
        danger
        onConfirm={async () => {
          const target = revoking!
          await auth.revokeSession(target.id)
          if (target.current) {
            markDemoSignedOut()
            setCsrfToken(null)
            qc.setQueryData(qk.me, null)
            navigate('/login', { replace: true })
            return
          }
          void qc.invalidateQueries({ queryKey: qk.webSessions })
          toast(t('webSessions.revoked'))
        }}
      />

      <ConfirmDialog
        open={confirmOthers}
        onOpenChange={setConfirmOthers}
        title={t('webSessions.revokeOthersTitle')}
        body={t('webSessions.revokeOthersBody')}
        confirmLabel={t('webSessions.revokeOthers')}
        danger
        onConfirm={async () => {
          const res = await auth.revokeOtherSessions()
          void qc.invalidateQueries({ queryKey: qk.webSessions })
          toast(
            res.revoked === 0
              ? t('webSessions.revokedNone')
              : res.revoked === 1
                ? t('webSessions.revokedOthersOne')
                : t('webSessions.revokedOthers', { n: res.revoked }),
          )
        }}
      />
    </Section>
  )
}

/** Settings card (administrators): require two-factor authentication. */
export function SecuritySettingsCard() {
  const { t } = useI18n()
  const qc = useQueryClient()
  const toast = useToast()
  const settings = useQuery({ queryKey: securityKey, queryFn: twoFactor.securitySettings })
  const save = useMutation({
    mutationFn: (require_2fa: boolean) => twoFactor.updateSecuritySettings({ require_2fa }),
    onSuccess: (s) => {
      qc.setQueryData(securityKey, s)
      void qc.invalidateQueries({ queryKey: twoFactorKey })
      toast(t('users.saved'))
    },
    onError: (e) => toast(errorMessage(t, e), 'error'),
  })
  return (
    <Section title={t('security.title')} description={t('security.description')}>
      {settings.isPending ? (
        <Loading />
      ) : settings.isError ? (
        <ErrorState error={settings.error} onRetry={() => void settings.refetch()} />
      ) : (
        <label className="check">
          <input type="checkbox" checked={settings.data.require_2fa} disabled={save.isPending} onChange={(e) => save.mutate(e.target.checked)} />
          <span>{t('security.require2fa')}</span>
        </label>
      )}
    </Section>
  )
}

/** Full page shown instead of the app while the session has required actions. */
export function AccountSetupPage() {
  const { t } = useI18n()
  const me = useMe()
  const qc = useQueryClient()
  const navigate = useNavigate()
  const actions = me.data?.required_actions ?? []
  const step = actions[0]
  async function signOut() {
    try {
      await auth.logout()
    } finally {
      qc.setQueryData(qk.me, null)
      navigate('/login', { replace: true })
    }
  }
  return (
    <div className="login-page">
      <main className="login-card login-card-wide" id="main">
        <div className="login-brand">
          <Logo />
          <span>{t('app.name')}</span>
        </div>
        <h1>{step === 'enroll_2fa' ? t('setup.mfaTitle') : t('setup.passwordTitle')}</h1>
        <p className="muted">{step === 'enroll_2fa' ? t('setup.mfaIntro') : t('setup.passwordIntro')}</p>
        {actions.length > 1 ? <p className="muted small">{t('setup.steps', { n: actions.length })}</p> : null}
        {step === 'enroll_2fa' ? <TwoFactorEnrol onDone={() => void qc.invalidateQueries({ queryKey: qk.me })} /> : <ChangePasswordForm />}
        <div className="btn-row">
          <button type="button" className="btn btn-sm btn-ghost" onClick={() => void signOut()}>
            {t('shell.signOut')}
          </button>
        </div>
        <Preferences />
      </main>
    </div>
  )
}

