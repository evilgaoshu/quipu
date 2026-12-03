import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useEffect, useId, useMemo, useState, type FormEvent } from 'react'
import { Link, useNavigate, useParams } from 'react-router'
import { isApiError } from '../api/client'
import { memories } from '../api/endpoints'
import { qk, useAgents, useMe, useMemory, useVersions } from '../api/queries'
import type { Agent, Memory, MemoryVersion, MemoryWriteResult, ProjectWithPerms, PromotionRef, UpdateMemoryRequest } from '../api/types'
import { ConfirmDialog, Modal } from '../components/Dialog'
import { DiffView } from '../components/DiffView'
import { InjectionHistory, RelationsPanel } from '../components/MemoryExtras'
import { draftFrom, MemoryFields, validateDraft, type MemoryDraft } from '../components/MemoryFields'
import { useToast } from '../components/Toast'
import { Badge, Empty, ErrorState, Field, KindBadge, Loading, ModeBadge, PageHeader, StatusBadge, Time, TrustBadge } from '../components/ui'
import { useI18n } from '../i18n'
import { labelByPrefix, labelVersionOp } from '../i18n/labels'
import { useCurrentProject } from '../lib/currentProject'
import { actorDisplay, agentName, cleanScope, errorMessage, fieldError, isFieldError, shortCommit, shortId, summary } from '../lib/util'
import { useTitle } from '../lib/useTitle'

function sameList(a: string[] | undefined, b: string[] | undefined) {
  return (a ?? []).join('\u0000') === (b ?? []).join('\u0000')
}

/** The PATCH body for the fields that changed between base and draft, or null. */
function changes(base: Memory, d: MemoryDraft): Omit<UpdateMemoryRequest, 'reason'> | null {
  const out: Omit<UpdateMemoryRequest, 'reason'> = {}
  const content = d.content.trim()
  if (content !== base.content) out.content = content
  if (d.kind !== base.kind) out.kind = d.kind
  if (d.mode !== base.mode) out.mode = d.mode
  const scope = cleanScope(d)
  if (!sameList(scope.repos, base.scope?.repos) || !sameList(scope.paths, base.scope?.paths) || !sameList(scope.tags, base.scope?.tags)) {
    out.scope = scope
  }
  return Object.keys(out).length ? out : null
}

function invalidateMemory(qc: ReturnType<typeof useQueryClient>, id: string) {
  void qc.invalidateQueries({ queryKey: qk.versions(id) })
  void qc.invalidateQueries({ queryKey: qk.memoriesAll })
  void qc.invalidateQueries({ queryKey: ['search'] })
}

export function MemoryDetailPage() {
  const { id = '' } = useParams()
  const { t } = useI18n()
  const memory = useMemory(id)
  useTitle(memory.data ? summary(memory.data.content, 40) : t('memory.title'))

  if (memory.isPending) return <Loading />
  if (memory.isError) {
    if (isApiError(memory.error) && memory.error.isNotFound) {
      return (
        <>
          <PageHeader title={t('memory.title')} />
          <Empty
            title={t('memory.notFound')}
            action={
              <Link className="btn" to="/memories">
                {t('memory.back')}
              </Link>
            }
          />
        </>
      )
    }
    return <ErrorState error={memory.error} onRetry={() => void memory.refetch()} />
  }
  return <MemoryDetail key={memory.data.id} memory={memory.data} />
}

