import { screen, waitFor, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { describe, expect, it } from 'vitest'
import type { DemoTour } from '../api/types'
import { markDemoSignedOut } from '../lib/demoAuth'
import { DEMO_INVITE } from '../mocks/db'
import { resetDB, server, testDB } from './server'
import { currentLocation, renderApp } from './utils'

function enableDemo(opts: {
  en?: string
  zh?: string
  username?: string
  password?: string
  tour?: DemoTour
} = {}) {
  testDB.demo = {
    enabled: true,
    ...(opts.en || opts.zh ? { banner: { ...(opts.en ? { en: opts.en } : {}), ...(opts.zh ? { zh: opts.zh } : {}) } } : {}),
    ...(opts.username
      ? { credentials: { username: opts.username, ...(opts.password ? { password: opts.password } : {}) } }
      : {}),
    ...(opts.tour ? { tour: opts.tour } : {}),
  }
}

describe('demo mode banner and credentials', () => {
  it('renders no demo banner when demo mode is disabled', async () => {
    resetDB({ loggedIn: false })
    renderApp('/login')
    await screen.findByRole('heading', { name: 'Sign in to Quipu' })
    expect(screen.queryByTestId('demo-banner')).toBeNull()
    expect(screen.queryByTestId('demo-login-box')).toBeNull()
  })

  it('renders default EN and ZH banners and switches cleanly with UI language on login', async () => {
    resetDB({ loggedIn: false })
    markDemoSignedOut()
    enableDemo({ username: 'admin', password: 'quipu' })
    const { user } = renderApp('/login', { lang: 'en' })

    const banner = await screen.findByTestId('demo-banner')
    expect(banner).toHaveTextContent('This is a live demo — data resets every hour.')
    expect(within(banner).getByTestId('demo-credentials')).toHaveTextContent('admin / quipu')

    await user.selectOptions(screen.getByLabelText('Language'), 'zh')
    expect(banner).toHaveTextContent('这是演示站，数据每小时清空')
    expect(within(banner).getByTestId('demo-credentials')).toHaveTextContent('演示账号：')
    expect(within(banner).getByTestId('demo-credentials')).toHaveTextContent('admin / quipu')
  })

  it('renders custom configured EN and ZH banner text inside the authenticated app shell', async () => {
    enableDemo({
      en: 'Custom EN notice — resets on the hour.',
      zh: '自定义中文提示：整点重置数据。',
      username: 'demo',
      password: 'quipu-demo',
    })
    const { user } = renderApp('/memories', { lang: 'en' })
    await screen.findByRole('heading', { name: 'Memories' })

    const banner = await screen.findByTestId('demo-banner')
    expect(banner).toHaveTextContent('Custom EN notice — resets on the hour.')
    expect(within(banner).getByTestId('demo-credentials')).toHaveTextContent('demo / quipu-demo')

    await user.selectOptions(screen.getByLabelText('Language'), 'zh')
    expect(banner).toHaveTextContent('自定义中文提示：整点重置数据。')
  })

  it('omits credentials block when demo credentials are not configured, while keeping 1-click entry', async () => {
    resetDB({ loggedIn: false })
    markDemoSignedOut()
    enableDemo()
    renderApp('/login', { lang: 'en' })

    const banner = await screen.findByTestId('demo-banner')
    expect(banner).toHaveTextContent('This is a live demo — data resets every hour.')
    expect(screen.queryByTestId('demo-credentials')).toBeNull()
    const box = await screen.findByTestId('demo-login-box')
    expect(within(box).getByRole('button', { name: 'Enter live demo' })).toBeInTheDocument()
    expect(within(box).queryByRole('button', { name: 'Fill demo credentials' })).toBeNull()
  })

  it('auto-enters demo mode on first landing on /login, and stays on /login after sign-out with 1-click re-entry', async () => {
    resetDB({ loggedIn: false })
    enableDemo({ username: 'admin', password: 'quipu' })
    const { user } = renderApp('/login', { lang: 'en' })

    // First visit auto-enters directly into the authenticated workspace.
    expect(await screen.findByRole('heading', { name: 'Memories' })).toBeInTheDocument()
    expect(currentLocation).toBe('/memories')
    expect(testDB.session.loggedIn).toBe(true)

    // Explicit sign-out lands on /login and does not bounce back.
    await user.click(screen.getByRole('button', { name: 'Sign out' }))
    expect(await screen.findByRole('heading', { name: 'Sign in to Quipu' })).toBeInTheDocument()
    expect(currentLocation).toMatch(/^\/login(\?|$)/)
    expect(testDB.session.loggedIn).toBe(false)
    const enterBtn = await screen.findByTestId('demo-enter-btn')
    expect(enterBtn).toHaveTextContent('Enter live demo')

    // 1-click button re-enters demo mode directly via POST /v1/auth/demo.
    await user.click(enterBtn)
    expect(await screen.findByRole('heading', { name: 'Memories' })).toBeInTheDocument()
    expect(testDB.session.loggedIn).toBe(true)
  })

  it('fills demo credentials on the login page as fallback and signs in', async () => {
    resetDB({ loggedIn: false })
    markDemoSignedOut()
    enableDemo({ username: 'admin', password: 'quipu' })
    const { user } = renderApp('/login', { lang: 'en' })

    const box = await screen.findByTestId('demo-login-box')
    expect(box).toHaveTextContent('admin / quipu')

    await user.click(within(box).getByRole('button', { name: 'Fill demo credentials' }))
    expect(screen.getByLabelText('Username')).toHaveValue('admin')
    expect(screen.getByLabelText('Password')).toHaveValue('quipu')

    await user.click(screen.getByRole('button', { name: 'Sign in' }))
    expect(await screen.findByRole('heading', { name: 'Memories' })).toBeInTheDocument()
    expect(await screen.findByTestId('demo-banner')).toBeInTheDocument()
  })

  it('falls back gracefully on /login when POST /v1/auth/demo fails', async () => {
    resetDB({ loggedIn: false })
    enableDemo({ username: 'admin', password: 'quipu' })
    server.use(http.post('/v1/auth/demo', () => HttpResponse.json({ error: { code: 'internal', message: 'demo unavailable' } }, { status: 500 })))
    renderApp('/login', { lang: 'en' })

    expect(await screen.findByRole('alert')).toHaveTextContent('demo unavailable')
    expect(screen.getByTestId('demo-enter-btn')).not.toBeDisabled()
    expect(screen.getByRole('button', { name: 'Fill demo credentials' })).toBeInTheDocument()
  })
})

describe('demo 3-step guided tour', () => {
  it('links to seeded tour targets, tracks visited steps, highlights the tour review, and persists in localStorage', async () => {
    const sessionId = testDB.sessions[0]!.id
    const reviewId = testDB.reviews[1]!.id
    const memoryId = testDB.memories[0]!.id
    enableDemo({
      username: 'admin',
      password: 'quipu',
      tour: { injection_session_id: sessionId, review_id: reviewId, memory_id: memoryId },
    })

    const first = renderApp('/memories', { lang: 'en' })
    const tour = await screen.findByTestId('demo-tour')
    expect(within(tour).getByTestId('demo-tour-progress')).toHaveTextContent('0/3 done')

    const step1 = within(tour).getByRole('link', { name: /Inspect an injection bill/ })
    const step2 = within(tour).getByRole('link', { name: /Review an agent diff/ })
    const step3 = within(tour).getByRole('link', { name: /Trace provenance & versions/ })
    expect(step1).toHaveAttribute('href', `/injections/${sessionId}`)
    expect(step2).toHaveAttribute('href', `/reviews?highlight=${reviewId}`)
    expect(step3).toHaveAttribute('href', `/memories/${memoryId}`)

    // Step 1: visit injection session bill.
    await first.user.click(step1)
    await screen.findByRole('heading', { name: /Session of claude-code@laptop/ })
    await waitFor(() => expect(within(screen.getByTestId('demo-tour')).getByTestId('demo-tour-progress')).toHaveTextContent('1/3 done'))

    // Step 2: visit reviews and verify the tour review card is highlighted.
    await first.user.click(within(screen.getByTestId('demo-tour')).getByRole('link', { name: /Review an agent diff/ }))
    await screen.findByRole('heading', { name: 'Review queue' })
    await waitFor(() => {
      const highlighted = document.querySelector(`[data-review-id="${reviewId}"]`)
      expect(highlighted).toHaveAttribute('data-highlighted', 'true')
    })
    expect(within(screen.getByTestId('demo-tour')).getByTestId('demo-tour-progress')).toHaveTextContent('2/3 done')

    // Step 3: visit memory detail -> all 3 steps complete.
    await first.user.click(within(screen.getByTestId('demo-tour')).getByRole('link', { name: /Trace provenance & versions/ }))
    await screen.findByRole('region', { name: 'Version history' })
    await waitFor(() => expect(within(screen.getByTestId('demo-tour')).getByTestId('demo-tour-progress')).toHaveTextContent('Tour complete'))

    // Dismiss and verify persistence across remount.
    await first.user.click(screen.getByTestId('demo-tour-dismiss'))
    expect(screen.queryByTestId('demo-tour')).toBeNull()
    expect(screen.getByTestId('demo-tour-reopen')).toHaveTextContent('Guided tour (3/3)')

    first.unmount()
    const second = renderApp('/memories', { lang: 'zh' })
    await screen.findByRole('heading', { name: '记忆' })
    const reopen = await screen.findByTestId('demo-tour-reopen')
    expect(reopen).toHaveTextContent('查账任务卡 (3/3)')

    await second.user.click(reopen)
    const zhTour = await screen.findByTestId('demo-tour')
    expect(zhTour).toHaveTextContent('查看一次注入账单')
    expect(zhTour).toHaveTextContent('审阅一次智能体改动')
    expect(zhTour).toHaveTextContent('追溯记忆来源与历史')
    expect(within(zhTour).getByTestId('demo-tour-progress')).toHaveTextContent('全部完成')

    // Reset clears completion progress.
    await second.user.click(screen.getByTestId('demo-tour-reset'))
    expect(within(screen.getByTestId('demo-tour')).getByTestId('demo-tour-progress')).toHaveTextContent('已完成 0/3')
  })

  it('falls back to collection routes when tour IDs are omitted and hides tour on /login', async () => {
    resetDB({ loggedIn: false })
    markDemoSignedOut()
    enableDemo({ username: 'admin', password: 'quipu' })

    const loginView = renderApp('/login', { lang: 'en' })
    await screen.findByTestId('demo-banner')
    expect(screen.queryByTestId('demo-tour')).toBeNull()
    loginView.unmount()

    resetDB({ loggedIn: true })
    enableDemo({ username: 'admin', password: 'quipu' })
    renderApp('/memories', { lang: 'en' })
    const tour = await screen.findByTestId('demo-tour')
    expect(within(tour).getByRole('link', { name: /Inspect an injection bill/ })).toHaveAttribute('href', '/injections')
    expect(within(tour).getByRole('link', { name: /Review an agent diff/ })).toHaveAttribute('href', '/reviews')
    expect(within(tour).getByRole('link', { name: /Trace provenance & versions/ })).toHaveAttribute('href', '/memories')
  })
})

describe('demo mode hides prohibited controls', () => {
  it('hides password, 2FA, security settings, providers, and index rebuild on /settings when enabled, and shows them when disabled', async () => {
    enableDemo({ username: 'demo', password: 'quipu-demo' })
    const first = renderApp('/settings', { lang: 'en' })
    await screen.findByRole('heading', { name: 'Settings' })
    await screen.findByTestId('demo-banner')

    expect(screen.getByText(/disabled in demo mode/i)).toBeInTheDocument()
    expect(screen.queryByRole('heading', { name: 'Change password' })).toBeNull()
    expect(screen.queryByRole('heading', { name: 'Two-factor authentication' })).toBeNull()
    expect(screen.queryByRole('heading', { name: 'Security' })).toBeNull()
    expect(screen.queryByRole('heading', { name: 'Model providers' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Rebuild index' })).toBeNull()
    expect(await screen.findByRole('heading', { name: 'Search index' })).toBeInTheDocument()

    first.unmount()
    resetDB({ loggedIn: true })
    renderApp('/settings', { lang: 'en' })
    expect(await screen.findByRole('heading', { name: 'Change password' })).toBeInTheDocument()
    expect(await screen.findByRole('heading', { name: 'Two-factor authentication' })).toBeInTheDocument()
    expect(await screen.findByRole('heading', { name: 'Security' })).toBeInTheDocument()
    expect(await screen.findByRole('heading', { name: 'Model providers' })).toBeInTheDocument()
    expect(await screen.findByRole('button', { name: 'Rebuild index' })).toBeInTheDocument()
  })

  it('hides agent API key creation and revocation when enabled, and shows them when disabled', async () => {
    const agentId = testDB.agents[0]!.id
    enableDemo({ username: 'demo', password: 'quipu-demo' })
    const first = renderApp(`/agents/${agentId}`, { lang: 'en' })
    await screen.findByRole('heading', { name: 'API keys' })
    await screen.findByTestId('demo-banner')

    expect(screen.queryByRole('button', { name: 'Generate key' })).toBeNull()
    expect(screen.queryByRole('button', { name: /Revoke/ })).toBeNull()
    expect(screen.getByText(/API keys is disabled in demo mode/i)).toBeInTheDocument()

    first.unmount()
    resetDB({ loggedIn: true })
    const normalAgentId = testDB.agents[0]!.id
    renderApp(`/agents/${normalAgentId}`, { lang: 'en' })
    expect(await screen.findByRole('button', { name: 'Generate key' })).toBeInTheDocument()
    expect(await screen.findByRole('button', { name: /Revoke key qp_7Hk2/ })).toBeInTheDocument()
  })

  it('hides Import and Export on /import-export when enabled, and shows them when disabled', async () => {
    enableDemo({ username: 'demo', password: 'quipu-demo' })
    const first = renderApp('/import-export', { lang: 'en' })
    await screen.findByTestId('demo-banner')
    expect(await screen.findByText(/Importing and exporting memories are disabled in demo mode/i)).toBeInTheDocument()

    expect(screen.queryByRole('heading', { name: 'Import' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Preview import' })).toBeNull()
    expect(screen.queryByRole('heading', { name: 'Export' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Download export' })).toBeNull()

    first.unmount()
    resetDB({ loggedIn: true })
    renderApp('/import-export', { lang: 'en' })
    expect(await screen.findByRole('heading', { name: 'Import' })).toBeInTheDocument()
    expect(await screen.findByRole('heading', { name: 'Export' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Download export' })).toBeInTheDocument()
  })

  it('only lets demo visitors revoke their own session, and shows every revoke control when disabled', async () => {
    enableDemo({ username: 'demo', password: 'quipu-demo' })
    const first = renderApp('/settings', { lang: 'en' })
    await screen.findByTestId('demo-banner')
    expect(await screen.findByText(/shared by every visitor/i)).toBeInTheDocument()
    await screen.findAllByText('Current')
    expect(screen.queryByRole('button', { name: 'Sign out all other devices' })).toBeNull()
    // Seed: 3 admin sessions, one current -> exactly one revoke button left.
    expect(screen.getAllByRole('button', { name: /^Revoke/ })).toHaveLength(1)

    first.unmount()
    resetDB({ loggedIn: true })
    renderApp('/settings', { lang: 'en' })
    await screen.findAllByText('Current')
    expect(screen.getAllByRole('button', { name: /^Revoke/ })).toHaveLength(3)
  })

  it('hides team invitations section when enabled, and shows it when disabled', async () => {
    const teamId = testDB.teams[0]!.id
    enableDemo({ username: 'demo', password: 'quipu-demo' })
    const first = renderApp(`/teams/${teamId}`, { lang: 'en' })
    await screen.findByRole('heading', { name: 'Members' })
    await screen.findByTestId('demo-banner')

    expect(screen.queryByRole('heading', { name: 'Invitations' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Invite someone' })).toBeNull()

    first.unmount()
    resetDB({ loggedIn: true })
    const normalTeamId = testDB.teams[0]!.id
    renderApp(`/teams/${normalTeamId}`, { lang: 'en' })
    expect(await screen.findByRole('heading', { name: 'Invitations' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Invite someone' })).toBeInTheDocument()
  })

  it('disables invite registration page when enabled, and shows signup form when disabled', async () => {
    resetDB({ loggedIn: false })
    enableDemo({ username: 'demo', password: 'quipu-demo' })
    const first = renderApp(`/invite/${DEMO_INVITE}`, { lang: 'en' })

    expect(await screen.findByRole('heading', { name: 'Invitations are disabled in demo mode' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Create account and join' })).toBeNull()

    first.unmount()
    resetDB({ loggedIn: false })
    renderApp(`/invite/${DEMO_INVITE}`, { lang: 'en' })
    expect(await screen.findByRole('button', { name: 'Create account and join' })).toBeInTheDocument()
  })

  it('hides user creation and password/2FA resets on /users when enabled, and shows them when disabled', async () => {
    const alice = testDB.users.find((u) => u.username === 'alice')!
    alice.totp_enabled = true
    enableDemo({ username: 'demo', password: 'quipu-demo' })
    const first = renderApp('/users', { lang: 'en' })
    await screen.findByRole('heading', { name: 'Users' })
    await screen.findByTestId('demo-banner')

    expect(screen.queryByRole('button', { name: 'New user' })).toBeNull()
    expect(screen.queryByRole('button', { name: /Reset the password/ })).toBeNull()
    expect(screen.queryByRole('button', { name: /Reset two-factor/ })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Make alice an administrator' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Disable alice' })).toBeNull()

    first.unmount()
    resetDB({ loggedIn: true })
    renderApp('/users', { lang: 'en' })
    expect(await screen.findByRole('button', { name: 'New user' })).toBeInTheDocument()
    expect(await screen.findByRole('button', { name: 'Reset the password of alice' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Make alice an administrator' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Disable alice' })).toBeInTheDocument()
  })
})
