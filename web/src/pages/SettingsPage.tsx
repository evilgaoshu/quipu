import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useEffect, useId, useState, type FormEvent } from 'react'
import { index as indexApi, settings as api } from '../api/endpoints'
import { qk, useIndexStatus, useProviders } from '../api/queries'
import {
  PROVIDERS,
  type EmbeddingProviderSettings,
  type LLMProviderSettings,
  type ProviderKind,
  type ProviderName,
  type ProviderSettings,
  type ProviderSettingsUpdate,
  type ProviderTestResult,
} from '../api/types'
import { ConfirmDialog } from '../components/Dialog'
import { useToast } from '../components/Toast'
import { Badge, ErrorState, Field, Loading, PageHeader, Section } from '../components/ui'
import { useI18n } from '../i18n'
import { errorMessage } from '../lib/util'
import { useTitle } from '../lib/useTitle'

interface ProviderForm {
  provider: ProviderName
  base_url: string
  model: string
  dim: number
  api_key: string
}

function formFrom(s: LLMProviderSettings | EmbeddingProviderSettings): ProviderForm {
  return { provider: s.provider, base_url: s.base_url ?? '', model: s.model ?? '', dim: 'dim' in s ? s.dim : 0, api_key: '' }
}

function toUpdate(current: ProviderSettings, kind: ProviderKind, f: ProviderForm): ProviderSettingsUpdate {
  // PUT takes the whole structure; the other section is sent unchanged and
  // without api_key, which means "keep".
  const llm = { provider: current.llm.provider, base_url: current.llm.base_url, model: current.llm.model }
  const embedding = { provider: current.embedding.provider, base_url: current.embedding.base_url, model: current.embedding.model, dim: current.embedding.dim }
  const key = f.api_key.trim() ? { api_key: f.api_key.trim() } : {}
  if (kind === 'llm') return { llm: { provider: f.provider, base_url: f.base_url.trim(), model: f.model.trim(), ...key }, embedding }
  return { llm, embedding: { provider: f.provider, base_url: f.base_url.trim(), model: f.model.trim(), dim: f.dim, ...key } }
}

function ProviderCard({ kind, current }: { kind: ProviderKind; current: ProviderSettings }) {
  const { t } = useI18n()
  const qc = useQueryClient()
  const toast = useToast()
  const section = current[kind]
  const [form, setForm] = useState<ProviderForm>(() => formFrom(section))
  useEffect(() => setForm(formFrom(section)), [section])
  const [test, setTest] = useState<ProviderTestResult | { error: string } | null>(null)
  const providerId = useId()
  const label = kind === 'llm' ? t('providers.llm') : t('providers.embedding')

  const saved = formFrom(section)
  const dirty =
    form.provider !== saved.provider ||
    form.base_url !== saved.base_url ||
    form.model !== saved.model ||
    (kind === 'embedding' && form.dim !== saved.dim) ||
    form.api_key.trim() !== ''
  const reindex = kind === 'embedding' && (form.provider !== saved.provider || form.model !== saved.model || form.dim !== saved.dim)

  const save = useMutation({
    mutationFn: () => api.putProviders(toUpdate(current, kind, form)),
    onSuccess: (s) => {
      qc.setQueryData(qk.providers, s)
      void qc.invalidateQueries({ queryKey: qk.indexStatus })
      setTest(null)
      toast(t('provider.saved', { kind: label }))
    },
  })
  const runTest = useMutation({
    mutationFn: () => api.testProvider(kind),
    onMutate: () => setTest(null),
    onSuccess: (r) => setTest(r),
    onError: (e) => setTest({ error: errorMessage(t, e) }),
  })

  function submit(e: FormEvent) {
    e.preventDefault()
    save.mutate()
  }

  const none = form.provider === 'none'
  return (
    <Section title={label} description={kind === 'llm' ? t('providers.llmHelp') : t('providers.embeddingHelp')}>
      <form onSubmit={submit}>
        <div className="field">
          <label htmlFor={providerId}>{t('provider.provider')}</label>
          <select id={providerId} value={form.provider} onChange={(e) => setForm({ ...form, provider: e.target.value as ProviderName })}>
            {PROVIDERS.map((p) => (
              <option key={p} value={p}>
                {t(`provider.${p}`)}
              </option>
            ))}
          </select>
        </div>
        {none ? (
          <p className="muted small">{t('provider.disabled')}</p>
        ) : (
          <>
            <Field label={t('provider.baseUrl')} optional>
              {({ id }) => (
                <input
                  id={id}
                  type="url"
                  className="mono"
                  value={form.base_url}
                  onChange={(e) => setForm({ ...form, base_url: e.target.value })}
                  placeholder={form.provider === 'gemini' ? 'https://generativelanguage.googleapis.com' : 'https://api.openai.com/v1'}
                  spellCheck={false}
                />
              )}
            </Field>
            <div className={kind === 'embedding' ? 'row-2' : undefined}>
              <Field label={t('provider.model')}>
                {({ id }) => <input id={id} className="mono" value={form.model} onChange={(e) => setForm({ ...form, model: e.target.value })} spellCheck={false} />}
              </Field>
              {kind === 'embedding' ? (
                <Field label={t('provider.dim')}>
                  {({ id }) => (
                    <input
                      id={id}
                      type="number"
                      min={1}
                      step={1}
                      value={Number.isNaN(form.dim) ? '' : form.dim}
                      onChange={(e) => setForm({ ...form, dim: e.target.valueAsNumber })}
                    />
                  )}
                </Field>
              ) : null}
            </div>
            <Field
              label={
                <>
                  {t('provider.apiKey')}{' '}
                  {section.api_key_set ? <Badge tone="green">{t('provider.keySet')}</Badge> : <Badge tone="muted">{t('provider.keyNotSet')}</Badge>}
                </>
              }
              help={t('provider.keyHelp')}
            >
              {({ id, describedBy }) => (
                <input
                  id={id}
                  type="password"
                  autoComplete="off"
                  value={form.api_key}
                  onChange={(e) => setForm({ ...form, api_key: e.target.value })}
                  placeholder={section.api_key_set ? t('provider.keyPlaceholderSet') : t('provider.keyPlaceholder')}
                  aria-describedby={describedBy}
                  spellCheck={false}
                />
              )}
            </Field>
          </>
        )}
        {reindex ? (
          <p className="alert alert-warn small" role="note">
            {t('provider.reindexWarning')}
          </p>
        ) : null}
        {save.isError ? <ErrorState error={save.error} /> : null}
        <div className="form-actions">
          <div className="test-result" role="status" aria-live="polite">
            {runTest.isPending ? <span className="muted">{t('provider.testing')}</span> : null}
            {test && 'ok' in test ? (
              test.ok ? (
                <span className="ok">✓ {t('provider.testOk', { ms: test.latency_ms })}</span>
              ) : (
                <span className="field-error">
                  ✕ {t('provider.testFail')}
                  {test.detail ? `: ${test.detail}` : ''}
                </span>
              )
            ) : null}
            {test && 'error' in test ? (
              <span className="field-error">
                ✕ {t('provider.testFail')}: {test.error}
              </span>
            ) : null}
            {dirty && !runTest.isPending && !test ? <span className="muted small">{t('provider.saveFirst')}</span> : null}
          </div>
          <button type="button" className="btn" onClick={() => runTest.mutate()} disabled={dirty || none || runTest.isPending}>
            {t('provider.test')}
          </button>
          <button type="submit" className="btn btn-primary" disabled={!dirty || save.isPending}>
            {save.isPending ? t('common.saving') : t('provider.save', { kind: label })}
          </button>
        </div>
      </form>
    </Section>
  )
}