function MemoryDetail({ memory }: { memory: Memory }) {
  const { t, formatDate } = useI18n()
  const qc = useQueryClient()
  const toast = useToast()
  const navigate = useNavigate()
  const agents = useAgents()
  const me = useMe()
  const { projects } = useCurrentProject()
  const project = projects.find((p) => p.id === memory.project_id)
  const perms = project?.perms ?? []
  const canEdit = !project?.archived_at && (perms.length === 0 || perms.includes('update'))

  // `base` is the version the user started editing from; it only moves when
  // the user has no unsaved edits, so a concurrent change surfaces as 409.
  const [base, setBase] = useState<Memory>(memory)
  const [draft, setDraft] = useState<MemoryDraft>(() => draftFrom(memory))
  const [reason, setReason] = useState('')
  const [touched, setTouched] = useState(false)
  const [conflict, setConflict] = useState<Memory | null>(null)
  const [showConflictDiff, setShowConflictDiff] = useState(false)
  const pending = changes(base, draft)
  const dirty = pending !== null

  useEffect(() => {
    if (!dirty && memory.version !== base.version) {
      setBase(memory)
      setDraft(draftFrom(memory))
    }
  }, [memory, dirty, base.version])

  const save = useMutation({
    mutationFn: (expected: number) =>
      memories.update(memory.id, { ...pending!, ...(reason.trim() ? { reason: reason.trim() } : {}), expected_version: expected }),
    onSuccess: (res) => {
      setConflict(null)
      setShowConflictDiff(false)
      setTouched(false)
      setReason('')
      if (res.kind === 'review') {
        toast(t('memory.submittedForReview'), 'info')
        void qc.invalidateQueries({ queryKey: qk.reviewsAll })
        setDraft(draftFrom(base))
        return
      }
      qc.setQueryData(qk.memory(memory.id), res.memory)
      setBase(res.memory)
      setDraft(draftFrom(res.memory))
      invalidateMemory(qc, memory.id)
      toast(t('memory.saved', { n: res.memory.version }))
    },
    onError: async (err) => {
      if (isApiError(err) && err.isConflict) {
        try {
          const latest = await memories.get(memory.id)
          qc.setQueryData(qk.memory(memory.id), latest)
          setConflict(latest)
        } catch {
          setConflict(null)
        }
      }
    },
  })

  const contentError = (touched ? validateDraft(t, draft) : undefined) ?? fieldError(t, save.error, 'content')
  function submit(e: FormEvent) {
    e.preventDefault()
    setTouched(true)
    if (validateDraft(t, draft)) return
    if (!pending) {
      toast(t('memory.unchanged'), 'info')
      return
    }
    save.mutate(base.version)
  }

  function discard() {
    const latest = conflict ?? memory
    setBase(latest)
    setDraft(draftFrom(latest))
    setConflict(null)
    setShowConflictDiff(false)
    save.reset()
  }

  // ---- actions ------------------------------------------------------------
  const [dialog, setDialog] = useState<null | 'archive' | 'softDelete' | 'delete'>(null)
  const [archiveReason, setArchiveReason] = useState('')
  const [deleteAck, setDeleteAck] = useState(false)

  const apply = (res: Memory | MemoryWriteResult, msg: string) => {
    const m = 'kind' in res && 'memory' in res ? res.memory : (res as Memory)
    qc.setQueryData(qk.memory(memory.id), m)
    invalidateMemory(qc, memory.id)
    if ('review' in res) {
      void qc.invalidateQueries({ queryKey: qk.reviewsAll })
      toast(t('memory.submittedForReview'), 'info')
    } else toast(msg)
  }
  const confirm = useMutation({
    mutationFn: () => memories.confirm(memory.id),
    onSuccess: (m) => apply(m, t('memory.confirmed')),
    onError: (e) => toast(errorMessage(t, e), 'error'),
  })
  const unarchive = useMutation({
    // Soft deletes are undone by restore(0); archives by unarchive.
    mutationFn: () => (memory.status === 'deleted' ? memories.restore(memory.id, 0) : memories.unarchive(memory.id)),
    onSuccess: (m) => apply(m, memory.status === 'deleted' ? t('memory.undeleted') : t('memory.unarchived')),
    onError: (e) => toast(errorMessage(t, e), 'error'),
  })
  const versions = useVersions(memory.id)
  const creator = versions.data?.find((v) => v.version === 1)
  const promoteTargets = projects.filter((p) => p.kind === 'team' && !p.archived_at && p.perms.includes('write') && p.id !== memory.project_id)
  const [promoting, setPromoting] = useState(false)

  const archived = memory.status === 'archived' || memory.status === 'deleted'
  const pendingReview = memory.status === 'pending'

  return (
    <>
      <p className="crumb">
        <Link to="/memories">← {t('memory.back')}</Link>
      </p>
      <PageHeader title={t('memory.title')}>
        <div className="badges">
          <Badge tone="muted">{t('memory.version', { n: memory.version })}</Badge>
          <KindBadge kind={memory.kind} />
          <ModeBadge mode={memory.mode} />
          <TrustBadge trust={memory.trust} />
          <StatusBadge status={memory.status} />
          {memory.stale ? (
            <Badge tone="ochre" title={t('memory.staleHelp')}>
              {t('memory.stale')}
            </Badge>
          ) : null}
          {memory.superseded_by?.length ? <Badge tone="indigo">{t('memory.superseded')}</Badge> : null}
          {project ? <span className="muted small">{project.name}</span> : null}
        </div>
      </PageHeader>

      <div className="detail-grid">
        <div className="detail-main">
          {pendingReview ? (
            <p className="alert alert-info" role="note">
              {t('memory.pendingNote')} <Link to="/reviews">{t('memory.openReviews')}</Link>
            </p>
          ) : null}
          {memory.superseded_by?.length ? (
            <p className="alert alert-info" role="note">
              {t('memory.supersededNote')}{' '}
              {memory.superseded_by.map((sid, i) => (
                <span key={sid}>
                  {i ? ', ' : ''}
                  <Link to={`/memories/${sid}`}>{memory.superseded_by!.length > 1 ? t('memory.openReplacementN', { n: i + 1 }) : t('memory.openReplacement')}</Link>
                </span>
              ))}
            </p>
          ) : null}
          {memory.stale ? (
            <p className="alert alert-warn" role="note">
              {t('memory.staleNote')}
            </p>
          ) : null}
          {conflict ? (
            <div className="alert alert-warn" role="alert">
              <p className="alert-title">{t('memory.conflict.title')}</p>
              <p>{t('memory.conflict.body', { version: conflict.version })}</p>
              <div className="btn-row">
                <button type="button" className="btn btn-sm" aria-expanded={showConflictDiff} onClick={() => setShowConflictDiff((v) => !v)}>
                  {t('memory.conflict.compare')}
                </button>
                <button
                  type="button"
                  className="btn btn-sm btn-primary"
                  onClick={() => {
                    setBase(conflict)
                    save.mutate(conflict.version)
                  }}
                  disabled={save.isPending}
                >
                  {t('memory.conflict.overwrite', { version: conflict.version })}
                </button>
                <button type="button" className="btn btn-sm btn-ghost" onClick={discard}>
                  {t('memory.conflict.discard')}
                </button>
              </div>
              {showConflictDiff ? (
                <div className="conflict-diff">
                  <p className="small muted">{t('memory.conflict.diffTitle', { version: conflict.version })}</p>
                  <DiffView before={conflict.content} after={draft.content.trim()} label={t('memory.conflict.diffTitle', { version: conflict.version })} />
                </div>
              ) : null}
            </div>
          ) : null}

          <form className="card form-card" onSubmit={submit} noValidate aria-label={t('memory.edit')}>
            {!canEdit ? <p className="muted small">{t('memory.readOnly')}</p> : null}
            <MemoryFields draft={draft} onChange={setDraft} contentError={contentError} disabled={!canEdit} />
            {canEdit ? (
              <>
                <div className="field">
                  <label htmlFor="edit-reason">
                    {t('common.reason')} <span className="muted small">({t('common.optional')})</span>
                  </label>
                  <input id="edit-reason" value={reason} onChange={(e) => setReason(e.target.value)} placeholder={t('common.reasonPlaceholder')} />
                </div>
                {save.isError && !(isApiError(save.error) && save.error.isConflict) && !isFieldError(save.error, ['content']) ? <ErrorState error={save.error} /> : null}
                <div className="form-actions">
                  <button type="button" className="btn btn-ghost" onClick={discard} disabled={!dirty}>
                    {t('common.reset')}
                  </button>
                  <button type="submit" className="btn btn-primary" disabled={save.isPending || !dirty}>
                    {save.isPending ? t('common.saving') : t('memory.save')}
                  </button>
                </div>
              </>
            ) : null}
          </form>

          <RelationsPanel memory={memory} canEdit={canEdit} />
          <History memory={memory} canRestore={canEdit} />
          <InjectionHistory memory={memory} />
        </div>

        <aside className="detail-side">
          <section className="card" aria-labelledby="mem-actions">
            <h2 id="mem-actions">{t('memory.actions')}</h2>
            <div className="stack">
              {memory.trust === 'agent' && memory.status === 'active' ? (
                <div>
                  <button type="button" className="btn btn-block" onClick={() => confirm.mutate()} disabled={confirm.isPending || !canEdit}>
                    ✓ {t('memory.confirm')}
                  </button>
                  <p className="help">{t('memory.confirmHelp')}</p>
                </div>
              ) : null}
              {archived ? (
                <button type="button" className="btn btn-block" onClick={() => unarchive.mutate()} disabled={unarchive.isPending || !canEdit}>
                  {memory.status === 'deleted' ? t('memory.undelete') : t('memory.unarchive')}
                </button>
              ) : (
                <>
                  <button type="button" className="btn btn-block" onClick={() => setDialog('archive')} disabled={!canEdit || pendingReview}>
                    {t('memory.archive')}
                  </button>
                  <button type="button" className="btn btn-block" onClick={() => setDialog('softDelete')} disabled={!canEdit || pendingReview}>
                    {t('memory.softDelete')}
                  </button>
                </>
              )}
              {memory.status === 'active' && promoteTargets.length > 0 ? (
                <div>
                  <button type="button" className="btn btn-block" onClick={() => setPromoting(true)}>
                    {t('promote.button')}
                  </button>
                  <p className="help">{t('promote.help')}</p>
                </div>
              ) : null}
              <button
                type="button"
                className="btn btn-block btn-danger-outline"
                onClick={() => {
                  setDeleteAck(false)
                  setDialog('delete')
                }}
              >
                {t('memory.delete')}
              </button>
            </div>
          </section>

          <section className="card" aria-labelledby="mem-details">
            <h2 id="mem-details">{t('memory.details')}</h2>
            <dl className="meta">
              <dt>{t('memory.id')}</dt>
              <dd className="mono small">{memory.id}</dd>
              <dt>{t('memory.createdBy')}</dt>
              <dd>{actorDisplay(t, memory.created_by, creator?.actor_name, agents.data, me.data?.principal.user_id)}</dd>
              {memory.promoted_from ? (
                <>
                  <dt>{t('promote.from')}</dt>
                  <dd>
                    <PromotionLink r={memory.promoted_from} projects={projects} />
                  </dd>
                </>
              ) : null}
              {memory.promoted_to?.length ? (
                <>
                  <dt>{t('promote.to')}</dt>
                  <dd>
                    <ul className="plain-list">
                      {memory.promoted_to.map((r) => (
                        <li key={r.memory_id}>
                          <PromotionLink r={r} projects={projects} />
                        </li>
                      ))}
                    </ul>
                  </dd>
                </>
              ) : null}
              <dt>{t('common.created')}</dt>
              <dd title={formatDate(memory.created_at)}>
                <Time iso={memory.created_at} />
              </dd>
              <dt>{t('common.updated')}</dt>
              <dd>
                <Time iso={memory.updated_at} />
              </dd>
              <dt>{t('memory.useCount')}</dt>
              <dd>{t('memory.useCountValue', { n: memory.use_count })}</dd>
              <dt>{t('memory.lastUsed')}</dt>
              <dd>
                <Time iso={memory.last_used_at} />
              </dd>
              {memory.expires_at ? (
                <>
                  <dt>{t('memory.expires')}</dt>
                  <dd>
                    <Time iso={memory.expires_at} />
                  </dd>
                </>
              ) : null}
            </dl>
          </section>

          <SourceCard memory={memory} agents={agents.data} />
        </aside>
      </div>

      <PromoteDialog memory={memory} targets={promoteTargets} canArchive={canEdit} open={promoting} onOpenChange={setPromoting} />

      <ConfirmDialog
        open={dialog === 'archive'}
        onOpenChange={(o) => setDialog(o ? 'archive' : null)}
        title={t('memory.archiveTitle')}
        body={t('memory.archiveBody')}
        confirmLabel={t('memory.archive')}
        onConfirm={async () => {
          const res = await memories.archive(memory.id, archiveReason.trim())
          setArchiveReason('')
          apply(res, t('memory.archived'))
        }}
      >
        <div className="field">
          <label htmlFor="archive-reason">
            {t('common.reason')} <span className="muted small">({t('common.optional')})</span>
          </label>
          <input id="archive-reason" value={archiveReason} onChange={(e) => setArchiveReason(e.target.value)} placeholder={t('common.reasonPlaceholder')} />
        </div>
      </ConfirmDialog>

      <ConfirmDialog
        open={dialog === 'softDelete'}
        onOpenChange={(o) => setDialog(o ? 'softDelete' : null)}
        title={t('memory.softDeleteTitle')}
        body={t('memory.softDeleteBody')}
        confirmLabel={t('memory.softDelete')}
        danger
        onConfirm={async () => apply(await memories.softDelete(memory.id), t('memory.softDeleted'))}
      />

      <ConfirmDialog
        open={dialog === 'delete'}
        onOpenChange={(o) => setDialog(o ? 'delete' : null)}
        title={t('memory.deleteTitle')}
        body={t('memory.deleteBody')}
        confirmLabel={t('memory.deleteConfirm')}
        danger
        canConfirm={deleteAck}
        onConfirm={async () => {
          await memories.hardDelete(memory.id)
          qc.removeQueries({ queryKey: qk.memory(memory.id) })
          void qc.invalidateQueries({ queryKey: qk.memoriesAll })
          toast(t('memory.deleted'))
          navigate('/memories', { replace: true })
        }}
      >
        <blockquote className="excerpt">{summary(memory.content, 240)}</blockquote>
        <label className="check">
          <input type="checkbox" checked={deleteAck} onChange={(e) => setDeleteAck(e.target.checked)} />
          {t('memory.deleteAck')}
        </label>
      </ConfirmDialog>
    </>
  )
}

