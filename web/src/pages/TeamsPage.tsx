import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useState, type FormEvent } from 'react'
import { Link, useNavigate, useSearchParams } from 'react-router'
import { teams as api } from '../api/endpoints'
import { qk, useMe, useTeams } from '../api/queries'
import { Modal } from '../components/Dialog'
import { useToast } from '../components/Toast'
import { Badge, Empty, ErrorState, Field, Loading, PageHeader, Time } from '../components/ui'
import { useI18n } from '../i18n'
import { labelRole } from '../i18n/labels'
import { fieldError, isFieldError } from '../lib/util'
import { useTitle } from '../lib/useTitle'

export const ROLE_TONE: Record<string, string> = { owner: 'red', admin: 'indigo', member: 'green', viewer: 'muted' }

function NewTeamDialog({ open, onOpenChange }: { open: boolean; onOpenChange: (o: boolean) => void }) {
  const { t } = useI18n()
  const qc = useQueryClient()
  const toast = useToast()
  const navigate = useNavigate()
  const [name, setName] = useState('')
  const [description, setDescription] = useState('')
  const create = useMutation({
    mutationFn: () => api.create({ name: name.trim(), ...(description.trim() ? { description: description.trim() } : {}) }),
    onSuccess: async (team) => {
      await qc.invalidateQueries({ queryKey: qk.teamsAll })
      toast(t('team.created'))
      setName('')
      setDescription('')
      onOpenChange(false)
      navigate(`/teams/${team.id}`)
    },
  })
  function submit(e: FormEvent) {
    e.preventDefault()
    if (name.trim()) create.mutate()
  }
  const nameErr = fieldError(t, create.error, 'name')
  return (
    <Modal open={open} onOpenChange={onOpenChange} title={t('teams.new')} description={t('teams.newHelp')}>
      <form onSubmit={submit} noValidate>
        <Field label={t('common.name')} error={nameErr}>
          {({ id, describedBy, invalid }) => (
            <input id={id} value={name} onChange={(e) => setName(e.target.value)} required autoFocus maxLength={100} aria-invalid={invalid || undefined} aria-describedby={describedBy} />
          )}
        </Field>
        <Field label={t('common.description')} optional error={fieldError(t, create.error, 'description')}>
          {({ id, describedBy, invalid }) => (
            <textarea id={id} rows={3} value={description} onChange={(e) => setDescription(e.target.value)} aria-invalid={invalid || undefined} aria-describedby={describedBy} />
          )}
        </Field>
        {create.isError && !isFieldError(create.error, ['name', 'description']) ? <ErrorState error={create.error} /> : null}
        <div className="dialog-actions">
          <button type="button" className="btn" onClick={() => onOpenChange(false)}>
            {t('common.cancel')}
          </button>
          <button type="submit" className="btn btn-primary" disabled={!name.trim() || create.isPending}>
            {create.isPending ? t('common.creating') : t('common.create')}
          </button>
        </div>
      </form>
    </Modal>
  )
}

export function TeamsPage() {
  const { t } = useI18n()
  useTitle(t('teams.title'))
  const me = useMe()
  const isAdmin = Boolean(me.data?.principal.is_admin)
  const [params, setParams] = useSearchParams()
  const all = isAdmin && params.get('all') === '1'
  const list = useTeams(all)
  const open = params.get('new') === '1'
  const setParam = (k: string, v: boolean) => {
    const next = new URLSearchParams(params)
    if (v) next.set(k, '1')
    else next.delete(k)
    setParams(next, { replace: true })
  }
  const newButton = (
    <button type="button" className="btn btn-primary" onClick={() => setParam('new', true)}>
      {t('teams.new')}
    </button>
  )
  const rows = list.data ?? []

  return (
    <>
      <PageHeader title={t('teams.title')} actions={newButton}>
        <p className="muted">{t('teams.intro')}</p>
      </PageHeader>
      {isAdmin ? (
        <div className="toolbar">
          <label className="check">
            <input type="checkbox" checked={all} onChange={(e) => setParam('all', e.target.checked)} />
            {t('teams.showAll')}
          </label>
        </div>
      ) : null}
      {list.isPending ? (
        <Loading />
      ) : list.isError ? (
        <ErrorState error={list.error} onRetry={() => void list.refetch()} />
      ) : rows.length === 0 ? (
        <Empty title={t('teams.empty.title')} action={newButton}>
          {t('teams.empty.body')}
        </Empty>
      ) : (
        <div className="table-wrap">
          <table className="table">
            <caption className="sr-only">{t('teams.title')}</caption>
            <thead>
              <tr>
                <th scope="col">{t('common.name')}</th>
                <th scope="col">{t('team.yourRole')}</th>
                <th scope="col" className="num">
                  {t('team.members')}
                </th>
                <th scope="col">{t('common.description')}</th>
                <th scope="col">{t('common.status')}</th>
                <th scope="col">{t('common.created')}</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((team) => (
                <tr key={team.id} className={team.archived_at ? 'is-dim' : undefined}>
                  <td>
                    <Link to={`/teams/${team.id}`} className="row-link">
                      {team.name}
                    </Link>
                  </td>
                  <td>{team.role ? <Badge tone={ROLE_TONE[team.role] ?? 'muted'}>{labelRole(t, team.role)}</Badge> : <span className="muted small">{t('team.notMember')}</span>}</td>
                  <td className="num">{team.member_count}</td>
                  <td className="muted">{team.description}</td>
                  <td>{team.archived_at ? <Badge tone="muted">{t('projects.archived')}</Badge> : <Badge tone="green">{t('projects.active')}</Badge>}</td>
                  <td className="nowrap">
                    <Time iso={team.created_at} />
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      <NewTeamDialog open={open} onOpenChange={(o) => setParam('new', o)} />
    </>
  )
}
