import { screen, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { DEMO_INVITE } from '../mocks/db'
import { resetDB, testDB } from './server'
import { renderApp } from './utils'

function enableDemo(opts: {
  en?: string
  zh?: string
  username?: string
  password?: string
} = {}) {
  testDB.demo = {
    enabled: true,
    ...(opts.en || opts.zh ? { banner: { ...(opts.en ? { en: opts.en } : {}), ...(opts.zh ? { zh: opts.zh } : {}) } } : {}),
    ...(opts.username
      ? { credentials: { username: opts.username, ...(opts.password ? { password: opts.password } : {}) } }
      : {}),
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

  it('omits credentials block when demo credentials are not configured', async () => {
    resetDB({ loggedIn: false })
    enableDemo()
    renderApp('/login', { lang: 'en' })

    const banner = await screen.findByTestId('demo-banner')
    expect(banner).toHaveTextContent('This is a live demo — data resets every hour.')
    expect(screen.queryByTestId('demo-credentials')).toBeNull()
    expect(screen.queryByTestId('demo-login-box')).toBeNull()
  })

  it('fills demo credentials on the login page and signs in', async () => {
    resetDB({ loggedIn: false })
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
