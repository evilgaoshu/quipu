import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useEffect, useId, useState, type FormEvent } from 'react'
import { isApiError } from '../api/client'
import { index as indexApi, settings as api } from '../api/endpoints'
import { qk, useDemo, useIndexStatus, useMe, useProviders } from '../api/queries'
import {
  PROVIDERS,
  type EmbeddingProviderSettings,
  type LLMProviderSettings,
  type ProviderKind,
  type ProviderName,
  type ProviderSettings,
  type ProviderTestResult,
  type ProviderUpdate,
} from '../api/types'
import { ConfirmDialog } from '../components/Dialog'
import { useToast } from '../components/Toast'
import { Badge, ErrorState, Field, Loading, PageHeader, Section } from '../components/ui'
import { useI18n } from '../i18n'
import { labelIndexSpaceStatus, labelProviderName, labelProviderSource } from '../i18n/labels'
import { errorMessage, fieldError, isFieldError } from '../lib/util'
import { useTitle } from '../lib/useTitle'
import { ActiveSessionsCard, PasswordCard, SecuritySettingsCard, TwoFactorCard } from './AccountSecurity'

interface ProviderForm {
  provider: ProviderName
  base_url: string
  model: string
  /** dim (embedding) or max_tokens (llm); NaN = empty = server default. */
  num: number
  api_key: string
}

function formFrom(kind: ProviderKind, s: LLMProviderSettings | EmbeddingProviderSettings): ProviderForm {
  const n = kind === 'embedding' ? (s as EmbeddingProviderSettings).dim : (s as LLMProviderSettings).max_tokens
  return { provider: s.provider || 'none', base_url: s.base_url ?? '', model: s.model ?? '', num: n && n > 0 ? n : NaN, api_key: '' }
}

function sameNum(a: number, b: number) {
  return (Number.isNaN(a) && Number.isNaN(b)) || a === b
}

/** PUT sends only the edited kind; api_key is omitted unless typed (omitted = keep). */
function toUpdate(kind: ProviderKind, f: ProviderForm): ProviderUpdate {
  const u: ProviderUpdate = { provider: f.provider, base_url: f.base_url.trim(), model: f.model.trim() }
  if (!Number.isNaN(f.num) && f.num > 0) {
    if (kind === 'embedding') u.dim = f.num
    else u.max_tokens = f.num
  }
  if (f.api_key.trim()) u.api_key = f.api_key.trim()
  return u
}

/**
 * True when the form sends requests somewhere else than the saved settings:
 * another base URL, or another provider's default endpoint. The server then
 * refuses to reuse the saved key (400 api_key_required), so it must be typed again.
 */
function endpointChanged(form: ProviderForm, saved: ProviderForm): boolean {
  const norm = (u: string) => u.trim().replace(/\/+$/, '')
  if (norm(form.base_url) !== norm(saved.base_url)) return true
  return norm(form.base_url) === '' && form.provider !== saved.provider && saved.provider !== 'none'
}

const FIELD_NAMES =['base_url', 'model', 'dim', 'max_tokens', 'api_key', 'provider'].flatMap((f) => [f, `llm.${f}`, `embedding.${f}`])

/** Progress of the background rebuild queued by an embedding change. */
function ReindexProgress({ job }: { job: number }) {
  const { t, formatNumber } = useI18n()
  const status = useIndexStatus()
  const s = status.data
  if (!s) return null
  const done = !s.rebuilding && s.pending === 0
  const pct = s.total ? Math.round((s.indexed / s.total) * 100) : 100
  return (
    <div className={`alert ${done ? 'alert-info' : 'alert-warn'} small`} role="status" aria-live="polite">
      <p className="alert-title">{done ? t('provider.reindexDone', { job }) : t('provider.reindexRunning', { job })}</p>
      <div className="meter" aria-hidden="true">
        <span style={{ width: `${pct}%` }} />
      </div>
      <p>{t('index.progress', { indexed: formatNumber(s.indexed), total: formatNumber(s.total) })}</p>
    </div>
  )
}

