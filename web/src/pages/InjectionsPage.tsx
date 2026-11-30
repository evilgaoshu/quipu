import { useId } from 'react'
import { Link, useSearchParams } from 'react-router'
import { useAgents, useSessions } from '../api/queries'
import type { SessionView } from '../api/types'
import { Badge, Empty, ErrorState, Loading, PageHeader, Time } from '../components/ui'
import { useI18n, type MessageKey, type Vars } from '../i18n'
import { useCurrentProject } from '../lib/currentProject'
import { useTitle } from '../lib/useTitle'

/** How far session extraction got, for the list and the detail page. */
export function extractionState(s: SessionView): { tone: string; key: MessageKey; vars?: Vars } {
  if (s.events.unextracted_count === 1) return { tone: 'ochre', key: 'sessions.extract.pendingOne' }
  if (s.events.unextracted_count > 0) return { tone: 'ochre', key: 'sessions.extract.pending', vars: { n: s.events.unextracted_count } }
  if (s.last_extracted_at) return { tone: 'green', key: 'sessions.extract.done' }
  if (s.events.count === 0) return { tone: 'muted', key: 'sessions.extract.nothing' }
  return { tone: 'muted', key: 'sessions.extract.none' }
}

export function RepoBranch({ repo, branch }: { repo: string; branch: string }) {
  const { t } = useI18n()
  if (!repo && !branch) return <span className="muted">{t('sessions.noRepo')}</span>
  return (
    <span className="mono small repo-branch">
      {repo || t('sessions.noRepo')}
      {branch ? <span className="muted">@{branch}</span> : null}
    </span>
  )
}

function shortId(s: string): string {
  return s.length > 12 ? `${s.slice(0, 8)}…` : s
}

export function InjectionsPage() {
  const { t, formatNumber } = useI18n()
  useTitle(t('nav.injections'))
  const [params, setParams] = useSearchParams()
  const agentId = params.get('agent') ?? ''
  const agents = useAgents()
  const list = useSessions(agentId)
  const { projects } = useCurrentProject()
  const names = new Map(projects.map((p) => [p.id, p.name]))
  const filterId = useId()
  const rows = list.data?.pages.flatMap((p) => p.items) ?? []

  return (
    <>
      <PageHeader title={t('injections.title')}>
        <p className="muted">{t('injections.intro')}</p>
      </PageHeader>
      <div className="toolbar">
        <div className="filter">
          <label htmlFor={filterId}>{t('sessions.agent')}</label>
          <select
            id={filterId}
            value={agentId}
            onChange={(e) => {
              const next = new URLSearchParams(params)
              if (e.target.value) next.set('agent', e.target.value)
              else next.delete('agent')
              setParams(next, { replace: true })
            }}
          >
            <option value="">{t('sessions.allAgents')}</option>
            {(agents.data ?? []).map((a) => (
              <option key={a.id} value={a.id}>
                {a.name}
              </option>
            ))}
          </select>
        </div>
      </div>
      {list.isPending ? (
        <Loading />
      ) : list.isError ? (
        <ErrorState error={list.error} onRetry={() => void list.refetch()} />
      ) : rows.length === 0 ? (
        <Empty title={t('sessions.empty.title')}>{t('sessions.empty.body')}</Empty>
      ) : (
        <>
          <div className="table-wrap">
            <table className="table sessions-table">
              <caption className="sr-only">{t('sessions.caption')}</caption>
              <thead>
                <tr>
                  <th scope="col">{t('sessions.col.session')}</th>
                  <th scope="col">{t('sessions.col.repo')}</th>
                  <th scope="col">{t('sessions.col.project')}</th>
                  <th scope="col">{t('sessions.col.started')}</th>
                  <th scope="col">{t('sessions.col.lastSeen')}</th>
                  <th scope="col" className="num">
                    {t('sessions.col.events')}
                  </th>
                  <th scope="col" className="num">
                    {t('sessions.col.injections')}
                  </th>
                  <th scope="col">{t('sessions.col.extraction')}</th>
                </tr>
              </thead>
              <tbody>
                {rows.map((s) => {
                  const ex = extractionState(s)
                  const project = s.project_id ? names.get(s.project_id) : undefined
                  const personal = s.personal_project_id && s.personal_project_id !== s.project_id ? names.get(s.personal_project_id) : undefined
                  return (
                    <tr key={s.id}>
                      <td>
                        <Link to={`/injections/${s.id}`} className="row-link" aria-label={t('sessions.openLabel', { agent: s.agent_name || s.agent_id, id: shortId(s.external_id || s.id) })}>
                          {s.agent_name || t('source.unknownAgent')}
                        </Link>
                        <div className="badges">
                          <Badge tone="brown">{s.harness}</Badge>
                          {s.ended_at ? <Badge tone="muted">{t('sessions.ended')}</Badge> : <Badge tone="green">{t('sessions.open')}</Badge>}
                          <span className="mono small muted" title={s.external_id}>
                            {shortId(s.external_id || s.id)}
                          </span>
                        </div>
                      </td>
                      <td className="cell-repo">
                        <RepoBranch repo={s.repo} branch={s.branch} />
                      </td>
                      <td className="small">
                        {project ?? (s.project_id ? <span className="mono">{shortId(s.project_id)}</span> : <span className="muted">—</span>)}
                        {personal ? <div className="muted">+ {personal}</div> : null}
                      </td>
                      <td className="nowrap">
                        <Time iso={s.started_at} />
                      </td>
                      <td className="nowrap">
                        <Time iso={s.last_seen_at} />
                      </td>
                      <td className="num">
                        {formatNumber(s.events.count)}
                        <div className="muted small">{t('sessions.tokens', { n: formatNumber(s.events.tokens) })}</div>
                      </td>
                      <td className="num">{s.injections ? <strong>{formatNumber(s.injections)}</strong> : <span className="muted">0</span>}</td>
                      <td>
                        <Badge tone={ex.tone}>{t(ex.key, ex.vars)}</Badge>
                        {s.last_extraction?.status === 'failed' ? (
                          <div className="small extraction-failed">
                            <Badge tone="red" solid title={s.last_extraction.error}>
                              {t('sessions.lastFailed')}
                            </Badge>
                            {s.last_extraction.error ? <div className="muted">{s.last_extraction.error}</div> : null}
                          </div>
                        ) : null}
                      </td>
                    </tr>
                  )
                })}
              </tbody>
            </table>
          </div>
          <div className="list-foot">
            <span className="muted small">{t('memories.shown', { n: rows.length })}</span>
            {list.hasNextPage ? (
              <button type="button" className="btn" onClick={() => void list.fetchNextPage()} disabled={list.isFetchingNextPage}>
                {list.isFetchingNextPage ? t('common.loading') : t('common.loadMore')}
              </button>
            ) : null}
          </div>
        </>
      )}
    </>
  )
}
