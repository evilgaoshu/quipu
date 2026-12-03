import { useId, useMemo } from 'react'
import { Link, useParams } from 'react-router'
import { isApiError } from '../api/client'
import { useMemoriesByIds, useSession } from '../api/queries'
import type { DroppedCandidate, ExtractionAction, ExtractionRun, Injection, InjectionItem, MemoryKind, MemoryStatus, SessionDetail } from '../api/types'
import { Badge, Empty, ErrorState, KindBadge, Loading, ModeBadge, PageHeader, Section, Time } from '../components/ui'
import { useI18n } from '../i18n'
import {
  labelExtractionAction,
  labelExtractionNote,
  labelExtractionOp,
  labelExtractionStatus,
  labelHitVia,
  labelRedactionType,
  labelSearchMode,
} from '../i18n/labels'
import { useCurrentProject } from '../lib/currentProject'
import { budgetSegments, explainItem, extraSignals } from '../lib/injection'
import { shortCommit, summary } from '../lib/util'
import { useTitle } from '../lib/useTitle'
import { extractionState, RepoBranch } from './InjectionsPage'

interface MemorySummary {
  content: string
  kind: MemoryKind
  status?: MemoryStatus
}
type MemoryLookup = Map<string, MemorySummary | 'missing' | 'loading'>

/**
 * Summaries of every memory the session refers to. Injections carry their
 * own, for injected and dropped memories alike (`memories`, v0.3);
 * extraction results and older log entries are filled in with one batch
 * request.
 */
function useMemoryLookup(log: Injection[], runs: ExtractionRun[]): MemoryLookup {
  const { known, wanted } = useMemo(() => {
    const known = new Map<string, MemorySummary | 'missing'>()
    const wanted = new Set<string>()
    for (const inj of log) {
      const ms = inj.memories
      const ids = [...(inj.details?.items ?? []), ...(inj.details?.dropped ?? [])].map((x) => x.id)
      for (const id of ids) {
        // Log entries without the map (pre-v0.3 mocks/servers) are fetched below.
        if (!ms) wanted.add(id)
        else if (ms[id]) known.set(id, ms[id]!)
        else if (!known.has(id)) known.set(id, 'missing')
      }
    }
    for (const run of runs) for (const r of run.results ?? []) if (r.memory_id) wanted.add(r.memory_id)
    for (const id of known.keys()) if (known.get(id) !== 'missing') wanted.delete(id)
    return { known, wanted: [...wanted] }
  }, [log, runs])
  const fetched = useMemoriesByIds(wanted)
  return useMemo(() => {
    const m: MemoryLookup = new Map(known)
    const found = new Map((fetched.data ?? []).map((x) => [x.id, x]))
    for (const id of wanted) {
      const f = found.get(id)
      if (f) m.set(id, { content: f.content, kind: f.kind, status: f.status })
      else if (!m.has(id) || m.get(id) === 'missing') m.set(id, fetched.isPending ? 'loading' : 'missing')
    }
    return m
  }, [known, wanted, fetched.data, fetched.isPending])
}

export function SessionPage() {
  const { id = '' } = useParams()
  const { t } = useI18n()
  const session = useSession(id)
  useTitle(session.data ? t('session.titleFor', { agent: session.data.agent_name }) : t('session.title'))
  if (session.isPending) return <Loading />
  if (session.isError) {
    if (isApiError(session.error) && session.error.isNotFound) {
      return (
        <>
          <PageHeader title={t('session.title')} />
          <Empty title={t('session.notFound')} action={<Link className="btn" to="/injections">{t('session.back')}</Link>} />
        </>
      )
    }
    return <ErrorState error={session.error} onRetry={() => void session.refetch()} />
  }
  return <SessionView s={session.data} />
}

