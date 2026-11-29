import { screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { testDB } from './server'
import { renderApp } from './utils'

describe('projects', () => {
  it('lists projects, hides archived ones by default, and creates one', async () => {
    const { user } = renderApp('/projects')
    const table = await screen.findByRole('table', { name: 'Projects' })
    expect(within(table).queryByText('old-experiments')).toBeNull()
    await user.click(screen.getByRole('checkbox', { name: /Show archived/ }))
    expect(within(table).getByText('old-experiments')).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: 'New project' }))
    const dialog = await screen.findByRole('dialog', { name: 'New project' })
    await user.type(within(dialog).getByLabelText('Name'), 'site')
    await user.click(within(dialog).getByRole('button', { name: 'Create' }))
    expect(await screen.findByRole('heading', { name: 'site' })).toBeInTheDocument()
    expect(testDB.projects.at(-1)).toMatchObject({ name: 'site', kind: 'personal' })
  })

  it('edits injection settings', async () => {
    const p = testDB.projects[0]!
    const { user } = renderApp(`/projects/${p.id}`)
    const budget = await screen.findByLabelText('Injection budget (tokens)')
    expect(budget).toHaveValue(1500)
    await user.clear(budget)
    await user.type(budget, '2000')
    await user.click(screen.getByRole('radio', { name: 'Off' }))
    await user.click(screen.getByRole('radio', { name: 'Only verified (human) memories' }))
    const section = screen.getByRole('region', { name: 'Injection and extraction' })
    await user.click(within(section).getByRole('button', { name: 'Save' }))
    expect(await screen.findByText('Settings saved')).toBeInTheDocument()
    expect(testDB.settings[p.id]).toEqual({ inject_budget_tokens: 2000, auto_inject_limit: 8, extraction: 'off', inject_trust: 'human' })
  })

  it('validates numbers', async () => {
    const p = testDB.projects[0]!
    const { user } = renderApp(`/projects/${p.id}`)
    const limit = await screen.findByLabelText('Auto-injected memories')
    await user.clear(limit)
    await user.type(limit, '2.5')
    expect(screen.getByText('Enter a whole number, 0 or more.')).toBeInTheDocument()
    const section = screen.getByRole('region', { name: 'Injection and extraction' })
    expect(within(section).getByRole('button', { name: 'Save' })).toBeDisabled()
  })

  it('adds and removes binding rules', async () => {
    const p = testDB.projects[0]!
    const { user } = renderApp(`/projects/${p.id}`)
    const section = await screen.findByRole('region', { name: 'Binding rules' })
    await within(section).findByText('github.com/evilgaoshu/quipu')
    await user.selectOptions(within(section).getByLabelText('Type'), 'path')
    await user.type(within(section).getByLabelText('Value'), '~/work/quipu/**')
    await user.click(within(section).getByRole('button', { name: 'Add rule' }))
    expect(await within(section).findByText('~/work/quipu/**')).toBeInTheDocument()
    expect(testDB.bindings[p.id]!.map((b) => b.value)).toContain('~/work/quipu/**')

    await user.click(within(section).getByRole('button', { name: 'Remove rule github.com/evilgaoshu/quipu' }))
    await waitFor(() => expect(within(section).queryByText('github.com/evilgaoshu/quipu')).toBeNull())
    expect(testDB.bindings[p.id]!.some((b) => b.value === 'github.com/evilgaoshu/quipu')).toBe(false)
  })

  it('archives a project after confirmation', async () => {
    const p = testDB.projects[1]!
    const { user } = renderApp(`/projects/${p.id}`)
    await user.click(await screen.findByRole('button', { name: 'Archive project' }))
    const dialog = await screen.findByRole('dialog', { name: `Archive ${p.name}?` })
    await user.click(within(dialog).getByRole('button', { name: 'Archive project' }))
    expect(await screen.findByText('This project is archived and read-only.')).toBeInTheDocument()
    expect(testDB.projects[1]!.archived_at).toBeTruthy()
  })
})

describe('settings', () => {
  it('saves an API key without ever displaying it, then tests the connection', async () => {
    testDB.providers.llm.api_key_set = false
    const { user } = renderApp('/settings')
    const llm = await screen.findByRole('region', { name: 'LLM' })
    expect(within(llm).getByText('Not set')).toBeInTheDocument()
    const key = within(llm).getByLabelText(/API key/)
    expect(key).toHaveAttribute('type', 'password')
    await user.type(key, 'sk-test-123')
    expect(within(llm).getByRole('button', { name: 'Test connection' })).toBeDisabled()
    await user.click(within(llm).getByRole('button', { name: 'Save LLM' }))
    expect(await screen.findByText('LLM settings saved')).toBeInTheDocument()
    expect(within(llm).getByText('Set')).toBeInTheDocument()
    expect(within(llm).getByLabelText(/API key/)).toHaveValue('')
    expect(testDB.providers.llm.api_key_set).toBe(true)
    expect(document.body.textContent).not.toContain('sk-test-123')

    await user.click(within(llm).getByRole('button', { name: 'Test connection' }))
    expect(await within(llm).findByText(/Connected in \d+ ms/)).toBeInTheDocument()
  })

  it('reports a failed connection test', async () => {
    testDB.providers.embedding.api_key_set = false
    const { user } = renderApp('/settings')
    const emb = await screen.findByRole('region', { name: 'Embedding' })
    await user.click(within(emb).getByRole('button', { name: 'Test connection' }))
    expect(await within(emb).findByText(/Connection failed: 401 from provider/)).toBeInTheDocument()
  })

  it('warns that changing the embedding model needs a reindex', async () => {
    const { user } = renderApp('/settings')
    const emb = await screen.findByRole('region', { name: 'Embedding' })
    const dim = within(emb).getByLabelText('Dimensions')
    await user.clear(dim)
    await user.type(dim, '1536')
    expect(within(emb).getByText(/requires rebuilding the index/)).toBeInTheDocument()
  })

  it('shows index status and starts a rebuild', async () => {
    const { user } = renderApp('/settings')
    const ix = await screen.findByRole('region', { name: 'Search index' })
    await within(ix).findByText('Total')
    expect(within(ix).getByRole('progressbar')).toHaveAttribute('aria-valuenow', String(testDB.index.indexed))
    await user.click(within(ix).getByRole('button', { name: 'Rebuild index' }))
    const dialog = await screen.findByRole('dialog', { name: 'Rebuild the search index?' })
    await user.click(within(dialog).getByRole('button', { name: 'Rebuild index' }))
    expect(await screen.findByText('Rebuild started')).toBeInTheDocument()
  })
})
