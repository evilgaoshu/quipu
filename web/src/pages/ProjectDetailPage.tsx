import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useEffect, useState, type FormEvent } from 'react'
import { Link, useNavigate, useParams } from 'react-router'
import { isApiError } from '../api/client'
import { projects as api } from '../api/endpoints'
import { qk } from '../api/queries'
import type { Binding, BindingType, DecayMode, ExtractionMode, InjectTrust, ProjectSettings, ProjectWithPerms } from '../api/types'
import type { MessageKey } from '../i18n'
import { ConfirmDialog } from '../components/Dialog'
import { useToast } from '../components/Toast'
import { Badge, Empty, ErrorState, Field, Loading, PageHeader, Section } from '../components/ui'
import { useI18n } from '../i18n'
import { labelBindingType, labelProjectKind } from '../i18n/labels'
import { useCurrentProject } from '../lib/currentProject'
import { errorMessage, fieldError, isFieldError } from '../lib/util'
import { useTitle } from '../lib/useTitle'

export function ProjectDetailPage() {
  const { id = '' } = useParams()
  const { t } = useI18n()
  const project = useQuery({ queryKey: qk.project(id), queryFn: () => api.get(id) })
  useTitle(project.data?.name ?? t('project.title'))
  if (project.isPending) return <Loading />
  if (project.isError) {
    if (isApiError(project.error) && project.error.isNotFound) {
      return (
        <>
          <PageHeader title={t('project.title')} />
          <Empty title={t('error.notFound')} action={<Link className="btn" to="/projects">{t('project.back')}</Link>} />
        </>
      )
    }
    return <ErrorState error={project.error} onRetry={() => void project.refetch()} />
  }
  return <ProjectDetail key={project.data.id} project={project.data} />
}