function SessionView({ s }: { s: SessionDetail }) {
  const { t, formatNumber } = useI18n()
  const { projects } = useCurrentProject()
  const names = useMemo(() => new Map(projects.map((p) => [p.id, p.name])), [projects])
  // Chronological: the log reads like the session did.
  const log = useMemo(() => [...s.injection_log].sort((a, b) => a.created_at.localeCompare(b.created_at)), [s.injection_log])
  const lookup = useMemoryLookup(log, s.extraction_runs)
  const ex = extractionState(s)
  const injectedTokens = log.reduce((n, i) => n + (i.tokens || 0), 0)
  const projectName = (id?: string) => (id ? (names.get(id) ?? id) : undefined)

  return (
    <>
      <p className="crumb">
        <Link to="/injections">← {t('session.back')}</Link>
      </p>
      <PageHeader title={t('session.titleFor', { agent: s.agent_name || t('source.unknownAgent') })}>
        <div className="badges">
          <Badge tone="brown">{s.harness}</Badge>
          {s.ended_at ? <Badge tone="muted">{t('sessions.ended')}</Badge> : <Badge tone="green">{t('sessions.open')}</Badge>}
          <RepoBranch repo={s.repo} branch={s.branch} />
          {s.commit ? (
            <code className="commit-sha" title={s.commit}>
              {shortCommit(s.commit)}
            </code>
          ) : null}
        </div>
      </PageHeader>

      <div className="detail-grid">
        <div className="detail-main">
          <Section title={t('session.injections')} description={t('session.injectionsHelp')}>
            {log.length === 0 ? (
              <p className="muted">{t('session.noInjections')}</p>
            ) : (
              <ol className="inj-timeline">
                {log.map((inj, i) => (
                  <InjectionEntry key={inj.id} inj={inj} n={i + 1} lookup={lookup} projectName={projectName} multiProject={new Set(inj.details?.items?.map((x) => x.project_id)).size > 1} />
                ))}
              </ol>
            )}
          </Section>
          <Section title={t('session.extraction')} description={t('session.extractionHelp')}>
            {s.extraction_runs.length === 0 ? (
              <p className="muted">{t('session.noRuns')}</p>
            ) : (
              <div className="stack">
                {s.extraction_runs.map((run) => (
                  <RunCard key={run.id} run={run} lookup={lookup} projectName={projectName} />
                ))}
              </div>
            )}
          </Section>
        </div>

        <aside className="detail-side">
          <section className="card" aria-labelledby="session-facts">
            <h2 id="session-facts">{t('session.details')}</h2>
            <dl className="meta">
              <dt>{t('sessions.agent')}</dt>
              <dd>{s.agent_id ? <Link to={`/agents/${s.agent_id}`}>{s.agent_name || s.agent_id}</Link> : '—'}</dd>
              <dt>{t('memory.sourceRepo')}</dt>
              <dd className="mono small">{s.repo || '—'}</dd>
              <dt>{t('memory.sourceBranch')}</dt>
              <dd className="mono small">{s.branch || '—'}</dd>
              {s.commit ? (
                <>
                  <dt>{t('memory.sourceCommit')}</dt>
                  <dd>
                    <code className="commit-sha" title={s.commit}>
                      {shortCommit(s.commit)}
                    </code>
                  </dd>
                </>
              ) : null}
              <dt>{t('memory.sourceCwd')}</dt>
              <dd className="mono small">{s.cwd || '—'}</dd>
              <dt>{t('session.project')}</dt>
              <dd>{s.project_id ? <Link to={`/projects/${s.project_id}`}>{projectName(s.project_id)}</Link> : '—'}</dd>
              {s.personal_project_id && s.personal_project_id !== s.project_id ? (
                <>
                  <dt>{t('session.personalProject')}</dt>
                  <dd>
                    <Link to={`/projects/${s.personal_project_id}`}>{projectName(s.personal_project_id)}</Link>
                  </dd>
                </>
              ) : null}
              <dt>{t('session.externalId')}</dt>
              <dd className="mono small">{s.external_id}</dd>
              <dt>{t('sessions.col.started')}</dt>
              <dd>
                <Time iso={s.started_at} />
              </dd>
              <dt>{t('sessions.col.lastSeen')}</dt>
              <dd>
                <Time iso={s.last_seen_at} />
              </dd>
              {s.ended_at ? (
                <>
                  <dt>{t('sessions.ended')}</dt>
                  <dd>
                    <Time iso={s.ended_at} />
                  </dd>
                </>
              ) : null}
            </dl>
            <dl className="stats stats-2">
              <div>
                <dt>{t('sessions.col.events')}</dt>
                <dd>{formatNumber(s.events.count)}</dd>
              </div>
              <div>
                <dt>{t('sessions.col.injections')}</dt>
                <dd>{formatNumber(log.length)}</dd>
              </div>
              <div>
                <dt>{t('session.injectedTokens')}</dt>
                <dd>{formatNumber(injectedTokens)}</dd>
              </div>
              <div>
                <dt>{t('session.runs')}</dt>
                <dd>{formatNumber(s.extraction_runs.length)}</dd>
              </div>
            </dl>
            {s.last_extraction?.status === 'failed' ? (
              <div className="alert alert-error small" role="note">
                <p className="alert-title">{t('sessions.lastFailed')}</p>
                {s.last_extraction.error ? <p>{s.last_extraction.error}</p> : null}
              </div>
            ) : null}
            <p className="small">
              <Badge tone={ex.tone}>{t(ex.key, ex.vars)}</Badge>{' '}
              {s.events.unextracted_tokens ? <span className="muted">{t('session.unextractedTokens', { n: formatNumber(s.events.unextracted_tokens) })}</span> : null}
            </p>
          </section>
        </aside>
      </div>
    </>
  )
}

