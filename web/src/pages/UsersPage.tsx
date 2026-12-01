import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState, type FormEvent } from 'react'
import { useNavigate } from 'react-router'
import { setCsrfToken } from '../api/client'
import { twoFactor, users as api } from '../api/endpoints'
import { qk, useDemo, useMe, useUsers } from '../api/queries'
import type { User, WebSession } from '../api/types'
import { ConfirmDialog, Modal } from '../components/Dialog'
import { useToast } from '../components/Toast'
import { Badge, Empty, ErrorState, Field, Loading, PageHeader, Time } from '../components/ui'
import { WebSessionsTable } from '../components/WebSessionsTable'
import { useI18n } from '../i18n'
import { errorMessage, fieldError, isFieldError } from '../lib/util'
import { useTitle } from '../lib/useTitle'

function NewUserDialog({ open, onOpenChange }: { open: boolean; onOpenChange: (o: boolean) => void }) {
  const { t } = useI18n()
  const qc = useQueryClient()
  const toast = useToast()
  const [username, setUsername] = useState('')
  const [displayName, setDisplayName] = useState('')
  const [email, setEmail] = useState('')
  const [password, setPassword] = useState('')
  const [isAdmin, setIsAdmin] = useState(false)
  const reset = () => {
    setUsername('')
    setDisplayName('')
    setEmail('')
    setPassword('')
    setIsAdmin(false)
  }
  const create = useMutation({
    mutationFn: () =>
      api.create({
        username: username.trim(),
        ...(displayName.trim() ? { display_name: displayName.trim() } : {}),
        ...(email.trim() ? { email: email.trim() } : {}),
        ...(password ? { password } : {}),
        ...(isAdmin ? { is_admin: true } : {}),
      }),
    onSuccess: (u) => {
      void qc.invalidateQueries({ queryKey: qk.users })
      toast(t('users.created', { name: u.username }))
      reset()
      onOpenChange(false)
    },
  })
  function submit(e: FormEvent) {
    e.preventDefault()
    if (username.trim()) create.mutate()
  }
  const fields = ['username', 'display_name', 'email', 'password']
  return (
    <Modal open={open} onOpenChange={onOpenChange} title={t('users.new')}>
      <form onSubmit={submit} noValidate>
        <Field label={t('login.username')} error={fieldError(t, create.error, 'username')}>
          {({ id, describedBy, invalid }) => (
            <input id={id} value={username} onChange={(e) => setUsername(e.target.value)} autoCapitalize="none" spellCheck={false} required autoFocus aria-invalid={invalid || undefined} aria-describedby={describedBy} />
          )}
        </Field>
        <div className="row-2">
          <Field label={t('users.displayName')} optional error={fieldError(t, create.error, 'display_name')}>
            {({ id, describedBy, invalid }) => <input id={id} value={displayName} onChange={(e) => setDisplayName(e.target.value)} aria-invalid={invalid || undefined} aria-describedby={describedBy} />}
          </Field>
          <Field label={t('users.email')} optional error={fieldError(t, create.error, 'email')}>
            {({ id, describedBy, invalid }) => <input id={id} type="email" value={email} onChange={(e) => setEmail(e.target.value)} aria-invalid={invalid || undefined} aria-describedby={describedBy} />}
          </Field>
        </div>
        <Field label={t('login.password')} optional help={t('users.passwordHelp')} error={fieldError(t, create.error, 'password')}>
          {({ id, describedBy, invalid }) => (
            <input id={id} type="password" autoComplete="new-password" value={password} onChange={(e) => setPassword(e.target.value)} aria-invalid={invalid || undefined} aria-describedby={describedBy} />
          )}
        </Field>
        <label className="check">
          <input type="checkbox" checked={isAdmin} onChange={(e) => setIsAdmin(e.target.checked)} />
          {t('users.makeAdmin')}
        </label>
        {create.isError && !isFieldError(create.error, fields) ? <ErrorState error={create.error} /> : null}
        <div className="dialog-actions">
          <button type="button" className="btn" onClick={() => onOpenChange(false)}>
            {t('common.cancel')}
          </button>
          <button type="submit" className="btn btn-primary" disabled={!username.trim() || create.isPending}>
            {create.isPending ? t('common.creating') : t('common.create')}
          </button>
        </div>
      </form>
    </Modal>
  )
}

