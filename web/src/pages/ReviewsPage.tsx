import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useEffect, useId, useRef, useState } from 'react'
import { Link, useSearchParams } from 'react-router'
import { reviews } from '../api/endpoints'
import { qk, useAgents, useMe, useMemoriesByIds, useReviews } from '../api/queries'
import type { Memory, Review, ReviewStatus } from '../api/types'
import { DiffView } from '../components/DiffView'
import { useToast } from '../components/Toast'
import { Badge, Empty, ErrorState, KindBadge, Loading, ModeBadge, PageHeader, Time } from '../components/ui'
import { useI18n } from '../i18n'
import { labelReviewAction, labelReviewStatus } from '../i18n/labels'
import { useCurrentProject } from '../lib/currentProject'
import { actorDisplay, actorLabel, errorMessage, summary } from '../lib/util'
import { useTitle } from '../lib/useTitle'

const ACTION_TONE: Record<string, string> = { add: 'green', update: 'indigo', archive: 'muted', unarchive: 'ochre', delete: 'red', restore: 'ochre' }

function ReviewCard({ review, projectName, highlighted = false }: { review: Review; projectName: string; highlighted?: boolean }) {
  const { t, lang } = useI18n()
  const qc = useQueryClient()
  const toast = useToast()
  const agents = useAgents()
  const me = useMe()
  const noteId = useId()
  const editId = useId()
  const cardRef = useRef<HTMLElement>(null)
  useEffect(() => {
    if (highlighted) cardRef.current?.scrollIntoView?.({ behavior: 'smooth', block: 'center' })
  }, [highlighted])
  // For `add`, current is the pending memory itself; show it as new content.
  const current = review.action === 'add' ? null : (review.current ?? null)
  const proposedContent = review.proposed?.content ?? current?.content ?? ''
  const [note, setNote] = useState('')
  const [editing, setEditing] = useState(false)
  const [edited, setEdited] = useState(proposedContent)
  const supersedes = review.action === 'add' ? (review.proposed?.supersedes ?? []) : []
  const related = review.action === 'add' ? (review.proposed?.related ?? []) : []
  const [linkOnly, setLinkOnly] = useState(false)

  const done = (msg: string) => {
    void qc.invalidateQueries({ queryKey: qk.reviewsAll })
    void qc.invalidateQueries({ queryKey: qk.memoriesAll })
    if (review.memory_id) void qc.invalidateQueries({ queryKey: qk.memory(review.memory_id) })
    toast(msg)
  }
  const approve = useMutation({
    mutationFn: () => {
      const body: { note?: string; edited_content?: string; supersede?: boolean } = {}
      if (note.trim()) body.note = note.trim()
      if (linkOnly && supersedes.length) body.supersede = false
      if (editing && edited.trim() !== proposedContent) body.edited_content = edited.trim()
      return reviews.approve(review.id, body)
    },
    onSuccess: () => done(t('review.approved')),
    onError: (e) => toast(errorMessage(t, e), 'error'),
  })
  const reject = useMutation({
    mutationFn: () => reviews.reject(review.id, note.trim() ? { note: note.trim() } : {}),
    onSuccess: () => done(t('review.rejected')),
    onError: (e) => toast(errorMessage(t, e), 'error'),
  })
  const busy = approve.isPending || reject.isPending
  const action = labelReviewAction(t, review.action)
  const headingId = useId()
  const p = review.proposed ?? {}
  const showsContent = review.action === 'add' || review.action === 'update' || review.action === 'restore'
  const decided = review.status !== 'pending'
  const meId = me.data?.principal.user_id

  return (
    <article
      ref={cardRef}
      className={`card review${highlighted ? ' review-highlighted' : ''}`}
      aria-labelledby={headingId}
      data-review-id={review.id}
      data-highlighted={highlighted ? 'true' : undefined}
    >
      <header className="review-head">
        <h2 id={headingId} className="review-title">
          <Badge tone={ACTION_TONE[review.action] ?? 'muted'} solid>
            {action}
          </Badge>{' '}
          <span>{projectName}</span>
        </h2>
        <div className="muted small review-meta">
          <span>{t('review.proposedBy', { actor: review.proposer_name || actorLabel(t, review.proposed_by, agents.data, meId) })}</span>
          <span aria-hidden="true">·</span>
          <Time iso={review.created_at} />
          {review.memory_id ? (
            <>
              <span aria-hidden="true">·</span>
              <Link to={`/memories/${review.memory_id}`}>{t('review.openMemory')}</Link>
            </>
          ) : null}
        </div>
      </header>

      <p className="review-reason">{review.reason ? `“${review.reason}”` : <span className="muted">{t('review.noReason')}</span>}</p>
      {review.stale ? (
        <p className="alert alert-warn small" role="note">
          {t('review.stale')}
        </p>
      ) : null}

      {(p.kind && current && p.kind !== current.kind) || (p.mode && current && p.mode !== current.mode) ? (
        <ul className="field-changes">
          {p.kind && current && p.kind !== current.kind ? (
            <li>
              {t('filter.kind')}
              {lang === 'zh' ? '：' : ': '}
              <KindBadge kind={current.kind} /> → <KindBadge kind={p.kind} />
            </li>
          ) : null}
          {p.mode && current && p.mode !== current.mode ? (
            <li>
              {t('filter.mode')}
              {lang === 'zh' ? '：' : ': '}
              <ModeBadge mode={current.mode} /> → <ModeBadge mode={p.mode} />
            </li>
          ) : null}
        </ul>
      ) : null}

      {showsContent ? (
        current && p.content === undefined && !editing ? (
          <div className="review-diff">
            <p className="small muted">{t('review.current')}</p>
            <blockquote className="excerpt">{current.content}</blockquote>
          </div>
        ) : current ? (
          <div className="review-diff">
            <p className="small muted">{t('review.diff')}</p>
            <DiffView before={current.content} after={editing ? edited : proposedContent} label={t('review.diff')} />
          </div>
        ) : (
          <div className="review-diff">
            <p className="small muted">
              {t('review.proposed')} {p.kind ? <KindBadge kind={p.kind} /> : null} {p.mode ? <ModeBadge mode={p.mode} /> : null}
            </p>
            <div className="diff">
              <ins>{editing ? edited : proposedContent}</ins>
            </div>
          </div>
        )
      ) : current ? (
        <div className="review-diff">
          <p className="small muted">{t('review.current')}</p>
          <blockquote className="excerpt">{current.content}</blockquote>
          <p className="warn small">{review.action === 'delete' ? t('review.deleteWarning') : t('review.archiveWarning')}</p>
        </div>
      ) : null}

      {supersedes.length || related.length ? (
        <ProposedRelations supersedes={supersedes} related={related} linkOnly={linkOnly} decided={decided} supersede={review.status === 'approved' ? review.supersede : undefined} />
      ) : null}

      {decided ? (
        <div className={`decision decision-${review.status}`}>
          <Badge tone={review.status === 'approved' ? 'green' : review.status === 'rejected' ? 'red' : 'muted'} solid>
            {labelReviewStatus(t, review.status)}
          </Badge>{' '}
          <span className="small">
            {review.decided_by
              ? t('review.decidedBy', { name: actorDisplay(t, { type: 'user', id: review.decided_by }, review.decided_by_name, agents.data, meId) })
              : null}{' '}
            {review.decided_at ? <Time iso={review.decided_at} /> : null}
          </span>
          {review.decision_note ? <p className="review-reason small">“{review.decision_note}”</p> : null}
        </div>
      ) : null}

      {showsContent && !decided ? (
        <label className="check">
          <input
            type="checkbox"
            checked={editing}
            onChange={(e) => {
              setEditing(e.target.checked)
              if (!e.target.checked) setEdited(proposedContent)
            }}
          />
          {t('review.editBefore')}
        </label>
      ) : null}
      {supersedes.length && !decided ? (
        <div className="field">
          <label className="check">
            <input type="checkbox" checked={linkOnly} onChange={(e) => setLinkOnly(e.target.checked)} aria-describedby={`${editId}-linkonly`} />
            {t('review.linkOnly')}
          </label>
          <p className="help" id={`${editId}-linkonly`}>
            {t('review.linkOnlyHelp')}
          </p>
        </div>
      ) : null}
      {editing ? (
        <div className="field">
          <label htmlFor={editId}>{t('review.editedContent')}</label>
          <textarea id={editId} rows={5} value={edited} onChange={(e) => setEdited(e.target.value)} />
        </div>
      ) : null}

      {decided ? null : (
        <>
          <div className="field">
            <label htmlFor={noteId}>
              {t('review.note')} <span className="muted small">({t('common.optional')})</span>
            </label>
            <input id={noteId} value={note} onChange={(e) => setNote(e.target.value)} placeholder={t('review.notePlaceholder')} />
          </div>

          <div className="btn-row">
            <button type="button" className="btn btn-primary" onClick={() => approve.mutate()} disabled={busy || (editing && !edited.trim())}>
              {editing && edited.trim() !== proposedContent ? t('review.approveEdited') : t('review.approve')}
            </button>
            <button type="button" className="btn btn-danger-outline" onClick={() => reject.mutate()} disabled={busy}>
              {t('review.reject')}
            </button>
          </div>
        </>
      )}
    </article>
  )
}

