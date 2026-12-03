// Statistics (v0.3, issue #21): memory counts and activity, injection
// effectiveness and model usage, scoped by projects and a time window
// (docs/api.md "统计").

import { useEffect, useId, useMemo, useRef, useState, type ReactNode } from 'react'
import { Link, useSearchParams } from 'react-router'
import { useMe, useStatsInjections, useStatsOverview, useStatsUsage } from '../api/queries'
import {
  KINDS,
  MODES,
  TRUSTS,
  type ExtractionAction,
  type ExtractionStats,
  type InjectionSummary,
  type ProviderUsage,
  type StatsInjections,
  type StatsOverview,
  type StatsParams,
  type StatsUsage,
  type StatsWriter,
} from '../api/types'
import { BarList, LineChart, Meter, StatTile, useFormatters } from '../components/charts'
import { Badge, ErrorState, KindBadge, Loading, ModeBadge, PageHeader, Section, StatusBadge } from '../components/ui'
import { useI18n, type MessageKey } from '../i18n'
import { labelDecayMode, labelExtractionAction, labelProjectKind } from '../i18n/labels'
import { useCurrentProject } from '../lib/currentProject'
import { summary } from '../lib/util'
import { useTitle } from '../lib/useTitle'

export const WINDOWS = [7, 30, 90, 365] as const

/** Reads the filters from the URL: ?project=a,b&days=30. */
function useStatsParams(): [StatsParams & { days: number }, (next: { project?: string[]; days?: number }) => void] {
  const [params, setParams] = useSearchParams()
  const days = Number(params.get('days'))
  const value = useMemo(() => {
    const ids = (params.get('project') ?? '').split(',').filter(Boolean)
    return { days: (WINDOWS as readonly number[]).includes(days) ? days : 30, ...(ids.length ? { project_id: ids } : {}) }
  }, [params, days])
  const set = (next: { project?: string[]; days?: number }) => {
    const p = new URLSearchParams(params)
    if (next.project !== undefined) {
      if (next.project.length) p.set('project', next.project.join(','))
      else p.delete('project')
    }
    if (next.days !== undefined) {
      if (next.days === 30) p.delete('days')
      else p.set('days', String(next.days))
    }
    setParams(p, { replace: true })
  }
  return [value, set]
}

export function StatsPage() {
  const { t } = useI18n()
  useTitle(t('stats.title'))
  const [params, setParams] = useStatsParams()
  const overview = useStatsOverview(params)
  const injections = useStatsInjections(params)
  const usage = useStatsUsage(params)
  const refreshing = (overview.isPlaceholderData && overview.isFetching) || (injections.isPlaceholderData && injections.isFetching) || (usage.isPlaceholderData && usage.isFetching)

  return (
    <>
      <PageHeader title={t('stats.title')}>
        <p className="muted">{t('stats.intro')}</p>
      </PageHeader>
      <Filters params={params} onChange={setParams} />
      <div className={`stats-page${refreshing ? ' is-refreshing' : ''}`} aria-busy={refreshing || undefined}>
        <Block q={overview}>{(d) => <OverviewSection d={d} />}</Block>
        <Block q={injections}>{(d) => <InjectionsSection d={d} />}</Block>
        <Block q={usage}>{(d) => <UsageSection d={d} filtered={Boolean(params.project_id?.length)} />}</Block>
      </div>
    </>
  )
}

function Block<T>({ q, children }: { q: { data: T | undefined; isPending: boolean; isError: boolean; error: unknown; refetch: () => unknown }; children: (d: T) => ReactNode }) {
  if (q.data !== undefined) return <>{children(q.data)}</>
  if (q.isError) return <ErrorState error={q.error} onRetry={() => void q.refetch()} />
  return <Loading />
}

// ---- filters ------------------------------------------------------------------

