import { screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { isLoopbackHostname } from '../pages/LoginPage'
import { resetDB, testDB } from './server'
import { currentLocation, renderApp } from './utils'

describe('memories empty-state activation checklist', () => {
  it('shows live 4-step checklist when a writable project has 0 memories, 0 agents, and 0 injections', async () => {
    testDB.memories = []
    testDB.agents = []
    testDB.injections = []

    const { user } = renderApp('/memories', { lang: 'en' })
    const checklist = await screen.findByTestId('onboarding-checklist')
    expect(within(checklist).getByTestId('onboarding-progress')).toHaveTextContent('1/4 complete')

    // Step 1: Service running (auto-checked)
    const step1 = checklist.querySelector('[data-step="service"]') as HTMLElement
    expect(step1).toHaveAttribute('data-done', 'true')
    expect(step1).toHaveTextContent('Service running')

    // Step 2: Connect a coding harness (unchecked, tabbed CLI commands)
    const step2 = checklist.querySelector('[data-step="harness"]') as HTMLElement
    expect(step2).toHaveAttribute('data-done', 'false')
    expect(within(step2).getByTestId('onboarding-harness-cmd')).toHaveTextContent('quipu install claude-code')

    await user.click(within(step2).getByRole('tab', { name: 'Codex CLI' }))
    expect(within(step2).getByTestId('onboarding-harness-cmd')).toHaveTextContent('quipu install codex')

    await user.click(within(step2).getByRole('tab', { name: 'Gemini CLI' }))
    expect(within(step2).getByTestId('onboarding-harness-cmd')).toHaveTextContent('quipu install gemini-cli')

    // Step 3: Seed initial memories (3 paths)
    const step3 = checklist.querySelector('[data-step="seed"]') as HTMLElement
    expect(step3).toHaveAttribute('data-done', 'false')
    expect(within(step3).getByTestId('onboarding-bootstrap-cmd')).toHaveTextContent('quipu bootstrap')
    expect(within(step3).getByRole('link', { name: 'Open import' })).toHaveAttribute('href', '/import-export')
    expect(within(step3).getByRole('link', { name: 'New memory' })).toHaveAttribute('href', '/memories/new')

    // Step 4: See your first injection (unchecked)
    const step4 = checklist.querySelector('[data-step="injection"]') as HTMLElement
    expect(step4).toHaveAttribute('data-done', 'false')
    expect(within(step4).getByRole('link', { name: 'Open injection log' })).toHaveAttribute('href', '/injections')
  })

  it('auto-checks harness and injection steps from live agents and injection logs', async () => {
    testDB.memories = []
    // Keep seeded agents and injections!
    const latestSessionId = testDB.injections.slice().sort((a, b) => b.created_at.localeCompare(a.created_at))[0]!.session_id!

    renderApp('/memories', { lang: 'en' })
    const checklist = await screen.findByTestId('onboarding-checklist')
    await waitFor(() => expect(within(checklist).getByTestId('onboarding-progress')).toHaveTextContent('3/4 complete'))

    const step2 = checklist.querySelector('[data-step="harness"]') as HTMLElement
    expect(step2).toHaveAttribute('data-done', 'true')
    expect(step2).toHaveTextContent('3 agents are already connected')
    expect(within(step2).queryByRole('tablist')).toBeNull()

    const step4 = checklist.querySelector('[data-step="injection"]') as HTMLElement
    expect(step4).toHaveAttribute('data-done', 'true')
    expect(within(step4).getByRole('link', { name: 'Inspect latest bill' })).toHaveAttribute('href', `/injections/${latestSessionId}`)
  })

  it('renders localized Chinese copy cleanly', async () => {
    testDB.memories = []
    testDB.agents = []
    testDB.injections = []

    renderApp('/memories', { lang: 'zh' })
    const checklist = await screen.findByTestId('onboarding-checklist')
    expect(checklist).toHaveTextContent('本地服务已就绪')
    expect(checklist).toHaveTextContent('接入编码工具')
    expect(checklist).toHaveTextContent('获取首批记忆')
    expect(checklist).toHaveTextContent('见证首次透明注入')
    expect(within(checklist).getByTestId('onboarding-progress')).toHaveTextContent('已完成 1/4')
  })

  it('does not show the checklist when filters are active, when searching, or on an archived project', async () => {
    testDB.memories = []

    const filtered = renderApp('/memories?kind=note', { lang: 'en' })
    expect(await screen.findByText('No memories match these filters.')).toBeInTheDocument()
    expect(screen.queryByTestId('onboarding-checklist')).toBeNull()
    filtered.unmount()

    const searched = renderApp('/memories?q=nothing', { lang: 'en' })
    expect(await screen.findByText('Nothing found for “nothing”.')).toBeInTheDocument()
    expect(screen.queryByTestId('onboarding-checklist')).toBeNull()
    searched.unmount()

    // Archived project (old-experiments) stays read-only empty state.
    const archived = testDB.projects.find((p) => Boolean(p.archived_at))!
    localStorage.setItem('quipu-project', archived.id)
    renderApp('/memories', { lang: 'en' })
    expect(await screen.findByText('No memories yet')).toBeInTheDocument()
    expect(screen.queryByTestId('onboarding-checklist')).toBeNull()
  })
})

describe('quipu open #local_ticket login', () => {
  it('immediately strips the hash, consumes a valid ticket, and redirects to ?next=', async () => {
    resetDB({ loggedIn: false })
    testDB.localTickets['qt_valid_once'] = {
      userId: testDB.users[0]!.id,
      expiresAt: Date.now() + 60_000,
    }
    const replaceSpy = vi.spyOn(window.history, 'replaceState')
    window.history.replaceState(null, '', '/login?next=%2Freviews#local_ticket=qt_valid_once')
    replaceSpy.mockClear()

    renderApp('/login?next=%2Freviews', { lang: 'en' })

    expect(await screen.findByRole('heading', { name: 'Review queue' })).toBeInTheDocument()
    expect(currentLocation).toBe('/reviews')
    expect(window.location.hash).toBe('')
    expect(replaceSpy).toHaveBeenCalledWith(null, '', '/login?next=%2Freviews')
    expect(testDB.session.loggedIn).toBe(true)
    expect(testDB.localTickets['qt_valid_once']!.used).toBe(true)
    replaceSpy.mockRestore()
  })

  it('shows a clear localized error on invalid, expired, or reused tickets and strips the hash', async () => {
    resetDB({ loggedIn: false })
    testDB.localTickets['qt_expired'] = {
      userId: testDB.users[0]!.id,
      expiresAt: Date.now() - 1000,
    }
    window.history.replaceState(null, '', '/login#local_ticket=qt_expired')

    const enView = renderApp('/login', { lang: 'en' })
    expect(await screen.findByRole('alert')).toHaveTextContent('This sign-in link has expired or was already used.')
    expect(window.location.hash).toBe('')
    expect(testDB.session.loggedIn).toBe(false)
    enView.unmount()

    window.history.replaceState(null, '', '/login#local_ticket=qt_missing')
    renderApp('/login', { lang: 'zh' })
    expect(await screen.findByRole('alert')).toHaveTextContent('此快捷登录链接已过期或已被使用')
    expect(window.location.hash).toBe('')
  })

  it('shows a clear localized error when local-ticket returns 403 (non-loopback / proxied)', async () => {
    resetDB({ loggedIn: false })
    testDB.localTicketForbidden = true
    testDB.localTickets['qt_blocked'] = {
      userId: testDB.users[0]!.id,
      expiresAt: Date.now() + 60_000,
    }
    window.history.replaceState(null, '', '/login#local_ticket=qt_blocked')

    renderApp('/login', { lang: 'en' })
    expect(await screen.findByRole('alert')).toHaveTextContent('Local quick sign-in is only allowed over a direct localhost connection.')
    expect(window.location.hash).toBe('')
    expect(testDB.session.loggedIn).toBe(false)
  })

  it('prefers #local_ticket over demo auto-enter when both are present', async () => {
    resetDB({ loggedIn: false })
    testDB.demo = { enabled: true, credentials: { username: 'admin', password: 'quipu' } }
    window.history.replaceState(null, '', '/login#local_ticket=qt_bad_in_demo')

    renderApp('/login', { lang: 'en' })
    expect(await screen.findByRole('alert')).toHaveTextContent('This sign-in link has expired or was already used.')
    expect(testDB.session.loggedIn).toBe(false)
  })

  it('shows the loopback passwordless quipu open hint in EN and ZH on localhost and hides it on remote hosts', async () => {
    expect(isLoopbackHostname('localhost')).toBe(true)
    expect(isLoopbackHostname('127.0.0.1')).toBe(true)
    expect(isLoopbackHostname('127.0.0.2')).toBe(true)
    expect(isLoopbackHostname('::1')).toBe(true)
    expect(isLoopbackHostname('[::1]')).toBe(true)
    expect(isLoopbackHostname('quipu.example.com')).toBe(false)
    expect(isLoopbackHostname('127.evil.com')).toBe(false)
    expect(isLoopbackHostname('192.168.1.10')).toBe(false)

    resetDB({ loggedIn: false })
    const enView = renderApp('/login', { lang: 'en' })
    expect(await screen.findByTestId('login-loopback-hint')).toHaveTextContent(
      'Using locally? Run quipu open to sign in without a password.',
    )
    enView.unmount()

    const zhView = renderApp('/login', { lang: 'zh' })
    expect(await screen.findByTestId('login-loopback-hint')).toHaveTextContent('本机使用可运行 quipu open 免密登录。')
    zhView.unmount()

    const origLocation = window.location
    try {
      Object.defineProperty(window, 'location', {
        configurable: true,
        value: { ...origLocation, hostname: 'quipu.example.com', hash: '' },
      })
      const remoteView = renderApp('/login', { lang: 'en' })
      await screen.findByRole('heading', { name: 'Sign in to Quipu' })
      expect(screen.queryByTestId('login-loopback-hint')).toBeNull()
      remoteView.unmount()
    } finally {
      Object.defineProperty(window, 'location', { configurable: true, value: origLocation })
    }
  })
})
