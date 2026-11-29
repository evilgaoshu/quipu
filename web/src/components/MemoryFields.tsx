import { useId } from 'react'
import { KINDS, MODES, type MemoryKind, type MemoryMode, type Scope } from '../api/types'
import { useI18n } from '../i18n'
import { charCount, HARD_LIMIT, SOFT_LIMIT } from '../lib/util'
import { Field } from './ui'

export interface MemoryDraft {
  content: string
  kind: MemoryKind
  mode: MemoryMode
  repos: string
  paths: string
  tags: string
}

export function draftFrom(m: { content: string; kind: MemoryKind; mode: MemoryMode; scope?: Scope }): MemoryDraft {
  return {
    content: m.content,
    kind: m.kind,
    mode: m.mode,
    repos: (m.scope?.repos ?? []).join(', '),
    paths: (m.scope?.paths ?? []).join(', '),
    tags: (m.scope?.tags ?? []).join(', '),
  }
}

export function validateDraft(t: ReturnType<typeof useI18n>['t'], d: MemoryDraft): string | undefined {
  const n = charCount(d.content)
  if (n === 0) return t('memory.contentRequired')
  if (n > HARD_LIMIT) return t('memory.overHard')
  return undefined
}

export function MemoryFields({
  draft,
  onChange,
  contentError,
  disabled,
  autoFocus,
}: {
  draft: MemoryDraft
  onChange: (d: MemoryDraft) => void
  contentError?: string | undefined
  disabled?: boolean
  autoFocus?: boolean
}) {
  const { t } = useI18n()
  const modeName = useId()
  const counterId = useId()
  const n = charCount(draft.content)
  const set = (patch: Partial<MemoryDraft>) => onChange({ ...draft, ...patch })
  const counterTone = n > HARD_LIMIT ? 'field-error' : n > SOFT_LIMIT ? 'warn' : 'muted'

  return (
    <div className="memory-fields">
      <Field label={t('memory.content')} help={t('memory.contentHelp', { soft: SOFT_LIMIT, hard: HARD_LIMIT })} error={contentError}>
        {({ id, describedBy, invalid }) => (
          <>
            <textarea
              id={id}
              className="content-input"
              rows={7}
              value={draft.content}
              onChange={(e) => set({ content: e.target.value })}
              aria-describedby={[describedBy, counterId].filter(Boolean).join(' ')}
              aria-invalid={invalid || n > HARD_LIMIT || undefined}
              disabled={disabled}
              autoFocus={autoFocus}
              required
            />
            <p id={counterId} className={`counter small ${counterTone}`}>
              {t('memory.chars', { n, hard: HARD_LIMIT })}
              {n > HARD_LIMIT ? ` · ${t('memory.overHard')}` : n > SOFT_LIMIT ? ` · ${t('memory.overSoft')}` : ''}
            </p>
          </>
        )}
      </Field>

      <div className="row-2">
        <Field label={t('memory.kind')}>
          {({ id }) => (
            <select id={id} value={draft.kind} onChange={(e) => set({ kind: e.target.value as MemoryKind })} disabled={disabled}>
              {KINDS.map((k) => (
                <option key={k} value={k}>
                  {t(`kind.${k}`)}
                </option>
              ))}
            </select>
          )}
        </Field>
      </div>

      <fieldset className="field radio-cards" disabled={disabled}>
        <legend>{t('memory.mode')}</legend>
        {MODES.map((m) => (
          <label key={m} className={`radio-card${draft.mode === m ? ' is-checked' : ''}`}>
            <input type="radio" name={modeName} value={m} checked={draft.mode === m} onChange={() => set({ mode: m })} />
            <span className="radio-card-body">
              <span className={`mode mode-${m}`}>
                <span className="mode-glyph" aria-hidden="true" />
                {t(`mode.${m}`)}
              </span>
              <span className="muted small">{t(`mode.${m}.help`)}</span>
            </span>
          </label>
        ))}
      </fieldset>

      <details className="scope-details" open={Boolean(draft.repos || draft.paths || draft.tags)}>
        <summary>{t('memory.scope')}</summary>
        <p className="help">{t('memory.scopeHelp')}</p>
        <div className="row-3">
          <Field label={t('memory.scopeRepos')} optional>
            {({ id }) => <input id={id} value={draft.repos} onChange={(e) => set({ repos: e.target.value })} disabled={disabled} placeholder="github.com/org/repo" />}
          </Field>
          <Field label={t('memory.scopePaths')} optional>
            {({ id }) => <input id={id} value={draft.paths} onChange={(e) => set({ paths: e.target.value })} disabled={disabled} placeholder="internal/**" />}
          </Field>
          <Field label={t('memory.scopeTags')} optional>
            {({ id }) => <input id={id} value={draft.tags} onChange={(e) => set({ tags: e.target.value })} disabled={disabled} />}
          </Field>
        </div>
      </details>
    </div>
  )
}
