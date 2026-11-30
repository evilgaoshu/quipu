import { screen, waitFor } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { DEMO_INVITE } from '../mocks/db'
import { resetDB, testDB } from './server'
import { currentLocation, renderApp } from './utils'

const platform = () => testDB.teams.find((t) => t.name === 'platform')!

describe('invitation page', () => {
  it('previews the invitation and accepts it when signed in', async () => {
    // bob is signed in and not yet a member of design-guild; invite him there.
    const bob = testDB.users.find((u) => u.username === 'bob')!
    testDB.user = bob
    const guild = testDB.teams.find((t) => t.name === 'design-guild')!
    testDB.invites.push({ ...testDB.invites[0]!, id: 'inv-guild', team_id: guild.id, code: 'qi_guild-code', role: 'viewer', created_by: testDB.users.find((u) => u.username === 'alice')!.id })
    const { user } = renderApp('/invite/qi_guild-code')
    expect(await screen.findByRole('heading', { name: 'Join design-guild' })).toBeInTheDocument()
    expect(screen.getByText('Viewer')).toBeInTheDocument()
    expect(screen.getByText('alice')).toBeInTheDocument()
    expect(screen.getByText('You are signed in as bob.')).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Join design-guild' }))
    await waitFor(() => expect(currentLocation).toBe(`/teams/${guild.id}`))
    expect(await screen.findByText('You joined design-guild')).toBeInTheDocument()
    expect(testDB.members.find((m) => m.team_id === guild.id && m.user_id === bob.id)?.role).toBe('viewer')
    expect(testDB.invites.find((i) => i.id === 'inv-guild')!.state).toBe('accepted')
  })

  it('tells members they already joined', async () => {
    const { user } = renderApp(`/invite/${DEMO_INVITE}`)
    await user.click(await screen.findByRole('button', { name: 'Join platform' }))
    expect(await screen.findByText('You are already a member of this team.')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Open the team' })).toHaveAttribute('href', `/teams/${platform().id}`)
  })

  it('signs up a new account, logs in and joins the team', async () => {
    resetDB({ loggedIn: false })
    const { user } = renderApp(`/invite/${DEMO_INVITE}`)
    expect(await screen.findByRole('heading', { name: 'Join platform' })).toBeInTheDocument()
    expect(screen.getByText('Create an account to join platform.')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Sign in to accept' })).toHaveAttribute('href', `/login?next=${encodeURIComponent(`/invite/${DEMO_INVITE}`)}`)

    // Client-side checks first.
    await user.type(screen.getByLabelText('Username'), 'Dana')
    await user.type(screen.getByLabelText('Password'), 'short')
    await user.type(screen.getByLabelText('Confirm password'), 'other')
    await user.click(screen.getByRole('button', { name: 'Create account and join' }))
    expect(screen.getByText('Use at least 8 characters.')).toBeInTheDocument()
    expect(screen.getByText('The passwords do not match.')).toBeInTheDocument()

    // A taken username is reported on the field (error.field = username).
    await user.clear(screen.getByLabelText('Username'))
    await user.type(screen.getByLabelText('Username'), 'alice')
    await user.clear(screen.getByLabelText('Password'))
    await user.type(screen.getByLabelText('Password'), 'correct horse')
    await user.clear(screen.getByLabelText('Confirm password'))
    await user.type(screen.getByLabelText('Confirm password'), 'correct horse')
    await user.click(screen.getByRole('button', { name: 'Create account and join' }))
    expect(await screen.findByText('username "alice" is taken')).toBeInTheDocument()
    expect(screen.getByLabelText('Username')).toHaveAttribute('aria-invalid', 'true')

    await user.clear(screen.getByLabelText('Username'))
    await user.type(screen.getByLabelText('Username'), 'dana')
    await user.click(screen.getByRole('button', { name: 'Create account and join' }))
    await waitFor(() => expect(currentLocation).toBe(`/teams/${platform().id}`))
    expect(await screen.findByRole('heading', { level: 1, name: 'platform' })).toBeInTheDocument()
    expect(testDB.user.username).toBe('dana')
    expect(testDB.members.find((m) => m.username === 'dana')?.role).toBe('member')
  })

  it('sends signed-out users with an account through the login page and back', async () => {
    resetDB({ loggedIn: false })
    const { user } = renderApp(`/invite/${DEMO_INVITE}`)
    await user.click(await screen.findByRole('link', { name: 'Sign in to accept' }))
    expect(await screen.findByRole('heading', { name: 'Sign in to Quipu' })).toBeInTheDocument()
    await user.type(screen.getByLabelText('Username'), 'bob')
    await user.type(screen.getByLabelText('Password'), 'password123')
    await user.click(screen.getByRole('button', { name: 'Sign in' }))
    expect(await screen.findByText('You are signed in as bob.')).toBeInTheDocument()
    expect(currentLocation).toBe(`/invite/${DEMO_INVITE}`)
  })

  it('explains an invalid or used invitation', async () => {
    renderApp('/invite/qi_8bx2-used')
    expect(await screen.findByRole('heading', { name: 'This invitation cannot be used' })).toBeInTheDocument()
  })
})
