import { useDemo } from '../api/queries'
import { useI18n } from '../i18n'

/** Persistent compact top bar shown across the Web UI when demo mode is enabled. */
export function DemoBanner() {
  const { t, lang } = useI18n()
  const demo = useDemo()
  const data = demo.data
  if (!data?.enabled) return null

  const message =
    lang === 'zh'
      ? data.banner?.zh || data.banner?.en || t('demo.defaultBanner')
      : data.banner?.en || data.banner?.zh || t('demo.defaultBanner')
  const creds = data.credentials?.username ? data.credentials : undefined

  return (
    <aside className="demo-banner" aria-label={t('demo.bannerLabel')} data-testid="demo-banner">
      <div className="demo-banner-inner">
        <span className="badge badge-ochre badge-solid">{t('demo.badge')}</span>
        <span className="demo-banner-text">{message}</span>
        {creds ? (
          <span className="demo-creds" data-testid="demo-credentials">
            <span className="demo-creds-label">{t('demo.credentials')}</span>{' '}
            <code className="mono">{creds.username}</code>
            {creds.password ? (
              <>
                {' / '}
                <code className="mono">{creds.password}</code>
              </>
            ) : null}
          </span>
        ) : null}
      </div>
    </aside>
  )
}
