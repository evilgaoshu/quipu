import { screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { DEMO_INVITE } from '../mocks/db'
import { testDB } from './server'
import { currentLocation, renderApp } from './utils'

const platform = () => testDB.teams.find((t) => t.name === 'platform')!

describe('teams', () => {
  it('lists teams and creates one, highlighting a duplicate name', async () => {
    const { user } = renderApp('/teams')
    const table = await screen.findByRole('table', { name: 'Teams' })
    expect(within(table).getByRole('link', { name: 'platform' })).toBeInTheDocument()
    expect(within(table).queryByText('design-guild')).toBeNull()

    await user.click(screen.getByRole('button', { name: 'New team' }))
    const dialog = await screen.findByRole('dialog', { name: 'New team' })
    await user.type(within(dialog).getByLabelText('Name'), 'Platform')
    await user.click(within(dialog).getByRole('button', { name: 'Create' }))
    const name = within(dialog).getByLabelText('Name')
    await waitFor(() => expect(name).toHaveAttribute('aria-invalid', 'true'))
    expect(within(dialog).getByText('team "Platform" already exists')).toBeInTheDocument()

    await user.clear(name)
    await user.type(name, 'search')
    await user.click(within(dialog).getByRole('button', { name: 'Create' }))
    expect(await screen.findByRole('heading', { level: 1, name: 'search' })).toBeInTheDocument()
    expect(screen.getByText('You: Owner')).toBeInTheDocument()
  })

  it('admins can list every team', async () => {
    const { user } = renderApp('/teams')
    await screen.findByRole('table', { name: 'Teams' })
    await user.click(screen.getByRole('checkbox', { name: /Show every team/ }))
    expect(await screen.findByRole('link', { name: 'design-guild' })).toBeInTheDocument()
  })

  it('changes roles and protects the last owner', async () => {
    const { user } = renderApp(`/teams/${platform().id}`)
    const members = await screen.findByRole('region', { name: 'Members' })
    await within(members).findByText('Alice Chen')
    // The signed-in admin is the only owner: no role select, no leave.
    expect(within(members).getByText('The last owner cannot be demoted or removed. Make someone else an owner first.')).toBeInTheDocument()
    expect(within(members).getByRole('button', { name: 'Leave team' })).toBeDisabled()

    await user.selectOptions(within(members).getByLabelText('Role of Bob Li'), 'viewer')
    expect(await screen.findByText('Bob Li is now Viewer')).toBeInTheDocument()
    expect(testDB.members.find((m) => m.username === 'bob')!.role).toBe('viewer')

    await user.selectOptions(within(members).getByLabelText('Role of Alice Chen'), 'owner')
    await screen.findByText('Alice Chen is now Owner')
    // Two owners now: leaving is possible.
    await waitFor(() => expect(within(members).getByRole('button', { name: 'Leave team' })).toBeEnabled())
  })

  it('adds and removes members', async () => {
    const { user } = renderApp(`/teams/${platform().id}`)
    const members = await screen.findByRole('region', { name: 'Members' })
    await within(members).findByText('Alice Chen')
    await user.type(within(members).getByLabelText('Add an existing user'), 'nobody')
    await user.click(within(members).getByRole('button', { name: 'Add member' }))
    expect(await within(members).findByRole('alert')).toHaveTextContent('no user "nobody"')
    expect(within(members).getByLabelText('Add an existing user')).toHaveAttribute('aria-invalid', 'true')

    await user.click(within(members).getByRole('button', { name: 'Remove Bob Li' }))
    const dialog = await screen.findByRole('dialog', { name: 'Remove Bob Li?' })
    await user.click(within(dialog).getByRole('button', { name: 'Remove' }))
    expect(await screen.findByText('Bob Li removed')).toBeInTheDocument()
    expect(testDB.members.some((m) => m.username === 'bob' && m.team_id === platform().id)).toBe(false)
  })

  it('creates an invitation, shows the code once and revokes it', async () => {
    const { user } = renderApp(`/teams/${platform().id}`)
    const invites = await screen.findByRole('region', { name: 'Invitations' })
    await within(invites).findByText('qi_demo…')
    await user.click(within(invites).getByRole('button', { name: 'Invite someone' }))
    const dialog = await screen.findByRole('dialog', { name: 'Invite someone' })
    await user.selectOptions(within(dialog).getByLabelText('Role'), 'viewer')
    await user.selectOptions(within(dialog).getByLabelText('Valid for'), '24')
    await user.type(within(dialog).getByLabelText(/Note/), 'for erin')
    await user.click(within(dialog).getByRole('button', { name: 'Create invitation' }))

    const created = await screen.findByRole('dialog', { name: 'Invitation created' })
    const code = within(created).getByLabelText('Invitation code') as HTMLInputElement
    expect(code.value).toMatch(/^qi_/)
    expect(within(created).getByLabelText('Invitation link')).toHaveValue(`http://localhost:3000/invite/${code.value}`)
    expect(within(created).getByRole('button', { name: 'Copy link' })).toBeInTheDocument()
    const inv = testDB.invites.at(-1)!
    expect(inv).toMatchObject({ role: 'viewer', note: 'for erin' })
    expect(Date.parse(inv.expires_at) - Date.now()).toBeLessThanOrEqual(24 * 3600_000)
    await user.click(within(created).getByRole('button', { name: 'Done' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    // The list shows only the prefix, never the code.
    expect(document.body.textContent).not.toContain(code.value)

    await user.click(within(invites).getByRole('button', { name: `Revoke invitation ${inv.prefix}` }))
    const confirm = await screen.findByRole('dialog')
    await user.click(within(confirm).getByRole('button', { name: 'Revoke' }))
    expect(await screen.findByText('Invitation revoked')).toBeInTheDocument()
    expect(testDB.invites.at(-1)!.state).toBe('revoked')
  })

  it('offers only the roles the caller may grant', async () => {
    // alice is an admin (not owner) of platform.
    const alice = testDB.users.find((u) => u.username === 'alice')!
    testDB.user = alice
    testDB.user.is_admin = false
    renderApp(`/teams/${platform().id}`)
    const members = await screen.findByRole('region', { name: 'Members' })
    await within(members).findByText('Bob Li')
    const role = within(members).getByLabelText('Role of Bob Li')
    expect(within(role).queryByRole('option', { name: 'Owner' })).toBeNull()
    expect(within(members).queryByLabelText('Role of Admin')).toBeNull()
    expect(screen.queryByRole('button', { name: 'Archive team' })).toBeNull()
  })

  it('links team projects and creates one with the team preselected', async () => {
    const { user } = renderApp(`/teams/${platform().id}`)
    const projects = await screen.findByRole('region', { name: 'Team projects' })
    expect(await within(projects).findByRole('link', { name: 'platform-handbook' })).toBeInTheDocument()
    await user.click(within(projects).getByRole('link', { name: 'New team project' }))
    const dialog = await screen.findByRole('dialog', { name: 'New project' })
    // The kind choice appears once the team list has loaded.
    expect(await within(dialog).findByRole('radio', { name: /Team/ })).toBeChecked()
    await waitFor(() => expect(within(dialog).getByLabelText('Team')).toHaveValue(platform().id))
    await user.type(within(dialog).getByLabelText('Name'), 'runbooks')
    await user.click(within(dialog).getByRole('button', { name: 'Create' }))
    expect(await screen.findByRole('heading', { level: 1, name: 'runbooks' })).toBeInTheDocument()
    expect(testDB.projects.at(-1)).toMatchObject({ name: 'runbooks', kind: 'team', team_id: platform().id })
    expect(testDB.settings[testDB.projects.at(-1)!.id]).toMatchObject({ agent_write_review: true, inject_trust: 'human' })
  })

  it('refuses to delete a team that has projects', async () => {
    const { user } = renderApp(`/teams/${platform().id}`)
    await user.click(await screen.findByRole('button', { name: 'Delete team' }))
    const dialog = await screen.findByRole('dialog')
    await user.click(within(dialog).getByRole('button', { name: 'Delete team' }))
    expect(await within(dialog).findByRole('alert')).toHaveTextContent('the team has projects; archive it instead')
    expect(currentLocation).toBe(`/teams/${platform().id}`)
  })

  it('has the demo invitation for the invite page', () => {
    expect(testDB.invites.some((i) => i.code === DEMO_INVITE && i.state === 'pending')).toBe(true)
  })
})
