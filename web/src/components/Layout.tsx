import { useQueryClient } from '@tanstack/react-query'
import { Suspense, useEffect, useRef } from 'react'
import { NavLink, Outlet, useLocation, useNavigate } from 'react-router'
import { auth } from '../api/endpoints'
import { qk, useHealth, useMe, useReviewCount } from '../api/queries'
import { useI18n, type Lang, type MessageKey } from '../i18n'
import { useCurrentProject } from '../lib/currentProject'
import { markDemoSignedOut } from '../lib/demoAuth'
import { useTheme, type ThemePref } from '../lib/theme'
import { Loading } from './ui'

export function Logo() {
  return (
    <svg className="logo" viewBox="0 0 32 32" aria-hidden="true" focusable="false">
      <g fill="none" strokeLinecap="round">
        <path className="lg-main" d="M3 7.5Q16 10 29 7.5" strokeWidth="3" />
        <path className="lg-red" d="M8.5 8.6V28" strokeWidth="2.2" />
        <path className="lg-indigo" d="M16 9.2V25" strokeWidth="2.2" />
        <path className="lg-ochre" d="M23.5 8.6V29" strokeWidth="2.2" />
      </g>
      <ellipse className="lk-red" cx="8.5" cy="14" rx="2.6" ry="2.1" />
      <ellipse className="lk-red" cx="8.5" cy="22" rx="2.6" ry="2.1" />
      <ellipse className="lk-indigo" cx="16" cy="18" rx="2.6" ry="2.1" />
      <g className="lk-ochre">
        <ellipse cx="23.5" cy="17.5" rx="2.6" ry="1.3" />
        <ellipse cx="23.5" cy="20.3" rx="2.6" ry="1.3" />
        <ellipse cx="23.5" cy="23.1" rx="2.6" ry="1.3" />
      </g>
    </svg>
  )
}

/** Planned pages, shown greyed out in the navigation (none right now). */
export const SOON: { slug: string; key: MessageKey }[] = []

export function Preferences() {
  const { t, lang, setLang } = useI18n()
  const { theme, setTheme } = useTheme()
  return (
    <div className="prefs">
      <label className="pref">
        <span className="sr-only">{t('shell.language')}</span>
        <select value={lang} onChange={(e) => setLang(e.target.value as Lang)} aria-label={t('shell.language')}>
          <option value="en">English</option>
          <option value="zh">中文</option>
        </select>
      </label>
      <label className="pref">
        <span className="sr-only">{t('shell.theme')}</span>
        <select value={theme} onChange={(e) => setTheme(e.target.value as ThemePref)} aria-label={t('shell.theme')}>
          <option value="system">{t('theme.system')}</option>
          <option value="light">{t('theme.light')}</option>
          <option value="dark">{t('theme.dark')}</option>
        </select>
      </label>
    </div>
  )
}

function ProjectSwitcher() {
  const { t } = useI18n()
  const { projects, projectId, setProjectId } = useCurrentProject()
  const active = projects.filter((p) => !p.archived_at || p.id === projectId)
  return (
    <div className="switcher">
      <label htmlFor="project-switcher" className="switcher-label">
        {t('shell.project')}
      </label>
      <select
        id="project-switcher"
        value={projectId ?? ''}
        onChange={(e) => setProjectId(e.target.value)}
        disabled={active.length === 0}
      >
        {active.length === 0 ? <option value="">{t('shell.noProjects')}</option> : null}
        {active.map((p) => (
          <option key={p.id} value={p.id}>
            {p.name}
            {p.archived_at ? ` (${t('projects.archived')})` : ''}
          </option>
        ))}
      </select>
    </div>
  )
}

function formatVersion(raw: string | undefined): string | null {
  const v = raw?.trim()
  if (!v) return null
  return /^\d/.test(v) ? `v${v}` : v
}

