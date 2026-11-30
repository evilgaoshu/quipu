import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useState, type FormEvent } from 'react'
import { Link, useNavigate } from 'react-router'
import { agents as agentsApi } from '../api/endpoints'
import { qk, useAgents } from '../api/queries'
import { Modal } from '../components/Dialog'
import { useToast } from '../components/Toast'
import { Badge, Empty, ErrorState, Field, Loading, PageHeader, Time } from '../components/ui'
import { useI18n } from '../i18n'
import { fieldError, isFieldError } from '../lib/util'
import { useTitle } from '../lib/useTitle'

export const HARNESSES = ['claude-code', 'codex', 'gemini-cli', 'cursor', 'opencode']

function NewAgentDialog({ open, onOpenChange }: { open: boolean; onOpenChange: (o: boolean) => void }) {
  const { t } = useI18n()
  const qc = useQueryClient()
  const toast = useToast()
  const navigate = useNavigate()
  const [name, setName] = useState('')
  const [harness, setHarness] = useState('claude-code')
  const [description, setDescription] = useState('')
  const create = useMutation({
    mutationFn: () =>
      agentsApi.create({
        name: name.trim(),
        ...(harness ? { harness } : {}),
        ...(description.trim() ? { description: description.trim() } : {}),
      }),
    onSuccess: (a) => {
      void qc.invalidateQueries({ queryKey: qk.agents })
      toast(t('agent.created'))
      setName('')
      setDescription('')
      onOpenChange(false)
      navigate(`/agents/${a.id}`)
    },
  })
  function submit(e: FormEvent) {
    e.preventDefault()
    if (name.trim()) create.mutate()
  }
  return (
    <Modal open={open} onOpenChange={onOpenChange} title={t('agents.new')}>
      <form onSubmit={submit}>
        <Field label={t('agent.name')} help={t('agent.nameHelp')} error={fieldError(t, create.error, 'name')}>
          {({ id, describedBy, invalid }) => (
            <input id={id} value={name} onChange={(e) => setName(e.target.value)} aria-describedby={describedBy} aria-invalid={invalid || undefined} required autoFocus maxLength={100} />
          )}
        </Field>
        <Field label={t('agent.harness')}>
          {({ id }) => (
            <select id={id} value={harness} onChange={(e) => setHarness(e.target.value)}>
              {HARNESSES.map((h) => (
                <option key={h} value={h}>
                  {h}
                </option>
              ))}
              <option value="">{t('agent.harnessOther')}</option>
            </select>
          )}
        </Field>
        <Field label={t('common.description')} optional>
          {({ id }) => <input id={id} value={description} onChange={(e) => setDescription(e.target.value)} />}
        </Field>
        {create.isError && !isFieldError(create.error, ['name']) ? <ErrorState error={create.error} /> : null}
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

export function AgentsPage() {
  const { t } = useI18n()
  useTitle(t('agents.title'))
  const list = useAgents()
  const [open, setOpen] = useState(false)
  const newButton = (
    <button type="button" className="btn btn-primary" onClick={() => setOpen(true)}>
      {t('agents.new')}
    </button>
  )

  return (
    <>
      <PageHeader title={t('agents.title')} actions={newButton} />
      {list.isPending ? (
        <Loading />
      ) : list.isError ? (
        <ErrorState error={list.error} onRetry={() => void list.refetch()} />
      ) : list.data.length === 0 ? (
        <Empty title={t('agents.empty.title')} action={newButton}>
          {t('agents.empty.body')}
        </Empty>
      ) : (
        <div className="table-wrap">
          <table className="table">
            <caption className="sr-only">{t('agents.tableCaption')}</caption>
            <thead>
              <tr>
                <th scope="col">{t('agents.col.name')}</th>
                <th scope="col">{t('agents.col.harness')}</th>
                <th scope="col">{t('common.description')}</th>
                <th scope="col">{t('agents.col.status')}</th>
                <th scope="col">{t('agents.col.created')}</th>
              </tr>
            </thead>
            <tbody>
              {list.data.map((a) => (
                <tr key={a.id} className={a.disabled_at ? 'is-dim' : undefined}>
                  <td>
                    <Link to={`/agents/${a.id}`} className="row-link">
                      {a.name}
                    </Link>
                  </td>
                  <td className="mono small">{a.harness || '—'}</td>
                  <td className="muted">{a.description}</td>
                  <td>{a.disabled_at ? <Badge tone="muted">{t('agents.disabled')}</Badge> : <Badge tone="green">{t('agents.active')}</Badge>}</td>
                  <td className="nowrap">
                    <Time iso={a.created_at} />
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      <NewAgentDialog open={open} onOpenChange={setOpen} />
    </>
  )
}
