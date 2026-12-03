import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useId, useState, type FormEvent } from 'react'
import { Link, useNavigate, useParams } from 'react-router'
import { isApiError } from '../api/client'
import { teams as api } from '../api/endpoints'
import { qk, useDemo, useMe, useProjects, useTeam } from '../api/queries'
import { ROLES, type CreatedInvite, type Role, type Team, type TeamInvite, type TeamMember } from '../api/types'
import { ConfirmDialog, Modal } from '../components/Dialog'
import { useToast } from '../components/Toast'
import { Badge, CopyButton, Empty, ErrorState, Field, Loading, PageHeader, Section, Time } from '../components/ui'
import { useI18n } from '../i18n'
import { labelInviteState, labelPerm, labelRole } from '../i18n/labels'
import { errorMessage, fieldError, isFieldError } from '../lib/util'
import { useTitle } from '../lib/useTitle'
import { ROLE_TONE } from './TeamsPage'

export function TeamDetailPage() {
  const { id = '' } = useParams()
  const { t } = useI18n()
  const team = useTeam(id)
  useTitle(team.data?.name ?? t('team.title'))
  if (team.isPending) return <Loading />
  if (team.isError) {
    if (isApiError(team.error) && team.error.isNotFound) {
      return (
        <>
          <PageHeader title={t('team.title')} />
          <Empty title={t('team.notFound')} action={<Link className="btn" to="/teams">{t('team.back')}</Link>} />
        </>
      )
    }
    return <ErrorState error={team.error} onRetry={() => void team.refetch()} />
  }
  return <TeamDetail key={team.data.id} team={team.data} />
}

/** What the caller may do in the team. */
function useTeamRights(team: Team) {
  const me = useMe()
  const isAdmin = Boolean(me.data?.principal.is_admin)
  // Instance admins who are not members manage teams for recovery (docs/api.md).
  const ownerRights = team.role === 'owner' || (team.can_manage && !team.role && isAdmin)
  return { meId: me.data?.principal.user_id, canManage: team.can_manage, ownerRights, isMember: Boolean(team.role) }
}