/**
 * The relations an `add` review proposes (recorded when it is approved).
 * For approved reviews, `supersede` is the recorded decision (undefined for
 * approvals made before the server kept it).
 */
function ProposedRelations({ supersedes, related, linkOnly, decided, supersede }: { supersedes: string[]; related: string[]; linkOnly: boolean; decided: boolean; supersede?: boolean }) {
  const { t } = useI18n()
  const found = useMemoriesByIds([...supersedes, ...related])
  const byId = new Map<string, Memory>((found.data ?? []).map((m) => [m.id, m]))
  const item = (id: string) => {
    const m = byId.get(id)
    return (
      <li key={id}>
        <Link to={`/memories/${id}`}>{m ? summary(m.content, 120) : found.isPending ? t('common.loading') : <span className="mono small">{id}</span>}</Link>
      </li>
    )
  }
  const known = decided && supersede !== undefined
  const onlyLinked = decided ? supersede === false : linkOnly
  const asRelated = onlyLinked ? [...supersedes, ...related] : related
  const supersedesLabel = !decided ? 'review.supersedes' : known ? 'review.supersedesApplied' : 'review.supersedesDecided'
  const relatedLabel = !decided ? 'review.related' : known ? 'review.relatedApplied' : 'review.relatedDecided'
  return (
    <div className="proposed-relations">
      {supersedes.length && known && !supersede ? <p className="small muted" style={{ margin: 0 }}>{t('review.linkOnlyApplied')}</p> : null}
      {supersedes.length && !onlyLinked ? (
        <div>
          <p className="small" style={{ margin: 0 }}>
            <strong>{t(supersedesLabel)}</strong> <span className="muted">{t('review.supersedesHelp')}</span>
          </p>
          <ul>{supersedes.map(item)}</ul>
        </div>
      ) : null}
      {asRelated.length ? (
        <div>
          <p className="small" style={{ margin: 0 }}>
            <strong>{t(relatedLabel)}</strong>
          </p>
          <ul>{asRelated.map(item)}</ul>
        </div>
      ) : null}
    </div>
  )
}

