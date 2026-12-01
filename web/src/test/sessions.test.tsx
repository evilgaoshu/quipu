import { screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { currentWebSession } from '../mocks/handlers_sessions'
import { resetDB, testDB } from './server'
import { currentLocation, renderApp } from './utils'

function expireReauth() {
  const cur = currentWebSession(testDB)
  if (cur) delete cur.reauthenticated_at
}

describe('active Web sessions', () => {
  it('lists own sessions, revokes one, and signs out all other devices', async () => {
    const { user } = renderApp('/settings')
    const card = await screen.findByRole('region', { name: 'Active sessions' })
    const table = await within(card).findByRole('table', { name: 'Active sessions' })
    const rows = within(table).getAllByRole('row')
    // 1 header + 3 seeded sessions for admin
    expect(rows).toHaveLength(4)
    expect(within(table).getByText('Current')).toBeInTheDocument()
    expect(within(table).getByText('198.51.100.42')).toBeInTheDocument()
    expect(within(table).getByText('Firefox · Linux')).toBeInTheDocument()
    expect(within(table).getAllByText('2FA')).toHaveLength(2)

    // Revoke the Firefox session.
    const ffRow = within(table).getByText('198.51.100.42').closest('tr')!
    await user.click(within(ffRow).getByRole('button', { name: 'Revoke session from Firefox · Linux' }))
    const dialog = await screen.findByRole('dialog', { name: 'Revoke this session?' })
    await user.click(within(dialog).getByRole('button', { name: 'Revoke' }))
    await waitFor(() => expect(within(table).queryByText('198.51.100.42')).not.toBeInTheDocument())

    // Sign out all other devices (revokes the remaining iPhone session).
    await user.click(within(card).getByRole('button', { name: 'Sign out all other devices' }))
    const allDialog = await screen.findByRole('dialog', { name: 'Sign out all other devices?' })
    await user.click(within(allDialog).getByRole('button', { name: 'Sign out all other devices' }))
    await waitFor(() => expect(within(table).queryByText('203.0.113.19')).not.toBeInTheDocument())
    expect(within(table).getByText('Current')).toBeInTheDocument()
    expect(within(card).getByRole('button', { name: 'Sign out all other devices' })).toBeDisabled()
  })

  it('signs the user out when revoking the current session', async () => {
    const { user } = renderApp('/settings')
    const card = await screen.findByRole('region', { name: 'Active sessions' })
    const table = await within(card).findByRole('table', { name: 'Active sessions' })
    const curRow = within(table).getByText('Current').closest('tr')!
    await user.click(within(curRow).getByRole('button', { name: /Revoke session/ }))
    const dialog = await screen.findByRole('dialog', { name: 'Sign out of this session?' })
    await user.click(within(dialog).getByRole('button', { name: 'Sign out' }))
    expect(await screen.findByRole('heading', { name: 'Sign in to Quipu' })).toBeInTheDocument()
    expect(currentLocation).toMatch(/^\/login/)
    expect(testDB.session.loggedIn).toBe(false)
  })

  it('lets administrators view and revoke another user’s sessions from the Users page', async () => {
    const { user } = renderApp('/users')
    const aliceRow = (await screen.findByText('Alice Chen')).closest('tr')!
    await user.click(within(aliceRow).getByRole('button', { name: 'Manage sessions of alice' }))
    const modal = await screen.findByRole('dialog', { name: 'Active sessions of alice' })
    expect(await within(modal).findByText('198.51.100.12')).toBeInTheDocument()
    expect(within(modal).getByText('203.0.113.8')).toBeInTheDocument()

    // Revoke one session.
    const edgeRow = within(modal).getByText('203.0.113.8').closest('tr')!
    await user.click(within(edgeRow).getByRole('button', { name: 'Revoke session from Edge · Windows' }))
    const confirmOne = await screen.findByRole('dialog', { name: 'Revoke this session?' })
    await user.click(within(confirmOne).getByRole('button', { name: 'Revoke' }))
    await waitFor(() => expect(within(modal).queryByText('203.0.113.8')).not.toBeInTheDocument())

    // Revoke all remaining sessions of alice.
    await user.click(within(modal).getByRole('button', { name: 'Revoke all sessions' }))
    const confirmAll = await screen.findByRole('dialog', { name: 'Revoke all sessions of alice?' })
    await user.click(within(confirmAll).getByRole('button', { name: 'Revoke all sessions' }))
    expect(await within(modal).findByText('No active sessions.')).toBeInTheDocument()
  })
})

describe('step-up re-authentication dialog and auto-retry', () => {
  it('prompts for password, shows inline & rate-limit errors, and retries creating an agent key', async () => {
    expireReauth()
    const agentId = testDB.agents[0]!.id
    const { user } = renderApp(`/agents/${agentId}`)
    await user.click(await screen.findByRole('button', { name: 'Generate key' }))
    const keyDialog = await screen.findByRole('dialog', { name: 'Generate key' })
    await user.type(within(keyDialog).getByLabelText(/Key name/), 'ci-key')
    await user.click(within(keyDialog).getByRole('button', { name: 'Generate key' }))

    // Re-auth modal opens on top of the Generate key modal.
    const reauth = await screen.findByRole('dialog', { name: 'Confirm your identity' })
    await user.type(within(reauth).getByLabelText('Current password'), 'wrong-pw')
    await user.click(within(reauth).getByRole('button', { name: 'Confirm' }))
    expect(await within(reauth).findByText('password is incorrect')).toBeInTheDocument()

    // Rate-limit feedback inside the dialog.
    testDB.failedReauths = 5
    await user.type(within(reauth).getByLabelText('Current password'), 'quipu')
    await user.click(within(reauth).getByRole('button', { name: 'Confirm' }))
    expect(await within(reauth).findByRole('alert')).toHaveTextContent(/Too many failed attempts/)

    // Valid password confirms and transparently retries key generation.
    testDB.failedReauths = 0
    await user.type(within(reauth).getByLabelText('Current password'), 'quipu')
    await user.click(within(reauth).getByRole('button', { name: 'Confirm' }))
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Confirm your identity' })).not.toBeInTheDocument())
    const keyInput = (await screen.findByLabelText('API key')) as HTMLInputElement
    expect(keyInput.value).toMatch(/^qp_/)
  })

  it('prompts for TOTP code when 2FA is enabled and retries transparently', async () => {
    resetDB()
    testDB.mfa[testDB.user.id] = { enabled: true, enabled_at: new Date().toISOString(), recovery: ['abcd-efgh-ijkl-mnop'] }
    testDB.user.totp_enabled = true
    expireReauth()
    const { user } = renderApp('/users')
    const aliceRow = (await screen.findByText('Alice Chen')).closest('tr')!
    await user.click(within(aliceRow).getByRole('button', { name: 'Manage sessions of alice' }))

    const reauth = await screen.findByRole('dialog', { name: 'Confirm your identity' })
    await user.type(within(reauth).getByLabelText('Authentication code'), '000000')
    await user.click(within(reauth).getByRole('button', { name: 'Confirm' }))
    expect(await within(reauth).findByText('invalid authentication code')).toBeInTheDocument()

    await user.type(within(reauth).getByLabelText('Authentication code'), '123456')
    await user.click(within(reauth).getByRole('button', { name: 'Confirm' }))
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Confirm your identity' })).not.toBeInTheDocument())
    const modal = await screen.findByRole('dialog', { name: 'Active sessions of alice' })
    expect(await within(modal).findByText('198.51.100.12')).toBeInTheDocument()
  })

  it('handles cancellation on Settings cleanly (retryable, not forbidden) while keeping non-gated cards working', async () => {
    expireReauth()
    const { user } = renderApp('/settings')

    // Opening Settings triggers Providers + Security concurrently -> ONE reauth dialog.
    const reauth = await screen.findByRole('dialog', { name: 'Confirm your identity' })
    await user.click(within(reauth).getByRole('button', { name: 'Cancel' }))
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Confirm your identity' })).not.toBeInTheDocument())

    // Active sessions (non-step-up) still loaded cleanly.
    const sessionsCard = await screen.findByRole('region', { name: 'Active sessions' })
    expect(await within(sessionsCard).findByText('198.51.100.42')).toBeInTheDocument()

    // Providers did NOT misrender as "Only administrators can change model providers."
    expect(screen.queryByText('Only administrators can change model providers.')).not.toBeInTheDocument()
    const alerts = await screen.findAllByRole('alert')
    expect(alerts.some((el) => el.textContent?.includes('Identity confirmation is required'))).toBe(true)

    // Clicking Try again re-opens reauth and loads providers on confirmation.
    const retryButtons = screen.getAllByRole('button', { name: 'Try again' })
    await user.click(retryButtons[0]!)
    const reauthAgain = await screen.findByRole('dialog', { name: 'Confirm your identity' })
    await user.type(within(reauthAgain).getByLabelText('Current password'), 'quipu')
    await user.click(within(reauthAgain).getByRole('button', { name: 'Confirm' }))
    expect(await screen.findByRole('region', { name: 'LLM' })).toBeInTheDocument()
  })

  it('intercepts export download (requestBlob) and retries after re-authentication', async () => {
    expireReauth()
    const origCreate = URL.createObjectURL
    const origRevoke = URL.revokeObjectURL
    URL.createObjectURL = vi.fn(() => 'blob:mock-export')
    URL.revokeObjectURL = vi.fn()
    const clickSpy = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})
    try {
      const { user } = renderApp('/import-export')
      const exp = await screen.findByRole('region', { name: 'Export' })
      await user.click(within(exp).getByRole('button', { name: 'Download export' }))

      const reauth = await screen.findByRole('dialog', { name: 'Confirm your identity' })
      await user.type(within(reauth).getByLabelText('Current password'), 'quipu')
      await user.click(within(reauth).getByRole('button', { name: 'Confirm' }))
      await waitFor(() => expect(clickSpy).toHaveBeenCalledTimes(1))
      expect(await screen.findByText(/Downloaded quipu-export-/)).toBeInTheDocument()
    } finally {
      clickSpy.mockRestore()
      URL.createObjectURL = origCreate
      URL.revokeObjectURL = origRevoke
    }
  })
})