function ProjectDetail({ project }: { project: ProjectWithPerms }) {
  const { t } = useI18n()
  const qc = useQueryClient()
  const toast = useToast()
  const navigate = useNavigate()
  const { setProjectId } = useCurrentProject()
  const archived = Boolean(project.archived_at)
  // Settings, bindings and lifecycle need manage rights (can_manage). An
  // archived project's memories are read-only, but its metadata, settings and
  // bindings stay editable (docs/api.md), so archiving does not lock them.
  const readOnly = !project.can_manage
  const [name, setName] = useState(project.name)
  const [description, setDescription] = useState(project.description)
  const [confirmArchive, setConfirmArchive] = useState(false)

  const refresh = () => {
    void qc.invalidateQueries({ queryKey: qk.project(project.id) })
    void qc.invalidateQueries({ queryKey: qk.projects })
  }
  const save = useMutation({
    mutationFn: () => api.update(project.id, { name: name.trim(), description: description.trim() }),
    onSuccess: () => {
      refresh()
      toast(t('project.saved'))
    },
  })
  const unarchive = useMutation({
    mutationFn: () => api.unarchive(project.id),
    onSuccess: () => {
      refresh()
      toast(t('project.unarchivedToast'))
    },
    onError: (e) => toast(errorMessage(t, e), 'error'),
  })
  function submit(e: FormEvent) {
    e.preventDefault()
    if (name.trim()) save.mutate()
  }
  const dirty = name.trim() !== project.name || description.trim() !== project.description

  return (
    <>
      <p className="crumb">
        <Link to="/projects">← {t('project.back')}</Link>
      </p>
      <PageHeader
        title={project.name}
        actions={
          <button
            type="button"
            className="btn"
            onClick={() => {
              setProjectId(project.id)
              navigate('/memories')
            }}
          >
            {t('project.openMemories')}
          </button>
        }
      >
        <div className="badges">
          <Badge tone="brown">{labelProjectKind(t, project.kind)}</Badge>
          {project.team_id ? (
            <Link to={`/teams/${project.team_id}`} className="small">
              {t('project.openTeam')}
            </Link>
          ) : null}
          {archived ? <Badge tone="muted">{t('projects.archived')}</Badge> : null}
          <span className="mono small muted">{project.id}</span>
        </div>
      </PageHeader>
      {archived ? (
        <p className="alert alert-info" role="note">
          {project.can_manage ? t('project.archivedManageBanner') : t('project.archivedBanner')}
        </p>
      ) : null}
      {!project.can_manage ? (
        <p className="alert alert-info" role="note">
          {t('project.cannotManage')}
        </p>
      ) : null}

      <div className="stack-lg">
        <Section title={t('project.details')}>
          <form onSubmit={submit}>
            <fieldset disabled={readOnly} className="plain">
              <div className="row-2">
                <Field label={t('common.name')} error={fieldError(t, save.error, 'name')}>
                  {({ id, describedBy, invalid }) => (
                    <input id={id} value={name} onChange={(e) => setName(e.target.value)} required maxLength={100} aria-invalid={invalid || undefined} aria-describedby={describedBy} />
                  )}
                </Field>
                <Field label={t('common.description')} optional>
                  {({ id }) => <input id={id} value={description} onChange={(e) => setDescription(e.target.value)} />}
                </Field>
              </div>
              <div className="form-actions">
                {save.isError && !isFieldError(save.error, ['name']) ? <span className="field-error">{errorMessage(t, save.error)}</span> : null}
                <button type="submit" className="btn btn-primary" disabled={!dirty || !name.trim() || save.isPending}>
                  {save.isPending ? t('common.saving') : t('common.save')}
                </button>
              </div>
            </fieldset>
          </form>
        </Section>

        <SettingsSection projectId={project.id} disabled={readOnly} />
        <BindingsSection projectId={project.id} disabled={readOnly} />

        {project.can_manage ? (
        <Section title={t('project.lifecycle')}>
          {archived ? (
            <button type="button" className="btn" onClick={() => unarchive.mutate()} disabled={unarchive.isPending}>
              {t('project.unarchive')}
            </button>
          ) : (
            <>
              <p className="muted small">{t('project.archiveBody')}</p>
              <button type="button" className="btn btn-danger-outline" onClick={() => setConfirmArchive(true)}>
                {t('project.archive')}
              </button>
            </>
          )}
        </Section>
        ) : null}
      </div>

      <ConfirmDialog
        open={confirmArchive}
        onOpenChange={setConfirmArchive}
        title={t('project.archiveTitle', { name: project.name })}
        body={t('project.archiveBody')}
        confirmLabel={t('project.archive')}
        danger
        onConfirm={async () => {
          await api.archive(project.id)
          refresh()
          toast(t('project.archivedToast'))
        }}
      />
    </>
  )
}

const LIMITS = {
  inject_budget_tokens: [1, 100000],
  prompt_budget_tokens: [1, 100000],
  auto_inject_limit: [1, 100],
  decay_days: [1, 3650],
} as const
type NumberField = keyof typeof LIMITS

function inRange(v: number, [min, max]: readonly [number, number]) {
  return Number.isInteger(v) && v >= min && v <= max
}

