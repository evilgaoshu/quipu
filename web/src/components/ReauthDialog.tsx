// Global step-up re-authentication modal. Registered with the API client so
// any request answering 403 reauth_required opens this dialog, verifies the
// caller's password or TOTP/recovery code via POST /v1/auth/reauth, and lets
// the client transparently retry the original request(s).

import { useQueryClient } from '@tanstack/react-query'
import { useCallback, useEffect, useRef, useState, type FormEvent } from 'react'
import { useLocation } from 'react-router'
import { isApiError, setReauthHandler } from '../api/client'
import { auth } from '../api/endpoints'
import { qk } from '../api/queries'
import type { MeResponse, ReauthMethod } from '../api/types'
import { useI18n } from '../i18n'
import { errorMessage, fieldError } from '../lib/util'
import { Modal } from './Dialog'
import { Field } from './ui'

interface PendingReauth {
  methods: ReauthMethod[]
  resolve: (ok: boolean) => void
}

export function ReauthBridge() {
  const { t } = useI18n()
  const qc = useQueryClient()
  const location = useLocation()
  const [pending, setPending] = useState<PendingReauth | null>(null)
  const pendingRef = useRef<PendingReauth | null>(null)
  const [value, setValue] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const inputRef = useRef<HTMLInputElement>(null)

  const settle = useCallback((ok: boolean) => {
    const cur = pendingRef.current
    pendingRef.current = null
    setPending(null)
    setValue('')
    setBusy(false)
    setError(null)
    cur?.resolve(ok)
  }, [])

  useEffect(() => {
    if (location.pathname === '/login' && pendingRef.current) settle(false)
  }, [location.pathname, settle])

  useEffect(() => {
    setReauthHandler((methods) => {
      // Never leak an earlier pending prompt if one somehow existed.
      if (pendingRef.current) settle(false)
      return new Promise<boolean>((resolve) => {
        const next: PendingReauth = { methods, resolve }
        pendingRef.current = next
        setValue('')
        setBusy(false)
        setError(null)
        setPending(next)
      })
    })
    return () => {
      setReauthHandler(null)
      if (pendingRef.current) settle(false)
    }
  }, [settle])

  useEffect(() => {
    if (pending) inputRef.current?.focus()
  }, [pending])

  // Drive mode from 403 error.methods first, falling back to cached /v1/auth/me.
  const cachedMe = qc.getQueryData<MeResponse | null>(qk.me)
  const isTotp = pending
    ? pending.methods.includes('totp') || pending.methods.includes('recovery_code')
      ? true
      : pending.methods.includes('password')
        ? false
        : Boolean(cachedMe?.user?.totp_enabled)
    : false

  const fieldName = isTotp ? 'code' : 'password'
  const fieldErr = error && !(isApiError(error) && error.isRateLimited) ? fieldError(t, error, fieldName) : undefined
  const genericErr =
    error && !fieldErr
      ? isApiError(error) && error.isRateLimited
        ? error.retryAfter
          ? t('login.rateLimited', { s: error.retryAfter })
          : t('login.rateLimitedLater')
        : errorMessage(t, error)
      : null

  const canSubmit = !busy && (isTotp ? value.trim().length > 0 : value.length > 0)

  async function submit(e: FormEvent) {
    e.preventDefault()
    if (!pending || !canSubmit) return
    setBusy(true)
    setError(null)
    try {
      const res = await auth.reauth(isTotp ? { code: value.trim() } : { password: value })
      qc.setQueryData<MeResponse | null | undefined>(qk.me, (prev) => (prev ? { ...prev, reauth_expires_at: res.expires_at } : prev))
      // Refetch any queries currently parked in a cancelled reauth_required error state.
      void qc.invalidateQueries({
        predicate: (q) => q.state.status === 'error' && isApiError(q.state.error) && q.state.error.isReauthRequired,
      })
      settle(true)
    } catch (err) {
      if (isApiError(err) && err.isUnauthenticated) {
        settle(false)
        return
      }
      setError(err)
      setValue('')
      setBusy(false)
      inputRef.current?.focus()
    }
  }

  return (
    <Modal
      open={pending !== null}
      onOpenChange={(open) => {
        if (!open) settle(false)
      }}
      title={t('reauth.title')}
      description={isTotp ? t('reauth.descTotp') : t('reauth.descPassword')}
      top
    >
      <form onSubmit={submit} noValidate>
        {isTotp ? (
          <Field label={t('reauth.code')} help={t('reauth.codeHelp')} error={fieldErr}>
            {({ id, describedBy, invalid }) => (
              <input
                id={id}
                ref={inputRef}
                name="code"
                autoComplete="one-time-code"
                autoCapitalize="none"
                spellCheck={false}
                maxLength={32}
                value={value}
                onChange={(e) => setValue(e.target.value)}
                aria-invalid={invalid || Boolean(genericErr) || undefined}
                aria-describedby={describedBy}
                autoFocus
              />
            )}
          </Field>
        ) : (
          <Field label={t('account.currentPassword')} error={fieldErr}>
            {({ id, describedBy, invalid }) => (
              <input
                id={id}
                ref={inputRef}
                name="password"
                type="password"
                autoComplete="current-password"
                value={value}
                onChange={(e) => setValue(e.target.value)}
                aria-invalid={invalid || Boolean(genericErr) || undefined}
                aria-describedby={describedBy}
                autoFocus
              />
            )}
          </Field>
        )}
        {genericErr ? (
          <p className="field-error" role="alert">
            {genericErr}
          </p>
        ) : null}
        <div className="dialog-actions">
          <button type="button" className="btn" onClick={() => settle(false)} disabled={busy}>
            {t('common.cancel')}
          </button>
          <button type="submit" className="btn btn-primary" disabled={!canSubmit}>
            {busy ? t('reauth.verifying') : t('reauth.submit')}
          </button>
        </div>
      </form>
    </Modal>
  )
}
