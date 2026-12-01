import { screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { resetDB, testDB } from './server'
import { currentLocation, renderApp } from './utils'

describe('two-factor authentication', () => {
  it('asks for the second factor at login', async () => {
    resetDB({ loggedIn: false })
    testDB.mfa[testDB.users[0]!.id] = { enabled: true, recovery: ['abcd-efgh-ijkl-mnop'] }
    const { user } = renderApp('/memories')
    await user.type(await screen.findByLabelText('Username'), 'admin')
    await user.type(screen.getByLabelText('Password'), 'quipu')
    await user.click(screen.getByRole('button', { name: 'Sign in' }))
    expect(await screen.findByRole('heading', { name: 'Two-factor authentication' })).toBeInTheDocument()
    expect(testDB.session.loggedIn).toBe(false)

    await user.type(screen.getByLabelText('Authentication code'), '000000')
    await user.click(screen.getByRole('button', { name: 'Verify' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('That code is not valid.')

    // A recovery code works too (case and spacing do not matter in the mock).
    await user.type(screen.getByLabelText('Authentication code'), 'ABCD-EFGH-IJKL-MNOP')
    await user.click(screen.getByRole('button', { name: 'Verify' }))
    expect(await screen.findByRole('heading', { level: 1, name: 'Memories' })).toBeInTheDocument()
    expect(currentLocation).toBe('/memories')
  })

  it('goes back to the password step when the challenge expired', async () => {
    resetDB({ loggedIn: false })
    testDB.mfa[testDB.users[0]!.id] = { enabled: true, recovery: [] }
    const { user } = renderApp('/login')
    await user.type(await screen.findByLabelText('Username'), 'admin')
    await user.type(screen.getByLabelText('Password'), 'quipu')
    await user.click(screen.getByRole('button', { name: 'Sign in' }))
    await screen.findByLabelText('Authentication code')
    testDB.mfaChallenge = null
    await user.type(screen.getByLabelText('Authentication code'), '123456')
    await user.click(screen.getByRole('button', { name: 'Verify' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('The sign-in expired.')
    expect(screen.getByLabelText('Password')).toBeInTheDocument()
  })

  it('enrols from the settings page and shows recovery codes once', async () => {
    const { user } = renderApp('/settings')
    const card = await screen.findByRole('region', { name: 'Two-factor authentication' })
    await user.click(await within(card).findByRole('button', { name: 'Set up two-factor authentication' }))
    await user.type(within(card).getByLabelText('Current password'), 'wrong-one')
    await user.click(within(card).getByRole('button', { name: 'Continue' }))
    expect(await within(card).findByText('password is incorrect')).toBeInTheDocument()
    await user.clear(within(card).getByLabelText('Current password'))
    await user.type(within(card).getByLabelText('Current password'), 'quipu')
    await user.click(within(card).getByRole('button', { name: 'Continue' }))

    expect(await within(card).findByRole('img', { name: 'QR code for your authenticator app' })).toBeInTheDocument()
    expect(within(card).getByTestId('totp-secret')).toHaveTextContent('JBSW Y3DP')
    await user.type(within(card).getByLabelText('Code from the app'), '123456')
    await user.click(within(card).getByRole('button', { name: 'Turn on' }))

    const list = await within(card).findByRole('list', { name: 'Recovery codes' })
    expect(within(list).getAllByRole('listitem')).toHaveLength(10)
    const done = within(card).getByRole('button', { name: 'Done' })
    expect(done).toBeDisabled()
    await user.click(within(card).getByRole('checkbox', { name: 'I have saved my recovery codes' }))
    await user.click(done)
    expect(await within(card).findByText('On')).toBeInTheDocument()
    expect(testDB.mfa[testDB.user.id]?.enabled).toBe(true)

    // Administrators can now require it for everyone.
    const sec = screen.getByRole('region', { name: 'Security' })
    await user.click(await within(sec).findByRole('checkbox', { name: /Require two-factor authentication/ }))
    await waitFor(() => expect(testDB.require2fa).toBe(true))
  })

  it('forces a password change before anything else', async () => {
    resetDB()
    testDB.user.must_change_password = true
    const { user } = renderApp('/memories')
    expect(await screen.findByRole('heading', { name: 'Choose a new password' })).toBeInTheDocument()
    await user.type(screen.getByLabelText('Current password'), 'quipu')
    await user.type(screen.getByLabelText('New password'), 'quipu')
    await user.type(screen.getByLabelText('Repeat the new password'), 'quipu')
    expect(screen.getByRole('button', { name: 'Change password' })).toBeDisabled()
    await user.clear(screen.getByLabelText('New password'))
    await user.clear(screen.getByLabelText('Repeat the new password'))
    await user.type(screen.getByLabelText('New password'), 'my-own-password')
    await user.type(screen.getByLabelText('Repeat the new password'), 'my-own-password')
    await user.click(screen.getByRole('button', { name: 'Change password' }))
    expect(await screen.findByRole('heading', { level: 1, name: 'Memories' })).toBeInTheDocument()
    expect(testDB.password).toBe('my-own-password')
  })

  it('forces enrolment when the server requires it', async () => {
    resetDB()
    testDB.require2fa = true
    const { user } = renderApp('/projects')
    expect(await screen.findByRole('heading', { name: 'Set up two-factor authentication' })).toBeInTheDocument()
    await user.type(screen.getByLabelText('Current password'), 'quipu')
    await user.click(screen.getByRole('button', { name: 'Continue' }))
    await user.type(await screen.findByLabelText('Code from the app'), '123456')
    await user.click(screen.getByRole('button', { name: 'Turn on' }))
    await user.click(await screen.findByRole('checkbox', { name: 'I have saved my recovery codes' }))
    await user.click(screen.getByRole('button', { name: 'Done' }))
    expect(await screen.findByRole('heading', { level: 1, name: 'Projects' })).toBeInTheDocument()
  })
})