function TeamDetail({ team }: { team: Team }) {
  const { t } = useI18n()
  const demo = useDemo()
  const demoMode = Boolean(demo.data?.enabled)
  const qc = useQueryClient()
  const toast = useToast()
  const navigate = useNavigate()
  const rights = useTeamRights(team)
  const archived = Boolean(team.archived_at)
  const [name, setName] = useState(team.name)
  const [description, setDescription] = useState(team.description)
  const [dialog, setDialog] = useState<null | 'archive' | 'delete'>(null)
  const refresh = () => {
    void qc.invalidateQueries({ queryKey: qk.team(team.id) })
    void qc.invalidateQueries({ queryKey: qk.teamsAll })
    void qc.invalidateQueries({ queryKey: qk.projects })
  }
  const save = useMutation({
    mutationFn: () => api.update(team.id, { name: name.trim(), description: description.trim() }),
    onSuccess: () => {
      refresh()
      toast(t('team.saved'))
    },
  })
  const unarchive = useMutation({
    mutationFn: () => api.unarchive(team.id),
    onSuccess: () => {
      refresh()
      toast(t('team.unarchivedToast'))
    },
    onError: (e) => toast(errorMessage(t, e), 'error'),
  })
  const dirty = name.trim() !== team.name || description.trim() !== team.description
  function submit(e: FormEvent) {
    e.preventDefault()
    if (name.trim()) save.mutate()
  }

  return (
    <>
      <p className="crumb">
        <Link to="/teams">← {t('team.back')}</Link>
      </p>
      <PageHeader title={team.name}>
        <div className="badges">
          {team.role ? <Badge tone={ROLE_TONE[team.role] ?? 'muted'}>{t('team.youAre', { role: labelRole(t, team.role) })}</Badge> : <Badge tone="muted">{t('team.notMember')}</Badge>}
          {archived ? <Badge tone="muted">{t('projects.archived')}</Badge> : null}
          <span className="muted small">{team.member_count === 1 ? t('team.memberCountOne') : t('team.memberCount', { n: team.member_count })}</span>
        </div>
      </PageHeader>
      {archived ? (
        <p className="alert alert-info" role="note">
          {t('team.archivedBanner')}
        </p>
      ) : null}
      {!rights.isMember && rights.canManage ? (
        <p className="alert alert-info" role="note">
          {t('team.adminRecovery')}
        </p>
      ) : null}

      <div className="stack-lg">
        {rights.canManage ? (
          <Section title={t('project.details')}>
            <form onSubmit={submit} noValidate>
              <div className="row-2">
                <Field label={t('common.name')} error={fieldError(t, save.error, 'name')}>
                  {({ id, describedBy, invalid }) => (
                    <input id={id} value={name} onChange={(e) => setName(e.target.value)} required maxLength={100} aria-invalid={invalid || undefined} aria-describedby={describedBy} />
                  )}
                </Field>
                <Field label={t('common.description')} optional>
                  {({ id }) => <input id={id} value={description} onChange={(e) => setDescription(e.target.value)} />}
                </Field>
              </div>
              <div className="form-actions">
                {save.isError && !isFieldError(save.error, ['name']) ? <span className="field-error">{errorMessage(t, save.error)}</span> : null}
                <button type="submit" className="btn btn-primary" disabled={!dirty || !name.trim() || save.isPending}>
                  {save.isPending ? t('common.saving') : t('common.save')}
                </button>
              </div>
            </form>
          </Section>
        ) : team.description ? (
          <p>{team.description}</p>
        ) : null}

        <MembersSection team={team} rights={rights} />
        {rights.canManage && !demo.isPending && !demoMode ? <InvitesSection team={team} ownerRights={rights.ownerRights} /> : null}
        <TeamProjects team={team} />

        {rights.ownerRights ? (
          <Section title={t('project.lifecycle')}>
            {archived ? (
              <button type="button" className="btn" onClick={() => unarchive.mutate()} disabled={unarchive.isPending}>
                {t('team.unarchive')}
              </button>
            ) : (
              <div className="stack">
                <p className="muted small">{t('team.archiveBody')}</p>
                <div className="btn-row">
                  <button type="button" className="btn btn-danger-outline" onClick={() => setDialog('archive')}>
                    {t('team.archive')}
                  </button>
                  <button type="button" className="btn btn-danger-outline" onClick={() => setDialog('delete')}>
                    {t('team.delete')}
                  </button>
                </div>
              </div>
            )}
          </Section>
        ) : null}
      </div>

      <ConfirmDialog
        open={dialog === 'archive'}
        onOpenChange={(o) => setDialog(o ? 'archive' : null)}
        title={t('team.archiveTitle', { name: team.name })}
        body={t('team.archiveBody')}
        confirmLabel={t('team.archive')}
        danger
        onConfirm={async () => {
          await api.archive(team.id)
          refresh()
          toast(t('team.archivedToast'))
        }}
      />
      <ConfirmDialog
        open={dialog === 'delete'}
        onOpenChange={(o) => setDialog(o ? 'delete' : null)}
        title={t('team.deleteTitle', { name: team.name })}
        body={t('team.deleteBody')}
        confirmLabel={t('team.delete')}
        danger
        onConfirm={async () => {
          await api.remove(team.id)
          qc.removeQueries({ queryKey: qk.team(team.id) })
          void qc.invalidateQueries({ queryKey: qk.teamsAll })
          toast(t('team.deletedToast'))
          navigate('/teams', { replace: true })
        }}
      />
    </>
  )
}

type Rights = ReturnType<typeof useTeamRights>

