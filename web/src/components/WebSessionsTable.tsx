// Shared table for listing and revoking active Web sessions, used by both
// Settings (the signed-in user's own sessions) and Users (admin view).

import type { WebSession } from '../api/types'
import { useI18n } from '../i18n'
import { Badge, Time } from './ui'

/** Turns a raw User-Agent header into a short readable label. */
export function summarizeUserAgent(raw: string): string {
  const ua = raw.trim()
  if (!ua) return ''
  let browser = ''
  if (/Edg\//i.test(ua)) browser = 'Edge'
  else if (/OPR\//i.test(ua)) browser = 'Opera'
  else if (/Firefox\//i.test(ua)) browser = 'Firefox'
  else if (/Chrome\//i.test(ua) && !/Chromium\//i.test(ua)) browser = 'Chrome'
  else if (/Chromium\//i.test(ua)) browser = 'Chromium'
  else if (/Safari\//i.test(ua) && !/Chrome\//i.test(ua)) browser = 'Safari'

  let os = ''
  if (/iPhone/i.test(ua)) os = 'iPhone'
  else if (/iPad/i.test(ua)) os = 'iPad'
  else if (/Android/i.test(ua)) os = 'Android'
  else if (/Mac OS X|Macintosh/i.test(ua)) os = 'macOS'
  else if (/Windows/i.test(ua)) os = 'Windows'
  else if (/Linux/i.test(ua)) os = 'Linux'

  if (browser && os) return `${browser} · ${os}`
  if (browser) return browser
  if (os) return os
  return ua
}

interface WebSessionsTableProps {
  sessions: WebSession[]
  onRevoke: (session: WebSession) => void
  caption?: string
  /** Which rows get a revoke button (default: every row). */
  canRevoke?: (session: WebSession) => boolean
}

export function WebSessionsTable({ sessions, onRevoke, caption, canRevoke }: WebSessionsTableProps) {
  const { t } = useI18n()
  if (sessions.length === 0) {
    return <p className="muted">{t('webSessions.empty')}</p>
  }
  return (
    <div className="table-wrap">
      <table className="table">
        <caption className="sr-only">{caption ?? t('webSessions.title')}</caption>
        <thead>
          <tr>
            <th scope="col">{t('webSessions.col.device')}</th>
            <th scope="col">{t('webSessions.col.ip')}</th>
            <th scope="col">{t('webSessions.col.created')}</th>
            <th scope="col">{t('webSessions.col.lastUsed')}</th>
            <th scope="col">
              <span className="sr-only">{t('common.actions')}</span>
            </th>
          </tr>
        </thead>
        <tbody>
          {sessions.map((s) => {
            const label = summarizeUserAgent(s.user_agent) || t('webSessions.unknownDevice')
            const showRaw = Boolean(s.user_agent.trim()) && s.user_agent.trim() !== label
            return (
              <tr key={s.id}>
                <td>
                  <div>
                    <strong>{label}</strong>
                    {s.current ? (
                      <>
                        {' '}
                        <Badge tone="green">{t('webSessions.current')}</Badge>
                      </>
                    ) : null}
                    {s.mfa_used ? (
                      <>
                        {' '}
                        <Badge tone="indigo">{t('users.mfaBadge')}</Badge>
                      </>
                    ) : null}
                  </div>
                  {showRaw ? (
                    <span className="muted small session-ua" title={s.user_agent}>
                      {s.user_agent}
                    </span>
                  ) : null}
                </td>
                <td className="mono nowrap">{s.ip || <span className="muted">—</span>}</td>
                <td className="nowrap">
                  <Time iso={s.created_at} />
                </td>
                <td className="nowrap">
                  <Time iso={s.last_used_at} />
                </td>
                <td className="num">
                  {!canRevoke || canRevoke(s) ? (
                    <button
                      type="button"
                      className="btn btn-sm btn-danger-outline"
                      onClick={() => onRevoke(s)}
                      aria-label={t('webSessions.revokeLabel', { device: label })}
                    >
                      {t('webSessions.revoke')}
                    </button>
                  ) : null}
                </td>
              </tr>
            )
          })}
        </tbody>
      </table>
    </div>
  )
}
