import { Link } from 'react-router'
import { Empty, PageHeader } from '../components/ui'
import { useI18n, type MessageKey } from '../i18n'
import { useTitle } from '../lib/useTitle'

export function ComingSoonPage({ feature }: { feature: MessageKey }) {
  const { t } = useI18n()
  useTitle(t(feature))
  return (
    <>
      <PageHeader title={t(feature)} />
      <Empty title={t('soon.title', { feature: t(feature) })}>{t('soon.body')}</Empty>
    </>
  )
}

export function NotFoundPage() {
  const { t } = useI18n()
  useTitle(t('error.pageNotFound'))
  return (
    <>
      <PageHeader title={t('error.pageNotFound')} />
      <Empty
        title={t('error.pageNotFoundBody')}
        action={
          <Link className="btn" to="/memories">
            {t('error.goHome')}
          </Link>
        }
      />
    </>
  )
}