function UserSessionsDialog({ user, isSelf, onClose }: { user: User; isSelf: boolean; onClose: () => void }) {
  const { t } = useI18n()
  const qc = useQueryClient()
  const toast = useToast()
  const navigate = useNavigate()
  const list = useQuery({ queryKey: qk.userSessions(user.id), queryFn: () => api.listSessions(user.id) })
  const [revoking, setRevoking] = useState<WebSession | null>(null)
  const [confirmAll, setConfirmAll] = useState(false)
  const items = list.data ?? []
  const revocableAllCount = isSelf ? items.filter((s) => !s.current).length : items.length

  return (
    <>
      <Modal
        open
        onOpenChange={(o) => !o && onClose()}
        title={t('users.sessionsTitle', { name: user.username })}
        description={t('users.sessionsDesc')}
        wide
      >
        {list.isPending ? (
          <Loading />
        ) : list.isError ? (
          <ErrorState error={list.error} onRetry={() => void list.refetch()} />
        ) : (
          <WebSessionsTable sessions={items} onRevoke={setRevoking} caption={t('users.sessionsTitle', { name: user.username })} />
        )}
        <div className="dialog-actions">
          {revocableAllCount > 0 ? (
            <button type="button" className="btn btn-danger-outline" onClick={() => setConfirmAll(true)}>
              {isSelf ? t('webSessions.revokeOthers') : t('users.sessionsRevokeAll')}
            </button>
          ) : null}
          <button type="button" className="btn" onClick={onClose}>
            {t('common.close')}
          </button>
        </div>
      </Modal>

      <ConfirmDialog
        open={revoking !== null}
        onOpenChange={(o) => !o && setRevoking(null)}
        title={revoking?.current ? t('webSessions.revokeCurrentTitle') : t('webSessions.revokeTitle')}
        body={revoking?.current ? t('webSessions.revokeCurrentBody') : t('webSessions.revokeBody')}
        confirmLabel={revoking?.current ? t('webSessions.signOutCurrent') : t('webSessions.revoke')}
        danger
        onConfirm={async () => {
          const target = revoking!
          await api.revokeSession(user.id, target.id)
          if (target.current) {
            setCsrfToken(null)
            qc.setQueryData(qk.me, null)
            navigate('/login', { replace: true })
            return
          }
          void qc.invalidateQueries({ queryKey: qk.userSessions(user.id) })
          if (isSelf) void qc.invalidateQueries({ queryKey: qk.webSessions })
          toast(t('webSessions.revoked'))
        }}
      />

      <ConfirmDialog
        open={confirmAll}
        onOpenChange={setConfirmAll}
        title={isSelf ? t('webSessions.revokeOthersTitle') : t('users.sessionsRevokeAllTitle', { name: user.username })}
        body={isSelf ? t('webSessions.revokeOthersBody') : t('users.sessionsRevokeAllBody', { name: user.username })}
        confirmLabel={isSelf ? t('webSessions.revokeOthers') : t('users.sessionsRevokeAll')}
        danger
        onConfirm={async () => {
          const res = await api.revokeAllSessions(user.id)
          void qc.invalidateQueries({ queryKey: qk.userSessions(user.id) })
          if (isSelf) void qc.invalidateQueries({ queryKey: qk.webSessions })
          toast(
            res.revoked === 0
              ? t('webSessions.revokedNone')
              : res.revoked === 1
                ? isSelf
                  ? t('webSessions.revokedOthersOne')
                  : t('users.sessionsRevokedOne')
                : isSelf
                  ? t('webSessions.revokedOthers', { n: res.revoked })
                  : t('users.sessionsRevokedAll', { n: res.revoked }),
          )
        }}
      />
    </>
  )
}

