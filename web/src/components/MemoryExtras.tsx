// v0.3 parts of the memory detail page: relations (supersedes / related /
// contradicts) and the injection history of the memory.

import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useId, useState, type FormEvent } from 'react'
import { Link } from 'react-router'
import { injections, memories, search } from '../api/endpoints'
import { qk, useAgents } from '../api/queries'
import type { Memory, MemoryRelation, RelatedMemory, RelationType } from '../api/types'
import { useI18n, type MessageKey } from '../i18n'
import { labelHitVia } from '../i18n/labels'
import { useCurrentProject } from '../lib/currentProject'
import { actorDisplay, errorMessage, summary } from '../lib/util'
import { useToast } from './Toast'
import { Badge, ErrorState, Field, KindBadge, Loading, Section, StatusBadge, Time } from './ui'

const TYPES: RelationType[] = ['supersedes', 'related', 'contradicts']
const ULID = /^[0-9A-HJKMNP-TV-Z]{26}$/i

/** "Replaces", "Replaced by", "Related to", "Contradicts", "Contradicted by". */
export function relationLabel(r: Pick<MemoryRelation, 'type' | 'direction'>): MessageKey {
  if (r.type === 'related') return 'rel.related'
  return `rel.${r.type}.${r.direction}` as MessageKey
}

export function RelationsPanel({ memory, canEdit }: { memory: Memory; canEdit: boolean }) {
  const { t } = useI18n()
  const qc = useQueryClient()
  const toast = useToast()
  const { projects } = useCurrentProject()
  const rels = useQuery({ queryKey: qk.relations(memory.id), queryFn: () => memories.relations(memory.id) })
  const refresh = (otherId?: string) => {
    void qc.invalidateQueries({ queryKey: qk.relations(memory.id) })
    void qc.invalidateQueries({ queryKey: qk.memory(memory.id) })
    if (otherId) {
      void qc.invalidateQueries({ queryKey: qk.memory(otherId) })
      void qc.invalidateQueries({ queryKey: qk.relations(otherId) })
    }
    void qc.invalidateQueries({ queryKey: qk.memoriesAll })
  }
  const remove = useMutation({
    mutationFn: (r: MemoryRelation) =>
      memories.removeRelation(memory.id, r.direction === 'outgoing' ? { to_id: r.other.id, type: r.type } : { from_id: r.other.id, type: r.type }),
    onSuccess: (_, r) => {
      refresh(r.other.id)
      toast(t('rel.removed'))
    },
    onError: (e) => toast(errorMessage(t, e), 'error'),
  })
  const projectName = (id: string) => projects.find((p) => p.id === id)?.name
  const list = rels.data ?? []

  return (
    <Section title={t('rel.title')} description={t('rel.help')}>
      {rels.isPending ? (
        <Loading />
      ) : rels.isError ? (
        <ErrorState error={rels.error} onRetry={() => void rels.refetch()} />
      ) : list.length === 0 ? (
        <p className="muted">{t('rel.empty')}</p>
      ) : (
        <ul className="relations">
          {list.map((r) => (
            <li key={`${r.direction}-${r.type}-${r.other.id}`} className="relation">
              <div className="relation-head">
                <Badge tone={r.type === 'supersedes' ? 'indigo' : r.type === 'contradicts' ? 'red' : 'brown'} solid>
                  {t(relationLabel(r))}
                </Badge>
                {r.type === 'supersedes' && !r.effective ? (
                  <Badge tone="muted" title={t('rel.notEffectiveHelp')}>
                    {t('rel.notEffective')}
                  </Badge>
                ) : null}
                {r.other.status !== 'active' ? <StatusBadge status={r.other.status} /> : null}
                {r.other.project_id !== memory.project_id ? <span className="muted small">{projectName(r.other.project_id) ?? t('promote.otherProject')}</span> : null}
                {canEdit ? (
                  <button
                    type="button"
                    className="btn btn-sm btn-ghost"
                    onClick={() => remove.mutate(r)}
                    disabled={remove.isPending}
                    aria-label={t('rel.removeLabel', { what: t(relationLabel(r)), memory: summary(r.other.content, 40) })}
                  >
                    {t('rel.remove')}
                  </button>
                ) : null}
              </div>
              <Link to={`/memories/${r.other.id}`} className="row-link">
                {summary(r.other.content, 160)}
              </Link>
              <p className="muted small" style={{ margin: 0 }}>
                {t('rel.by', { name: actorDisplay(t, r.created_by, r.created_by_name, undefined) })} · <Time iso={r.created_at} />
                {r.note ? <> · “{r.note}”</> : null}
              </p>
            </li>
          ))}
        </ul>
      )}
      {canEdit && memory.status !== 'deleted' ? <AddRelation memory={memory} existing={list} onAdded={refresh} /> : null}
    </Section>
  )
}

