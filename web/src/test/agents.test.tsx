import { screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { testDB } from './server'
import { currentLocation, renderApp } from './utils'

describe('agents', () => {
  it('lists and creates agents', async () => {
    const { user } = renderApp('/agents')
    const table = await screen.findByRole('table', { name: 'Agents' })
    expect(within(table).getAllByRole('row')).toHaveLength(4)
    expect(within(table).getByText('Disabled')).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: 'New agent' }))
    const dialog = await screen.findByRole('dialog', { name: 'New agent' })
    await user.type(within(dialog).getByLabelText('Name'), 'codex@laptop')
    await user.selectOptions(within(dialog).getByLabelText('Harness'), 'codex')
    await user.click(within(dialog).getByRole('button', { name: 'Create' }))
    expect(await screen.findByRole('heading', { name: 'codex@laptop' })).toBeInTheDocument()
    const created = testDB.agents.at(-1)!
    expect(created).toMatchObject({ name: 'codex@laptop', harness: 'codex' })
    expect(currentLocation).toBe(`/agents/${created.id}`)
  })

  it('shows a generated key exactly once, with a copy button and warning', async () => {
    const a = testDB.agents[0]!
    const { user } = renderApp(`/agents/${a.id}`)
    await user.click(await screen.findByRole('button', { name: 'Generate key' }))
    const ask = await screen.findByRole('dialog', { name: 'Generate key' })
    await user.type(within(ask).getByLabelText(/Key name/), 'ci')
    await user.click(within(ask).getByRole('button', { name: 'Generate key' }))

    const shown = await screen.findByRole('dialog', { name: 'Your new API key' })
    expect(within(shown).getByRole('alert')).toHaveTextContent('will never show this key again')
    const input = within(shown).getByLabelText('API key') as HTMLInputElement
    expect(input.value).toMatch(/^qp_[A-Za-z0-9]{40}$/)
    const key = input.value
    // Escape does not dismiss the one-time secret by accident.
    await user.keyboard('{Escape}')
    expect(screen.getByRole('dialog', { name: 'Your new API key' })).toBeInTheDocument()

    await user.click(within(shown).getByRole('button', { name: 'Copy' }))
    expect(await within(shown).findByRole('button', { name: 'Copied' })).toBeInTheDocument()
    await expect(navigator.clipboard.readText()).resolves.toBe(key)

    await user.click(within(shown).getByRole('button', { name: 'I have saved the key' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(document.body.textContent).not.toContain(key)
    const table = screen.getByRole('table', { name: 'API keys' })
    expect(within(table).getByText(`${key.slice(0, 7)}…`)).toBeInTheDocument()
  })

  it('revokes a key after confirmation', async () => {
    const a = testDB.agents[0]!
    const { user } = renderApp(`/agents/${a.id}`)
    await user.click(await screen.findByRole('button', { name: 'Revoke key qp_7Hk2' }))
    const dialog = await screen.findByRole('dialog', { name: 'Revoke key qp_7Hk2…?' })
    await user.click(within(dialog).getByRole('button', { name: 'Revoke' }))
    await waitFor(() => expect(testDB.keys.find((k) => k.prefix === 'qp_7Hk2')!.revoked_at).toBeTruthy())
    expect(await screen.findByText('Key revoked')).toBeInTheDocument()
  })

  it('edits the grant matrix and saves it with PUT', async () => {
    const a = testDB.agents[0]!
    const [p0, p1] = testDB.projects
    const { user } = renderApp(`/agents/${a.id}`)
    const del = await screen.findByRole('checkbox', { name: 'Delete in quipu' })
    expect(del).toBeChecked()
    expect(screen.getByRole('checkbox', { name: 'Write in dotfiles' })).not.toBeChecked()
    // Archived projects without a grant are hidden.
    expect(screen.queryByRole('checkbox', { name: /in old-experiments/ })).toBeNull()

    await user.click(del)
    await user.click(screen.getByRole('checkbox', { name: 'Write in dotfiles' }))
    expect(screen.getByText('Unsaved changes')).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Save access' }))
    expect(await screen.findByText('Access saved')).toBeInTheDocument()
    expect(testDB.grants[a.id]!.map((g) => ({ project_id: g.project_id, perms: g.perms }))).toEqual([
      { project_id: p0!.id, perms: ['read', 'inject', 'write', 'update'] },
      { project_id: p1!.id, perms: ['read', 'inject', 'write'] },
    ])
  })

  it('shows effective permissions when narrower than the grant', async () => {
    const a = testDB.agents[0]!
    testDB.grants[a.id]![1]!.effective = ['read']
    renderApp(`/agents/${a.id}`)
    expect(await screen.findByText('Effective: Read')).toBeInTheDocument()
  })

  it('toggles all permissions of a project', async () => {
    const a = testDB.agents[1]!
    const { user } = renderApp(`/agents/${a.id}`)
    const all = await screen.findByRole('checkbox', { name: 'All permissions in dotfiles' })
    await user.click(all)
    for (const p of ['Read', 'Inject', 'Write', 'Update', 'Delete']) {
      expect(screen.getByRole('checkbox', { name: `${p} in dotfiles` })).toBeChecked()
    }
  })

  it('grants sessions only explicitly and revokes it with the row toggle', async () => {
    const a = testDB.agents[1]!
    const { user } = renderApp(`/agents/${a.id}`)
    const all = await screen.findByRole('checkbox', { name: 'All permissions in dotfiles' })
    const sessions = screen.getByRole('checkbox', { name: 'Sessions in dotfiles' })
    if (!(all as HTMLInputElement).checked) await user.click(all)
    expect(all).toBeChecked()
    expect(sessions).not.toBeChecked()

    await user.click(sessions)
    await user.click(screen.getByRole('button', { name: 'Save access' }))
    expect(await screen.findByText('Access saved')).toBeInTheDocument()
    const dotfiles = testDB.projects.find((p) => p.name === 'dotfiles')!
    const saved = () => testDB.grants[a.id]!.find((g) => g.project_id === dotfiles.id)?.perms
    expect(saved()).toEqual(['read', 'inject', 'write', 'update', 'delete', 'sessions'])

    await user.click(screen.getByRole('checkbox', { name: 'All permissions in dotfiles' }))
    expect(screen.getByRole('checkbox', { name: 'Sessions in dotfiles' })).not.toBeChecked()
    await user.click(screen.getByRole('button', { name: 'Save access' }))
    await waitFor(() => expect(saved()).toBeUndefined())
  })

  it('disables and re-enables an agent', async () => {
    const a = testDB.agents[0]!
    const { user } = renderApp(`/agents/${a.id}`)
    await user.click(await screen.findByRole('button', { name: 'Disable' }))
    const dialog = await screen.findByRole('dialog', { name: `Disable ${a.name}?` })
    await user.click(within(dialog).getByRole('button', { name: 'Disable' }))
    expect(await screen.findByText('This agent is disabled. Its keys are rejected.')).toBeInTheDocument()
    expect(testDB.agents[0]!.disabled_at).toBeTruthy()
    await user.click(screen.getByRole('button', { name: 'Enable' }))
    await waitFor(() => expect(testDB.agents[0]!.disabled_at).toBeUndefined())
  })
})