// ---- one injection ----------------------------------------------------------

function InjectionEntry({
  inj,
  n,
  lookup,
  projectName,
  multiProject,
}: {
  inj: Injection
  n: number
  lookup: MemoryLookup
  projectName: (id?: string) => string | undefined
  multiProject: boolean
}) {
  const { t, formatNumber } = useI18n()
  const headingId = useId()
  const d = inj.details ?? { budget: 0, tokens: inj.tokens, chars: 0, items: [] }
  const items = d.items ?? []
  return (
    <li className={`inj inj-${inj.event}`}>
      <span className="tl-dot" aria-hidden="true" />
      <div className="inj-body">
        <h3 className="inj-head" id={headingId}>
          <Badge tone={inj.event === 'session-start' ? 'indigo' : 'ochre'} solid>
            {t(inj.event === 'session-start' ? 'inj.event.start' : 'inj.event.prompt')}
          </Badge>
          <span className="inj-count">{items.length === 1 ? t('inj.summaryOne', { tokens: formatNumber(d.tokens || inj.tokens) }) : t('inj.summary', { n: items.length, tokens: formatNumber(d.tokens || inj.tokens) })}</span>
          <span className="muted small">
            #{n} · <Time iso={inj.created_at} />
          </span>
          {d.mode ? <Badge tone={d.mode === 'hybrid' ? 'indigo' : 'muted'}>{labelSearchMode(t, d.mode)}</Badge> : null}
        </h3>
        {inj.query ? (
          <blockquote className="excerpt inj-query">
            <span className="sr-only">{t('inj.prompt')}: </span>
            {inj.query}
          </blockquote>
        ) : null}
        {inj.event === 'prompt' && d.min_score ? (
          <p className="threshold small muted">{t('inj.threshold', { score: d.min_score.toFixed(2), pct: Math.round(d.min_score * 100) })}</p>
        ) : null}
        <BudgetBar inj={inj} />
        {d.pinned_over_budget ? (
          <p className="alert alert-warn small" role="note">
            {d.pinned_over_budget === 1 ? t('inj.pinnedOverOne') : t('inj.pinnedOver', { n: d.pinned_over_budget })}
          </p>
        ) : null}
        <ol className="inj-items">
          {items.map((it) => (
            <InjectedMemory
              key={it.id}
              event={inj.event}
              item={it}
              memory={lookup.get(it.id)}
              hit={inj.memories?.[it.id]?.hit}
              project={multiProject ? projectName(it.project_id) : undefined}
            />
          ))}
        </ol>
        <Dropped inj={inj} lookup={lookup} />
      </div>
    </li>
  )
}

const DROP_REASON = {
  budget: 'inj.drop.budget',
  limit: 'inj.drop.limit',
  char_cap: 'inj.drop.char_cap',
  in_rules_file: 'inj.drop.in_rules_file',
} as const