export function Layout() {
  const { t } = useI18n()
  const me = useMe()
  const health = useHealth()
  const pending = useReviewCount()
  const location = useLocation()
  const navigate = useNavigate()
  const qc = useQueryClient()
  const mainRef = useRef<HTMLElement>(null)
  const first = useRef(true)

  // Move focus to the page heading after client-side navigation so screen
  // reader and keyboard users land on the new content.
  useEffect(() => {
    if (first.current) {
      first.current = false
      return
    }
    const id = requestAnimationFrame(() => {
      const h = mainRef.current?.querySelector<HTMLElement>('[data-page-title]')
      ;(h ?? mainRef.current)?.focus({ preventScroll: false })
    })
    return () => cancelAnimationFrame(id)
  }, [location.pathname])

  async function signOut() {
    markDemoSignedOut()
    try {
      await auth.logout()
    } finally {
      qc.setQueryData(qk.me, null)
      qc.removeQueries({ predicate: (q) => q.queryKey[0] !== 'me' })
      navigate('/login', { replace: true })
    }
  }

  const name = me.data?.user?.display_name || me.data?.principal.username || me.data?.principal.user_id || ''
  const version = formatVersion(health.data?.version)
  const count = pending.data?.pending ?? 0
  const isAdmin = Boolean(me.data?.principal.is_admin)
  const nav: { to: string; key: MessageKey; badge?: string }[] = [
    { to: '/memories', key: 'nav.memories' },
    { to: '/reviews', key: 'nav.reviews', ...(count ? { badge: String(count) } : {}) },
    { to: '/injections', key: 'nav.injections' },
    { to: '/stats', key: 'nav.stats' },
    { to: '/projects', key: 'nav.projects' },
    { to: '/teams', key: 'nav.teams' },
    { to: '/agents', key: 'nav.agents' },
    { to: '/import-export', key: 'nav.importExport' },
    { to: '/audit', key: 'nav.audit' },
    ...(isAdmin ? [{ to: '/users', key: 'nav.users' as MessageKey }] : []),
    { to: '/settings', key: 'nav.settings' },
  ]

  return (
    <div className="shell">
      <a className="skip" href="#main">
        {t('shell.skip')}
      </a>
      <aside className="sidebar">
        <div className="brand">
          <Logo />
          <span>{t('app.name')}</span>
          {import.meta.env.MODE === 'mock' ? <span className="badge badge-ochre">{t('shell.mockMode')}</span> : null}
        </div>
        <ProjectSwitcher />
        <nav aria-label={t('nav.main')}>
          <ul className="nav">
            {nav.map((n) => (
              <li key={n.to}>
                <NavLink to={n.to} className="nav-item">
                  <span>{t(n.key)}</span>
                  {n.badge ? (
                    <span className="nav-count" aria-label={t('nav.pendingCount', { n: n.badge })}>
                      {n.badge}
                    </span>
                  ) : null}
                </NavLink>
              </li>
            ))}
          </ul>
          {SOON.length ? (
            <>
              <p className="nav-group" id="nav-soon">
                {t('nav.soon')}
              </p>
              <ul className="nav nav-soon" aria-labelledby="nav-soon">
                {SOON.map((s) => (
                  <li key={s.slug}>
                    <span className="nav-item is-disabled" aria-disabled="true">
                      <span>{t(s.key)}</span>
                      <span className="soon-tag" aria-hidden="true">
                        {t('nav.soonBadge')}
                      </span>
                    </span>
                  </li>
                ))}
              </ul>
            </>
          ) : null}
        </nav>
        {version ? (
          <div className="sidebar-foot">
            <span className="sidebar-version" title={`${t('app.name')} ${version}`} data-testid="sidebar-version">
              {version}
            </span>
          </div>
        ) : null}
      </aside>
      <div className="shell-body">
        <header className="topbar">
          <Preferences />
          <div className="user">
            {name ? (
              <span className="user-name" title={t('shell.signedInAs', { name })}>
                {name}
              </span>
            ) : null}
            <button type="button" className="btn btn-sm btn-ghost" onClick={signOut}>
              {t('shell.signOut')}
            </button>
          </div>
        </header>
        <main id="main" ref={mainRef} tabIndex={-1} className="main">
          <Suspense fallback={<Loading />}>
            <Outlet />
          </Suspense>
        </main>
      </div>
    </div>
  )
}
