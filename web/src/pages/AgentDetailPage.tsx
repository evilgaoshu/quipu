import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useEffect, useId, useMemo, useState, type FormEvent } from 'react'
import { Link, useNavigate, useParams } from 'react-router'
import { isApiError } from '../api/client'
import { agents as api } from '../api/endpoints'
import { qk, useDemo } from '../api/queries'
import { OPT_IN_PERMS, PERMS, type Agent, type APIKey, type CreatedKey, type GrantEntry, type Perm } from '../api/types'
import { ConfirmDialog, Modal } from '../components/Dialog'
import { useToast } from '../components/Toast'
import { Badge, CopyButton, Empty, ErrorState, Field, Loading, PageHeader, Section, Time } from '../components/ui'
import { useI18n } from '../i18n'
import { labelPerm } from '../i18n/labels'
import { useCurrentProject } from '../lib/currentProject'
import { errorMessage } from '../lib/util'
import { useTitle } from '../lib/useTitle'

export function AgentDetailPage() {
  const { id = '' } = useParams()
  const { t } = useI18n()
  const agent = useQuery({ queryKey: qk.agent(id), queryFn: () => api.get(id) })
  useTitle(agent.data?.name ?? t('agent.title'))
  if (agent.isPending) return <Loading />
  if (agent.isError) {
    if (isApiError(agent.error) && agent.error.isNotFound) {
      return (
        <>
          <PageHeader title={t('agent.title')} />
          <Empty title={t('error.notFound')} action={<Link className="btn" to="/agents">{t('agent.back')}</Link>} />
        </>
      )
    }
    return <ErrorState error={agent.error} onRetry={() => void agent.refetch()} />
  }
  return <AgentDetail key={agent.data.id} agent={agent.data} />
}

function AgentDetail({ agent }: { agent: Agent }) {
  const { t } = useI18n()
  const qc = useQueryClient()
  const toast = useToast()
  const navigate = useNavigate()
  const [name, setName] = useState(agent.name)
  const [description, setDescription] = useState(agent.description)
  const [dialog, setDialog] = useState<null | 'disable' | 'delete'>(null)
  const disabled = Boolean(agent.disabled_at)

  const set = (a: Agent) => {
    qc.setQueryData(qk.agent(a.id), a)
    void qc.invalidateQueries({ queryKey: qk.agents })
  }
  const save = useMutation({
    mutationFn: () => api.update(agent.id, { name: name.trim(), description: description.trim() }),
    onSuccess: (a) => {
      set(a)
      toast(t('agent.saved'))
    },
  })
  const enable = useMutation({
    mutationFn: () => api.update(agent.id, { disabled: false }),
    onSuccess: (a) => {
      set(a)
      toast(t('agent.enabledToast'))
    },
    onError: (e) => toast(errorMessage(t, e), 'error'),
  })

  function submit(e: FormEvent) {
    e.preventDefault()
    if (name.trim()) save.mutate()
  }
  const dirty = name.trim() !== agent.name || description.trim() !== agent.description

  return (
    <>
      <p className="crumb">
        <Link to="/agents">← {t('agent.back')}</Link>
      </p>
      <PageHeader
        title={agent.name}
        actions={
          <>
            {disabled ? (
              <button type="button" className="btn" onClick={() => enable.mutate()} disabled={enable.isPending}>
                {t('agent.enable')}
              </button>
            ) : (
              <button type="button" className="btn" onClick={() => setDialog('disable')}>
                {t('agent.disable')}
              </button>
            )}
            <button type="button" className="btn btn-danger-outline" onClick={() => setDialog('delete')}>
              {t('agent.delete')}
            </button>
          </>
        }
      >
        <div className="badges">
          {agent.harness ? <span className="mono small muted">{agent.harness}</span> : null}
          {disabled ? <Badge tone="muted">{t('agents.disabled')}</Badge> : <Badge tone="green">{t('agents.active')}</Badge>}
        </div>
      </PageHeader>
      {disabled ? (
        <p className="alert alert-warn" role="note">
          {t('agent.disabledBanner')}
        </p>
      ) : null}

      <div className="stack-lg">
        <Section title={t('project.details')}>
          <form onSubmit={submit} className="row-2 align-end">
            <Field label={t('agent.name')}>{({ id }) => <input id={id} value={name} onChange={(e) => setName(e.target.value)} required maxLength={100} />}</Field>
            <Field label={t('common.description')} optional>
              {({ id }) => <input id={id} value={description} onChange={(e) => setDescription(e.target.value)} />}
            </Field>
            <div className="form-actions span-2">
              {save.isError ? <span className="field-error">{errorMessage(t, save.error)}</span> : null}
              <button type="submit" className="btn btn-primary" disabled={!dirty || !name.trim() || save.isPending}>
                {save.isPending ? t('common.saving') : t('common.save')}
              </button>
            </div>
          </form>
        </Section>
        <KeysSection agent={agent} />
        <GrantsSection agent={agent} />
      </div>

      <ConfirmDialog
        open={dialog === 'disable'}
        onOpenChange={(o) => setDialog(o ? 'disable' : null)}
        title={t('agent.disableTitle', { name: agent.name })}
        body={t('agent.disableBody')}
        confirmLabel={t('agent.disable')}
        danger
        onConfirm={async () => {
          set(await api.update(agent.id, { disabled: true }))
          toast(t('agent.disabledToast'))
        }}
      />
      <ConfirmDialog
        open={dialog === 'delete'}
        onOpenChange={(o) => setDialog(o ? 'delete' : null)}
        title={t('agent.deleteTitle', { name: agent.name })}
        body={t('agent.deleteBody')}
        confirmLabel={t('agent.delete')}
        danger
        onConfirm={async () => {
          await api.remove(agent.id)
          qc.removeQueries({ queryKey: qk.agent(agent.id) })
          void qc.invalidateQueries({ queryKey: qk.agents })
          toast(t('agent.deletedToast'))
          navigate('/agents', { replace: true })
        }}
      />
    </>
  )
}