export function ReviewsPage() {
  const { t } = useI18n()
  useTitle(t('reviews.title'))
  const { projects } = useCurrentProject()
  const [searchParams] = useSearchParams()
  const highlightId = searchParams.get('highlight') ?? ''
  const [projectId, setProjectId] = useState('')
  const [status, setStatus] = useState<ReviewStatus | 'all'>('pending')
  const list = useReviews(status, projectId || undefined)
  const filterId = useId()
  const statusId = useId()
  const names = new Map(projects.map((p) => [p.id, p.name]))
  const items = list.data?.pages.flatMap((p) => p.items) ?? []

  return (
    <>
      <PageHeader title={t('reviews.title')}>
        {items.length && status === 'pending' ? <p className="muted">{t('reviews.count', { n: items.length + (list.hasNextPage ? '+' : '') })}</p> : null}
      </PageHeader>
      <div className="toolbar">
        <div className="filter">
          <label htmlFor={filterId}>{t('reviews.project')}</label>
          <select id={filterId} value={projectId} onChange={(e) => setProjectId(e.target.value)}>
            <option value="">{t('reviews.allProjects')}</option>
            {projects.map((p) => (
              <option key={p.id} value={p.id}>
                {p.name}
              </option>
            ))}
          </select>
        </div>
        <div className="filter">
          <label htmlFor={statusId}>{t('filter.status')}</label>
          <select id={statusId} value={status} onChange={(e) => setStatus(e.target.value as ReviewStatus | 'all')}>
            {(['pending', 'approved', 'rejected', 'superseded', 'all'] as const).map((s) => (
              <option key={s} value={s}>
                {t(`review.status.${s}`)}
              </option>
            ))}
          </select>
        </div>
      </div>
      {list.isPending ? (
        <Loading />
      ) : list.isError ? (
        <ErrorState error={list.error} onRetry={() => void list.refetch()} />
      ) : items.length === 0 ? (
        status === 'pending' ? <Empty title={t('reviews.empty.title')}>{t('reviews.empty.body')}</Empty> : <Empty title={t('reviews.emptyDecided')} />
      ) : (
        <div className="review-list">
          {items.map((r) => (
            <ReviewCard key={r.id} review={r} projectName={names.get(r.project_id) ?? r.project_id} highlighted={Boolean(highlightId && r.id === highlightId)} />
          ))}
          {list.hasNextPage ? (
            <button type="button" className="btn" onClick={() => void list.fetchNextPage()} disabled={list.isFetchingNextPage}>
              {t('common.loadMore')}
            </button>
          ) : null}
        </div>
      )}
    </>
  )
}