function Filters({ params, onChange }: { params: StatsParams & { days: number }; onChange: (n: { project?: string[]; days?: number }) => void }) {
  const { t } = useI18n()
  const { projects } = useCurrentProject()
  const pickerId = useId()
  const pickerRef = useRef<HTMLDetailsElement>(null)
  // Close the project list on Escape or a click elsewhere, like a select.
  useEffect(() => {
    const close = (e: Event) => {
      const el = pickerRef.current
      if (!el?.open) return
      if (e instanceof KeyboardEvent ? e.key === 'Escape' : !el.contains(e.target as Node)) {
        el.open = false
        if (e instanceof KeyboardEvent) el.querySelector('summary')?.focus()
      }
    }
    document.addEventListener('pointerdown', close)
    document.addEventListener('keydown', close)
    return () => {
      document.removeEventListener('pointerdown', close)
      document.removeEventListener('keydown', close)
    }
  }, [])
  // Local copies so the controls answer at once; the URL update that drives
  // the queries runs in a transition.
  const urlProjects = (params.project_id ?? []).join(',')
  const [picked, setPicked] = useState(urlProjects)
  const [days, setDays] = useState(params.days)
  useEffect(() => setPicked(urlProjects), [urlProjects])
  useEffect(() => setDays(params.days), [params.days])
  const selected = new Set(picked.split(',').filter(Boolean))
  const setProjects = (ids: string[]) => {
    setPicked(ids.join(','))
    onChange({ project: ids })
  }
  const toggle = (id: string, on: boolean) => {
    const next = new Set(selected)
    if (on) next.add(id)
    else next.delete(id)
    setProjects(projects.filter((p) => next.has(p.id)).map((p) => p.id))
  }
  const label =
    selected.size === 0
      ? t('stats.allProjects')
      : selected.size === 1
        ? (projects.find((p) => selected.has(p.id))?.name ?? t('stats.nProjects', { n: 1 }))
        : t('stats.nProjects', { n: selected.size })
  return (
    <div className="toolbar" role="group" aria-label={t('stats.filters')}>
      <div className="stat-filter">
        <span className="filter-label" id={pickerId}>
          {t('stats.projects')}
        </span>
        <details className="project-picker" ref={pickerRef}>
          <summary aria-labelledby={`${pickerId} ${pickerId}-v`}>
            <span id={`${pickerId}-v`}>{label}</span>
          </summary>
          <fieldset className="picker-panel">
            <legend className="sr-only">{t('stats.projects')}</legend>
            <label className="check">
              <input type="checkbox" checked={selected.size === 0} onChange={() => setProjects([])} />
              {t('stats.allProjects')}
            </label>
            {projects.map((p) => (
              <label key={p.id} className="check">
                <input type="checkbox" checked={selected.has(p.id)} onChange={(e) => toggle(p.id, e.target.checked)} />
                {p.name}
                {p.archived_at ? <span className="muted small">({t('projects.archived')})</span> : null}
              </label>
            ))}
          </fieldset>
        </details>
      </div>
      <fieldset className="stat-filter">
        <legend className="filter-label">{t('stats.window')}</legend>
        <div className="segmented">
          {WINDOWS.map((d) => (
            <label key={d}>
              <input
                type="radio"
                name="stats-days"
                checked={days === d}
                onChange={() => {
                  setDays(d)
                  onChange({ days: d })
                }}
              />
              {t('stats.days', { n: d })}
            </label>
          ))}
        </div>
      </fieldset>
    </div>
  )
}

// ---- overview -------------------------------------------------------------------

function writerName(t: (k: MessageKey, v?: Record<string, string | number>) => string, w: StatsWriter): string {
  if (w.type === 'agent') return w.agent_name || t('source.unknownAgent')
  if (w.type === 'system') return t('stats.writer.system')
  return t('stats.writer.people')
}

