import { screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { en } from '../i18n/en'
import { zh } from '../i18n/zh'
import { resetDB, testDB } from './server'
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
  it('shows coming-soon items as disabled, not links', async () => {
    renderApp('/memories')
    const nav = await screen.findByRole('navigation', { name: 'Main navigation' })
    const soon = within(nav).getByText('Statistics').closest('[aria-disabled]')
    expect(soon).toHaveAttribute('aria-disabled', 'true')
    expect(within(nav).queryByRole('link', { name: /Statistics/ })).toBeNull()
    // v0.2 pages are real links now.
    for (const name of ['Injection log', 'Teams', 'Audit log', 'Import / export', 'Users']) {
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

  it('has a complete Chinese dictionary with matching placeholders', () => {
    for (const k of Object.keys(en) as (keyof typeof en)[]) {
      expect(zh[k], k).toBeTruthy()
      const vars = (s: string) => (s.match(/\{\w+\}/g) ?? []).sort().join(',')
      expect(vars(zh[k]), k).toBe(vars(en[k]))
    }
  })
})