// ---- provenance / source ---------------------------------------------------

function SourceCard({ memory, agents }: { memory: Memory; agents: Agent[] | undefined }) {
  const { t } = useI18n()
  const source = memory.source ?? {}
  const ownAgent = source.agent_id ? agents?.find((a) => a.id === source.agent_id) : undefined
  const resolvedAgent = source.agent_name || agentName(agents, source.agent_id) || source.agent_id
  const hasExcerptBlock = Boolean(source.excerpt || source.excerpt_status === 'expired' || source.excerpt_status === 'restricted')
  const hasSource = Boolean(
    resolvedAgent || source.harness || source.session_id || source.repo || source.branch || source.commit || source.cwd || hasExcerptBlock,
  )

  return (
    <section className="card" aria-labelledby="mem-source">
      <h2 id="mem-source">{t('memory.source')}</h2>
      {hasSource ? (
        <dl className="meta">
          {resolvedAgent ? (
            <div className="meta-row">
              <dt>{t('memory.sourceAgent')}</dt>
              <dd>
                {ownAgent ? (
                  <Link to={`/agents/${ownAgent.id}`}>{resolvedAgent}</Link>
                ) : source.agent_name ? (
                  <span>{source.agent_name}</span>
                ) : (
                  <span className="mono small">{resolvedAgent}</span>
                )}
              </dd>
            </div>
          ) : null}
          {source.harness ? (
            <div className="meta-row">
              <dt>{t('memory.sourceHarness')}</dt>
              <dd>
                <Badge tone="brown">{source.harness}</Badge>
              </dd>
            </div>
          ) : null}
          {source.session_id ? (
            <div className="meta-row">
              <dt>{t('memory.sourceSession')}</dt>
              <dd className="source-session-val">
                {source.session_accessible ? (
                  <>
                    <Link to={`/injections/${source.session_id}`} title={source.session_id}>
                      {t('memory.sourceSessionOpen')}
                    </Link>
                    <span className="mono small muted" title={source.session_id}>
                      {shortId(source.session_id)}
                    </span>
                  </>
                ) : (
                  <>
                    <span className="mono small muted" title={source.session_id}>
                      {shortId(source.session_id)}
                    </span>
                    <Badge tone="muted">{t('memory.sourceSessionRestricted')}</Badge>
                  </>
                )}
              </dd>
            </div>
          ) : null}
          {source.repo ? (
            <div className="meta-row">
              <dt>{t('memory.sourceRepo')}</dt>
              <dd className="mono small">{source.repo}</dd>
            </div>
          ) : null}
          {source.branch ? (
            <div className="meta-row">
              <dt>{t('memory.sourceBranch')}</dt>
              <dd className="mono small">{source.branch}</dd>
            </div>
          ) : null}
          {source.commit ? (
            <div className="meta-row">
              <dt>{t('memory.sourceCommit')}</dt>
              <dd>
                <code className="commit-sha" title={source.commit}>
                  {shortCommit(source.commit)}
                </code>
              </dd>
            </div>
          ) : null}
          {source.cwd ? (
            <div className="meta-row">
              <dt>{t('memory.sourceCwd')}</dt>
              <dd className="mono small">{source.cwd}</dd>
            </div>
          ) : null}
          {hasExcerptBlock ? (
            <div className="meta-row meta-block">
              <dt>{t('memory.sourceExcerpt')}</dt>
              <dd>
                {source.excerpt ? (
                  <>
                    <blockquote className="excerpt">{source.excerpt}</blockquote>
                    {source.excerpt.includes('[REDACTED:') ? <p className="muted small excerpt-redacted">{t('memory.sourceExcerptRedacted')}</p> : null}
                  </>
                ) : source.excerpt_status === 'expired' ? (
                  <p className="excerpt-note muted small">{t('memory.sourceExcerptExpired')}</p>
                ) : (
                  <p className="excerpt-note muted small">{t('memory.sourceExcerptRestricted')}</p>
                )}
              </dd>
            </div>
          ) : null}
        </dl>
      ) : (
        <p className="muted small">{t('memory.noSource')}</p>
      )}
    </section>
  )
}