function ProviderCard({ kind, current }: { kind: ProviderKind; current: ProviderSettings }) {
  const { t } = useI18n()
  const qc = useQueryClient()
  const toast = useToast()
  const section = current[kind]
  const [form, setForm] = useState<ProviderForm>(() => formFrom(kind, section))
  useEffect(() => setForm(formFrom(kind, section)), [kind, section])
  const [test, setTest] = useState<ProviderTestResult | { error: string } | null>(null)
  const [confirmClear, setConfirmClear] = useState(false)
  const [reindexJob, setReindexJob] = useState<number | null>(null)
  const providerId = useId()
  const label = kind === 'llm' ? t('providers.llm') : t('providers.embedding')

  const saved = formFrom(kind, section)
  const dirty =
    form.provider !== saved.provider ||
    form.base_url !== saved.base_url ||
    form.model !== saved.model ||
    !sameNum(form.num, saved.num) ||
    form.api_key.trim() !== ''
  // A saved key is never sent to a new endpoint: ask for it again.
  const keyNeeded = form.provider !== 'none' && section.api_key_set && !form.api_key.trim() && endpointChanged(form, saved)
  const reindex = kind === 'embedding' &&(form.provider !== saved.provider || form.model !== saved.model || !sameNum(form.num, saved.num))

  const onSaved = (s: ProviderSettings, msg: string) => {
    // reindex_job_id is only part of the PUT response; keep the cache shape of GET.
    const { reindex_job_id, ...view } = s
    qc.setQueryData(qk.providers, view)
    void qc.invalidateQueries({ queryKey: qk.indexStatus })
    setTest(null)
    setReindexJob(kind === 'embedding' && reindex_job_id ? reindex_job_id : null)
    toast(msg)
  }
  const save = useMutation({
    mutationFn: () => api.putProviders({ [kind]: toUpdate(kind, form) }),
    onSuccess: (s) => onSaved(s, t('provider.saved', { kind: label })),
  })
  const keyError = keyNeeded
    ? t('provider.keyRequired')
    : isApiError(save.error) && save.error.code === 'api_key_required'
      ? t('provider.keyRequired')
      : fieldError(t, save.error, [`${kind}.api_key`, 'api_key'])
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
  const numLabel = kind === 'embedding' ? t('provider.dim') : t('provider.maxTokens')
  const numHelp = kind === 'embedding' ? t('provider.dimHelp') : t('provider.maxTokensHelp')
  return (
    <Section
      title={label}
      description={kind === 'llm' ? t('providers.llmHelp') : t('providers.embeddingHelp')}
      actions={<Badge tone={section.source === 'database' ? 'indigo' : section.source === 'config' ? 'brown' : 'muted'}>{labelProviderSource(t, section.source || 'none')}</Badge>}
    >
      {section.error ? (
        <p className="alert alert-error small" role="alert">
          {t('provider.error', { error: section.error })}
        </p>
      ) : null}
      <form onSubmit={submit} noValidate>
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
            <Field label={t('provider.baseUrl')} optional error={fieldError(t, save.error, [`${kind}.base_url`, 'base_url'])}>
              {({ id, describedBy, invalid }) => (
                <input
                  id={id}
                  aria-describedby={describedBy}
                  aria-invalid={invalid || undefined}
                  type="url"
                  className="mono"
                  value={form.base_url}
                  onChange={(e) => setForm({ ...form, base_url: e.target.value })}
                  placeholder={form.provider === 'gemini' ? 'https://generativelanguage.googleapis.com' : 'https://api.openai.com/v1'}
                  spellCheck={false}
                />
              )}
            </Field>
            <div className="row-2">
              <Field label={t('provider.model')} error={fieldError(t, save.error, [`${kind}.model`, 'model'])}>
                {({ id, describedBy, invalid }) => (
                  <input id={id} className="mono" value={form.model} onChange={(e) => setForm({ ...form, model: e.target.value })} spellCheck={false} aria-describedby={describedBy} aria-invalid={invalid || undefined} />
                )}
              </Field>
              <Field label={numLabel} help={numHelp} optional error={fieldError(t, save.error, kind === 'embedding' ? ['embedding.dim', 'dim'] : ['llm.max_tokens', 'max_tokens'])}>
                {({ id, describedBy, invalid }) => (
                  <input
                    aria-invalid={invalid || undefined}
                    id={id}
                    type="number"
                    min={1}
                    step={1}
                    value={Number.isNaN(form.num) ? '' : form.num}
                    onChange={(e) => setForm({ ...form, num: e.target.valueAsNumber })}
                    aria-describedby={describedBy}
                  />
                )}
              </Field>
            </div>
            <Field
              label={
                <>
                  {t('provider.apiKey')}{' '}
                  {section.api_key_set ? <Badge tone="green">{t('provider.keySet')}</Badge> : <Badge tone="muted">{t('provider.keyNotSet')}</Badge>}
                </>
              }
              help={t('provider.keyHelp')}
              error={keyError}
            >
              {({ id, describedBy, invalid }) => (
                <div className="input-row">
                  <input
                    id={id}
                    aria-invalid={invalid || undefined}
                    type="password"
                    autoComplete="off"
                    value={form.api_key}
                    onChange={(e) => setForm({ ...form, api_key: e.target.value })}
                    placeholder={section.api_key_set ? t('provider.keyPlaceholderSet') : t('provider.keyPlaceholder')}
                    aria-describedby={describedBy}
                    spellCheck={false}
                  />
                  {section.api_key_set && section.source === 'database' ? (
                    <button type="button" className="btn btn-ghost" onClick={() => setConfirmClear(true)}>
                      {t('provider.clearKey')}
                    </button>
                  ) : null}
                </div>
              )}
            </Field>
          </>
        )}
        {reindex ? (
          <p className="alert alert-warn small" role="note">
            {t('provider.reindexWarning')}
          </p>
        ) : null}
        {reindexJob !== null && !reindex ? <ReindexProgress job={reindexJob} /> : null}
        {save.isError && !isFieldError(save.error, FIELD_NAMES) ? <ErrorState error={save.error} /> : null}
        <div className="form-actions">
          <div className="test-result" role="status" aria-live="polite">
            {runTest.isPending ? <span className="muted">{t('provider.testing')}</span> : null}
            {test && 'ok' in test ? (
              test.ok ? (
                <span className="ok">✓ {t('provider.testOk', { ms: test.latency_ms })}</span>
              ) : (
                <span className="field-error">
                  ✕ {test.detail ? t('provider.testFailDetail', { label: t('provider.testFail'), detail: test.detail }) : t('provider.testFail')}
                </span>
              )
            ) : null}
            {test && 'error' in test ? (
              <span className="field-error">
                ✕ {t('provider.testFailDetail', { label: t('provider.testFail'), detail: test.error })}
              </span>
            ) : null}
            {dirty && !runTest.isPending && !test ? <span className="muted small">{t('provider.saveFirst')}</span> : null}
          </div>
          <button type="button" className="btn" onClick={() => runTest.mutate()} disabled={dirty || none || runTest.isPending}>
            {t('provider.test')}
          </button>
          <button type="submit" className="btn btn-primary" disabled={!dirty || save.isPending || keyNeeded}>
            {save.isPending ? t('common.saving') : t('provider.save', { kind: label })}
          </button>
        </div>
      </form>
      <ConfirmDialog
        open={confirmClear}
        onOpenChange={setConfirmClear}
        title={t('provider.clearKeyTitle', { kind: label })}
        body={t('provider.clearKeyBody')}
        confirmLabel={t('provider.clearKey')}
        danger
        onConfirm={async () => {
          // An empty api_key clears the stored key; other fields stay as saved.
          onSaved(await api.putProviders({ [kind]: { ...toUpdate(kind, saved), api_key: '' } }), t('provider.keyCleared'))
        }}
      />
    </Section>
  )
}