function SettingsSection({ projectId, disabled }: { projectId: string; disabled: boolean }) {
  const { t } = useI18n()
  const qc = useQueryClient()
  const toast = useToast()
  const settings = useQuery({ queryKey: qk.projectSettings(projectId), queryFn: () => api.getSettings(projectId) })
  const [form, setForm] = useState<ProjectSettings | null>(null)
  useEffect(() => {
    if (settings.data) setForm(settings.data)
  }, [settings.data])

  const save = useMutation({
    // PUT replaces the whole object, so always send every field.
    mutationFn: (s: ProjectSettings) => api.putSettings(projectId, s),
    onSuccess: (s) => {
      qc.setQueryData(qk.projectSettings(projectId), s)
      toast(t('project.settingsSaved'))
    },
  })

  const valid = form ? (Object.keys(LIMITS) as NumberField[]).every((k) => inRange(form[k], LIMITS[k])) : true
  const dirty = form && settings.data ? JSON.stringify(form) !== JSON.stringify(settings.data) : false

  const numberField = (k: NumberField, label: MessageKey, help: MessageKey, step: number) => {
    const ok = form ? inRange(form[k], LIMITS[k]) : true
    return (
      <Field label={t(label)} help={t(help)} error={ok ? fieldError(t, save.error, k) : t('common.range', { min: LIMITS[k][0], max: LIMITS[k][1] })}>
        {({ id, describedBy, invalid }) => (
          <input
            id={id}
            type="number"
            inputMode="numeric"
            min={LIMITS[k][0]}
            max={LIMITS[k][1]}
            step={step}
            value={form && !Number.isNaN(form[k]) ? form[k] : ''}
            onChange={(e) => form && setForm({ ...form, [k]: e.target.valueAsNumber })}
            aria-describedby={describedBy}
            aria-invalid={invalid || undefined}
          />
        )}
      </Field>
    )
  }

  return (
    <Section title={t('project.settings')}>
      {settings.isPending || !form ? (
        settings.isError ? (
          <ErrorState error={settings.error} onRetry={() => void settings.refetch()} />
        ) : (
          <Loading />
        )
      ) : (
        <form
          noValidate
          onSubmit={(e) => {
            e.preventDefault()
            if (valid) save.mutate(form)
          }}
        >
          <fieldset disabled={disabled} className="plain">
            <div className="row-3">
              {numberField('inject_budget_tokens', 'project.injectBudget', 'project.injectBudgetHelp', 1)}
              {numberField('prompt_budget_tokens', 'project.promptBudget', 'project.promptBudgetHelp', 1)}
              {numberField('auto_inject_limit', 'project.autoLimit', 'project.autoLimitHelp', 1)}
            </div>
            <div className="row-2">
              <fieldset className="field">
                <legend>{t('project.extraction')}</legend>
                {(['on', 'review', 'off'] as ExtractionMode[]).map((m) => (
                  <label key={m} className="check">
                    <input type="radio" name={`extraction-${projectId}`} checked={form.extraction === m} onChange={() => setForm({ ...form, extraction: m })} />
                    {t(`project.extraction.${m}`)}
                  </label>
                ))}
              </fieldset>
              <fieldset className="field">
                <legend>{t('project.injectTrust')}</legend>
                {(['any', 'human'] as InjectTrust[]).map((m) => (
                  <label key={m} className="check">
                    <input type="radio" name={`trust-${projectId}`} checked={form.inject_trust === m} onChange={() => setForm({ ...form, inject_trust: m })} />
                    {t(`project.injectTrust.${m}`)}
                  </label>
                ))}
              </fieldset>
            </div>
            <div className="field">
              <label className="check">
                <input
                  type="checkbox"
                  checked={form.agent_write_review}
                  onChange={(e) => setForm({ ...form, agent_write_review: e.target.checked })}
                  aria-describedby={`awr-help-${projectId}`}
                />
                {t('project.agentWriteReview')}
              </label>
              <p className="help" id={`awr-help-${projectId}`}>
                {t('project.agentWriteReviewHelp')}
              </p>
            </div>
            <fieldset className="field decay" aria-describedby={`decay-help-${projectId}`}>
              <legend>{t('project.decay')}</legend>
              <p className="help" id={`decay-help-${projectId}`}>
                {t('project.decayHelp')}
              </p>
              <div className="radio-cards">
                {(['off', 'flag', 'demote'] as DecayMode[]).map((m) => (
                  <label key={m} className={`radio-card${form.decay === m ? ' is-checked' : ''}`}>
                    <input type="radio" name={`decay-${projectId}`} checked={form.decay === m} onChange={() => setForm({ ...form, decay: m })} aria-describedby={`decay-${m}-${projectId}`} />
                    <span className="radio-card-body">
                      <strong>{t(`decay.${m}`)}</strong>
                      <span className="help" id={`decay-${m}-${projectId}`}>
                        {t(`decay.${m}.help`, { days: form.decay_days || 90 })}
                      </span>
                    </span>
                  </label>
                ))}
              </div>
            </fieldset>
            {form.decay !== 'off' ? <div className="row-3">{numberField('decay_days', 'project.decayDays', 'project.decayDaysHelp', 1)}</div> : null}
            <div className="form-actions">
              {save.isError && !isFieldError(save.error, Object.keys(LIMITS)) ? <span className="field-error">{errorMessage(t, save.error)}</span> : null}
              <button type="button" className="btn btn-ghost" disabled={!dirty} onClick={() => setForm(settings.data ?? null)}>
                {t('common.reset')}
              </button>
              <button type="submit" className="btn btn-primary" disabled={!dirty || !valid || save.isPending}>
                {save.isPending ? t('common.saving') : t('common.save')}
              </button>
            </div>
          </fieldset>
        </form>
      )}
    </Section>
  )
}