// ---- promotion -------------------------------------------------------------

function PromotionLink({ r, projects }: { r: PromotionRef; projects: ProjectWithPerms[] }) {
  const { t } = useI18n()
  const name = projects.find((p) => p.id === r.project_id)?.name
  return (
    <span>
      <Link to={`/memories/${r.memory_id}`}>{name ? t('promote.inProject', { project: name }) : t('promote.otherProject')}</Link>{' '}
      <span className="muted small">
        <Time iso={r.at} />
      </span>
    </span>
  )
}

function PromoteDialog({
  memory,
  targets,
  canArchive,
  open,
  onOpenChange,
}: {
  memory: Memory
  targets: ProjectWithPerms[]
  canArchive: boolean
  open: boolean
  onOpenChange: (o: boolean) => void
}) {
  const { t } = useI18n()
  const qc = useQueryClient()
  const toast = useToast()
  const navigate = useNavigate()
  const [projectId, setProjectId] = useState('')
  const [archiveSource, setArchiveSource] = useState(false)
  const [reason, setReason] = useState('')
  const target = projectId || targets[0]?.id || ''
  const promote = useMutation({
    mutationFn: () => memories.promote(memory.id, { project_id: target, ...(archiveSource ? { archive_source: true } : {}), ...(reason.trim() ? { reason: reason.trim() } : {}) }),
    onSuccess: (res) => {
      qc.setQueryData(qk.memory(res.source.id), res.source)
      qc.setQueryData(qk.memory(res.memory.id), res.memory)
      invalidateMemory(qc, memory.id)
      onOpenChange(false)
      toast(t('promote.done', { project: targets.find((p) => p.id === target)?.name ?? '' }))
      navigate(`/memories/${res.memory.id}`)
    },
  })
  return (
    <Modal
      open={open}
      onOpenChange={(o) => {
        if (!o) promote.reset()
        onOpenChange(o)
      }}
      title={t('promote.title')}
      description={t('promote.body')}
    >
      <form
        onSubmit={(e) => {
          e.preventDefault()
          if (target) promote.mutate()
        }}
        noValidate
      >
        <blockquote className="excerpt">{summary(memory.content, 240)}</blockquote>
        <Field label={t('promote.target')} error={fieldError(t, promote.error, 'project_id')}>
          {({ id, describedBy, invalid }) => (
            <select id={id} value={target} onChange={(e) => setProjectId(e.target.value)} aria-invalid={invalid || undefined} aria-describedby={describedBy}>
              {targets.map((p) => (
                <option key={p.id} value={p.id}>
                  {p.name}
                </option>
              ))}
            </select>
          )}
        </Field>
        <label className="check">
          <input type="checkbox" checked={archiveSource} onChange={(e) => setArchiveSource(e.target.checked)} disabled={!canArchive} />
          {t('promote.archiveSource')}
        </label>
        <p className="help">{t('promote.archiveHelp')}</p>
        <Field label={t('common.reason')} optional>
          {({ id }) => <input id={id} value={reason} onChange={(e) => setReason(e.target.value)} placeholder={t('common.reasonPlaceholder')} />}
        </Field>
        {promote.isError && !isFieldError(promote.error, ['project_id']) ? (
          <p className="field-error" role="alert">
            {errorMessage(t, promote.error)}
          </p>
        ) : null}
        <div className="dialog-actions">
          <button type="button" className="btn" onClick={() => onOpenChange(false)}>
            {t('common.cancel')}
          </button>
          <button type="submit" className="btn btn-primary" disabled={!target || promote.isPending}>
            {promote.isPending ? t('common.saving') : t('promote.confirm')}
          </button>
        </div>
      </form>
    </Modal>
  )
}

