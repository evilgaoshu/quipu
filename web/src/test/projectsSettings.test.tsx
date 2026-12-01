import { screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { http, HttpResponse } from 'msw'
import { server, testDB } from './server'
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
    const budget = await screen.findByLabelText('Session-start budget (tokens)')
    expect(budget).toHaveValue(1500)
    await user.clear(budget)
    await user.type(budget, '2000')
    await user.clear(screen.getByLabelText('Per-prompt budget (tokens)'))
    await user.type(screen.getByLabelText('Per-prompt budget (tokens)'), '600')
    await user.click(screen.getByRole('radio', { name: 'Off' }))
    await user.click(screen.getByRole('radio', { name: 'Only verified (human) memories' }))
    await user.click(screen.getByRole('checkbox', { name: 'Review memories that agents add' }))
    const section = screen.getByRole('region', { name: 'Injection and extraction' })
    await user.click(within(section).getByRole('button', { name: 'Save' }))
    expect(await screen.findByText('Settings saved')).toBeInTheDocument()
    // PUT is a whole replacement, so every field is sent.
    expect(testDB.settings[p.id]).toEqual({
      inject_budget_tokens: 2000,
      prompt_budget_tokens: 600,
      auto_inject_limit: 8,
      extraction: 'off',
      agent_write_review: true,
      inject_trust: 'human',
      // Decay fields untouched in this test are sent back unchanged.
      decay: 'flag',
      decay_days: 90,
    })
  })

  it('validates numbers', async () => {
    const p = testDB.projects[0]!
    const { user } = renderApp(`/projects/${p.id}`)
    const limit = await screen.findByLabelText('Auto-injected memories')
    await user.clear(limit)
    await user.type(limit, '2.5')
    expect(screen.getByText('Enter a whole number from 1 to 100.')).toBeInTheDocument()
    const section = screen.getByRole('region', { name: 'Injection and extraction' })
    expect(within(section).getByRole('button', { name: 'Save' })).toBeDisabled()
  })

  it('adds and removes binding rules', async () => {
    const p = testDB.projects[0]!
    const { user } = renderApp(`/projects/${p.id}`)
    const section = await screen.findByRole('region', { name: 'Binding rules' })
    await within(section).findByText('github.com/evilgaoshu/quipu')
    await user.type(within(section).getByLabelText('Value'), 'git@github.com:example/other.git')
    await user.click(within(section).getByRole('button', { name: 'Add rule' }))
    expect(await within(section).findByText('github.com/example/other')).toBeInTheDocument()
    await user.selectOptions(within(section).getByLabelText('Type'), 'path')
    await user.type(within(section).getByLabelText('Value'), 'relative/dir')
    await user.click(within(section).getByRole('button', { name: 'Add rule' }))
    expect(await within(section).findByRole('alert')).toHaveTextContent('path pattern must be absolute')
    await user.clear(within(section).getByLabelText('Value'))
    await user.type(within(section).getByLabelText('Value'), '/home/dev/work')
    await user.click(within(section).getByRole('button', { name: 'Add rule' }))
    expect(await within(section).findByText('/home/dev/work')).toBeInTheDocument()
    expect(testDB.bindings[p.id]!.map((b) => b.pattern)).toContain('/home/dev/work')

    await user.click(within(section).getByRole('button', { name: 'Remove rule github.com/evilgaoshu/quipu' }))
    await waitFor(() => expect(within(section).queryByText('github.com/evilgaoshu/quipu')).toBeNull())
    expect(testDB.bindings[p.id]!.some((b) => b.pattern === 'github.com/evilgaoshu/quipu')).toBe(false)
  })

  it('is read-only when the user cannot manage the project', async () => {
    const p = testDB.projects[0]!
    p.can_manage = false
    renderApp(`/projects/${p.id}`)
    expect(await screen.findByText('Only the owner of this project can change it.')).toBeInTheDocument()
    expect(await screen.findByLabelText('Session-start budget (tokens)')).toBeDisabled()
    expect(screen.queryByRole('button', { name: 'Archive project' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Add rule' })).toBeNull()
  })

  it('archives a project after confirmation', async () => {
    const p = testDB.projects[1]!
    const { user } = renderApp(`/projects/${p.id}`)
    await user.click(await screen.findByRole('button', { name: 'Archive project' }))
    const dialog = await screen.findByRole('dialog', { name: `Archive ${p.name}?` })
    await user.click(within(dialog).getByRole('button', { name: 'Archive project' }))
    expect(await screen.findByText(/This project is archived: its memories are read-only/)).toBeInTheDocument()
    expect(testDB.projects[1]!.archived_at).toBeTruthy()
    // Archiving only locks memories: metadata, settings and bindings stay editable.
    expect(screen.getByLabelText('Session-start budget (tokens)')).toBeEnabled()
    expect(screen.getByRole('button', { name: 'Add rule' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Unarchive project' })).toBeInTheDocument()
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

  it('sends only the edited kind and can clear a saved key', async () => {
    const bodies: unknown[] = []
    server.events.on('request:start', async ({ request }) => {
      if (request.method === 'PUT' && request.url.endsWith('/v1/settings/providers')) bodies.push(await request.clone().json())
    })
    const { user } = renderApp('/settings')
    const llm = await screen.findByRole('region', { name: 'LLM' })
    expect(within(llm).getByText('Saved here')).toBeInTheDocument()
    const max = within(llm).getByLabelText(/Max output tokens/)
    expect(max).toHaveValue(4096)
    await user.clear(max)
    await user.type(max, '8192')
    await user.click(within(llm).getByRole('button', { name: 'Save LLM' }))
    expect(await screen.findByText('LLM settings saved')).toBeInTheDocument()
    expect(bodies[0]).toEqual({ llm: { provider: 'openai', base_url: 'https://gateway.example.com/v1', model: 'gemini-4-hydrogen', max_tokens: 8192 } })

    await user.click(within(llm).getByRole('button', { name: 'Clear saved key' }))
    const dialog = await screen.findByRole('dialog', { name: 'Clear the saved LLM key?' })
    await user.click(within(dialog).getByRole('button', { name: 'Clear saved key' }))
    expect(await screen.findByText('Key cleared')).toBeInTheDocument()
    expect(bodies[1]).toMatchObject({ llm: { api_key: '' } })
    expect(testDB.providers.llm.api_key_set).toBe(false)
    // Keys from the config file cannot be cleared here.
    const emb = screen.getByRole('region', { name: 'Embedding' })
    expect(within(emb).getByText('From config file')).toBeInTheDocument()
    expect(within(emb).queryByRole('button', { name: 'Clear saved key' })).toBeNull()
    server.events.removeAllListeners()
  })

  it('asks for the API key again when the base URL changes', async () => {
    const { user } = renderApp('/settings')
    const llm = await screen.findByRole('region', { name: 'LLM' })
    const save = within(llm).getByRole('button', { name: 'Save LLM' })
    const url = within(llm).getByLabelText(/Base URL/)
    await user.clear(url)
    await user.type(url, 'https://other.example.com/v1')
    expect(within(llm).getByText(/Enter the API key again/)).toBeInTheDocument()
    expect(within(llm).getByLabelText(/API key/)).toHaveAttribute('aria-invalid', 'true')
    expect(save).toBeDisabled()
    await user.type(within(llm).getByLabelText(/API key/), 'sk-other-1')
    expect(within(llm).queryByText(/Enter the API key again/)).toBeNull()
    await user.click(save)
    expect(await screen.findByText('LLM settings saved')).toBeInTheDocument()
    expect(testDB.providers.llm.base_url).toBe('https://other.example.com/v1')
  })

  it('shows the server refusing to move a saved key', async () => {
    server.use(
      http.put('/v1/settings/providers', () =>
        HttpResponse.json({ error: { code: 'api_key_required', message: 'llm: needs the api_key again', field: 'llm.api_key' } }, { status: 400 }),
      ),
    )
    const { user } = renderApp('/settings')
    const llm = await screen.findByRole('region', { name: 'LLM' })
    await user.type(within(llm).getByLabelText(/Model/), '-2')
    await user.click(within(llm).getByRole('button', { name: 'Save LLM' }))
    expect(await within(llm).findByText(/Enter the API key again/)).toBeInTheDocument()
  })

  it('shows provider errors and the admin-only message', async () => {
    testDB.providers.llm.error = 'unknown model'
    const first = renderApp('/settings')
    expect(await screen.findByText('This provider cannot be used: unknown model')).toBeInTheDocument()
    first.unmount()
    server.use(
      http.get('/v1/settings/providers', () => HttpResponse.json({ error: { code: 'forbidden', message: 'admin only' } }, { status: 403 })),
      http.get('/v1/index/status', () => HttpResponse.json({ error: { code: 'forbidden', message: 'admin only' } }, { status: 403 })),
    )
    renderApp('/settings')
    expect(await screen.findByText('Only administrators can change model providers.')).toBeInTheDocument()
    expect(await screen.findByText('Only administrators can see and manage the index.')).toBeInTheDocument()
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
    const dim = within(emb).getByLabelText(/Dimensions/)
    await user.clear(dim)
    await user.type(dim, '1536')
    expect(within(emb).getByText(/builds a new index in the background/)).toBeInTheDocument()
  })

  it('shows index status and starts a rebuild', async () => {
    const { user } = renderApp('/settings')
    const ix = await screen.findByRole('region', { name: 'Search index' })
    await within(ix).findByText('Total')
    expect(within(ix).getByRole('progressbar')).toHaveAttribute('aria-valuenow', String(testDB.index.indexed))
    expect(within(ix).getByText('gemini/gemini-embedding-2@768', { selector: 'dd' })).toBeInTheDocument()
    expect(within(ix).getByText('Active')).toBeInTheDocument()
    let sent: unknown
    server.events.on('request:start', async ({ request }) => {
      if (request.url.endsWith('/v1/index/rebuild')) sent = await request.clone().json()
    })
    await user.click(within(ix).getByRole('button', { name: 'Rebuild index' }))
    const dialog = await screen.findByRole('dialog', { name: 'Rebuild the search index?' })
    await user.click(within(dialog).getByRole('checkbox', { name: /Recompute every vector/ }))
    await user.click(within(dialog).getByRole('button', { name: 'Rebuild index' }))
    expect(await screen.findByText('Rebuild started')).toBeInTheDocument()
    expect(sent).toEqual({ force: true })
    server.events.removeAllListeners()
  })
})
