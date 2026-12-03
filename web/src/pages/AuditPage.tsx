import { useInfiniteQuery } from '@tanstack/react-query'
import { useEffect, useId, useMemo, useState, type FormEvent, type ReactNode } from 'react'
import { Link, useSearchParams } from 'react-router'
import { audit } from '../api/endpoints'
import { qk, useAgents, useMe, useUsers } from '../api/queries'
import type { AuditEntry, AuditFilters } from '../api/types'
import { Badge, Empty, ErrorState, Loading, PageHeader, Time } from '../components/ui'
import { useI18n } from '../i18n'
import { labelActorType, labelAuditAction, labelAuditMetaKey, labelAuditMetaValue, labelAuditTargetType } from '../i18n/labels'
import { useCurrentProject } from '../lib/currentProject'
import { actorDisplay } from '../lib/util'
import { useTitle } from '../lib/useTitle'

const ACTIONS = [
  'memory.',
  'memory.create',
  'memory.update',
  'memory.archive',
  'memory.unarchive',
  'memory.restore',
  'memory.delete',
  'memory.purge',
  'memory.confirm',
  'memory.promote',
  'review.',
  'project.',
  'project.settings',
  'agent.',
  'api_key.',
  'grant.',
  'team.',
  'team.member.',
  'team.invite.',
  'user.',
  'auth.',
  'auth.login_failed',
  'settings.provider.update',
  'import',
  'export',
]

const REQUEST_KEYS = ['ip', 'user_agent', 'request_id', 'forwarded_for']

/** YYYY-MM-DD of the day after `d` (the UI's "to" date is inclusive; the API's until is exclusive). */
export function nextDay(d: string): string {
  const dt = new Date(`${d}T00:00:00Z`)
  if (Number.isNaN(dt.getTime())) return d
  dt.setUTCDate(dt.getUTCDate() + 1)
  return dt.toISOString().slice(0, 10)
}

function isPair(v: unknown): v is [unknown, unknown] {
  return Array.isArray(v) && v.length === 2
}

function show(v: unknown): string {
  if (v === null || v === undefined || v === '') return '∅'
  if (typeof v === 'object') return JSON.stringify(v)
  return String(v)
}

function Change({ name, before, after }: { name: string; before: unknown; after: unknown }) {
  const { t } = useI18n()
  return (
    <li>
      <span className="meta-key" title={name}>
        {labelAuditMetaKey(t, name)}
      </span>{' '}
      <span className="diff-inline">
        <del>
          <span className="sr-only">{t('diff.removed')} </span>
          {labelAuditMetaValue(t, name, before)}
        </del>
        <span aria-hidden="true"> → </span>
        <ins>
          <span className="sr-only">{t('diff.added')} </span>
          {labelAuditMetaValue(t, name, after)}
        </ins>
      </span>
    </li>
  )
}

/** meta as a diff: [old, new] pairs become changes, nested objects are flattened one level. */
export function AuditMeta({ meta }: { meta: Record<string, unknown> }) {
  const { t } = useI18n()
  const items: ReactNode[] = []
  const request: [string, string][] = []
  for (const [k, v] of Object.entries(meta ?? {})) {
    if (REQUEST_KEYS.includes(k)) {
      request.push([k, show(v)])
      continue
    }
    if (isPair(v)) items.push(<Change key={k} name={k} before={v[0]} after={v[1]} />)
    else if (v && typeof v === 'object' && !Array.isArray(v) && Object.values(v).some(isPair)) {
      for (const [k2, v2] of Object.entries(v as Record<string, unknown>)) {
        const fullKey = `${k}.${k2}`
        if (isPair(v2)) items.push(<Change key={fullKey} name={fullKey} before={v2[0]} after={v2[1]} />)
        else
          items.push(
            <li key={fullKey}>
              <span className="meta-key" title={fullKey}>
                {labelAuditMetaKey(t, fullKey)}
              </span>{' '}
              {labelAuditMetaValue(t, fullKey, v2)}
            </li>,
          )
      }
    } else
      items.push(
        <li key={k}>
          <span className="meta-key" title={k}>
            {labelAuditMetaKey(t, k)}
          </span>{' '}
          <span className="mono">{labelAuditMetaValue(t, k, v)}</span>
        </li>,
      )
  }
  return (
    <>
      {items.length ? <ul className="audit-meta">{items}</ul> : <span className="muted small">—</span>}
      {request.length ? (
        <details className="audit-request">
          <summary className="small muted">{t('audit.request')}</summary>
          <dl className="meta small">
            {request.map(([k, v]) => (
              <div key={k} className="meta-row">
                <dt title={k}>{labelAuditMetaKey(t, k)}</dt>
                <dd className="mono">{v}</dd>
              </div>
            ))}
          </dl>
        </details>
      ) : null}
    </>
  )
}

