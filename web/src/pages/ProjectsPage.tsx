import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useEffect, useId, useState, type FormEvent } from 'react'
import { Link, useNavigate, useSearchParams } from 'react-router'
import { projects as api } from '../api/endpoints'
import { qk, useProjects, useTeams } from '../api/queries'
import type { ProjectKind } from '../api/types'
import { Modal } from '../components/Dialog'
import { useToast } from '../components/Toast'
import { Badge, Empty, ErrorState, Field, Loading, PageHeader, Time } from '../components/ui'
import { useI18n } from '../i18n'
import { labelPerm, labelProjectKind } from '../i18n/labels'
import { useCurrentProject } from '../lib/currentProject'
import { fieldError, isFieldError } from '../lib/util'
import { useTitle } from '../lib/useTitle'

function NewProjectDialog({ open, onOpenChange, teamId }: { open: boolean; onOpenChange: (o: boolean) => void; teamId?: string | undefined }) {
  const { t } = useI18n()
  const qc = useQueryClient()
  const toast = useToast()
  const navigate = useNavigate()
  const { setProjectId } = useCurrentProject()
  const teams = useTeams()
  // Team projects can be created by the team's owners and admins.
  const manageable = (teams.data ?? []).filter((x) => !x.archived_at && (x.role === 'owner' || x.role === 'admin'))
  const [name, setName] = useState('')
  const [description, setDescription] = useState('')
  const [kind, setKind] = useState<ProjectKind>(teamId ? 'team' : 'personal')
  const [team, setTeam] = useState(teamId ?? '')
  const kindName = useId()
  useEffect(() => {
    if (teamId) {
      setKind('team')
      setTeam(teamId)
    }
  }, [teamId])
  const effectiveTeam = team || manageable[0]?.id || ''
  const create = useMutation({
    mutationFn: () =>
      api.create({
        name: name.trim(),
        kind,
        ...(kind === 'team' ? { team_id: effectiveTeam } : {}),
        ...(description.trim() ? { description: description.trim() } : {}),
      }),
    onSuccess: async (p) => {
      await qc.invalidateQueries({ queryKey: qk.projects })
      setProjectId(p.id)
      toast(t('project.created'))
      setName('')
      setDescription('')
      onOpenChange(false)
      navigate(`/projects/${p.id}`)
    },
  })
  function submit(e: FormEvent) {
    e.preventDefault()
    if (name.trim() && (kind === 'personal' || effectiveTeam)) create.mutate()
  }
  return (
    <Modal open={open} onOpenChange={onOpenChange} title={t('projects.new')}>
      <form onSubmit={submit} noValidate>
        <Field label={t('common.name')} error={fieldError(t, create.error, 'name')}>
          {({ id, describedBy, invalid }) => (
            <input id={id} value={name} onChange={(e) => setName(e.target.value)} required autoFocus maxLength={100} aria-invalid={invalid || undefined} aria-describedby={describedBy} />
          )}
        </Field>
        <Field label={t('common.description')} optional error={fieldError(t, create.error, 'description')}>
          {({ id, describedBy, invalid }) => <textarea id={id} rows={3} value={description} onChange={(e) => setDescription(e.target.value)} aria-invalid={invalid || undefined} aria-describedby={describedBy} />}
        </Field>
        {manageable.length > 0 ? (
          <fieldset className="field">
            <legend>{t('projects.col.kind')}</legend>
            {(['personal', 'team'] as ProjectKind[]).map((k) => (
              <label key={k} className="check">
                <input type="radio" name={kindName} checked={kind === k} onChange={() => setKind(k)} />
                {t(`projectKind.${k}`)} <span className="muted small">— {t(`projects.kindHelp.${k}`)}</span>
              </label>
            ))}
          </fieldset>
        ) : null}
        {kind === 'team' && manageable.length > 0 ? (
          <Field label={t('projects.team')} error={fieldError(t, create.error, ['team_id', 'kind'])}>
            {({ id, describedBy, invalid }) => (
              <select id={id} value={effectiveTeam} onChange={(e) => setTeam(e.target.value)} aria-invalid={invalid || undefined} aria-describedby={describedBy}>
                {manageable.map((x) => (
                  <option key={x.id} value={x.id}>
                    {x.name}
                  </option>
                ))}
              </select>
            )}
          </Field>
        ) : null}
        {kind === 'team' ? <p className="help">{t('projects.teamDefaults')}</p> : null}
        {create.isError && !isFieldError(create.error, ['name', 'description', 'team_id', 'kind']) ? <ErrorState error={create.error} /> : null}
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

export function ProjectsPage() {
  const { t } = useI18n()
  useTitle(t('projects.title'))
  const list = useProjects()
  const teams = useTeams()
  const teamNames = new Map((teams.data ?? []).map((x) => [x.id, x.name]))
  const [params, setParams] = useSearchParams()
  const [showArchived, setShowArchived] = useState(false)
  const open = params.get('new') === '1'
  const setOpen = (o: boolean) => {
    const next = new URLSearchParams(params)
    if (o) next.set('new', '1')
    else {
      next.delete('new')
      next.delete('team')
    }
    setParams(next, { replace: true })
  }
  const newButton = (
    <button type="button" className="btn btn-primary" onClick={() => setOpen(true)}>
      {t('projects.new')}
    </button>
  )
  const all = list.data ?? []
  const rows = all.filter((p) => showArchived || !p.archived_at)
  const archivedCount = all.length - all.filter((p) => !p.archived_at).length

  return (
    <>
      <PageHeader title={t('projects.title')} actions={newButton} />
      {archivedCount > 0 ? (
        <div className="toolbar">
          <label className="check">
            <input type="checkbox" checked={showArchived} onChange={(e) => setShowArchived(e.target.checked)} />
            {t('projects.showArchived')} ({archivedCount})
          </label>
        </div>
      ) : null}
      {list.isPending ? (
        <Loading />
      ) : list.isError ? (
        <ErrorState error={list.error} onRetry={() => void list.refetch()} />
      ) : rows.length === 0 ? (
        <Empty title={t('projects.empty.title')} action={newButton}>
          {t('projects.empty.body')}
        </Empty>
      ) : (
        <div className="table-wrap">
          <table className="table">
            <caption className="sr-only">{t('projects.tableCaption')}</caption>
            <thead>
              <tr>
                <th scope="col">{t('projects.col.name')}</th>
                <th scope="col">{t('projects.col.kind')}</th>
                <th scope="col">{t('common.description')}</th>
                <th scope="col">{t('projects.col.perms')}</th>
                <th scope="col">{t('projects.col.status')}</th>
                <th scope="col">{t('common.updated')}</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((p) => (
                <tr key={p.id} className={p.archived_at ? 'is-dim' : undefined}>
                  <td>
                    <Link to={`/projects/${p.id}`} className="row-link">
                      {p.name}
                    </Link>
                  </td>
                  <td>
                    {labelProjectKind(t, p.kind)}
                    {p.team_id ? (
                      <>
                        {' · '}
                        <Link to={`/teams/${p.team_id}`}>{teamNames.get(p.team_id) ?? t('nav.teams')}</Link>
                      </>
                    ) : null}
                  </td>
                  <td className="muted">{p.description}</td>
                  <td className="small">{p.perms.map((x) => labelPerm(t, x)).join(' · ') || '—'}</td>
                  <td>{p.archived_at ? <Badge tone="muted">{t('projects.archived')}</Badge> : <Badge tone="green">{t('projects.active')}</Badge>}</td>
                  <td className="nowrap">
                    <Time iso={p.updated_at} />
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      <NewProjectDialog open={open} onOpenChange={setOpen} teamId={params.get('team') ?? undefined} />
    </>
  )
}