// ---- version history --------------------------------------------------------

const FIELDS = ['kind', 'mode', 'trust', 'status'] as const

function History({ memory, canRestore }: { memory: Memory; canRestore: boolean }) {
  const { t } = useI18n()
  const versions = useVersions(memory.id)
  const agents = useAgents()
  const me = useMe()
  const qc = useQueryClient()
  const toast = useToast()
  const fromName = useId()
  const toName = useId()
  const [from, setFrom] = useState<number | null>(null)
  const [to, setTo] = useState<number | null>(null)
  const [restoring, setRestoring] = useState<MemoryVersion | null>(null)

  const list = useMemo(() => versions.data ?? [], [versions.data])
  const latest = list[0]?.version
  // Default comparison: previous version -> newest.
  const effFrom = from ?? list[1]?.version ?? list[0]?.version ?? null
  const effTo = to ?? latest ?? null
  const a = list.find((v) => v.version === effFrom)
  const b = list.find((v) => v.version === effTo)

  return (
    <section className="card" aria-labelledby="history-title">
      <div className="card-head">
        <h2 id="history-title">{t('history.title')}</h2>
      </div>
      {versions.isPending ? (
        <Loading />
      ) : versions.isError ? (
        <ErrorState error={versions.error} onRetry={() => void versions.refetch()} />
      ) : list.length === 0 ? (
        <p className="muted">{t('history.empty')}</p>
      ) : (
        <>
          <ol className="timeline">
            {list.map((v) => (
              <li key={v.id} className={`tl-item tl-${v.op}`}>
                <span className="tl-dot" aria-hidden="true" />
                <div className="tl-body">
                  <div className="tl-head">
                    <strong>{t('memory.version', { n: v.version })}</strong>
                    <Badge tone={v.op === 'archive' || v.op === 'delete' ? 'muted' : v.op === 'restore' ? 'indigo' : v.op === 'approve' || v.op === 'confirm' ? 'green' : v.op === 'reject' ? 'red' : 'brown'}>
                      {labelVersionOp(t, v.op)}
                    </Badge>
                    {v.version === memory.version ? <Badge tone="green">{t('history.current')}</Badge> : null}
                    <span className="muted small">{actorDisplay(t, v.actor, v.actor_name, agents.data, me.data?.principal.user_id)}</span>
                    <span className="muted small">
                      <Time iso={v.created_at} />
                    </span>
                  </div>
                  {v.reason ? <p className="tl-reason">“{v.reason}”</p> : null}
                  <p className="tl-snippet small">{summary(v.snapshot.content, 140)}</p>
                  <div className="tl-controls">
                    <label className="check small">
                      <input type="radio" name={fromName} checked={effFrom === v.version} onChange={() => setFrom(v.version)} aria-label={t('history.fromLabel', { n: v.version })} />
                      {t('history.from')}
                    </label>
                    <label className="check small">
                      <input type="radio" name={toName} checked={effTo === v.version} onChange={() => setTo(v.version)} aria-label={t('history.toLabel', { n: v.version })} />
                      {t('history.to')}
                    </label>
                    {canRestore && v.version !== memory.version && v.op !== 'delete' ? (
                      <button type="button" className="btn btn-sm" onClick={() => setRestoring(v)} aria-label={t('history.restoreLabel', { n: v.version })}>
                        {t('history.restore')}
                      </button>
                    ) : null}
                  </div>
                </div>
              </li>
            ))}
          </ol>

          <div className="compare" aria-live="polite">
            <h3>{t('history.compare')}</h3>
            {a && b && a.version !== b.version ? (
              <>
                <p className="small muted">{t('history.diffTitle', { a: a.version, b: b.version })}</p>
                <ul className="field-changes">
                  {FIELDS.filter((f) => a.snapshot[f] !== b.snapshot[f]).map((f) => (
                    <li key={f}>
                      {t('history.field', {
                        field: t(`filter.${f}`),
                        from: labelByPrefix(t, f, a.snapshot[f]),
                        to: labelByPrefix(t, f, b.snapshot[f]),
                      })}
                    </li>
                  ))}
                </ul>
                <DiffView before={a.snapshot.content} after={b.snapshot.content} label={t('history.diffTitle', { a: a.version, b: b.version })} />
              </>
            ) : (
              <p className="muted small">{t('history.pickTwo')}</p>
            )}
          </div>
        </>
      )}

      <ConfirmDialog
        open={restoring !== null}
        onOpenChange={(o) => !o && setRestoring(null)}
        title={t('history.restoreTitle', { n: restoring?.version ?? 0 })}
        body={t('history.restoreBody', { n: restoring?.version ?? 0 })}
        confirmLabel={t('history.restore')}
        onConfirm={async () => {
          const v = restoring!.version
          const m = (await memories.restore(memory.id, v)).memory
          qc.setQueryData(qk.memory(memory.id), m)
          invalidateMemory(qc, memory.id)
          setFrom(null)
          setTo(null)
          toast(t('history.restored', { n: v }))
        }}
      />
    </section>
  )
}
