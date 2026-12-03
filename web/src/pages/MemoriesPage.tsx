import { useQuery } from '@tanstack/react-query'
import { useEffect, useId, useMemo, useState, type FormEvent } from 'react'
import { Link, useSearchParams } from 'react-router'
import { search } from '../api/endpoints'
import { qk, useAgents, useMe, useMemoryList } from '../api/queries'
import {
  KINDS,
  MODES,
  STATUSES,
  TRUSTS,
  type Agent,
  type Memory,
  type MemoryFilters,
  type MemoryKind,
  type MemoryMode,
  type MemoryStatus,
  type SearchHit,
  type SearchMode,
  type Trust,
} from '../api/types'
import { Badge, Empty, ErrorState, KindBadge, Loading, ModeBadge, PageHeader, StatusBadge, Time, TrustBadge } from '../components/ui'
import { useI18n, type MessageKey } from '../i18n'
import { labelSearchMode } from '../i18n/labels'
import { useCurrentProject } from '../lib/currentProject'
import { shortCommit, summary } from '../lib/util'
import { useTitle } from '../lib/useTitle'

const STATUS_FILTER = [...STATUSES, 'all'] as const
const STALE_FILTER = ['true', 'false'] as const

function pick<T extends string>(v: string | null, allowed: readonly T[]): T | undefined {
  return v && (allowed as readonly string[]).includes(v) ? (v as T) : undefined
}

function FilterSelect<T extends string>({
  label,
  value,
  values,
  prefix,
  anyLabel,
  onChange,
}: {
  label: string
  value: T | undefined
  values: readonly T[]
  prefix: string
  anyLabel?: string
  onChange: (v: T | undefined) => void
}) {
  const { t } = useI18n()
  const id = useId()
  return (
    <div className="filter">
      <label htmlFor={id}>{label}</label>
      <select id={id} value={value ?? ''} onChange={(e) => onChange((e.target.value || undefined) as T | undefined)}>
        {anyLabel ? <option value="">{anyLabel}</option> : null}
        {values.map((v) => (
          <option key={v} value={v}>
            {t(`${prefix}.${v}` as MessageKey)}
          </option>
        ))}
      </select>
    </div>
  )
}

function SourceCell({ m, agents, meId }: { m: Memory; agents: Agent[] | undefined; meId: string | undefined }) {
  const { t } = useI18n()
  const agent = m.source.agent_id ? agents?.find((a) => a.id === m.source.agent_id) : undefined
  let who: string
  // While the agent list loads, fall back to the harness instead of flashing "unknown".
  const unknown = agents ? t('source.unknownAgent') : (m.source.harness ?? '…')
  if (m.source.agent_name) who = m.source.agent_name
  else if (m.source.agent_id) who = agent?.name ?? unknown
  else if (m.created_by.type === 'agent') who = agents?.find((a) => a.id === m.created_by.id)?.name ?? unknown
  else if (m.created_by.type === 'system') who = t('source.system')
  else who = m.created_by.id === meId ? t('actor.you') : t('source.person')
  const where = [m.source.repo, m.source.branch].filter(Boolean).join(' @ ')
  const hasMeta = Boolean(m.source.harness || m.source.commit || m.source.session_id)
  return (
    <div className="source">
      <span>{who}</span>
      {where ? <span className="mono small muted">{where}</span> : null}
      {hasMeta ? (
        <div className="prov-chips">
          {m.source.harness ? (
            <span className="prov-chip prov-chip-harness" title={t('memory.sourceHarness')}>
              {m.source.harness}
            </span>
          ) : null}
          {m.source.commit ? (
            <code className="prov-chip mono" title={m.source.commit}>
              {shortCommit(m.source.commit)}
            </code>
          ) : null}
          {m.source.session_id ? (
            m.source.session_accessible ? (
              <Link to={`/injections/${m.source.session_id}`} className="prov-chip prov-chip-session" title={t('memory.sourceSessionOpen')}>
                {t('source.sessionBadge')}
              </Link>
            ) : (
              <span className="prov-chip" title={m.source.session_id}>
                {t('source.sessionBadge')}
              </span>
            )
          ) : null}
        </div>
      ) : null}
    </div>
  )
}

