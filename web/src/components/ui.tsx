import { useEffect, useId, useRef, useState, type ReactNode } from 'react'
import type { MemoryKind, MemoryMode, MemoryStatus, Trust } from '../api/types'
import { useI18n } from '../i18n'
import { labelKind, labelMode, labelModeHelp, labelStatus, labelTrust, labelTrustTitle } from '../i18n/labels'
import { errorMessage } from '../lib/util'

// ---- badges ---------------------------------------------------------------

const KIND_TONE: Record<MemoryKind, string> = {
  fact: 'indigo',
  preference: 'green',
  decision: 'red',
  procedure: 'ochre',
  note: 'brown',
}

export function Badge({ tone = 'muted', solid, title, children }: { tone?: string; solid?: boolean; title?: string; children: ReactNode }) {
  return (
    <span className={`badge badge-${tone}${solid ? ' badge-solid' : ''}`} title={title}>
      {children}
    </span>
  )
}

export function KindBadge({ kind }: { kind: MemoryKind }) {
  const { t } = useI18n()
  return <Badge tone={KIND_TONE[kind] ?? 'muted'}>{labelKind(t, kind)}</Badge>
}

export function ModeBadge({ mode }: { mode: MemoryMode }) {
  const { t } = useI18n()
  return (
    <span className={`mode mode-${mode}`} title={labelModeHelp(t, mode)}>
      <span className="mode-glyph" aria-hidden="true" />
      {labelMode(t, mode)}
    </span>
  )
}

export function TrustBadge({ trust }: { trust: Trust }) {
  const { t } = useI18n()
  return (
    <Badge tone={trust === 'human' ? 'green' : 'ochre'} title={labelTrustTitle(t, trust)}>
      <span aria-hidden="true">{trust === 'human' ? '✓ ' : '◇ '}</span>
      {labelTrust(t, trust)}
    </Badge>
  )
}

export function StatusBadge({ status }: { status: MemoryStatus }) {
  const { t } = useI18n()
  const tone = status === 'active' ? 'green' : status === 'pending' ? 'ochre' : status === 'deleted' ? 'red' : 'muted'
  return <Badge tone={tone}>{labelStatus(t, status)}</Badge>
}

// ---- layout bits ----------------------------------------------------------

export function PageHeader({ title, actions, children }: { title: ReactNode; actions?: ReactNode; children?: ReactNode }) {
  return (
    <header className="page-header">
      <div className="page-header-main">
        <h1 tabIndex={-1} data-page-title>
          {title}
        </h1>
        {children}
      </div>
      {actions ? <div className="page-header-actions">{actions}</div> : null}
    </header>
  )
}

export function Section({ title, description, actions, children, id }: { title: ReactNode; description?: ReactNode; actions?: ReactNode; children: ReactNode; id?: string }) {
  const hid = useId()
  return (
    <section className="card" aria-labelledby={hid} id={id}>
      <div className="card-head">
        <div>
          <h2 id={hid}>{title}</h2>
          {description ? <p className="muted small">{description}</p> : null}
        </div>
        {actions ? <div className="card-actions">{actions}</div> : null}
      </div>
      {children}
    </section>
  )
}

export function Empty({ title, children, action }: { title: string; children?: ReactNode; action?: ReactNode }) {
  return (
    <div className="empty">
      <svg className="empty-art" viewBox="0 0 64 40" aria-hidden="true">
        <path d="M4 6 Q32 12 60 6" />
        <path d="M16 8 V30" className="cord-red" />
        <path d="M32 9 V26" className="cord-indigo" />
        <path d="M48 8 V34" className="cord-ochre" />
      </svg>
      <p className="empty-title">{title}</p>
      {children ? <p className="muted">{children}</p> : null}
      {action}
    </div>
  )
}

export function ErrorState({ error, onRetry }: { error: unknown; onRetry?: () => void }) {
  const { t } = useI18n()
  return (
    <div className="alert alert-error" role="alert">
      <p className="alert-title">{t('error.title')}</p>
      <p>{errorMessage(t, error)}</p>
      {onRetry ? (
        <button type="button" className="btn btn-sm" onClick={onRetry}>
          {t('common.retry')}
        </button>
      ) : null}
    </div>
  )
}

export function Loading({ label }: { label?: string }) {
  const { t } = useI18n()
  return (
    <div className="loading" role="status" aria-live="polite">
      <span className="spinner" aria-hidden="true" />
      {label ?? t('common.loading')}
    </div>
  )
}

export function Time({ iso }: { iso: string | undefined }) {
  const { formatRelative, formatDate, t } = useI18n()
  if (!iso) return <span className="muted">{t('common.never')}</span>
  return (
    <time dateTime={iso} title={formatDate(iso)}>
      {formatRelative(iso)}
    </time>
  )
}

// ---- form fields ----------------------------------------------------------

interface FieldProps {
  label: ReactNode
  help?: ReactNode
  error?: string | undefined
  optional?: boolean
  children: (ids: { id: string; describedBy: string | undefined; invalid: boolean }) => ReactNode
  className?: string
}

/** Wires label, help text and error message to the control via ids. */
export function Field({ label, help, error, optional, children, className }: FieldProps) {
  const { t } = useI18n()
  const id = useId()
  const helpId = help ? `${id}-help` : undefined
  const errId = error ? `${id}-err` : undefined
  const describedBy = [helpId, errId].filter(Boolean).join(' ') || undefined
  return (
    <div className={`field${className ? ' ' + className : ''}`}>
      <label htmlFor={id}>
        {label}
        {optional ? <span className="muted small"> ({t('common.optional')})</span> : null}
      </label>
      {children({ id, describedBy, invalid: Boolean(error) })}
      {help ? (
        <p id={helpId} className="help">
          {help}
        </p>
      ) : null}
      {error ? (
        <p id={errId} className="field-error">
          {error}
        </p>
      ) : null}
    </div>
  )
}

export function CopyButton({ text, label, className }: { text: string; label?: string; className?: string }) {
  const { t } = useI18n()
  const [state, setState] = useState<'idle' | 'ok' | 'fail'>('idle')
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined)
  useEffect(() => () => clearTimeout(timer.current), [])
  async function copy() {
    try {
      await navigator.clipboard.writeText(text)
      setState('ok')
    } catch {
      setState('fail')
    }
    clearTimeout(timer.current)
    timer.current = setTimeout(() => setState('idle'), 2500)
  }
  return (
    <>
      <button type="button" className={className ? `btn ${className}` : 'btn'} onClick={copy}>
        {state === 'ok' ? t('common.copied') : (label ?? t('common.copy'))}
      </button>
      <span role="status" className="sr-only">
        {state === 'ok' ? t('common.copied') : ''}
      </span>
      {state === 'fail' ? (
        <p className="field-error" role="alert">
          {t('common.copyFailed')}
        </p>
      ) : null}
    </>
  )
}