function Target({ e }: { e: AuditEntry }) {
  const { t } = useI18n()
  const path =
    e.target_type === 'memory' ? `/memories/${e.target_id}` : e.target_type === 'project' ? `/projects/${e.target_id}` : e.target_type === 'team' ? `/teams/${e.target_id}` : e.target_type === 'agent' ? `/agents/${e.target_id}` : e.target_type === 'session' ? `/injections/${e.target_id}` : null
  const id = e.target_id.length > 14 ? `${e.target_id.slice(0, 12)}…` : e.target_id
  return (
    <span className="small">
      <span className="muted">{labelAuditTargetType(t, e.target_type)}</span>{' '}
      {e.target_id ? (
        path && e.action !== 'memory.purge' && e.action !== 'team.delete' && e.action !== 'agent.delete' ? (
          <Link to={path} className="mono" title={e.target_id}>
            {id}
          </Link>
        ) : (
          <span className="mono" title={e.target_id}>
            {id}
          </span>
        )
      ) : null}
    </span>
  )
}

const TONE: Record<string, string> = { memory: 'indigo', review: 'ochre', project: 'brown', agent: 'green', api_key: 'green', grant: 'green', team: 'red', user: 'red', auth: 'muted', settings: 'muted', import: 'brown', export: 'brown' }

