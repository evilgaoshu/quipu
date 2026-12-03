import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useId, useState, type FormEvent } from 'react'
import { Link } from 'react-router'
import { importExport } from '../api/endpoints'
import { qk, useDemo } from '../api/queries'
import type { ExportFormat, ImportFormat, ImportItemStatus, ImportOptions, ImportReport } from '../api/types'
import { useToast } from '../components/Toast'
import { Badge, ErrorState, PageHeader, Section } from '../components/ui'
import { useI18n, type MessageKey } from '../i18n'
import { labelImportFormat, labelImportStatus, labelProjectKind, labelRedactionType } from '../i18n/labels'
import { useCurrentProject } from '../lib/currentProject'
import { errorMessage, fieldError, isFieldError, saveBlob } from '../lib/util'
import { useTitle } from '../lib/useTitle'

const IMPORT_FORMATS: ImportFormat[] = ['quipu-jsonl', 'mem0', 'markdown']
const STATUS_TONE: Record<ImportItemStatus, string> = { created: 'green', updated: 'indigo', unchanged: 'muted', duplicate: 'brown', skipped: 'muted', error: 'red' }
const MAX_ROWS = 200

export function ImportExportPage() {
  const { t } = useI18n()
  const demo = useDemo()
  const demoMode = Boolean(demo.data?.enabled)
  useTitle(t('nav.importExport'))
  return (
    <>
      <PageHeader title={t('nav.importExport')}>
        <p className="muted">{t('io.intro')}</p>
      </PageHeader>
      <div className="stack-lg">
        {demoMode ? (
          <p className="alert alert-info" role="note">
            {t('demo.importExportDisabled')}
          </p>
        ) : !demo.isPending ? (
          <>
            <ImportSection />
            <ExportSection />
          </>
        ) : null}
      </div>
    </>
  )
}

