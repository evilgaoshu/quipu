import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useState, type FormEvent } from 'react'
import { Link, useNavigate, useSearchParams } from 'react-router'
import { projects as api } from '../api/endpoints'
import { qk, useProjects } from '../api/queries'
import { Modal } from '../components/Dialog'
import { useToast } from '../components/Toast'
import { Badge, Empty, ErrorState, Field, Loading, PageHeader, Time } from '../components/ui'
import { useI18n } from '../i18n'
import { useCurrentProject } from '../lib/currentProject'
import { useTitle } from '../lib/useTitle'

function NewProjectDialog({ open, onOpenChange }: { open: boolean; onOpenChange: (o: boolean) => void }) {
  const { t } = useI18n()
  const qc = useQueryClient()
  const toast = useToast()
  const navigate = useNavigate()
  const { setProjectId } = useCurrentProject()
  const [name, setName] = useState('')
  const [description, setDescription] = useState('')
  const create = useMutation({
    mutationFn: () => api.create({ name: name.trim(), kind: 'personal', ...(description.trim() ? { description: description.trim() } : {}) }),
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
    if (name.trim()) create.mutate()
  }
  return (
    <Modal open={open} onOpenChange={onOpenChange} title={t('projects.new')}>
      <form onSubmit={submit}>
        <Field label={t('common.name')}>
          {({ id }) => <input id={id} value={name} onChange={(e) => setName(e.target.value)} required autoFocus maxLength={100} />}
        </Field>
        <Field label={t('common.description')} optional>
          {({ id }) => <textarea id={id} rows={3} value={description} onChange={(e) => setDescription(e.target.value)} />}
        </Field>
        {create.isError ? <ErrorState error={create.error} /> : null}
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
  const [params, setParams] = useSearchParams()
  const [showArchived, setShowArchived] = useState(false)
  const open = params.get('new') === '1'
  const setOpen = (o: boolean) => {
    const next = new URLSearchParams(params)
    if (o) next.set('new', '1')
    else next.delete('new')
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
                  <td>{t(`projectKind.${p.kind}`)}</td>
                  <td className="muted">{p.description}</td>
                  <td className="small">{p.perms.map((x) => t(`perm.${x}`)).join(' · ') || '—'}</td>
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
      <NewProjectDialog open={open} onOpenChange={setOpen} />
    </>
  )
}
