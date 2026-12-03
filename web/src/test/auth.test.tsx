import { screen, waitFor, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { describe, expect, it } from 'vitest'
import { en } from '../i18n/en'
import { zh } from '../i18n/zh'
import { resetDB, server, testDB } from './server'
import { currentLocation, renderApp } from './utils'

describe('login', () => {
  it('redirects to login and back to the requested page', async () => {
    resetDB({ loggedIn: false })
    const { user } = renderApp('/memories?kind=decision')
    expect(await screen.findByRole('heading', { name: 'Sign in to Quipu' })).toBeInTheDocument()
    expect(currentLocation).toBe('/login?next=%2Fmemories%3Fkind%3Ddecision')

    await user.type(screen.getByLabelText('Username'), 'admin')
    await user.type(screen.getByLabelText('Password'), 'wrong')
    await user.click(screen.getByRole('button', { name: 'Sign in' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('Wrong username or password.')
    expect(screen.getByLabelText('Password')).toHaveValue('')

    await user.type(screen.getByLabelText('Password'), 'quipu')
    await user.click(screen.getByRole('button', { name: 'Sign in' }))
    expect(await screen.findByRole('heading', { name: 'Memories' })).toBeInTheDocument()
    expect(currentLocation).toBe('/memories?kind=decision')
  })

  it('shows the rate-limit message with Retry-After', async () => {
    resetDB({ loggedIn: false })
    testDB.failedLogins = 5
    const { user } = renderApp('/login')
    await user.type(await screen.findByLabelText('Username'), 'admin')
    await user.type(screen.getByLabelText('Password'), 'quipu')
    await user.click(screen.getByRole('button', { name: 'Sign in' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('Too many failed attempts. Try again in 30 seconds.')
  })

  it('ignores off-site next parameters', async () => {
    resetDB({ loggedIn: false })
    const { user } = renderApp('/login?next=//evil.example/x')
    await user.type(await screen.findByLabelText('Username'), 'admin')
    await user.type(screen.getByLabelText('Password'), 'quipu')
    await user.click(screen.getByRole('button', { name: 'Sign in' }))
    await waitFor(() => expect(currentLocation).toBe('/memories'))
  })

  it('sends the user to login when the session expires mid-use', async () => {
    const { user } = renderApp('/projects')
    await screen.findByRole('link', { name: 'quipu' })
    testDB.session.loggedIn = false
    await user.click(screen.getByRole('link', { name: 'Agents' }))
    expect(await screen.findByRole('heading', { name: 'Sign in to Quipu' })).toBeInTheDocument()
    expect(currentLocation).toBe('/login?next=%2Fagents')
  })

  it('signs out', async () => {
    const { user } = renderApp('/memories')
    await user.click(await screen.findByRole('button', { name: 'Sign out' }))
    expect(await screen.findByRole('heading', { name: 'Sign in to Quipu' })).toBeInTheDocument()
    expect(testDB.session.loggedIn).toBe(false)
  })
})

describe('shell', () => {
  it('links every page, statistics included (no coming-soon group left)', async () => {
    renderApp('/memories')
    const nav = await screen.findByRole('navigation', { name: 'Main navigation' })
    expect(within(nav).queryByText('Coming soon')).toBeNull()
    for (const name of ['Injection log', 'Statistics', 'Teams', 'Audit log', 'Import / export', 'Users']) {
      expect(within(nav).getByRole('link', { name })).toBeInTheDocument()
    }
    expect(within(nav).getByRole('link', { name: 'Memories' })).toHaveAttribute('aria-current', 'page')
  })

  it('shows the pending review count in the nav', async () => {
    renderApp('/memories')
    expect(await screen.findByLabelText('4 pending')).toHaveTextContent('4')
  })

  it('switches language at runtime', async () => {
    const { user } = renderApp('/memories', { lang: 'zh' })
    expect(await screen.findByRole('heading', { name: '记忆' })).toBeInTheDocument()
    await user.selectOptions(screen.getByLabelText('语言'), 'en')
    expect(await screen.findByRole('heading', { name: 'Memories' })).toBeInTheDocument()
    expect(document.documentElement.lang).toBe('en')
  })

  it('places language, theme, username, and sign-out in the top bar and version in the sidebar footer', async () => {
    renderApp('/memories')
    const header = await screen.findByRole('banner')
    const sidebar = screen.getByRole('complementary')

    expect(within(header).getByLabelText('Language')).toBeInTheDocument()
    expect(within(header).getByLabelText('Theme')).toBeInTheDocument()
    expect(within(header).getByText('Admin')).toBeInTheDocument()
    expect(within(header).getByRole('button', { name: 'Sign out' })).toBeInTheDocument()

    expect(within(sidebar).queryByLabelText('Language')).toBeNull()
    expect(within(sidebar).queryByLabelText('Theme')).toBeNull()
    expect(within(sidebar).queryByRole('button', { name: 'Sign out' })).toBeNull()
    expect(await within(sidebar).findByTestId('sidebar-version')).toHaveTextContent('v1.0.0')
  })

  it('formats non-numeric versions and still shows version on degraded healthz', async () => {
    server.use(
      http.get('/healthz', () =>
        HttpResponse.json({ status: 'degraded', version: 'dev', api_version: '1', db: 'unavailable' }, { status: 503 }),
      ),
    )
    renderApp('/memories')
    const sidebar = await screen.findByRole('complementary')
    expect(await within(sidebar).findByTestId('sidebar-version')).toHaveTextContent('dev')
  })

  it('omits the version footer cleanly when /healthz is unavailable', async () => {
    server.use(http.get('/healthz', () => HttpResponse.error()))
    renderApp('/memories')
    await screen.findByRole('heading', { name: 'Memories' })
    const sidebar = screen.getByRole('complementary')
    await waitFor(() => {
      expect(within(sidebar).queryByTestId('sidebar-version')).toBeNull()
    })
    expect(sidebar.textContent).not.toContain('undefined')
  })

  it('has a complete Chinese dictionary with matching placeholders', () => {
    for (const k of Object.keys(en) as (keyof typeof en)[]) {
      expect(zh[k], k).toBeTruthy()
      const vars = (s: string) => (s.match(/\{\w+\}/g) ?? []).sort().join(',')
      expect(vars(zh[k]), k).toBe(vars(en[k]))
    }
  })
})