function IndexCard() {
  const { t, formatNumber } = useI18n()
  const qc = useQueryClient()
  const toast = useToast()
  const status = useIndexStatus()
  const [confirm, setConfirm] = useState(false)

  return (
    <Section
      title={t('index.title')}
      actions={
        <button type="button" className="btn" onClick={() => setConfirm(true)} disabled={!status.data || status.data.rebuilding || status.data.provider === 'none' || !status.data.provider}>
          {t('index.rebuild')}
        </button>
      }
    >
      {status.isPending ? (
        <Loading />
      ) : status.isError ? (
        <ErrorState error={status.error} onRetry={() => void status.refetch()} />
      ) : (
        (() => {
          const s = status.data
          const pct = s.total ? Math.round((s.indexed / s.total) * 100) : 100
          return (
            <>
              <p className="small">
                <span className="muted">{t('index.embedding')}: </span>
                {s.provider && s.provider !== 'none' ? (
                  <span className="mono">
                    {s.provider} · {s.model} · {s.dim}d
                  </span>
                ) : (
                  <span className="muted">{t('index.none')}</span>
                )}
              </p>
              <dl className="stats">
                <div>
                  <dt>{t('index.total')}</dt>
                  <dd>{formatNumber(s.total)}</dd>
                </div>
                <div>
                  <dt>{t('index.indexed')}</dt>
                  <dd>{formatNumber(s.indexed)}</dd>
                </div>
                <div>
                  <dt>{t('index.pending')}</dt>
                  <dd className={s.pending ? 'warn' : undefined}>{formatNumber(s.pending)}</dd>
                </div>
                <div>
                  <dt>{t('index.failed')}</dt>
                  <dd className={s.failed ? 'field-error' : undefined}>{formatNumber(s.failed)}</dd>
                </div>
              </dl>
              <div
                className="meter"
                role="progressbar"
                aria-valuemin={0}
                aria-valuemax={s.total}
                aria-valuenow={s.indexed}
                aria-valuetext={t('index.progress', { indexed: s.indexed, total: s.total })}
                aria-label={t('index.title')}
              >
                <span style={{ width: `${pct}%` }} />
              </div>
              <p className="small muted" aria-live="polite">
                {s.rebuilding ? t('index.rebuilding') : t('index.progress', { indexed: formatNumber(s.indexed), total: formatNumber(s.total) })}
              </p>
            </>
          )
        })()
      )}
      <ConfirmDialog
        open={confirm}
        onOpenChange={setConfirm}
        title={t('index.rebuildTitle')}
        body={t('index.rebuildBody')}
        confirmLabel={t('index.rebuild')}
        onConfirm={async () => {
          await indexApi.rebuild()
          await qc.invalidateQueries({ queryKey: qk.indexStatus })
          toast(t('index.rebuildStarted'))
        }}
      />
    </Section>
  )
}

export function SettingsPage() {
  const { t } = useI18n()
  useTitle(t('settings.title'))
  const providers = useProviders()
  return (
    <>
      <PageHeader title={t('settings.title')} />
      <div className="stack-lg">
        <div>
          <h2 className="section-title">{t('providers.title')}</h2>
          <p className="muted">{t('providers.help')}</p>
        </div>
        {providers.isPending ? (
          <Loading />
        ) : providers.isError ? (
          <ErrorState error={providers.error} onRetry={() => void providers.refetch()} />
        ) : (
          <div className="grid-2">
            <ProviderCard kind="llm" current={providers.data} />
            <ProviderCard kind="embedding" current={providers.data} />
          </div>
        )}
        <IndexCard />
      </div>
    </>
  )
}