function MembersSection({ team, rights }: { team: Team; rights: Rights }) {
  const { t } = useI18n()
  const qc = useQueryClient()
  const toast = useToast()
  const navigate = useNavigate()
  const members = useQuery({ queryKey: qk.members(team.id), queryFn: () => api.members(team.id) })
  const [removing, setRemoving] = useState<TeamMember | null>(null)
  const [user, setUser] = useState('')
  const [role, setRole] = useState<Role>('member')
  const userId = useId()
  const roleId = useId()
  const list = members.data ?? []
  const owners = list.filter((m) => m.role === 'owner').length
  const assignable = ROLES.filter((r) => r !== 'owner' || rights.ownerRights)

  const refresh = () => {
    void qc.invalidateQueries({ queryKey: qk.members(team.id) })
    void qc.invalidateQueries({ queryKey: qk.team(team.id) })
    void qc.invalidateQueries({ queryKey: qk.teamsAll })
  }
  const setMemberRole = useMutation({
    mutationFn: ({ m, role }: { m: TeamMember; role: Role }) => api.setRole(team.id, m.user_id, role),
    onSuccess: (m) => {
      refresh()
      if (m.user_id === rights.meId) void qc.invalidateQueries({ queryKey: qk.projects })
      toast(t('member.roleChanged', { name: m.display_name || m.username, role: t(`role.${m.role}`) }))
    },
    onError: (e) => toast(errorMessage(t, e), 'error'),
  })
  const add = useMutation({
    mutationFn: () => api.addMember(team.id, user.trim(), role),
    onSuccess: (m) => {
      refresh()
      setUser('')
      toast(t('member.added', { name: m.display_name || m.username }))
    },
  })

  return (
    <Section title={t('team.members')} description={t('team.membersHelp')}>
      {members.isPending ? (
        <Loading />
      ) : members.isError ? (
        <ErrorState error={members.error} onRetry={() => void members.refetch()} />
      ) : (
        <div className="table-wrap">
          <table className="table">
            <caption className="sr-only">{t('team.members')}</caption>
            <thead>
              <tr>
                <th scope="col">{t('member.user')}</th>
                <th scope="col">{t('member.role')}</th>
                <th scope="col">{t('member.since')}</th>
                <th scope="col">
                  <span className="sr-only">{t('common.actions')}</span>
                </th>
              </tr>
            </thead>
            <tbody>
              {list.map((m) => {
                const self = m.user_id === rights.meId
                const lastOwner = m.role === 'owner' && owners <= 1
                const canTouch = rights.canManage && (m.role !== 'owner' || rights.ownerRights)
                const label = m.display_name || m.username
                return (
                  <tr key={m.user_id} className={m.disabled ? 'is-dim' : undefined}>
                    <th scope="row" className="cell-name">
                      <div className="name-cell">
                        <span>{label}</span>
                        {m.display_name && m.display_name !== m.username ? <span className="muted small mono">{m.username}</span> : null}
                        {self ? <Badge tone="muted">{t('actor.you')}</Badge> : null}
                        {m.disabled ? <Badge tone="muted">{t('users.disabled')}</Badge> : null}
                      </div>
                    </th>
                    <td>
                      {canTouch && !lastOwner ? (
                        <select
                          aria-label={t('member.roleOf', { name: label })}
                          value={m.role}
                          onChange={(e) => setMemberRole.mutate({ m, role: e.target.value as Role })}
                          disabled={setMemberRole.isPending}
                          className="select-sm"
                        >
                          {assignable.map((r) => (
                            <option key={r} value={r}>
                              {t(`role.${r}`)}
                            </option>
                          ))}
                        </select>
                      ) : (
                        <Badge tone={ROLE_TONE[m.role] ?? 'muted'}>{labelRole(t, m.role)}</Badge>
                      )}
                      {lastOwner ? <p className="help">{t('member.lastOwner')}</p> : null}
                    </td>
                    <td className="nowrap">
                      <Time iso={m.created_at} />
                    </td>
                    <td className="num">
                      {self ? (
                        <button
                          type="button"
                          className="btn btn-sm btn-danger-outline"
                          onClick={() => setRemoving(m)}
                          disabled={lastOwner}
                          title={lastOwner ? t('member.lastOwnerLeave') : undefined}
                        >
                          {t('member.leave')}
                        </button>
                      ) : canTouch && !lastOwner ? (
                        <button type="button" className="btn btn-sm btn-ghost" onClick={() => setRemoving(m)} aria-label={t('member.removeLabel', { name: label })}>
                          {t('member.remove')}
                        </button>
                      ) : null}
                    </td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        </div>
      )}
      {rights.canManage ? (
        <form
          className="binding-form member-form"
          onSubmit={(e) => {
            e.preventDefault()
            if (user.trim()) add.mutate()
          }}
          noValidate
        >
          <div className="field grow">
            <label htmlFor={userId}>{t('member.addUser')}</label>
            <input
              id={userId}
              value={user}
              onChange={(e) => setUser(e.target.value)}
              placeholder={t('member.addPlaceholder')}
              autoCapitalize="none"
              spellCheck={false}
              aria-invalid={fieldError(t, add.error, 'user') ? true : undefined}
              aria-describedby={add.isError ? `${userId}-err` : undefined}
            />
          </div>
          <div className="field">
            <label htmlFor={roleId}>{t('member.role')}</label>
            <select id={roleId} value={role} onChange={(e) => setRole(e.target.value as Role)}>
              {assignable.map((r) => (
                <option key={r} value={r}>
                  {t(`role.${r}`)}
                </option>
              ))}
            </select>
          </div>
          <button type="submit" className="btn" disabled={add.isPending || !user.trim()}>
            {t('member.add')}
          </button>
          {add.isError ? (
            <p className="field-error" role="alert" id={`${userId}-err`}>
              {errorMessage(t, add.error)}
            </p>
          ) : null}
        </form>
      ) : null}
      {rights.canManage ? <p className="help">{t('member.rolesHelp')}</p> : null}

      <ConfirmDialog
        open={removing !== null}
        onOpenChange={(o) => !o && setRemoving(null)}
        title={removing?.user_id === rights.meId ? t('member.leaveTitle', { team: team.name }) : t('member.removeTitle', { name: removing?.display_name || removing?.username || '' })}
        body={removing?.user_id === rights.meId ? t('member.leaveBody') : t('member.removeBody')}
        confirmLabel={removing?.user_id === rights.meId ? t('member.leave') : t('member.remove')}
        danger
        onConfirm={async () => {
          const m = removing!
          await api.removeMember(team.id, m.user_id)
          if (m.user_id === rights.meId) {
            qc.removeQueries({ queryKey: qk.team(team.id) })
            void qc.invalidateQueries({ queryKey: qk.teamsAll })
            void qc.invalidateQueries({ queryKey: qk.projects })
            toast(t('member.left', { team: team.name }))
            navigate('/teams', { replace: true })
            return
          }
          refresh()
          toast(t('member.removed', { name: m.display_name || m.username }))
        }}
      />
    </Section>
  )
}

const EXPIRY_HOURS = [24, 72, 168, 336, 720] as const

function InvitesSection({ team, ownerRights }: { team: Team; ownerRights: boolean }) {
  const { t, formatDate } = useI18n()
  const qc = useQueryClient()
  const toast = useToast()
  const invites = useQuery({ queryKey: qk.invites(team.id), queryFn: () => api.invites(team.id) })
  const [creating, setCreating] = useState(false)
  const [role, setRole] = useState<Role>('member')
  const [hours, setHours] = useState<number>(168)
  const [note, setNote] = useState('')
  const [created, setCreated] = useState<CreatedInvite | null>(null)
  const [revoking, setRevoking] = useState<TeamInvite | null>(null)
  const roles = ROLES.filter((r) => r !== 'owner' || ownerRights)
  const create = useMutation({
    mutationFn: () => api.createInvite(team.id, { role, expires_in_hours: hours, ...(note.trim() ? { note: note.trim() } : {}) }),
    onSuccess: (inv) => {
      void qc.invalidateQueries({ queryKey: qk.invites(team.id) })
      setCreating(false)
      setNote('')
      setCreated(inv)
    },
  })
  const list = invites.data ?? []
  const stateTone: Record<string, string> = { pending: 'ochre', accepted: 'green', revoked: 'muted', expired: 'muted' }

  return (
    <Section
      title={t('invites.title')}
      description={t('invites.help')}
      actions={
        <button
          type="button"
          className="btn"
          onClick={() => {
            create.reset()
            setCreating(true)
          }}
          disabled={Boolean(team.archived_at)}
        >
          {t('invites.new')}
        </button>
      }
    >
      {invites.isPending ? (
        <Loading />
      ) : invites.isError ? (
        <ErrorState error={invites.error} onRetry={() => void invites.refetch()} />
      ) : list.length === 0 ? (
        <p className="muted">{t('invites.empty')}</p>
      ) : (
        <div className="table-wrap">
          <table className="table">
            <caption className="sr-only">{t('invites.title')}</caption>
            <thead>
              <tr>
                <th scope="col">{t('invites.col.code')}</th>
                <th scope="col">{t('member.role')}</th>
                <th scope="col">{t('invites.col.note')}</th>
                <th scope="col">{t('common.status')}</th>
                <th scope="col">{t('invites.col.expires')}</th>
                <th scope="col">
                  <span className="sr-only">{t('common.actions')}</span>
                </th>
              </tr>
            </thead>
            <tbody>
              {list.map((inv) => (
                <tr key={inv.id} className={inv.state === 'pending' ? undefined : 'is-dim'}>
                  <td className="mono">{inv.prefix}…</td>
                  <td>
                    <Badge tone={ROLE_TONE[inv.role] ?? 'muted'}>{labelRole(t, inv.role)}</Badge>
                  </td>
                  <td className="small">{inv.note || <span className="muted">—</span>}</td>
                  <td>
                    <Badge tone={stateTone[inv.state] ?? 'muted'}>{labelInviteState(t, inv.state)}</Badge>
                  </td>
                  <td className="nowrap">
                    <Time iso={inv.accepted_at ?? inv.revoked_at ?? inv.expires_at} />
                  </td>
                  <td className="num">
                    {inv.state === 'pending' ? (
                      <button type="button" className="btn btn-sm btn-ghost" onClick={() => setRevoking(inv)} aria-label={t('invites.revokeLabel', { prefix: inv.prefix })}>
                        {t('invites.revoke')}
                      </button>
                    ) : null}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      <Modal open={creating} onOpenChange={setCreating} title={t('invites.new')} description={t('invites.newHelp', { team: team.name })}>
        <form
          onSubmit={(e) => {
            e.preventDefault()
            create.mutate()
          }}
          noValidate
        >
          <div className="row-2">
            <Field label={t('member.role')} error={fieldError(t, create.error, 'role')}>
              {({ id, describedBy, invalid }) => (
                <select id={id} value={role} onChange={(e) => setRole(e.target.value as Role)} aria-describedby={describedBy} aria-invalid={invalid || undefined}>
                  {roles.map((r) => (
                    <option key={r} value={r}>
                      {t(`role.${r}`)}
                    </option>
                  ))}
                </select>
              )}
            </Field>
            <Field label={t('invites.expiresIn')} error={fieldError(t, create.error, 'expires_in_hours')}>
              {({ id, describedBy, invalid }) => (
                <select id={id} value={hours} onChange={(e) => setHours(Number(e.target.value))} aria-describedby={describedBy} aria-invalid={invalid || undefined}>
                  {EXPIRY_HOURS.map((h) => (
                    <option key={h} value={h}>
                      {h < 168 ? t('invites.days', { n: h / 24 }) : h === 168 ? t('invites.week') : t('invites.days', { n: h / 24 })}
                    </option>
                  ))}
                </select>
              )}
            </Field>
          </div>
          <p className="help">{t(`role.${role}.help`)}</p>
          <Field label={t('invites.col.note')} optional help={t('invites.noteHelp')}>
            {({ id, describedBy }) => <input id={id} value={note} onChange={(e) => setNote(e.target.value)} maxLength={200} aria-describedby={describedBy} />}
          </Field>
          {create.isError && !isFieldError(create.error, ['role', 'expires_in_hours']) ? <ErrorState error={create.error} /> : null}
          <div className="dialog-actions">
            <button type="button" className="btn" onClick={() => setCreating(false)}>
              {t('common.cancel')}
            </button>
            <button type="submit" className="btn btn-primary" disabled={create.isPending}>
              {create.isPending ? t('common.creating') : t('invites.create')}
            </button>
          </div>
        </form>
      </Modal>

      <Modal open={created !== null} onOpenChange={(o) => !o && setCreated(null)} title={t('invites.createdTitle')} locked>
        {created ? (
          <>
            <p className="alert alert-warn" role="alert">
              {t('invites.once')}
            </p>
            <div className="field">
              <label htmlFor="invite-url">{t('invites.link')}</label>
              <div className="input-row">
                <input id="invite-url" className="mono" readOnly value={created.url} onFocus={(e) => e.currentTarget.select()} spellCheck={false} />
                <CopyButton text={created.url} label={t('invites.copyLink')} />
              </div>
            </div>
            <div className="field">
              <label htmlFor="invite-code">{t('invites.code')}</label>
              <div className="input-row">
                <input id="invite-code" className="mono" readOnly value={created.code} onFocus={(e) => e.currentTarget.select()} spellCheck={false} />
                <CopyButton text={created.code} label={t('invites.copyCode')} />
              </div>
              <p className="help">{t('invites.summary', { role: labelRole(t, created.role), when: formatDate(created.expires_at) })}</p>
            </div>
            <div className="dialog-actions">
              <button type="button" className="btn btn-primary" onClick={() => setCreated(null)}>
                {t('invites.done')}
              </button>
            </div>
          </>
        ) : null}
      </Modal>

      <ConfirmDialog
        open={revoking !== null}
        onOpenChange={(o) => !o && setRevoking(null)}
        title={t('invites.revokeTitle', { prefix: revoking?.prefix ?? '' })}
        body={t('invites.revokeBody')}
        confirmLabel={t('invites.revoke')}
        danger
        onConfirm={async () => {
          await api.revokeInvite(team.id, revoking!.id)
          void qc.invalidateQueries({ queryKey: qk.invites(team.id) })
          toast(t('invites.revoked'))
        }}
      />
    </Section>
  )
}

function TeamProjects({ team }: { team: Team }) {
  const { t } = useI18n()
  const projects = useProjects()
  const list = (projects.data ?? []).filter((p) => p.team_id === team.id)
  const canCreate = (team.role === 'owner' || team.role === 'admin') && !team.archived_at
  return (
    <Section
      title={t('team.projects')}
      description={t('team.projectsHelp')}
      actions={
        canCreate ? (
          <Link className="btn" to={`/projects?new=1&team=${encodeURIComponent(team.id)}`}>
            {t('team.newProject')}
          </Link>
        ) : null
      }
    >
      {projects.isPending ? (
        <Loading />
      ) : list.length === 0 ? (
        <p className="muted">{team.role ? t('team.noProjects') : t('team.projectsMembersOnly')}</p>
      ) : (
        <ul className="bindings">
          {list.map((p) => (
            <li key={p.id}>
              <Link to={`/projects/${p.id}`} className="grow">
                {p.name}
              </Link>
              {p.archived_at ? <Badge tone="muted">{t('projects.archived')}</Badge> : null}
              <span className="small muted">{p.perms.map((x) => labelPerm(t, x)).join(' · ') || '—'}</span>
            </li>
          ))}
        </ul>
      )}
    </Section>
  )
}