export function UsersPage() {
  const { t } = useI18n()
  useTitle(t('nav.users'))
  const demo = useDemo()
  const allowRestricted = !demo.isPending && !demo.data?.enabled
  const me = useMe()
  const isAdmin = Boolean(me.data?.principal.is_admin)
  const list = useUsers(isAdmin)
  const qc = useQueryClient()
  const toast = useToast()
  const [creating, setCreating] = useState(false)
  const [pending, setPending] = useState<{ user: User; action: 'disable' | 'admin' | 'unadmin' } | null>(null)
  const [resetting, setResetting] = useState<User | null>(null)
  const [resetting2fa, setResetting2fa] = useState<User | null>(null)
  const [sessionsOf, setSessionsOf] = useState<User | null>(null)
  const [newPassword, setNewPassword] = useState('')
  const meId = me.data?.principal.user_id

  const enable = useMutation({
    mutationFn: (u: User) => api.update(u.id, { disabled: false }),
    onSuccess: (u) => {
      void qc.invalidateQueries({ queryKey: qk.users })
      toast(t('users.enabledToast', { name: u.username }))
    },
    onError: (e) => toast(errorMessage(t, e), 'error'),
  })

  if (!isAdmin) {
    return (
      <>
        <PageHeader title={t('nav.users')} />
        <p className="alert alert-info">{t('users.adminOnly')}</p>
      </>
    )
  }
  const rows = list.data ?? []
  const newButton = allowRestricted ? (
    <button type="button" className="btn btn-primary" onClick={() => setCreating(true)}>
      {t('users.new')}
    </button>
  ) : undefined

  return (
    <>
      <PageHeader title={t('nav.users')} actions={newButton}>
        <p className="muted">{t('users.intro')}</p>
      </PageHeader>
      {list.isPending ? (
        <Loading />
      ) : list.isError ? (
        <ErrorState error={list.error} onRetry={() => void list.refetch()} />
      ) : rows.length === 0 ? (
        <Empty title={t('users.empty')} action={newButton} />
      ) : (
        <div className="table-wrap">
          <table className="table">
            <caption className="sr-only">{t('nav.users')}</caption>
            <thead>
              <tr>
                <th scope="col">{t('login.username')}</th>
                <th scope="col">{t('users.displayName')}</th>
                <th scope="col">{t('users.email')}</th>
                <th scope="col">{t('users.role')}</th>
                <th scope="col">{t('common.status')}</th>
                <th scope="col">{t('common.created')}</th>
                <th scope="col">
                  <span className="sr-only">{t('common.actions')}</span>
                </th>
              </tr>
            </thead>
            <tbody>
              {rows.map((u) => {
                const self = u.id === meId
                return (
                  <tr key={u.id} className={u.disabled_at ? 'is-dim' : undefined}>
                    <th scope="row" className="mono">
                      {u.username} {self ? <Badge tone="muted">{t('actor.you')}</Badge> : null}
                    </th>
                    <td>{u.display_name}</td>
                    <td className="small">{u.email || <span className="muted">—</span>}</td>
                    <td>{u.is_admin ? <Badge tone="red">{t('users.admin')}</Badge> : <span className="muted small">{t('users.user')}</span>}</td>
                    <td>
                      {u.disabled_at ? <Badge tone="muted">{t('users.disabled')}</Badge> : <Badge tone="green">{t('agents.active')}</Badge>}
                      {u.totp_enabled ? (
                        <>
                          {' '}
                          <Badge tone="indigo">{t('users.mfaBadge')}</Badge>
                        </>
                      ) : null}
                      {!u.has_password ? <div className="muted small">{t('users.noPassword')}</div> : null}
                      {u.must_change_password ? <div className="muted small">{t('users.mustChange')}</div> : null}
                    </td>
                    <td className="nowrap">
                      <Time iso={u.created_at} />
                    </td>
                    <td>
                      <div className="btn-row nowrap">
                        <button type="button" className="btn btn-sm" onClick={() => setSessionsOf(u)} aria-label={t('users.sessionsLabel', { name: u.username })}>
                          {t('users.sessions')}
                        </button>
                        {allowRestricted ? (
                          <button type="button" className="btn btn-sm" onClick={() => setPending({ user: u, action: u.is_admin ? 'unadmin' : 'admin' })} disabled={self} title={self ? t('users.selfHint') : undefined} aria-label={u.is_admin ? t('users.unadminLabel', { name: u.username }) : t('users.adminLabel', { name: u.username })}>
                            {u.is_admin ? t('users.removeAdmin') : t('users.grantAdmin')}
                          </button>
                        ) : null}
                        {allowRestricted ? (
                          <button
                            type="button"
                            className="btn btn-sm"
                            onClick={() => {
                              setNewPassword('')
                              setResetting(u)
                            }}
                            aria-label={t('users.resetLabel', { name: u.username })}
                          >
                            {t('users.resetPassword')}
                          </button>
                        ) : null}
                        {allowRestricted && u.totp_enabled && !self ? (
                          <button type="button" className="btn btn-sm" onClick={() => setResetting2fa(u)} aria-label={t('users.reset2faLabel', { name: u.username })}>
                            {t('users.reset2fa')}
                          </button>
                        ) : null}
                        {!allowRestricted ? null : u.disabled_at ? (
                          <button type="button" className="btn btn-sm" onClick={() => enable.mutate(u)} disabled={enable.isPending} aria-label={t('users.enableLabel', { name: u.username })}>
                            {t('agent.enable')}
                          </button>
                        ) : (
                          <button type="button" className="btn btn-sm btn-danger-outline" onClick={() => setPending({ user: u, action: 'disable' })} disabled={self} title={self ? t('users.selfHint') : undefined} aria-label={t('users.disableLabel', { name: u.username })}>
                            {t('agent.disable')}
                          </button>
                        )}
                      </div>
                    </td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        </div>
      )}
      <p className="help">{t('users.lastAdminHelp')}</p>

      <NewUserDialog open={creating} onOpenChange={setCreating} />
      {sessionsOf ? <UserSessionsDialog user={sessionsOf} isSelf={sessionsOf.id === meId} onClose={() => setSessionsOf(null)} /> : null}

      <ConfirmDialog
        open={pending !== null}
        onOpenChange={(o) => !o && setPending(null)}
        title={
          pending?.action === 'disable'
            ? t('users.disableTitle', { name: pending.user.username })
            : pending?.action === 'admin'
              ? t('users.adminTitle', { name: pending.user.username })
              : t('users.unadminTitle', { name: pending?.user.username ?? '' })
        }
        body={pending?.action === 'disable' ? t('users.disableBody') : pending?.action === 'admin' ? t('users.adminBody') : t('users.unadminBody')}
        confirmLabel={pending?.action === 'disable' ? t('agent.disable') : pending?.action === 'admin' ? t('users.grantAdmin') : t('users.removeAdmin')}
        danger={pending?.action !== 'admin'}
        onConfirm={async () => {
          const { user, action } = pending!
          await api.update(user.id, action === 'disable' ? { disabled: true } : { is_admin: action === 'admin' })
          void qc.invalidateQueries({ queryKey: qk.users })
          toast(action === 'disable' ? t('users.disabledToast', { name: user.username }) : t('users.saved'))
        }}
      />

      <ConfirmDialog
        open={resetting2fa !== null}
        onOpenChange={(o) => !o && setResetting2fa(null)}
        title={t('users.reset2faTitle', { name: resetting2fa?.username ?? '' })}
        body={t('users.reset2faBody')}
        confirmLabel={t('users.reset2fa')}
        danger
        onConfirm={async () => {
          await twoFactor.reset(resetting2fa!.id)
          void qc.invalidateQueries({ queryKey: qk.users })
          toast(t('users.reset2faDone', { name: resetting2fa!.username }))
        }}
      />

      <ConfirmDialog
        open={resetting !== null}
        onOpenChange={(o) => !o && setResetting(null)}
        title={t('users.resetTitle', { name: resetting?.username ?? '' })}
        body={t('users.resetBody')}
        confirmLabel={t('users.resetPassword')}
        canConfirm={newPassword.length >= 8}
        onConfirm={async () => {
          await api.setPassword(resetting!.id, newPassword)
          setNewPassword('')
          void qc.invalidateQueries({ queryKey: qk.users })
          toast(t('users.passwordSet', { name: resetting!.username }))
        }}
      >
        <Field label={t('users.newPassword')} help={t('invite.passwordHelp')}>
          {({ id, describedBy }) => <input id={id} type="password" autoComplete="new-password" value={newPassword} onChange={(e) => setNewPassword(e.target.value)} aria-describedby={describedBy} />}
        </Field>
      </ConfirmDialog>
    </>
  )
}
