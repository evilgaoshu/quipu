import * as RD from '@radix-ui/react-dialog'
import { useState, type FormEvent, type ReactNode } from 'react'
import { useI18n } from '../i18n'
import { errorMessage } from '../lib/util'

interface ModalProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  title: ReactNode
  description?: ReactNode
  children?: ReactNode
  /** Prevent closing by Escape / outside click (e.g. while showing a one-time secret). */
  locked?: boolean
  wide?: boolean
  /** Stack above regular modals (e.g. global step-up re-authentication prompt). */
  top?: boolean
}

export function Modal({ open, onOpenChange, title, description, children, locked, wide, top }: ModalProps) {
  const { t } = useI18n()
  return (
    <RD.Root open={open} onOpenChange={onOpenChange}>
      <RD.Portal>
        <RD.Overlay className={`dialog-overlay${top ? ' dialog-overlay-top' : ''}`} />
        <RD.Content
          className={`dialog${wide ? ' dialog-wide' : ''}${top ? ' dialog-top' : ''}`}
          onEscapeKeyDown={locked ? (e) => e.preventDefault() : undefined}
          onPointerDownOutside={locked ? (e) => e.preventDefault() : undefined}
          onInteractOutside={locked ? (e) => e.preventDefault() : undefined}
          {...(description ? {} : { 'aria-describedby': undefined })}
        >
          <RD.Title className="dialog-title">{title}</RD.Title>
          {description ? <RD.Description className="dialog-desc">{description}</RD.Description> : null}
          {children}
          {!locked ? (
            <RD.Close className="dialog-x" aria-label={t('common.close')}>
              <span aria-hidden="true">×</span>
            </RD.Close>
          ) : null}
        </RD.Content>
      </RD.Portal>
    </RD.Root>
  )
}

interface ConfirmProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  title: ReactNode
  body?: ReactNode
  confirmLabel: string
  danger?: boolean
  /** Extra fields (reason, acknowledgement). */
  children?: ReactNode
  /** Disable the confirm button (e.g. until an acknowledgement box is ticked). */
  canConfirm?: boolean
  onConfirm: () => Promise<unknown> | void
}

/** A confirmation dialog that runs an async action and shows its error inline. */
export function ConfirmDialog({ open, onOpenChange, title, body, confirmLabel, danger, children, canConfirm = true, onConfirm }: ConfirmProps) {
  const { t } = useI18n()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)

  async function submit(e: FormEvent) {
    e.preventDefault()
    setBusy(true)
    setError(null)
    try {
      await onConfirm()
      onOpenChange(false)
    } catch (err) {
      setError(err)
    } finally {
      setBusy(false)
    }
  }

  return (
    <Modal
      open={open}
      onOpenChange={(o) => {
        if (!o) setError(null)
        onOpenChange(o)
      }}
      title={title}
      description={body}
    >
      <form onSubmit={submit}>
        {children}
        {error ? (
          <p className="field-error" role="alert">
            {errorMessage(t, error)}
          </p>
        ) : null}
        <div className="dialog-actions">
          <RD.Close type="button" className="btn">
            {t('common.cancel')}
          </RD.Close>
          <button type="submit" className={`btn ${danger ? 'btn-danger' : 'btn-primary'}`} disabled={busy || !canConfirm}>
            {busy ? t('common.saving') : confirmLabel}
          </button>
        </div>
      </form>
    </Modal>
  )
}