function Signals({ hit }: { hit: SearchHit }) {
  const { t } = useI18n()
  const s = hit.signals ?? {}
  return (
    <div className="signals" aria-label={t('search.mode')}>
      <span className="signal">{t('search.score', { score: hit.score.toFixed(3) })}</span>
      {s.fts_rank != null ? <span className="signal">{t('search.fts', { rank: s.fts_rank })}</span> : null}
      {s.fts_partial ? <span className="signal">{t('search.partial')}</span> : null}
      {s.vector_rank != null ? (
        <span className="signal">{t('search.vector', { rank: s.vector_rank, score: (s.vector_score ?? 0).toFixed(2) })}</span>
      ) : null}
    </div>
  )
}

function MemoryTable({
  rows,
  caption,
  hits,
}: {
  rows: Memory[]
  caption: string
  hits?: Map<string, SearchHit>
}) {
  const { t, formatNumber } = useI18n()
  const agents = useAgents()
  const me = useMe()
  return (
    <div className="table-wrap">
      <table className="table memories-table">
        <caption className="sr-only">{caption}</caption>
        <thead>
          <tr>
            <th scope="col">{t('memories.col.content')}</th>
            <th scope="col">{t('memories.col.kind')}</th>
            <th scope="col">{t('memories.col.mode')}</th>
            <th scope="col">{t('memories.col.trust')}</th>
            <th scope="col">{t('memories.col.source')}</th>
            <th scope="col">{t('memories.col.updated')}</th>
            <th scope="col" className="num">
              {t('memories.col.uses')}
            </th>
          </tr>
        </thead>
        <tbody>
          {rows.map((m) => {
            const hit = hits?.get(m.id)
            return (
              <tr key={m.id}>
                <td className="cell-content">
                  <Link to={`/memories/${m.id}`} className="row-link">
                    {summary(m.content)}
                  </Link>
                  {m.status !== 'active' ? (
                    <span className="inline-badge">
                      <StatusBadge status={m.status} />
                    </span>
                  ) : null}
                  {m.stale ? (
                    <span className="inline-badge">
                      <Badge tone="ochre" title={t('memory.staleHelp')}>
                        {t('memory.stale')}
                      </Badge>
                    </span>
                  ) : null}
                  {m.superseded_by?.length ? (
                    <span className="inline-badge">
                      <Badge tone="indigo" title={t('memory.supersededHelp')}>
                        {t('memory.superseded')}
                      </Badge>
                    </span>
                  ) : null}
                  {hit ? <Signals hit={hit} /> : null}
                </td>
                <td>
                  <KindBadge kind={m.kind} />
                </td>
                <td>
                  <ModeBadge mode={m.mode} />
                </td>
                <td>
                  <TrustBadge trust={m.trust} />
                </td>
                <td className="cell-source">
                  <SourceCell m={m} agents={agents.data} meId={me.data?.principal.user_id} />
                </td>
                <td className="nowrap">
                  <Time iso={m.updated_at} />
                </td>
                <td className="num">{formatNumber(m.use_count)}</td>
              </tr>
            )
          })}
        </tbody>
      </table>
    </div>
  )
}

function SearchModeNote({ mode, notice }: { mode: SearchMode; notice?: string | undefined }) {
  const { t, lang } = useI18n()
  return (
    <div className="search-mode" role="status">
      <span className="muted">
        {t('search.mode')}
        {lang === 'zh' ? '：' : ':'}
      </span>{' '}
      <span className={`badge ${mode === 'hybrid' ? 'badge-indigo' : 'badge-muted'}`}>{labelSearchMode(t, mode)}</span>
      {notice ? (
        <span className="warn small"> {t('search.notice', { notice })}</span>
      ) : mode === 'keyword' ? (
        <span className="muted small"> {t('search.keywordHint')}</span>
      ) : null}
    </div>
  )
}