function OverviewSection({ d }: { d: StatsOverview }) {
  const { t } = useI18n()
  const f = useFormatters()
  const by = d.memories.by_status
  return (
    <section className="stats-section" aria-labelledby="stats-overview">
      <h2 id="stats-overview">{t('stats.overview')}</h2>
      <dl className="tiles">
        <StatTile
          label={t('stats.memories')}
          value={f.number(d.memories.total)}
          sub={t('stats.byStatus', { active: f.number(by.active ?? 0), pending: f.number(by.pending ?? 0), archived: f.number(by.archived ?? 0), deleted: f.number(by.deleted ?? 0) })}
        />
        <StatTile label={t('stats.active')} value={f.number(d.active.total)} sub={t('stats.activeSub', { auto: f.number(d.active.by_mode.auto ?? 0) })} />
        <StatTile label={t('stats.stale')} value={f.number(d.stale.total)} sub={t('stats.staleSub', { human: f.number(d.stale.human), demotable: f.number(d.stale.demotable) })}>
          {d.stale.total ? <Link to="/memories?stale=true">{t('stats.staleLink')}</Link> : null}
        </StatTile>
        <StatTile label={t('stats.pendingReviews')} value={f.number(d.pending_reviews)}>
          {d.pending_reviews ? <Link to="/reviews">{t('stats.reviewLink')}</Link> : null}
        </StatTile>
      </dl>
      <Section title={t('stats.distribution')} description={t('stats.distributionHelp', { n: f.number(d.active.total) })}>
        <div className="chart-grid-3">
          <BarList caption={t('filter.kind')} sort rows={KINDS.map((k) => ({ key: k, label: t(`kind.${k}`), value: d.active.by_kind[k] ?? 0 }))} />
          <BarList caption={t('filter.mode')} rows={MODES.map((k) => ({ key: k, label: t(`mode.${k}`), value: d.active.by_mode[k] ?? 0 }))} />
          <BarList caption={t('filter.trust')} rows={TRUSTS.map((k) => ({ key: k, label: t(`trust.${k}`), value: d.active.by_trust[k] ?? 0 }))} />
        </div>
      </Section>
      <Section title={t('stats.trend')} description={t('stats.trendHelp')}>
        <LineChart
          title={t('stats.trend')}
          rows={d.trend}
          series={[
            { key: 'created', label: t('stats.trend.created') },
            { key: 'modified', label: t('stats.trend.modified') },
            { key: 'archived', label: t('stats.trend.archived') },
            { key: 'deleted', label: t('stats.trend.deleted') },
          ]}
          emptyText={t('stats.trendEmpty')}
        />
      </Section>
      <div className="stats-split">
        <Section title={t('stats.writers')} description={t('stats.writersHelp')}>
          {d.writers.length === 0 ? (
            <p className="muted">{t('stats.writersEmpty')}</p>
          ) : (
            <BarList
              caption={t('stats.writers')}
              hideCaption
              sort
              rows={d.writers.map((w, i) => ({
                key: `${w.type}-${w.agent_id ?? i}`,
                label: (
                  <>
                    {w.type === 'agent' && w.agent_id ? <Link to={`/agents/${w.agent_id}`}>{writerName(t, w)}</Link> : writerName(t, w)}
                    {w.harness ? <span className="muted small"> · {w.harness}</span> : null}
                  </>
                ),
                value: w.count,
              }))}
            />
          )}
        </Section>
        <Section title={t('stats.projectsTable')}>
          <div className="table-wrap">
            <table className="table">
              <caption className="sr-only">{t('stats.projectsTable')}</caption>
              <thead>
                <tr>
                  <th scope="col">{t('common.name')}</th>
                  <th scope="col" className="num">
                    {t('stats.col.memories')}
                  </th>
                  <th scope="col" className="num">
                    {t('stats.col.active')}
                  </th>
                  <th scope="col" className="num">
                    {t('stats.col.stale')}
                  </th>
                  <th scope="col" className="num">
                    {t('stats.col.reviews')}
                  </th>
                  <th scope="col">{t('stats.col.decay')}</th>
                </tr>
              </thead>
              <tbody>
                {d.projects.map((p) => (
                  <tr key={p.id} className={p.archived ? 'is-dim' : undefined}>
                    <th scope="row" className="cell-name">
                      <Link to={`/projects/${p.id}`}>{p.name}</Link>
                      <div className="badges">
                        <Badge tone="brown">{labelProjectKind(t, p.kind)}</Badge>
                        {p.archived ? <Badge tone="muted">{t('projects.archived')}</Badge> : null}
                      </div>
                    </th>
                    <td className="num">{f.number(p.memories)}</td>
                    <td className="num">
                      {f.number(p.active)}
                      {p.pending ? <div className="muted small">{t('stats.pendingN', { n: f.number(p.pending) })}</div> : null}
                    </td>
                    <td className="num">{f.number(p.stale)}</td>
                    <td className="num">{p.pending_reviews ? <Link to="/reviews">{f.number(p.pending_reviews)}</Link> : '0'}</td>
                    <td className="nowrap">
                      <Link to={`/projects/${p.id}`} aria-label={t('stats.decaySettings', { project: p.name })}>
                        {labelDecayMode(t, p.decay)}
                      </Link>
                      {p.decay !== 'off' ? <div className="muted small">{t('stats.decayDays', { n: p.decay_days })}</div> : null}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </Section>
      </div>
    </section>
  )
}

// ---- injections -----------------------------------------------------------------

function InjectionsSection({ d }: { d: StatsInjections }) {
  const { t } = useI18n()
  const f = useFormatters()
  const hours = d.hit_window_minutes / 60
  const window = Number.isInteger(hours) ? t('stats.hours', { n: hours }) : t('stats.minutes', { n: d.hit_window_minutes })
  const events = ['session-start', 'prompt'] as const
  const row = (label: string, get: (s: InjectionSummary) => string): ReactNode[] => [label, ...events.map((e) => get(d.by_event[e] ?? emptySummary))]
  const compare: ReactNode[][] = [
    row(t('stats.inj.count'), (s) => f.number(s.injections)),
    row(t('stats.inj.items'), (s) => f.number(s.items)),
    row(t('stats.inj.avgTokens'), (s) => f.number(Math.round(s.avg_tokens))),
    row(t('stats.inj.utilization'), (s) => f.pct(s.avg_budget_utilization)),
    row(t('stats.inj.hitRate'), (s) => f.pct(s.hit_rate)),
    row(t('stats.inj.injectionHitRate'), (s) => f.pct(s.injection_hit_rate)),
  ]
  return (
    <section className="stats-section" aria-labelledby="stats-injections">
      <h2 id="stats-injections">{t('stats.injections')}</h2>
      <dl className="tiles">
        <StatTile label={t('stats.inj.count')} value={f.number(d.injections)} sub={t('stats.inj.countSub', { items: f.number(d.items), tokens: f.compact(d.tokens) })} />
        <StatTile label={t('stats.inj.hitRate')} value={f.pct(d.hit_rate)} sub={t('stats.inj.hitRateSub', { hits: f.number(d.hit_items), items: f.number(d.items) })} />
        <StatTile
          label={t('stats.inj.injectionHitRate')}
          value={f.pct(d.injection_hit_rate)}
          sub={t('stats.inj.injectionHitRateSub', { n: f.number(d.injections_with_hit), total: f.number(d.injections) })}
        />
        <StatTile label={t('stats.inj.avgTokens')} value={f.number(Math.round(d.avg_tokens))} sub={t('stats.inj.avgTokensSub')} />
        <StatTile label={t('stats.inj.utilization')} value={f.pct(d.avg_budget_utilization)} sub={t('stats.inj.utilizationSub')} />
      </dl>
      <p className="definition">{t('stats.inj.hitDefinition', { window })}</p>
      <Section title={t('stats.inj.series')}>
        <LineChart
          title={t('stats.inj.series')}
          rows={d.series}
          series={[
            { key: 'injections', label: t('stats.inj.count') },
            { key: 'items', label: t('stats.inj.items') },
            { key: 'hits', label: t('stats.inj.hits') },
          ]}
          emptyText={t('stats.inj.empty')}
        />
      </Section>
      <div className="grid-2">
        <Section title={t('stats.inj.byEvent')}>
          <div className="table-wrap">
            <table className="table compare-table">
              <caption className="sr-only">{t('stats.inj.byEvent')}</caption>
              <thead>
                <tr>
                  <th scope="col">{t('stats.inj.metric')}</th>
                  <th scope="col" className="num">
                    {t('inj.event.start')}
                  </th>
                  <th scope="col" className="num">
                    {t('inj.event.prompt')}
                  </th>
                </tr>
              </thead>
              <tbody>
                {compare.map((r, i) => (
                  <tr key={i}>
                    <th scope="row">{r[0]}</th>
                    <td className="num">{r[1]}</td>
                    <td className="num">{r[2]}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </Section>
        <Section title={t('stats.inj.hitsVia')} description={t('stats.inj.hitsViaHelp')}>
          <BarList
            caption={t('stats.inj.hitsVia')}
            hideCaption
            rows={[
              { key: 'transcript', label: t('stats.inj.via.transcript'), value: d.hits_via.transcript ?? 0 },
              { key: 'mcp', label: t('stats.inj.via.mcp'), value: d.hits_via.mcp ?? 0 },
            ]}
            emptyText={t('stats.inj.noHits')}
          />
          <div className="stack" style={{ marginTop: 16 }}>
            <h3>{t('stats.inj.cleanup')}</h3>
            <Meter value={d.never_injected_auto} max={d.active_auto} />
            <p className="small">
              {t('stats.inj.neverInjected', { n: f.number(d.never_injected_auto), total: f.number(d.active_auto) })}{' '}
              {d.never_injected_auto ? <Link to="/memories?mode=auto">{t('stats.inj.reviewAuto')}</Link> : null}
            </p>
          </div>
        </Section>
      </div>
      <Section title={t('stats.inj.top')} description={t('stats.inj.topHelp')}>
        {d.top.length === 0 ? (
          <p className="muted">{t('stats.inj.empty')}</p>
        ) : (
          <div className="table-wrap">
            <table className="table memories-table">
              <caption className="sr-only">{t('stats.inj.top')}</caption>
              <thead>
                <tr>
                  <th scope="col">{t('memories.col.content')}</th>
                  <th scope="col" className="num">
                    {t('stats.inj.count')}
                  </th>
                  <th scope="col" className="num">
                    {t('stats.inj.hits')}
                  </th>
                  <th scope="col" className="num">
                    {t('stats.col.tokens')}
                  </th>
                  <th scope="col">{t('stats.col.lastInjected')}</th>
                </tr>
              </thead>
              <tbody>
                {d.top.map((r) => (
                  <tr key={r.memory.id}>
                    <td className="cell-content">
                      <Link to={`/memories/${r.memory.id}`} className="row-link">
                        {summary(r.memory.content, 140)}
                      </Link>
                      <div className="badges">
                        <KindBadge kind={r.memory.kind} />
                        <ModeBadge mode={r.memory.mode} />
                        {r.memory.status !== 'active' ? <StatusBadge status={r.memory.status} /> : null}
                      </div>
                    </td>
                    <td className="num">{f.number(r.injections)}</td>
                    <td className="num">
                      {f.number(r.hits)}
                      <div className="muted small">{f.pct(r.injections ? r.hits / r.injections : 0)}</div>
                    </td>
                    <td className="num">{f.compact(r.tokens)}</td>
                    <td className="nowrap small">
                      <RelTime iso={r.last_injected_at} />
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </Section>
    </section>
  )
}

const emptySummary: InjectionSummary = { injections: 0, items: 0, tokens: 0, avg_tokens: 0, avg_budget_utilization: 0, hit_items: 0, hit_rate: 0, injections_with_hit: 0, injection_hit_rate: 0 }

function RelTime({ iso }: { iso: string }) {
  const { formatRelative, formatDate } = useI18n()
  return (
    <time dateTime={iso} title={formatDate(iso)}>
      {formatRelative(iso)}
    </time>
  )
}

// ---- usage ----------------------------------------------------------------------

const OUTCOMES: ExtractionAction[] = ['created', 'pending_review', 'update_proposed', 'archive_proposed', 'duplicate', 'skipped']

function UsageSection({ d, filtered }: { d: StatsUsage; filtered: boolean }) {
  const { t } = useI18n()
  const f = useFormatters()
  const me = useMe()
  const isAdmin = Boolean(me.data?.principal.is_admin)
  const x = d.extraction
  const seconds = (ms: number) => t('stats.seconds', { n: (ms / 1000).toFixed(1) })
  return (
    <section className="stats-section" aria-labelledby="stats-usage">
      <h2 id="stats-usage">{t('stats.usage')}</h2>
      <dl className="tiles">
        <StatTile label={t('stats.use.runs')} value={f.number(x.runs)} sub={t('stats.use.runsSub', { ok: f.number(x.ok), skipped: f.number(x.skipped), proposed: f.number(x.proposed) })} />
        <StatTile label={t('stats.use.failed')} value={f.number(x.failed)} sub={x.runs ? t('stats.use.failedSub', { pct: f.pct(x.failed / x.runs) }) : undefined}>
          {x.failed ? <Link to="/injections">{t('stats.use.failedLink')}</Link> : null}
        </StatTile>
        <StatTile label={t('stats.use.input')} value={f.compact(x.input_tokens)} sub={t('stats.use.tokensSub')} />
        <StatTile label={t('stats.use.output')} value={f.compact(x.output_tokens)} sub={t('stats.use.outputSub')} />
        <StatTile label={t('stats.use.avgDuration')} value={seconds(x.avg_duration_ms)} sub={t('stats.use.calls', { n: f.number(x.llm_calls) })} />
      </dl>
      <div className="stats-split">
        <Section title={t('stats.use.outcomes')} description={t('stats.use.outcomesHelp')}>
          <BarList caption={t('stats.use.outcomes')} hideCaption rows={OUTCOMES.map((o) => ({ key: o, label: labelExtractionAction(t, o), value: d.outcomes[o] ?? 0 }))} emptyText={t('stats.use.noRuns')} />
        </Section>
        <Section title={t('stats.use.byModel')}>
          {d.extraction_by_model.length === 0 ? <p className="muted">{t('stats.use.noRuns')}</p> : <ModelTable rows={d.extraction_by_model} />}
        </Section>
      </div>
      <Section title={t('stats.use.series')}>
        <div className="grid-2">
          <LineChart
            title={t('stats.use.seriesRuns')}
            rows={d.extraction_series}
            series={[
              { key: 'runs', label: t('stats.use.runs') },
              { key: 'failed', label: t('stats.use.failed') },
            ]}
            emptyText={t('stats.use.noRuns')}
          />
          <LineChart
            title={t('stats.use.seriesTokens')}
            rows={d.extraction_series}
            series={[
              { key: 'input_tokens', label: t('stats.use.input') },
              { key: 'output_tokens', label: t('stats.use.output') },
            ]}
            format={f.compact}
            emptyText={t('stats.use.noRuns')}
          />
        </div>
      </Section>
      {d.providers ? (
        <Section title={t('stats.prov.title')} description={t('stats.prov.help')}>
          <ProviderTable rows={[...d.providers.llm, ...d.providers.embedding]} />
          <div className="grid-2" style={{ marginTop: 14 }}>
            <LineChart
              title={t('stats.prov.calls')}
              rows={d.providers.series}
              series={[
                { key: 'llm_calls', label: t('stats.prov.llmCalls') },
                { key: 'embedding_calls', label: t('stats.prov.embeddingCalls') },
              ]}
              emptyText={t('stats.prov.empty')}
            />
            <LineChart
              title={t('stats.prov.tokens')}
              rows={d.providers.series}
              series={[
                { key: 'llm_input_tokens', label: t('stats.prov.llmInput') },
                { key: 'llm_output_tokens', label: t('stats.prov.llmOutput') },
                { key: 'embedding_est_tokens', label: t('stats.prov.embeddingEst') },
              ]}
              format={f.compact}
              emptyText={t('stats.prov.empty')}
            />
          </div>
        </Section>
      ) : isAdmin && filtered ? (
        <p className="muted small">{t('stats.prov.filtered')}</p>
      ) : null}
    </section>
  )
}

function ModelTable({ rows }: { rows: ExtractionStats[] }) {
  const { t } = useI18n()
  const f = useFormatters()
  return (
    <div className="table-wrap">
      <table className="table">
        <caption className="sr-only">{t('stats.use.byModel')}</caption>
        <thead>
          <tr>
            <th scope="col">{t('stats.col.model')}</th>
            <th scope="col" className="num">
              {t('stats.use.runs')}
            </th>
            <th scope="col" className="num">
              {t('stats.use.failed')}
            </th>
            <th scope="col" className="num">
              {t('stats.use.input')}
            </th>
            <th scope="col" className="num">
              {t('stats.use.output')}
            </th>
            <th scope="col" className="num">
              {t('stats.use.avgDuration')}
            </th>
          </tr>
        </thead>
        <tbody>
          {rows.map((r, i) => (
            <tr key={`${r.provider}/${r.model}/${i}`}>
              <th scope="row" className="mono small">
                {[r.provider, r.model].filter(Boolean).join('/') || '—'}
              </th>
              <td className="num">{f.number(r.runs)}</td>
              <td className="num">{f.number(r.failed)}</td>
              <td className="num">{f.compact(r.input_tokens)}</td>
              <td className="num">{f.compact(r.output_tokens)}</td>
              <td className="num">{t('stats.seconds', { n: (r.avg_duration_ms / 1000).toFixed(1) })}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}

function ProviderTable({ rows }: { rows: ProviderUsage[] }) {
  const { t } = useI18n()
  const f = useFormatters()
  if (!rows.length) return <p className="muted">{t('stats.prov.empty')}</p>
  return (
    <div className="table-wrap">
      <table className="table">
        <caption className="sr-only">{t('stats.prov.title')}</caption>
        <thead>
          <tr>
            <th scope="col">{t('stats.prov.kind')}</th>
            <th scope="col">{t('stats.col.model')}</th>
            <th scope="col">{t('stats.prov.purpose')}</th>
            <th scope="col" className="num">
              {t('stats.prov.callsCol')}
            </th>
            <th scope="col" className="num">
              {t('stats.prov.errors')}
            </th>
            <th scope="col" className="num">
              {t('stats.use.input')}
            </th>
            <th scope="col" className="num">
              {t('stats.use.output')}
            </th>
            <th scope="col" className="num">
              {t('stats.prov.avgLatency')}
            </th>
          </tr>
        </thead>
        <tbody>
          {rows.map((r, i) => (
            <tr key={`${r.kind}/${r.provider}/${r.model}/${r.purpose}/${i}`}>
              <td>
                <Badge tone={r.kind === 'llm' ? 'indigo' : 'ochre'}>{t(r.kind === 'llm' ? 'providers.llm' : 'providers.embedding')}</Badge>
              </td>
              <th scope="row" className="mono small">
                {r.provider}/{r.model}
              </th>
              <td className="small">{r.purpose ? t(purposeKey(r.purpose)) : '—'}</td>
              <td className="num">
                {f.number(r.calls)}
                {r.kind === 'embedding' && r.items ? <div className="muted small">{t('stats.prov.texts', { n: f.number(r.items) })}</div> : null}
              </td>
              <td className="num">{r.errors ? <strong className="warn">{f.number(r.errors)}</strong> : '0'}</td>
              <td className="num">
                {r.kind === 'embedding' ? '≈ ' : ''}
                {f.compact(r.input_tokens)}
                {r.kind === 'embedding' ? <div className="muted small">{t('stats.prov.estimated')}</div> : null}
              </td>
              <td className="num">{r.kind === 'embedding' ? '—' : f.compact(r.output_tokens)}</td>
              <td className="num">{r.calls ? t('stats.ms', { n: f.number(Math.round(r.duration_ms / r.calls)) }) : '—'}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}

function purposeKey(p: string): MessageKey {
  return (['extract', 'query', 'index', 'test'].includes(p) ? `stats.purpose.${p}` : 'stats.purpose.other') as MessageKey
}