/** Candidates that were ranked but left out, and why (details.dropped, v0.3). */
function Dropped({ inj, lookup }: { inj: Injection; lookup: MemoryLookup }) {
  const { t, formatNumber } = useI18n()
  const d = inj.details
  const dropped: DroppedCandidate[] = d?.dropped ?? []
  const n = Math.max(d?.skipped ?? 0, dropped.length)
  if (!n) return null
  const text = n === 1 ? t('inj.skippedOne') : t('inj.skipped', { n })
  if (!dropped.length) return <p className="muted small">{text}</p>
  return (
    <details className="dropped">
      <summary>{text}</summary>
      <ul>
        {dropped.map((c) => {
          const m = lookup.get(c.id)
          return (
            <li key={c.id}>
              <span>
                {m === 'missing' ? (
                  <span className="muted">
                    {t('inj.memoryGone')} <span className="mono small">{c.id}</span>
                  </span>
                ) : (
                  <Link to={`/memories/${c.id}`}>{typeof m === 'object' ? summary(m.content, 140) : <span className="mono small">{c.id}</span>}</Link>
                )}
              </span>
              <span className="badges">
                <ModeBadge mode={c.mode} />
                <Badge tone="muted">{t('inj.tokens', { n: formatNumber(c.tokens) })}</Badge>
                {c.score ? <span className="muted small">{t('inj.dropScore', { score: c.score.toFixed(inj.event === 'prompt' ? 3 : 2) })}</span> : null}
              </span>
              <span className="small">{t(DROP_REASON[c.reason] ?? 'inj.drop.other', { tokens: formatNumber(c.tokens) })}</span>
            </li>
          )
        })}
      </ul>
    </details>
  )
}

function BudgetBar({ inj }: { inj: Injection }) {
  const { t, formatNumber } = useI18n()
  const d = inj.details
  if (!d || !d.budget) return null
  const { segments, usedPct, overhead } = budgetSegments(d)
  return (
    <div className="budget">
      <p className="budget-label small">
        {t('inj.budget', { used: formatNumber(d.tokens), budget: formatNumber(d.budget), pct: usedPct })}
        {d.chars ? <span className="muted"> · {t('inj.chars', { n: formatNumber(d.chars) })}</span> : null}
      </p>
      <div className="budget-bar" aria-hidden="true">
        {segments.map((s) => (
          <span key={s.id} className={`seg seg-${s.mode}`} style={{ width: `${s.pct}%` }} title={t('inj.tokens', { n: formatNumber(s.tokens) })} />
        ))}
      </div>
      <p className="budget-legend small muted" aria-hidden="true">
        {segments.some((s) => s.mode === 'pinned') ? (
          <span>
            <span className="swatch seg-pinned" /> {t('mode.pinned')}
          </span>
        ) : null}
        {segments.some((s) => s.mode === 'auto') ? (
          <span>
            <span className="swatch seg-auto" /> {t('mode.auto')}
          </span>
        ) : null}
        {overhead ? (
          <span>
            <span className="swatch seg-overhead" /> {t('inj.overhead', { n: overhead })}
          </span>
        ) : null}
        <span>
          <span className="swatch seg-free" /> {t('inj.free', { n: formatNumber(Math.max(0, d.budget - d.tokens)) })}
        </span>
      </p>
    </div>
  )
}

function InjectedMemory({
  event,
  item,
  memory,
  hit,
  project,
}: {
  event: Injection['event']
  item: InjectionItem
  memory: MemorySummary | 'missing' | 'loading' | undefined
  hit?: { at: string; via: 'transcript' | 'mcp' } | undefined
  project?: string | undefined
}) {
  const { t } = useI18n()
  const reasons = explainItem(event, item)
  const extras = extraSignals(item)
  const m = typeof memory === 'object' ? memory : undefined
  return (
    <li className="inj-item">
      <div className="inj-item-head">
        <span className={`swatch seg-${item.mode}`} aria-hidden="true" />
        {memory === 'missing' ? (
          <span className="muted">
            {t('inj.memoryGone')} <span className="mono small">{item.id}</span>
          </span>
        ) : (
          <Link to={`/memories/${item.id}`} className="row-link">
            {m ? summary(m.content, 160) : <span className="mono small">{item.id}</span>}
          </Link>
        )}
      </div>
      <div className="badges">
        {m ? <KindBadge kind={m.kind} /> : null}
        <ModeBadge mode={item.mode} />
        <Badge tone="muted">{t('inj.tokens', { n: item.tokens })}</Badge>
        {hit ? (
          <Badge tone="green" title={t('hit.help')}>
            {labelHitVia(t, hit.via)}
          </Badge>
        ) : null}
        {project ? <span className="muted small">{project}</span> : null}
      </div>
      <div className="why">
        <p className="why-label small">{t('why.label')}</p>
        <ul className="why-list">
          {reasons.map((r) => (
            <li key={r.key} className={`why-${r.tone}`}>
              {t(r.key, r.vars)}
              {r.points ? <span className="why-points"> {r.points}</span> : null}
            </li>
          ))}
        </ul>
        {event === 'session-start' && item.mode === 'auto' ? <p className="muted small why-score">{t('why.score', { score: item.score.toFixed(2) })}</p> : null}
        {reasons.length === 0 && item.reason ? <p className="small">{item.reason}</p> : null}
        {extras.length ? (
          <div className="signals">
            {extras.map(([k, v]) => (
              <span key={k} className="signal">
                {k}={v}
              </span>
            ))}
          </div>
        ) : null}
      </div>
    </li>
  )
}