// ---- keys -------------------------------------------------------------------

function keyState(k: APIKey): 'active' | 'revoked' | 'expired' {
  if (k.revoked_at) return 'revoked'
  if (k.expires_at && new Date(k.expires_at).getTime() <= Date.now()) return 'expired'
  return 'active'
}

function KeysSection({ agent }: { agent: Agent }) {
  const { t } = useI18n()
  const demo = useDemo()
  const demoMode = Boolean(demo.data?.enabled)
  const allowKeyActions = !demo.isPending && !demoMode
  const qc = useQueryClient()
  const toast = useToast()
  const keys = useQuery({ queryKey: qk.keys(agent.id), queryFn: () => api.listKeys(agent.id) })
  const [askName, setAskName] = useState(false)
  const [keyName, setKeyName] = useState('')
  const [created, setCreated] = useState<CreatedKey | null>(null)
  const [revoking, setRevoking] = useState<APIKey | null>(null)
  const nameId = useId()

  const generate = useMutation({
    mutationFn: () => api.createKey(agent.id, keyName.trim() || undefined),
    onSuccess: (k) => {
      setAskName(false)
      setKeyName('')
      setCreated(k)
      void qc.invalidateQueries({ queryKey: qk.keys(agent.id) })
    },
  })

  return (
    <Section
      title={t('keys.title')}
      description={demoMode ? t('demo.keysDisabled') : undefined}
      actions={
        allowKeyActions ? (
          <button type="button" className="btn btn-primary" onClick={() => setAskName(true)} disabled={Boolean(agent.disabled_at)}>
            {t('keys.generate')}
          </button>
        ) : undefined
      }
    >
      {keys.isPending ? (
        <Loading />
      ) : keys.isError ? (
        <ErrorState error={keys.error} onRetry={() => void keys.refetch()} />
      ) : keys.data.length === 0 ? (
        <p className="muted">{t('keys.empty')}</p>
      ) : (
        <div className="table-wrap">
          <table className="table">
            <caption className="sr-only">{t('keys.title')}</caption>
            <thead>
              <tr>
                <th scope="col">{t('keys.col.key')}</th>
                <th scope="col">{t('keys.col.name')}</th>
                <th scope="col">{t('keys.col.created')}</th>
                <th scope="col">{t('keys.col.lastUsed')}</th>
                <th scope="col">{t('keys.col.status')}</th>
                <th scope="col">
                  <span className="sr-only">{t('common.actions')}</span>
                </th>
              </tr>
            </thead>
            <tbody>
              {keys.data.map((k) => {
                const st = keyState(k)
                return (
                  <tr key={k.id} className={st !== 'active' ? 'is-dim' : undefined}>
                    <td className="mono">{k.prefix}…</td>
                    <td>{k.name || '—'}</td>
                    <td className="nowrap">
                      <Time iso={k.created_at} />
                    </td>
                    <td className="nowrap">
                      <Time iso={k.last_used_at} />
                    </td>
                    <td>
                      <Badge tone={st === 'active' ? 'green' : 'muted'}>{t(`keys.${st}`)}</Badge>
                    </td>
                    <td className="num">
                      {allowKeyActions && st === 'active' ? (
                        <button type="button" className="btn btn-sm btn-danger-outline" onClick={() => setRevoking(k)} aria-label={t('keys.revokeLabel', { prefix: k.prefix })}>
                          {t('keys.revoke')}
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

      <Modal open={askName} onOpenChange={setAskName} title={t('keys.generate')}>
        <form
          onSubmit={(e) => {
            e.preventDefault()
            generate.mutate()
          }}
        >
          <div className="field">
            <label htmlFor={nameId}>
              {t('keys.nameLabel')} <span className="muted small">({t('common.optional')})</span>
            </label>
            <input id={nameId} value={keyName} onChange={(e) => setKeyName(e.target.value)} placeholder={t('keys.namePlaceholder')} autoFocus />
          </div>
          {generate.isError ? <ErrorState error={generate.error} /> : null}
          <div className="dialog-actions">
            <button type="button" className="btn" onClick={() => setAskName(false)}>
              {t('common.cancel')}
            </button>
            <button type="submit" className="btn btn-primary" disabled={generate.isPending}>
              {generate.isPending ? t('common.creating') : t('keys.generate')}
            </button>
          </div>
        </form>
      </Modal>

      <Modal open={created !== null} onOpenChange={(o) => !o && setCreated(null)} title={t('keys.newTitle')} locked>
        {created ? (
          <>
            <p className="alert alert-warn" role="alert">
              {t('keys.newWarning')}
            </p>
            <div className="field">
              <label htmlFor="new-key">{t('keys.newLabel')}</label>
              <div className="input-row">
                <input id="new-key" className="mono" readOnly value={created.key} onFocus={(e) => e.currentTarget.select()} spellCheck={false} />
                <CopyButton text={created.key} />
              </div>
              <p className="help">{t('keys.usage')}</p>
            </div>
            <div className="dialog-actions">
              <button type="button" className="btn btn-primary" onClick={() => setCreated(null)}>
                {t('keys.done')}
              </button>
            </div>
          </>
        ) : null}
      </Modal>

      <ConfirmDialog
        open={revoking !== null}
        onOpenChange={(o) => !o && setRevoking(null)}
        title={t('keys.revokeTitle', { prefix: revoking?.prefix ?? '' })}
        body={t('keys.revokeBody')}
        confirmLabel={t('keys.revoke')}
        danger
        onConfirm={async () => {
          await api.revokeKey(agent.id, revoking!.id)
          void qc.invalidateQueries({ queryKey: qk.keys(agent.id) })
          toast(t('keys.revokedToast'))
        }}
      />
    </Section>
  )
}

// ---- grants -----------------------------------------------------------------

type Matrix = Record<string, Set<string>>

const COLUMNS: readonly Perm[] = [...PERMS, ...OPT_IN_PERMS]

function isKnownPerm(p: string): p is Perm {
  return (COLUMNS as readonly string[]).includes(p)
}

function toMatrix(grants: GrantEntry[]): Matrix {
  const m: Matrix = {}
  for (const g of grants) m[g.project_id] = new Set(g.perms)
  return m
}
function sameMatrix(a: Matrix, b: Matrix): boolean {
  const keys = new Set([...Object.keys(a), ...Object.keys(b)])
  for (const k of keys) {
    const x = a[k] ?? new Set()
    const y = b[k] ?? new Set()
    if (x.size !== y.size) return false
    for (const p of x) if (!y.has(p)) return false
  }
  return true
}

function GrantsSection({ agent }: { agent: Agent }) {
  const { t } = useI18n()
  const qc = useQueryClient()
  const toast = useToast()
  const { projects } = useCurrentProject()
  const grants = useQuery({ queryKey: qk.grants(agent.id), queryFn: () => api.getGrants(agent.id) })
  const saved = useMemo(() => toMatrix(grants.data ?? []), [grants.data])
  // effective = grant ∩ the owner's role; show it when it is narrower.
  const effective = useMemo(() => new Map((grants.data ?? []).map((g) => [g.project_id, g.effective ?? g.perms])), [grants.data])
  const [matrix, setMatrix] = useState<Matrix>({})
  useEffect(() => setMatrix(toMatrix(grants.data ?? [])), [grants.data])
  const dirty = !sameMatrix(matrix, saved)

  // Show every active project plus any archived project that still has a grant.
  const rows = projects.filter((p) => !p.archived_at || (saved[p.id]?.size ?? 0) > 0)

  const save = useMutation({
    mutationFn: () => {
      const body: GrantEntry[] = Object.entries(matrix)
        .filter(([, perms]) => perms.size > 0)
        .map(([project_id, perms]) => ({
          project_id,
          perms: [
            ...COLUMNS.filter((p) => perms.has(p)),
            ...[...perms].filter((p) => !isKnownPerm(p)).sort(),
          ] as Perm[],
        }))
      return api.putGrants(agent.id, body)
    },
    onSuccess: (g) => {
      qc.setQueryData(qk.grants(agent.id), g)
      toast(t('grants.saved'))
    },
    onError: (e) => toast(errorMessage(t, e), 'error'),
  })

  function toggle(projectId: string, perm: Perm, on: boolean) {
    setMatrix((m) => {
      const next = { ...m }
      const s = new Set(next[projectId] ?? [])
      if (on) s.add(perm)
      else s.delete(perm)
      next[projectId] = s
      return next
    })
  }
  function toggleAll(projectId: string, on: boolean) {
    setMatrix((m) => {
      // "All" never adds opt-in permissions, but clearing it revokes everything.
      return { ...m, [projectId]: new Set(on ? [...(m[projectId] ?? []), ...PERMS] : []) }
    })
  }

  return (
    <Section
      title={t('grants.title')}
      description={t('grants.help')}
      actions={
        <>
          {dirty ? <span className="warn small" role="status">{t('grants.unsaved')}</span> : null}
          <button type="button" className="btn btn-ghost" onClick={() => setMatrix(saved)} disabled={!dirty}>
            {t('common.reset')}
          </button>
          <button type="button" className="btn btn-primary" onClick={() => save.mutate()} disabled={!dirty || save.isPending}>
            {save.isPending ? t('common.saving') : t('grants.save')}
          </button>
        </>
      }
    >
      {grants.isPending ? (
        <Loading />
      ) : grants.isError ? (
        <ErrorState error={grants.error} onRetry={() => void grants.refetch()} />
      ) : rows.length === 0 ? (
        <p className="muted">{t('grants.empty')}</p>
      ) : (
        <div className="table-wrap">
          <table className="table matrix">
            <caption className="sr-only">{t('grants.title')}</caption>
            <thead>
              <tr>
                <th scope="col">{t('grants.project')}</th>
                {COLUMNS.map((p) => (
                  <th scope="col" key={p} className="center" title={t(`perm.${p}.help`)}>
                    <span>{t(`perm.${p}`)}</span>
                    <span className="th-help">{t(`perm.${p}.help`)}</span>
                  </th>
                ))}
                <th scope="col" className="center">
                  {t('common.all')}
                </th>
              </tr>
            </thead>
            <tbody>
              {rows.map((proj) => {
                const set = matrix[proj.id] ?? new Set<string>()
                const all = PERMS.every((p) => set.has(p))
                return (
                  <tr key={proj.id}>
                    <th scope="row">
                      {proj.name}
                      {proj.archived_at ? <span className="muted small"> ({t('grants.archived')})</span> : null}
                      {(() => {
                        const eff = effective.get(proj.id)
                        const granted = saved[proj.id]
                        if (!eff || !granted || eff.length >= granted.size) return null
                        return (
                          <span className="th-help warn">
                            {t('grants.effective', { perms: eff.map((p) => labelPerm(t, p)).join(', ') || t('grants.none') })}
                          </span>
                        )
                      })()}
                    </th>
                    {COLUMNS.map((p) => (
                      <td key={p} className="center">
                        <input
                          type="checkbox"
                          className="matrix-check"
                          checked={set.has(p)}
                          onChange={(e) => toggle(proj.id, p, e.target.checked)}
                          aria-label={t('grants.cell', { perm: t(`perm.${p}`), project: proj.name })}
                        />
                      </td>
                    ))}
                    <td className="center">
                      <input
                        type="checkbox"
                        className="matrix-check"
                        checked={all}
                        ref={(el) => {
                          if (el) el.indeterminate = !all && set.size > 0
                        }}
                        onChange={(e) => toggleAll(proj.id, e.target.checked)}
                        aria-label={t('grants.allInProject', { project: proj.name })}
                      />
                    </td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        </div>
      )}
    </Section>
  )
}