export function MemoriesPage() {
  const { t } = useI18n()
  useTitle(t('memories.title'))
  const { project, projectId, loading: projectsLoading, projects } = useCurrentProject()
  const [params, setParams] = useSearchParams()

  const filters: MemoryFilters = {
    kind: pick<MemoryKind>(params.get('kind'), KINDS),
    mode: pick<MemoryMode>(params.get('mode'), MODES),
    trust: pick<Trust>(params.get('trust'), TRUSTS),
    status: pick<MemoryStatus | 'all'>(params.get('status'), STATUS_FILTER),
  }
  const staleParam = pick(params.get('stale'), STALE_FILTER)
  if (staleParam) filters.stale = staleParam === 'true'
  const q = (params.get('q') ?? '').trim()
  const [draft, setDraft] = useState(q)
  useEffect(() => setDraft(q), [q])

  function setParam(key: string, value: string | undefined) {
    const next = new URLSearchParams(params)
    if (value) next.set(key, value)
    else next.delete(key)
    setParams(next, { replace: true })
  }

  function submitSearch(e: FormEvent) {
    e.preventDefault()
    setParam('q', draft.trim() || undefined)
  }

  const listFilters = useMemo(() => {
    const f: MemoryFilters = {}
    if (filters.kind) f.kind = filters.kind
    if (filters.mode) f.mode = filters.mode
    if (filters.trust) f.trust = filters.trust
    if (filters.status) f.status = filters.status
    if (filters.stale !== undefined) f.stale = filters.stale
    return f
  }, [filters.kind, filters.mode, filters.trust, filters.status, filters.stale])

  const list = useMemoryList(q ? undefined : projectId, listFilters)
  // Mode, trust and status filters are applied by the server before the limit.
  const searchQ = useQuery({
    queryKey: qk.search(projectId ?? '', q, listFilters),
    enabled: Boolean(q && projectId),
    queryFn: () =>
      search.query({
        query: q,
        project_ids: [projectId!],
        ...(filters.kind ? { kinds: [filters.kind] } : {}),
        ...(filters.mode ? { modes: [filters.mode] } : {}),
        ...(filters.trust ? { trusts: [filters.trust] } : {}),
        ...(filters.status ? { statuses: filters.status === 'all' ? [...STATUSES] : [filters.status] } : {}),
        limit: 50,
      }),
  })

  const anyFilter = Boolean(filters.kind || filters.mode || filters.trust || filters.status || filters.stale !== undefined)

  if (projectsLoading) return <Loading />
  if (!project) {
    return (
      <>
        <PageHeader title={t('memories.title')} />
        <Empty
          title={t('memories.noProject.title')}
          action={
            <Link className="btn btn-primary" to="/projects?new=1">
              {t('memories.createProject')}
            </Link>
          }
        >
          {t('memories.noProject.body')}
        </Empty>
      </>
    )
  }

  const readOnly = Boolean(project.archived_at)
  let body
  if (q) {
    if (searchQ.isPending) body = <Loading />
    else if (searchQ.isError) body = <ErrorState error={searchQ.error} onRetry={() => void searchQ.refetch()} />
    else {
      // Search has no stale parameter; every memory carries the derived flag.
      const hits = searchQ.data.items.filter((h) => filters.stale === undefined || Boolean(h.memory.stale) === filters.stale)
      body = (
        <>
          <SearchModeNote mode={searchQ.data.mode} notice={searchQ.data.notice} />
          {filters.status && filters.status !== 'active' ? <p className="muted small">{t('search.statusNote')}</p> : null}
          {hits.length === 0 ? (
            <Empty title={t('search.noResults', { q })} />
          ) : (
            <>
              <p className="muted small" aria-live="polite">
                {t('search.results', { n: hits.length, q })}
              </p>
              <MemoryTable
                rows={hits.map((h) => h.memory)}
                hits={new Map(hits.map((h) => [h.memory.id, h]))}
                caption={t('search.results', { n: hits.length, q })}
              />
            </>
          )}
        </>
      )
    }
  } else if (list.isPending) {
    body = <Loading />
  } else if (list.isError) {
    body = <ErrorState error={list.error} onRetry={() => void list.refetch()} />
  } else {
    const rows = list.data.pages.flatMap((p) => p.items)
    body =
      rows.length === 0 ? (
        anyFilter ? (
          <Empty
            title={t('memories.emptyFiltered')}
            action={
              <button type="button" className="btn" onClick={() => setParams(new URLSearchParams(), { replace: true })}>
                {t('memories.clearFilters')}
              </button>
            }
          />
        ) : (
          <Empty
            title={t('memories.empty.title')}
            action={
              readOnly ? null : (
                <Link className="btn btn-primary" to="/memories/new">
                  {t('memories.new')}
                </Link>
              )
            }
          >
            {t('memories.empty.body')}
          </Empty>
        )
      ) : (
        <>
          <MemoryTable rows={rows} caption={t('memories.tableCaption', { project: project.name })} />
          <div className="list-foot">
            <span className="muted small">{t('memories.shown', { n: rows.length })}</span>
            {list.hasNextPage ? (
              <button type="button" className="btn" onClick={() => void list.fetchNextPage()} disabled={list.isFetchingNextPage}>
                {list.isFetchingNextPage ? t('common.loading') : t('common.loadMore')}
              </button>
            ) : null}
          </div>
        </>
      )
  }

  return (
    <>
      <PageHeader
        title={t('memories.title')}
        actions={
          readOnly ? null : (
            <Link className="btn btn-primary" to="/memories/new">
              {t('memories.new')}
            </Link>
          )
        }
      >
        <p className="muted">{projects.length > 1 ? project.name : null}</p>
      </PageHeader>
      {readOnly ? (
        <p className="alert alert-info" role="note">
          {t('project.archivedBanner')}
        </p>
      ) : null}
      <div className="toolbar">
        <form role="search" className="search" onSubmit={submitSearch} aria-label={t('memories.searchLabel')}>
          <label htmlFor="memory-search" className="sr-only">
            {t('memories.searchLabel')}
          </label>
          <input
            id="memory-search"
            type="search"
            value={draft}
            onChange={(e) => setDraft(e.target.value)}
            placeholder={t('memories.searchPlaceholder')}
          />
          <button type="submit" className="btn">
            {t('memories.searchSubmit')}
          </button>
          {q ? (
            <button type="button" className="btn btn-ghost" onClick={() => setParam('q', undefined)}>
              {t('memories.clearSearch')}
            </button>
          ) : null}
        </form>
        <fieldset className="filters">
          <legend className="sr-only">{t('memories.filters')}</legend>
          <FilterSelect label={t('filter.kind')} value={filters.kind} values={KINDS} prefix="kind" anyLabel={t('common.any')} onChange={(v) => setParam('kind', v)} />
          <FilterSelect label={t('filter.mode')} value={filters.mode} values={MODES} prefix="mode" anyLabel={t('common.any')} onChange={(v) => setParam('mode', v)} />
          <FilterSelect label={t('filter.trust')} value={filters.trust} values={TRUSTS} prefix="trust" anyLabel={t('common.any')} onChange={(v) => setParam('trust', v)} />
          <FilterSelect
            label={t('filter.status')}
            value={filters.status ?? 'active'}
            values={STATUS_FILTER}
            prefix="status"
            onChange={(v) => setParam('status', v === 'active' ? undefined : v)}
          />
          <FilterSelect label={t('filter.stale')} value={staleParam} values={STALE_FILTER} prefix="staleFilter" anyLabel={t('common.any')} onChange={(v) => setParam('stale', v)} />
        </fieldset>
      </div>
      {body}
    </>
  )
}