// ---- extraction runs ---------------------------------------------------------

const ACTION_TONE: Record<ExtractionAction, string> = {
  created: 'green',
  pending_review: 'ochre',
  update_proposed: 'indigo',
  archive_proposed: 'muted',
  duplicate: 'brown',
  skipped: 'muted',
}

function RunCard({ run, lookup, projectName }: { run: ExtractionRun; lookup: MemoryLookup; projectName: (id?: string) => string | undefined }) {
  const { t, formatNumber } = useI18n()
  const results = run.results ?? []
  const headingId = useId()
  return (
    <article className="run" aria-labelledby={headingId}>
      <h3 className="run-head" id={headingId}>
        <Badge tone={run.status === 'ok' ? 'green' : run.status === 'failed' ? 'red' : 'muted'} solid>
          {labelExtractionStatus(t, run.status)}
        </Badge>
        <Time iso={run.created_at} />
        <span className="muted small">{t('run.range', { from: run.from_seq, to: run.to_seq })}</span>
      </h3>
      <p className="run-stats small muted">
        {run.model ? <span className="mono">{run.model}</span> : null}
        <span>{t('run.tokens', { input: formatNumber(run.input_tokens), output: formatNumber(run.output_tokens) })}</span>
        <span>{t('run.duration', { s: (run.duration_ms / 1000).toFixed(1) })}</span>
        <span>{t('run.calls', { chunks: run.chunks, calls: run.llm_calls })}</span>
      </p>
      {run.error ? (
        <p className="alert alert-error small" role="note">
          {run.error}
        </p>
      ) : null}
      {results.length === 0 ? (
        <p className="muted small">{t('run.noResults')}</p>
      ) : (
        <div className="table-wrap">
          <table className="table">
            <caption className="sr-only">{t('run.caption')}</caption>
            <thead>
              <tr>
                <th scope="col">{t('run.col.outcome')}</th>
                <th scope="col">{t('run.col.memory')}</th>
                <th scope="col">{t('run.col.project')}</th>
                <th scope="col">{t('run.col.note')}</th>
              </tr>
            </thead>
            <tbody>
              {results.map((r, i) => {
                const m = r.memory_id ? lookup.get(r.memory_id) : undefined
                return (
                  <tr key={i}>
                    <td className="nowrap">
                      <Badge tone={ACTION_TONE[r.action] ?? 'muted'}>{labelExtractionAction(t, r.action)}</Badge>
                      {r.op !== 'add' ? <div className="muted small">{labelExtractionOp(t, r.op)}</div> : null}
                    </td>
                    <td className="cell-content">
                      {r.memory_id && m !== 'missing' ? (
                        <Link to={`/memories/${r.memory_id}`} className="row-link">
                          {summary(r.content || (typeof m === 'object' ? m.content : r.memory_id), 160)}
                        </Link>
                      ) : (
                        <span>{summary(r.content, 160)}</span>
                      )}
                      <div className="badges">
                        {r.kind ? <KindBadge kind={r.kind} /> : null}
                        {r.mode ? <ModeBadge mode={r.mode} /> : null}
                        {r.review_id ? (
                          <Link to="/reviews" className="small">
                            {t('run.openReview')}
                          </Link>
                        ) : null}
                        {r.redactions?.length ? (
                          <Badge tone="red">{t('run.redacted', { types: r.redactions.map((x) => labelRedactionType(t, x)).join(', ') })}</Badge>
                        ) : null}
                      </div>
                    </td>
                    <td className="small">{projectName(r.project_id) ?? '—'}</td>
                    <td className="small">
                      {r.note ? <div>{labelExtractionNote(t, r.note)}</div> : null}
                      {r.reason ? <div className="muted">{r.reason}</div> : null}
                    </td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        </div>
      )}
    </article>
  )
}