function AddRelation({ memory, existing, onAdded }: { memory: Memory; existing: MemoryRelation[]; onAdded: (otherId: string) => void }) {
  const { t } = useI18n()
  const toast = useToast()
  const typeId = useId()
  const pickName = useId()
  const [type, setType] = useState<RelationType>('related')
  const [query, setQuery] = useState('')
  const [results, setResults] = useState<RelatedMemory[] | null>(null)
  const [target, setTarget] = useState<string>('')
  const [note, setNote] = useState('')

  const find = useMutation({
    mutationFn: async (q: string): Promise<RelatedMemory[]> => {
      if (ULID.test(q)) {
        const m = await memories.get(q.toUpperCase())
        return [m]
      }
      const res = await search.query({ query: q, statuses: ['active', 'archived'], limit: 10 })
      return res.items.map((h) => h.memory)
    },
    onSuccess: (items) => {
      const list = items.filter((m) => m.id !== memory.id)
      setResults(list)
      setTarget(list.length === 1 ? list[0]!.id : '')
    },
  })
  const add = useMutation({
    mutationFn: () => memories.addRelation(memory.id, { to_id: target, type, ...(note.trim() ? { note: note.trim() } : {}) }),
    onSuccess: () => {
      onAdded(target)
      toast(t('rel.added'))
      setResults(null)
      setTarget('')
      setQuery('')
      setNote('')
    },
  })
  function submitSearch(e: FormEvent) {
    e.preventDefault()
    if (query.trim()) find.mutate(query.trim())
  }
  const already = (id: string) => existing.some((r) => r.other.id === id && r.type === type)

  return (
    <div className="stack">
      <h3>{t('rel.add')}</h3>
      <form className="relation-form" onSubmit={submitSearch} role="search" aria-label={t('rel.findLabel')}>
        <div className="field">
          <label htmlFor={typeId}>{t('rel.type')}</label>
          <select id={typeId} value={type} onChange={(e) => setType(e.target.value as RelationType)} aria-describedby={`${typeId}-help`}>
            {TYPES.map((x) => (
              <option key={x} value={x}>
                {t(`rel.type.${x}`)}
              </option>
            ))}
          </select>
        </div>
        <Field label={t('rel.find')} help={t('rel.findHelp')}>
          {({ id, describedBy }) => (
            <div className="input-row">
              <input id={id} type="search" value={query} onChange={(e) => setQuery(e.target.value)} aria-describedby={describedBy} />
              <button type="submit" className="btn" disabled={!query.trim() || find.isPending}>
                {find.isPending ? t('common.loading') : t('rel.findSubmit')}
              </button>
            </div>
          )}
        </Field>
        <p className="help span-2" id={`${typeId}-help`}>
          {t(`rel.type.${type}.help`)}
        </p>
      </form>
      {find.isError ? (
        <p className="field-error" role="alert">
          {errorMessage(t, find.error)}
        </p>
      ) : null}
      {results ? (
        results.length === 0 ? (
          <p className="muted small" role="status">
            {t('rel.noMatches')}
          </p>
        ) : (
          <form
            onSubmit={(e) => {
              e.preventDefault()
              if (target) add.mutate()
            }}
          >
            <fieldset>
              <legend>{t('rel.pick')}</legend>
              <ul className="pick-list">
                {results.map((m) => (
                  <li key={m.id}>
                    <label>
                      <input type="radio" name={pickName} value={m.id} checked={target === m.id} onChange={() => setTarget(m.id)} disabled={already(m.id)} />
                      <span>
                        {summary(m.content, 140)}
                        <span className="badges">
                          <KindBadge kind={m.kind} />
                          {m.status !== 'active' ? <StatusBadge status={m.status} /> : null}
                          {already(m.id) ? <span className="muted small">{t('rel.already')}</span> : null}
                        </span>
                      </span>
                    </label>
                  </li>
                ))}
              </ul>
            </fieldset>
            <Field label={t('rel.note')} optional>
              {({ id }) => <input id={id} value={note} onChange={(e) => setNote(e.target.value)} />}
            </Field>
            {add.isError ? (
              <p className="field-error" role="alert">
                {errorMessage(t, add.error)}
              </p>
            ) : null}
            <div className="form-actions">
              <button type="submit" className="btn btn-primary" disabled={!target || add.isPending}>
                {add.isPending ? t('common.saving') : t(`rel.submit.${type}`)}
              </button>
            </div>
          </form>
        )
      ) : null}
    </div>
  )
}

// ---- injection history ------------------------------------------------------------

export function InjectionHistory({ memory }: { memory: Memory }) {
  const { t } = useI18n()
  const agents = useAgents()
  const q = useQuery({ queryKey: qk.memoryInjections(memory.id), queryFn: () => injections.list({ memory_id: memory.id, limit: 50 }) })
  const rows = q.data ?? []
  return (
    <Section title={t('injHist.title')} description={t('injHist.help')}>
      {q.isPending ? (
        <Loading />
      ) : q.isError ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      ) : rows.length === 0 ? (
        <p className="muted">{t('injHist.empty')}</p>
      ) : (
        <div className="table-wrap">
          <table className="table">
            <caption className="sr-only">{t('injHist.title')}</caption>
            <thead>
              <tr>
                <th scope="col">{t('injHist.when')}</th>
                <th scope="col">{t('injHist.event')}</th>
                <th scope="col">{t('injHist.session')}</th>
                <th scope="col">{t('injHist.used')}</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((inj) => {
                const hit = inj.memories?.[memory.id]?.hit
                const agent = agents.data?.find((a) => a.id === inj.agent_id)?.name
                return (
                  <tr key={inj.id}>
                    <td className="nowrap">
                      <Time iso={inj.created_at} />
                    </td>
                    <td>
                      <Badge tone={inj.event === 'session-start' ? 'indigo' : 'ochre'}>{t(inj.event === 'session-start' ? 'inj.event.start' : 'inj.event.prompt')}</Badge>
                      {inj.query ? <div className="small muted">“{summary(inj.query, 80)}”</div> : null}
                    </td>
                    <td className="small">
                      {inj.session_id ? <Link to={`/injections/${inj.session_id}`}>{agent ? t('injHist.sessionOf', { agent }) : t('injHist.openSession')}</Link> : '—'}
                    </td>
                    <td className="small">
                      {hit ? (
                        <>
                          <Badge tone="green">{labelHitVia(t, hit.via)}</Badge> <Time iso={hit.at} />
                        </>
                      ) : (
                        <span className="muted">{t('injHist.notUsed')}</span>
                      )}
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
