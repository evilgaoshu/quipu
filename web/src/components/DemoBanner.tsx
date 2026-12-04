import { useCallback, useEffect, useState } from 'react'
import { Link, useLocation } from 'react-router'
import { useDemo, useMe } from '../api/queries'
import type { DemoTour } from '../api/types'
import { useI18n, type MessageKey } from '../i18n'

type TourStepId = 'injection' | 'review' | 'memory'

const TOUR_STORAGE_KEY = 'quipu-demo-tour'
const VALID_STEPS: readonly TourStepId[] = ['injection', 'review', 'memory']

interface TourState {
  visited: TourStepId[]
  dismissed: boolean
}

function loadTourState(): TourState {
  try {
    const raw = localStorage.getItem(TOUR_STORAGE_KEY)
    if (!raw) return { visited: [], dismissed: false }
    const parsed = JSON.parse(raw) as Partial<{ visited: unknown; dismissed: unknown }>
    const visited = Array.isArray(parsed.visited)
      ? parsed.visited.filter((s): s is TourStepId => typeof s === 'string' && (VALID_STEPS as readonly string[]).includes(s))
      : []
    return { visited: [...new Set(visited)], dismissed: parsed.dismissed === true }
  } catch {
    return { visited: [], dismissed: false }
  }
}

function saveTourState(state: TourState): void {
  try {
    localStorage.setItem(TOUR_STORAGE_KEY, JSON.stringify(state))
  } catch {
    /* ignore storage errors */
  }
}

function matchStepForPath(pathname: string, tour: DemoTour | undefined): TourStepId | null {
  if (pathname.startsWith('/injections/')) return 'injection'
  if (!tour?.injection_session_id && pathname === '/injections') return 'injection'
  if (pathname === '/reviews') return 'review'
  if (pathname.startsWith('/memories/') && pathname !== '/memories/new') return 'memory'
  return null
}

function buildSteps(tour: DemoTour | undefined): { id: TourStepId; num: string; key: MessageKey; to: string; isFallback: boolean }[] {
  return [
    {
      id: 'injection',
      num: '01',
      key: 'demo.tour.stepInjection',
      to: tour?.injection_session_id ? `/injections/${encodeURIComponent(tour.injection_session_id)}` : '/injections',
      isFallback: !tour?.injection_session_id,
    },
    {
      id: 'review',
      num: '02',
      key: 'demo.tour.stepReview',
      to: tour?.review_id ? `/reviews?highlight=${encodeURIComponent(tour.review_id)}` : '/reviews',
      isFallback: !tour?.review_id,
    },
    {
      id: 'memory',
      num: '03',
      key: 'demo.tour.stepMemory',
      to: tour?.memory_id ? `/memories/${encodeURIComponent(tour.memory_id)}` : '/memories',
      isFallback: !tour?.memory_id,
    },
  ]
}

/** Persistent compact top bar + 3-step Guided Tour shown when demo mode is enabled. */
export function DemoBanner() {
  const { t, lang } = useI18n()
  const demo = useDemo()
  const me = useMe()
  const location = useLocation()
  const [tourState, setTourState] = useState<TourState>(() => loadTourState())

  const data = demo.data
  const tour = data?.tour
  const isAuthenticated = Boolean(me.data) && location.pathname !== '/login' && !location.pathname.startsWith('/invite/')

  const markVisited = useCallback((step: TourStepId) => {
    setTourState((prev) => {
      if (prev.visited.includes(step)) return prev
      const next: TourState = { ...prev, visited: [...prev.visited, step] }
      saveTourState(next)
      return next
    })
  }, [])

  // Auto-mark a tour step completed as the visitor navigates to its route.
  useEffect(() => {
    if (!data?.enabled || !isAuthenticated) return
    const matched = matchStepForPath(location.pathname, tour)
    if (matched) markVisited(matched)
  }, [data?.enabled, isAuthenticated, location.pathname, tour, markVisited])

  if (!data?.enabled) return null

  const message =
    lang === 'zh'
      ? data.banner?.zh || data.banner?.en || t('demo.defaultBanner')
      : data.banner?.en || data.banner?.zh || t('demo.defaultBanner')
  const creds = data.credentials?.username ? data.credentials : undefined
  const steps = buildSteps(tour)
  const completedCount = tourState.visited.length
  const allDone = completedCount === steps.length

  function setDismissed(dismissed: boolean) {
    setTourState((prev) => {
      const next: TourState = { ...prev, dismissed }
      saveTourState(next)
      return next
    })
  }

  function resetTour() {
    const next: TourState = { visited: [], dismissed: false }
    saveTourState(next)
    setTourState(next)
  }

  function isActiveStep(stepId: TourStepId): boolean {
    if (stepId === 'injection') return location.pathname === '/injections' || location.pathname.startsWith('/injections/')
    if (stepId === 'review') return location.pathname === '/reviews'
    if (stepId === 'memory') return location.pathname.startsWith('/memories/') && location.pathname !== '/memories/new'
    return false
  }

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
        {isAuthenticated && tourState.dismissed ? (
          <button type="button" className="demo-tour-reopen" onClick={() => setDismissed(false)} data-testid="demo-tour-reopen">
            {t('demo.tour.show')} ({completedCount}/{steps.length})
          </button>
        ) : null}
      </div>

      {isAuthenticated && !tourState.dismissed ? (
        <nav className="demo-tour" aria-label={t('demo.tour.label')} data-testid="demo-tour">
          <div className="demo-tour-inner">
            <div className="demo-tour-head">
              <span className="demo-tour-title">{t('demo.tour.title')}</span>
              <span className={`demo-tour-progress${allDone ? ' is-complete' : ''}`} data-testid="demo-tour-progress">
                {allDone ? t('demo.tour.complete') : t('demo.tour.progress', { done: completedCount, total: steps.length })}
              </span>
            </div>
            <ol className="demo-tour-steps">
              {steps.map((s) => {
                const done = tourState.visited.includes(s.id)
                const active = isActiveStep(s.id)
                return (
                  <li key={s.id} className={`demo-tour-step${done ? ' is-done' : ''}${active ? ' is-active' : ''}`} data-step={s.id} data-done={done ? 'true' : 'false'}>
                    <Link
                      to={s.to}
                      className="demo-tour-link"
                      aria-current={active ? 'page' : undefined}
                      onClick={() => {
                        if (s.isFallback && s.id === 'memory') markVisited('memory')
                      }}
                    >
                      <span className="demo-tour-check" aria-hidden="true">
                        {done ? '✓' : s.num}
                      </span>
                      <span className="demo-tour-step-label">{t(s.key)}</span>
                      {done ? <span className="sr-only"> ({t('demo.tour.stepDone')})</span> : null}
                    </Link>
                  </li>
                )
              })}
            </ol>
            <div className="demo-tour-actions">
              {completedCount > 0 ? (
                <button type="button" className="demo-tour-btn" onClick={resetTour} data-testid="demo-tour-reset">
                  {t('demo.tour.reset')}
                </button>
              ) : null}
              <button
                type="button"
                className="demo-tour-btn"
                onClick={() => setDismissed(true)}
                aria-label={t('demo.tour.dismiss')}
                data-testid="demo-tour-dismiss"
              >
                {t('demo.tour.dismiss')}
              </button>
            </div>
          </div>
        </nav>
      ) : null}
    </aside>
  )
}