function ReportView({ report }: { report: ImportReport }) {
  const { t, formatNumber } = useI18n()
  const [filter, setFilter] = useState<ImportItemStatus | ''>('')
  const filterId = useId()
  const stats: [MessageKey, number, string?][] = [
    ['io.total', report.total],
    ['io.created', report.created, 'ok'],
    ['io.updated', report.updated],
    ['io.unchanged', report.unchanged],
    ['io.duplicates', report.duplicates],
    ['io.skipped', report.skipped],
    ['io.errors', report.errors, report.errors ? 'field-error' : undefined],
    ['io.redacted', report.redacted, report.redacted ? 'warn' : undefined],
  ]
  const items = report.items.filter((i) => !filter || i.status === filter)
  return (
    <div className="stack">
      <dl className="stats stats-8" aria-label={t('io.reportLabel')}>
        {stats.map(([k, n, cls]) => (
          <div key={k}>
            <dt>{t(k)}</dt>
            <dd className={cls}>{formatNumber(n)}</dd>
          </div>
        ))}
      </dl>
      {report.redacted ? (
        <p className="alert alert-warn small" role="note">
          {report.redacted === 1 ? t('io.redactedNoteOne') : t('io.redactedNote', { n: report.redacted })}
        </p>
      ) : null}
      {report.projects_created?.length ? (
        <p className="small">
          {report.dry_run ? t('io.projectsWillBeCreated') : t('io.projectsCreated')}{' '}
          {report.projects_created.map((p, i) => (
            <span key={p.id || p.name}>
              {i ? ', ' : ''}
              {report.dry_run ? <strong>{p.name}</strong> : <Link to={`/projects/${p.id}`}>{p.name}</Link>}
            </span>
          ))}
        </p>
      ) : null}
      {report.items.length ? (
        <>
          <div className="toolbar">
            <div className="filter">
              <label htmlFor={filterId}>{t('io.showRows')}</label>
              <select id={filterId} value={filter} onChange={(e) => setFilter(e.target.value as ImportItemStatus | '')}>
                <option value="">{t('common.all')}</option>
                {(Object.keys(STATUS_TONE) as ImportItemStatus[]).map((s) => (
                  <option key={s} value={s}>
                    {t(`io.status.${s}`)}
                  </option>
                ))}
              </select>
            </div>
          </div>
          <div className="table-wrap report-table">
            <table className="table">
              <caption className="sr-only">{t('io.reportLabel')}</caption>
              <thead>
                <tr>
                  <th scope="col" className="num">
                    {t('io.line')}
                  </th>
                  <th scope="col">{t('common.status')}</th>
                  <th scope="col">{t('io.detail')}</th>
                </tr>
              </thead>
              <tbody>
                {items.slice(0, MAX_ROWS).map((it, i) => (
                  <tr key={`${it.line}-${i}`}>
                    <td className="num">{it.line}</td>
                    <td>
                      <Badge tone={STATUS_TONE[it.status] ?? 'muted'}>{labelImportStatus(t, it.status)}</Badge>
                    </td>
                    <td className="small">
                      {it.reason ? <span>{it.reason} </span> : null}
                      {it.external_id ? <span className="mono muted">{it.external_id} </span> : null}
                      {it.redactions?.length ? (
                        <Badge tone="red">{t('run.redacted', { types: it.redactions.map((r) => labelRedactionType(t, r)).join(', ') })}</Badge>
                      ) : null}
                      {!report.dry_run && it.memory_id && (it.status === 'created' || it.status === 'updated') ? (
                        <Link to={`/memories/${it.memory_id}`} className="mono">
                          {t('review.openMemory')}
                        </Link>
                      ) : null}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          {items.length > MAX_ROWS || report.items_truncated ? <p className="muted small">{t('io.truncated', { n: Math.min(items.length, MAX_ROWS) })}</p> : null}
        </>
      ) : null}
    </div>
  )
}

function ImportSection() {
  const { t } = useI18n()
  const qc = useQueryClient()
  const toast = useToast()
  const { projects } = useCurrentProject()
  const writable = projects.filter((p) => !p.archived_at && p.perms.includes('write'))
  const [file, setFile] = useState<File | null>(null)
  const [format, setFormat] = useState<ImportFormat | ''>('')
  const [projectId, setProjectId] = useState('')
  const [projectBy, setProjectBy] = useState<'app' | 'agent' | 'user'>('app')
  const [preview, setPreview] = useState<ImportReport | null>(null)
  const [done, setDone] = useState<ImportReport | null>(null)
  const ids = { file: useId(), format: useId(), project: useId(), by: useId() }

  const opts = (): ImportOptions => ({
    ...(format ? { format } : {}),
    ...(projectId ? { project_id: projectId } : {}),
    ...(format === 'mem0' && !projectId ? { project_by: projectBy } : {}),
  })
  const reset = () => {
    setPreview(null)
    setDone(null)
    dry.reset()
    run.reset()
  }
  const dry = useMutation({
    mutationFn: () => importExport.importFile(file!, { ...opts(), dry_run: true }),
    onSuccess: (r) => setPreview(r),
  })
  const run = useMutation({
    mutationFn: () => importExport.importFile(file!, opts()),
    onSuccess: (r) => {
      setDone(r)
      setPreview(null)
      void qc.invalidateQueries({ queryKey: qk.memoriesAll })
      void qc.invalidateQueries({ queryKey: qk.projects })
      void qc.invalidateQueries({ queryKey: qk.reviewsAll })
      toast(r.created + r.updated === 1 ? t('io.importedOne') : t('io.imported', { n: r.created + r.updated }))
    },
  })
  function submit(e: FormEvent) {
    e.preventDefault()
    if (file) dry.mutate()
  }
  const error = dry.error ?? run.error
  const changes = preview ? preview.created + preview.updated : 0

  return (
    <Section title={t('io.importTitle')} description={t('io.importHelp')}>
      <form onSubmit={submit} noValidate>
        <div className="row-2">
          <div className="field">
            <label htmlFor={ids.file}>{t('io.file')}</label>
            <input
              id={ids.file}
              type="file"
              accept=".jsonl,.ndjson,.json,.md,.markdown,.zip,.gz,application/json,text/markdown"
              onChange={(e) => {
                setFile(e.target.files?.[0] ?? null)
                reset()
              }}
              aria-describedby={`${ids.file}-help`}
            />
            <p className="help" id={`${ids.file}-help`}>
              {t('io.fileHelp')}
            </p>
          </div>
          <div className="field">
            <label htmlFor={ids.format}>{t('io.format')}</label>
            <select
              id={ids.format}
              value={format}
              onChange={(e) => {
                setFormat(e.target.value as ImportFormat | '')
                reset()
              }}
              aria-invalid={fieldError(t, error, 'format') ? true : undefined}
            >
              <option value="">{t('io.detect')}</option>
              {IMPORT_FORMATS.map((f) => (
                <option key={f} value={f}>
                  {t(`io.format.${f}`)}
                </option>
              ))}
            </select>
            {fieldError(t, error, 'format') ? <p className="field-error">{fieldError(t, error, 'format')}</p> : null}
          </div>
        </div>
        <div className="row-2">
          <div className="field">
            <label htmlFor={ids.project}>{t('io.target')}</label>
            <select
              id={ids.project}
              value={projectId}
              onChange={(e) => {
                setProjectId(e.target.value)
                reset()
              }}
              aria-describedby={`${ids.project}-help`}
              aria-invalid={fieldError(t, error, 'project_id') ? true : undefined}
            >
              <option value="">{t('io.targetFromFile')}</option>
              {writable.map((p) => (
                <option key={p.id} value={p.id}>
                  {p.name} ({labelProjectKind(t, p.kind)})
                </option>
              ))}
            </select>
            <p className="help" id={`${ids.project}-help`}>
              {t('io.targetHelp')}
            </p>
            {fieldError(t, error, 'project_id') ? <p className="field-error">{fieldError(t, error, 'project_id')}</p> : null}
          </div>
          {format === 'mem0' && !projectId ? (
            <div className="field">
              <label htmlFor={ids.by}>{t('io.projectBy')}</label>
              <select id={ids.by} value={projectBy} onChange={(e) => setProjectBy(e.target.value as 'app' | 'agent' | 'user')}>
                <option value="app">{t('io.projectBy.app')}</option>
                <option value="agent">{t('io.projectBy.agent')}</option>
                <option value="user">{t('io.projectBy.user')}</option>
              </select>
            </div>
          ) : null}
        </div>
        {error && !isFieldError(error, ['format', 'project_id']) ? <ErrorState error={error} /> : null}
        <div className="form-actions">
          <button type="submit" className="btn" disabled={!file || dry.isPending || run.isPending}>
            {dry.isPending ? t('io.previewing') : t('io.preview')}
          </button>
        </div>
      </form>

      {preview ? (
        <div className="io-report" aria-live="polite">
          <h3>{t('io.previewTitle', { name: file?.name ?? '' })}</h3>
          <p className="muted small">{t('io.previewHelp', { format: labelImportFormat(t, preview.format) })}</p>
          <ReportView report={preview} />
          <div className="form-actions">
            <button type="button" className="btn btn-ghost" onClick={reset}>
              {t('common.cancel')}
            </button>
            <button type="button" className="btn btn-primary" onClick={() => run.mutate()} disabled={run.isPending || changes === 0}>
              {run.isPending ? t('io.importing') : changes === 1 ? t('io.confirmOne') : t('io.confirm', { n: changes })}
            </button>
          </div>
          {changes === 0 ? <p className="muted small">{t('io.nothingToImport')}</p> : null}
        </div>
      ) : null}
      {done ? (
        <div className="io-report" aria-live="polite">
          <h3>{t('io.doneTitle')}</h3>
          <ReportView report={done} />
        </div>
      ) : null}
    </Section>
  )
}

function ExportSection() {
  const { t } = useI18n()
  const toast = useToast()
  const { projects } = useCurrentProject()
  const readable = projects.filter((p) => p.perms.includes('read'))
  const [selected, setSelected] = useState<string[]>([])
  const [format, setFormat] = useState<ExportFormat>('quipu-jsonl')
  const [allStatuses, setAllStatuses] = useState(false)
  const formatName = useId()
  const download = useMutation({
    mutationFn: () =>
      importExport.download({
        format,
        ...(selected.length ? { project_ids: selected } : {}),
        ...(allStatuses ? { status: ['all'] } : {}),
      }),
    onSuccess: ({ blob, filename }) => {
      saveBlob(blob, filename)
      toast(t('io.downloaded', { name: filename }))
    },
    onError: (e) => toast(errorMessage(t, e), 'error'),
  })
  const toggle = (id: string, on: boolean) => setSelected((s) => (on ? [...s, id] : s.filter((x) => x !== id)))

  return (
    <Section title={t('io.exportTitle')} description={t('io.exportHelp')}>
      <form
        onSubmit={(e) => {
          e.preventDefault()
          download.mutate()
        }}
      >
        <fieldset className="field">
          <legend>{t('io.projects')}</legend>
          <p className="help">{t('io.projectsHelp')}</p>
          <div className="check-grid">
            {readable.map((p) => (
              <label key={p.id} className="check">
                <input type="checkbox" checked={selected.includes(p.id)} onChange={(e) => toggle(p.id, e.target.checked)} />
                {p.name}
                {p.archived_at ? <span className="muted small"> ({t('projects.archived')})</span> : null}
              </label>
            ))}
          </div>
        </fieldset>
        <fieldset className="field">
          <legend>{t('io.format')}</legend>
          {(['quipu-jsonl', 'markdown'] as ExportFormat[]).map((f) => (
            <label key={f} className="check">
              <input type="radio" name={formatName} checked={format === f} onChange={() => setFormat(f)} />
              {t(`io.format.${f}`)} <span className="muted small">— {t(`io.format.${f}.help`)}</span>
            </label>
          ))}
        </fieldset>
        <label className="check">
          <input type="checkbox" checked={allStatuses} onChange={(e) => setAllStatuses(e.target.checked)} />
          {t('io.allStatuses')}
        </label>
        <p className="help">{format === 'markdown' ? t('io.statusMarkdown') : t('io.statusJsonl')}</p>
        <div className="form-actions">
          <button type="submit" className="btn btn-primary" disabled={download.isPending}>
            {download.isPending ? t('io.downloading') : t('io.download')}
          </button>
        </div>
      </form>
    </Section>
  )
}