export function AuditPage() {
  const { t } = useI18n()
  useTitle(t('nav.audit'))
  const [params, setParams] = useSearchParams()
  const me = useMe()
  const agents = useAgents()
  const users = useUsers()
  const { projects } = useCurrentProject()
  const names = new Map(projects.map((p) => [p.id, p.name]))
  const ids = { actor: useId(), project: useId(), action: useId(), since: useId(), until: useId(), list: useId() }

  const actor = params.get('actor') ?? ''
  const projectId = params.get('project') ?? ''
  const action = params.get('action') ?? ''
  const since = params.get('since') ?? ''
  const until = params.get('until') ?? ''
  const [actionDraft, setActionDraft] = useState(action)
  useEffect(() => setActionDraft(action), [action])

  const filters = useMemo(() => {
    const f: AuditFilters = {}
    if (actor) {
      const [type, id] = actor.split(':')
      if (type === 'user' || type === 'agent' || type === 'system') f.actor_type = type
      if (id) f.actor_id = id
    }
    if (projectId) f.project_id = projectId
    if (action) f.action = action
    if (since) f.since = since
    if (until) f.until = nextDay(until)
    return f
  }, [actor, projectId, action, since, until])

  const list = useInfiniteQuery({
    queryKey: qk.audit(filters as Record<string, string>),
    initialPageParam: undefined as string | undefined,
    queryFn: ({ pageParam }) => audit.list({ ...filters, limit: 50, ...(pageParam ? { cursor: pageParam } : {}) }),
    getNextPageParam: (last) => last.next_cursor || undefined,
  })

  function set(key: string, value: string) {
    const next = new URLSearchParams(params)
    if (value) next.set(key, value)
    else next.delete(key)
    setParams(next, { replace: true })
  }
  function submitAction(e: FormEvent) {
    e.preventDefault()
    set('action', actionDraft.trim())
  }
  const rows = list.data?.pages.flatMap((p) => p.items) ?? []
  const any = Boolean(actor || projectId || action || since || until)
  const meId = me.data?.principal.user_id

  return (
    <>
      <PageHeader title={t('nav.audit')}>
        <p className="muted">{t('audit.intro')}</p>
      </PageHeader>
      <form className="toolbar audit-filters" onSubmit={submitAction} aria-label={t('memories.filters')}>
        <div className="filter">
          <label htmlFor={ids.actor}>{t('audit.actor')}</label>
          <select id={ids.actor} value={actor} onChange={(e) => set('actor', e.target.value)}>
            <option value="">{t('common.any')}</option>
            <optgroup label={t('audit.people')}>
              {(users.data ?? []).map((u) => (
                <option key={u.id} value={`user:${u.id}`}>
                  {u.id === meId ? `${u.username} (${t('actor.you')})` : u.username}
                </option>
              ))}
            </optgroup>
            <optgroup label={t('nav.agents')}>
              {(agents.data ?? []).map((a) => (
                <option key={a.id} value={`agent:${a.id}`}>
                  {a.name}
                </option>
              ))}
            </optgroup>
            <option value="system">{t('actor.system')}</option>
          </select>
        </div>
        <div className="filter">
          <label htmlFor={ids.project}>{t('reviews.project')}</label>
          <select id={ids.project} value={projectId} onChange={(e) => set('project', e.target.value)}>
            <option value="">{t('reviews.allProjects')}</option>
            {projects.map((p) => (
              <option key={p.id} value={p.id}>
                {p.name}
              </option>
            ))}
          </select>
        </div>
        <div className="filter">
          <label htmlFor={ids.action}>{t('audit.action')}</label>
          <div className="input-row">
            <input id={ids.action} list={ids.list} value={actionDraft} onChange={(e) => setActionDraft(e.target.value)} placeholder="memory." className="mono" spellCheck={false} />
            <datalist id={ids.list}>
              {ACTIONS.map((a) => (
                <option key={a} value={a} label={a.endsWith('.') ? undefined : labelAuditAction(t, a)} />
              ))}
            </datalist>
            <button type="submit" className="btn">
              {t('audit.apply')}
            </button>
          </div>
        </div>
        <div className="filter">
          <label htmlFor={ids.since}>{t('audit.since')}</label>
          <input id={ids.since} type="date" value={since} onChange={(e) => set('since', e.target.value)} />
        </div>
        <div className="filter">
          <label htmlFor={ids.until}>{t('audit.until')}</label>
          <input id={ids.until} type="date" value={until} onChange={(e) => set('until', e.target.value)} />
        </div>
        {any ? (
          <button type="button" className="btn btn-ghost" onClick={() => setParams(new URLSearchParams(), { replace: true })}>
            {t('memories.clearFilters')}
          </button>
        ) : null}
      </form>
      <p className="help">{t('audit.actionHelp')}</p>

      {list.isPending ? (
        <Loading />
      ) : list.isError ? (
        <ErrorState error={list.error} onRetry={() => void list.refetch()} />
      ) : rows.length === 0 ? (
        <Empty title={any ? t('audit.emptyFiltered') : t('audit.empty')} />
      ) : (
        <>
          <div className="table-wrap">
            <table className="table audit-table">
              <caption className="sr-only">{t('nav.audit')}</caption>
              <thead>
                <tr>
                  <th scope="col">{t('audit.when')}</th>
                  <th scope="col">{t('audit.actor')}</th>
                  <th scope="col">{t('audit.action')}</th>
                  <th scope="col">{t('audit.target')}</th>
                  <th scope="col">{t('reviews.project')}</th>
                  <th scope="col">{t('audit.changes')}</th>
                </tr>
              </thead>
              <tbody>
                {rows.map((e) => (
                  <tr key={e.id}>
                    <td className="nowrap">
                      <Time iso={e.created_at} />
                    </td>
                    <td>
                      {actorDisplay(t, e.actor, e.actor_name, agents.data, meId)}
                      <div className="muted small">{labelActorType(t, e.actor.type)}</div>
                    </td>
                    <td>
                      <Badge tone={TONE[e.action.split('.')[0] ?? ''] ?? 'muted'} title={e.action}>
                        {labelAuditAction(t, e.action)}
                      </Badge>
                    </td>
                    <td>
                      <Target e={e} />
                    </td>
                    <td className="small">{e.project_id ? (names.get(e.project_id) ?? <span className="mono">{e.project_id.slice(0, 10)}…</span>) : <span className="muted">—</span>}</td>
                    <td className="cell-meta">
                      <AuditMeta meta={e.meta} />
                    </td>
                  </tr>
                ))}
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