function IndexCard({ demoMode }: { demoMode: boolean }) {
  const { t, formatNumber } = useI18n()
  const qc = useQueryClient()
  const toast = useToast()
  const status = useIndexStatus()
  const [confirm, setConfirm] = useState(false)
  const [force, setForce] = useState(false)
  const configured = Boolean(status.data?.provider && status.data.provider !== 'none')

  return (
    <Section
      title={t('index.title')}
      actions={
        demoMode ? undefined : (
          <button
            type="button"
            className="btn"
            onClick={() => {
              setForce(false)
              setConfirm(true)
            }}
            disabled={!status.data || status.data.rebuilding || !configured || status.data.can_rebuild === false}
            aria-describedby={status.data?.can_rebuild === false ? 'rebuild-admin-only' : undefined}
          >
            {t('index.rebuild')}
          </button>
        )
      }
    >
      {!demoMode && status.data?.can_rebuild === false ? (
        <p className="muted small" id="rebuild-admin-only">
          {t('index.rebuildAdminOnly')}
        </p>
      ) : null}
      {status.isPending ? (
        <Loading />
      ) : status.isError ? (
        isApiError(status.error) && status.error.isForbidden ? (
          <p className="muted">{t('index.forbidden')}</p>
        ) : (
          <ErrorState error={status.error} onRetry={() => void status.refetch()} />
        )
      ) : (
        (() => {
          const s = status.data
          const pct = s.total ? Math.round((s.indexed / s.total) * 100) : 100
          return (
            <>
              <dl className="meta">
                <dt>{t('index.embedding')}</dt>
                <dd>
                  {configured ? (
                    <span className="mono">
                      {labelProviderName(t, s.provider)} · {s.model} · {t('index.dim', { n: s.dim })}
                    </span>
                  ) : (
                    <span className="muted">{t('index.none')}</span>
                  )}
                </dd>
                <dt>{t('index.serving')}</dt>
                <dd className={s.serving ? 'mono' : 'muted'}>{s.serving || t('index.servingNone')}</dd>
              </dl>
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
              {s.spaces && s.spaces.length > 0 ? (
                <>
                  <h3>{t('index.spaces')}</h3>
                  <ul className="bindings">
                    {s.spaces.map((sp) => (
                      <li key={sp.id}>
                        <Badge tone={sp.status === 'active' ? 'green' : sp.status === 'building' ? 'ochre' : 'muted'}>{labelIndexSpaceStatus(t, sp.status)}</Badge>
                        <span className="mono">
                          {sp.model.provider}/{sp.model.model}@{sp.model.dim}
                        </span>
                        <span className="muted small">{t('index.vectors', { n: formatNumber(sp.vectors) })}</span>
                      </li>
                    ))}
                  </ul>
                </>
              ) : null}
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
          await indexApi.rebuild(force)
          await qc.invalidateQueries({ queryKey: qk.indexStatus })
          toast(t('index.rebuildStarted'))
        }}
      >
        <label className="check">
          <input type="checkbox" checked={force} onChange={(e) => setForce(e.target.checked)} />
          {t('index.force')}
        </label>
      </ConfirmDialog>
    </Section>
  )
}

export function SettingsPage() {
  const { t } = useI18n()
  useTitle(t('settings.title'))
  const demo = useDemo()
  const demoMode = Boolean(demo.data?.enabled)
  const allowRestricted = !demo.isPending && !demoMode
  const providers = useProviders(allowRestricted)
  const me = useMe()
  const isUser = me.data?.principal.type === 'user'
  return (
    <>
      <PageHeader title={t('settings.title')} />
      <div className="stack-lg">
        {demoMode ? (
          <p className="alert alert-info" role="note">
            {t('demo.settingsDisabled')}
          </p>
        ) : null}
        {isUser ? (
          <>
            <div>
              <h2 className="section-title">{t('account.title')}</h2>
            </div>
            {allowRestricted ? (
              <div className="grid-2">
                <TwoFactorCard />
                <PasswordCard />
              </div>
            ) : null}
            <ActiveSessionsCard />
            {allowRestricted && me.data?.principal.is_admin ? <SecuritySettingsCard /> : null}
          </>
        ) : null}
        {allowRestricted ? (
          <>
            <div>
              <h2 className="section-title">{t('providers.title')}</h2>
              <p className="muted">{t('providers.help')}</p>
            </div>
            {providers.isPending ? (
              <Loading />
            ) : providers.isError ? (
              isApiError(providers.error) && providers.error.isForbidden ? (
                <p className="alert alert-info">{t('settings.forbidden')}</p>
              ) : (
                <ErrorState error={providers.error} onRetry={() => void providers.refetch()} />
              )
            ) : (
              <div className="grid-2">
                <ProviderCard kind="llm" current={providers.data} />
                <ProviderCard kind="embedding" current={providers.data} />
              </div>
            )}
          </>
        ) : null}
        <IndexCard demoMode={!allowRestricted} />
      </div>
    </>
  )
}