function BindingsSection({ projectId, disabled }: { projectId: string; disabled: boolean }) {
  const { t } = useI18n()
  const qc = useQueryClient()
  const toast = useToast()
  const bindings = useQuery({ queryKey: qk.bindings(projectId), queryFn: () => api.listBindings(projectId) })
  const [type, setType] = useState<BindingType>('git_remote')
  const [pattern, setPattern] = useState('')

  const add = useMutation({
    mutationFn: () => api.addBinding(projectId, { type, pattern: pattern.trim() }),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: qk.bindings(projectId) })
      void qc.invalidateQueries({ queryKey: qk.projects })
      setPattern('')
      toast(t('binding.added'))
    },
  })
  const remove = useMutation({
    mutationFn: (b: Binding) => api.deleteBinding(projectId, b.id),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: qk.bindings(projectId) })
      toast(t('binding.removed'))
    },
    onError: (e) => toast(errorMessage(t, e), 'error'),
  })

  function submit(e: FormEvent) {
    e.preventDefault()
    if (pattern.trim()) add.mutate()
  }

  return (
    <Section title={t('project.bindings')} description={t('project.bindingsHelp')}>
      {bindings.isPending ? (
        <Loading />
      ) : bindings.isError ? (
        <ErrorState error={bindings.error} onRetry={() => void bindings.refetch()} />
      ) : bindings.data.length === 0 ? (
        <p className="muted">{t('binding.empty')}</p>
      ) : (
        <ul className="bindings">
          {bindings.data.map((b) => (
            <li key={b.id}>
              <Badge tone={b.type === 'git_remote' ? 'indigo' : 'ochre'}>{labelBindingType(t, b.type)}</Badge>
              <span className="mono">{b.pattern}</span>
              {!disabled ? (
                <button
                  type="button"
                  className="btn btn-sm btn-ghost"
                  onClick={() => remove.mutate(b)}
                  disabled={remove.isPending}
                  aria-label={t('binding.removeLabel', { value: b.pattern })}
                >
                  {t('binding.remove')}
                </button>
              ) : null}
            </li>
          ))}
        </ul>
      )}
      {!disabled ? (
        <form className="binding-form" onSubmit={submit}>
          <div className="field">
            <label htmlFor={`btype-${projectId}`}>{t('binding.type')}</label>
            <select id={`btype-${projectId}`} value={type} onChange={(e) => setType(e.target.value as BindingType)}>
              <option value="git_remote">{t('binding.type.git_remote')}</option>
              <option value="path">{t('binding.type.path')}</option>
            </select>
          </div>
          <div className="field grow">
            <label htmlFor={`bvalue-${projectId}`}>{t('binding.value')}</label>
            <input
              id={`bvalue-${projectId}`}
              className="mono"
              value={pattern}
              onChange={(e) => setPattern(e.target.value)}
              placeholder={type === 'git_remote' ? t('binding.repoPlaceholder') : t('binding.pathPlaceholder')}
              spellCheck={false}
            />
          </div>
          <button type="submit" className="btn" disabled={add.isPending || !pattern.trim()}>
            {t('binding.add')}
          </button>
          {add.isError ? (
            <p className="field-error" role="alert">
              {errorMessage(t, add.error)}
            </p>
          ) : null}
        </form>
      ) : null}
    </Section>
  )
}
