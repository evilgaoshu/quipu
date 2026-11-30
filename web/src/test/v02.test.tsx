import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { afterEach, describe, expect, it } from 'vitest'
import { server, testDB } from './server'
import { currentLocation, renderApp } from './utils'

const handbook = () => testDB.projects.find((p) => p.name === 'platform-handbook')!

afterEach(() => server.events.removeAllListeners())

function captureJSON(method: string, path: string): unknown[] {
  const bodies: unknown[] = []
  server.events.on('request:start', async ({ request }) => {
    if (request.method === method && new URL(request.url).pathname === path) bodies.push(await request.clone().json())
  })
  return bodies
}

describe('promotion', () => {
  it('copies a personal memory into a team project and archives the source', async () => {
    const m = testDB.memories[1]!
    const { user } = renderApp(`/memories/${m.id}`)
    await user.click(await screen.findByRole('button', { name: 'Promote to a team' }))
    const dialog = await screen.findByRole('dialog', { name: 'Promote to a team project' })
    expect(within(dialog).getByLabelText('Team project')).toHaveValue(handbook().id)
    await user.click(within(dialog).getByRole('checkbox', { name: 'Archive this memory after copying' }))
    await user.type(within(dialog).getByLabelText(/Reason/), 'useful for everyone')
    await user.click(within(dialog).getByRole('button', { name: 'Promote' }))
    expect(await screen.findByText('Promoted to platform-handbook')).toBeInTheDocument()
    const copy = testDB.memories.at(-1)!
    await waitFor(() => expect(currentLocation).toBe(`/memories/${copy.id}`))
    expect(copy).toMatchObject({ project_id: handbook().id, trust: 'human', content: m.content, promoted_from: { memory_id: m.id } })
    expect(testDB.memories[1]!.status).toBe('archived')
    // The copy links back to its source.
    const back = await screen.findByRole('link', { name: 'memory in quipu' })
    expect(back).toHaveAttribute('href', `/memories/${m.id}`)
    expect(within(screen.getByRole('region', { name: 'Details' })).getByText('Promoted from')).toBeInTheDocument()
  })

  it('shows where a memory was promoted to', async () => {
    renderApp(`/memories/${testDB.memories[3]!.id}`)
    const details = await screen.findByRole('region', { name: 'Details' })
    expect(within(details).getByText('Promoted to')).toBeInTheDocument()
    expect(within(details).getByRole('link', { name: 'memory in platform-handbook' })).toBeInTheDocument()
  })

  it('reports a duplicate in the team project', async () => {
    const { user } = renderApp(`/memories/${testDB.memories[3]!.id}`)
    await user.click(await screen.findByRole('button', { name: 'Promote to a team' }))
    const dialog = await screen.findByRole('dialog')
    await user.click(within(dialog).getByRole('button', { name: 'Promote' }))
    expect(await within(dialog).findByRole('alert')).toHaveTextContent('already has a memory with this content')
  })
})

describe('v0.1 workarounds replaced', () => {
  it('unarchives with POST /unarchive', async () => {
    const archived = testDB.memories[9]!
    const paths: string[] = []
    server.events.on('request:start', ({ request }) => {
      if (request.method === 'POST') paths.push(new URL(request.url).pathname)
    })
    const { user } = renderApp(`/memories/${archived.id}`)
    await user.click(await screen.findByRole('button', { name: 'Unarchive' }))
    expect(await screen.findByText('Memory restored')).toBeInTheDocument()
    expect(paths).toContain(`/v1/memories/${archived.id}/unarchive`)
    expect(paths.some((p) => p.endsWith('/restore'))).toBe(false)
  })

  it('shows actor names in the version history', async () => {
    renderApp(`/memories/${testDB.memories[2]!.id}`)
    const history = await screen.findByRole('region', { name: 'Version history' })
    expect((await within(history).findAllByText('codex@build-box')).length).toBeGreaterThan(0)
  })

  it('shows other people by name', async () => {
    const m = testDB.memories.find((x) => x.project_id === handbook().id && x.created_by.type === 'user' && x.created_by.id !== testDB.user.id)!
    renderApp(`/memories/${m.id}`)
    const history = await screen.findByRole('region', { name: 'Version history' })
    expect(await within(history).findByText('alice')).toBeInTheDocument()
    const details = screen.getByRole('region', { name: 'Details' })
    expect(within(details).getByText('alice')).toBeInTheDocument()
  })

  it('sends mode, trust and status filters to /v1/search', async () => {
    const bodies = captureJSON('POST', '/v1/search')
    const { user } = renderApp('/memories?mode=auto&trust=agent&status=all')
    await user.type(await screen.findByRole('searchbox', { name: 'Search memories' }), 'hybrid search')
    await user.click(screen.getByRole('button', { name: 'Search' }))
    await screen.findAllByText(/Results for/)
    expect(bodies[0]).toMatchObject({ query: 'hybrid search', modes: ['auto'], trusts: ['agent'], statuses: ['active', 'pending', 'archived', 'deleted'] })
  })

  it('takes the nav badge from /v1/reviews/count', async () => {
    server.use(http.get('/v1/reviews/count', () => HttpResponse.json({ pending: 12, by_project: {} })))
    renderApp('/memories')
    expect(await screen.findByLabelText('12 pending')).toHaveTextContent('12')
  })

  it('shows review decisions with the reviewer name', async () => {
    const r = testDB.reviews[0]!
    Object.assign(r, { status: 'approved', decided_by: testDB.user.id, decided_at: new Date().toISOString(), decision_note: 'ok' })
    const { user } = renderApp('/reviews')
    await screen.findAllByRole('article')
    await user.selectOptions(screen.getByLabelText('Status'), 'approved')
    const card = await screen.findByRole('article')
    expect(within(card).getByText('by You')).toBeInTheDocument()
    expect(within(card).getByText('“ok”')).toBeInTheDocument()
    expect(within(card).queryByRole('button', { name: 'Approve' })).toBeNull()
  })

  it('disables rebuild without can_rebuild and tracks reindex_job_id', async () => {
    testDB.user.is_admin = false
    const { user, unmount } = renderApp('/settings')
    const ix = await screen.findByRole('region', { name: 'Search index' })
    expect(await within(ix).findByText('Only administrators can rebuild the index.')).toBeInTheDocument()
    expect(within(ix).getByRole('button', { name: 'Rebuild index' })).toBeDisabled()
    unmount()
    testDB.user.is_admin = true
    renderApp('/settings')
    const emb = await screen.findByRole('region', { name: 'Embedding' })
    await user.clear(within(emb).getByLabelText(/Dimensions/))
    await user.type(within(emb).getByLabelText(/Dimensions/), '1536')
    await user.click(within(emb).getByRole('button', { name: 'Save Embedding' }))
    expect(await within(emb).findByText(/Re-indexing with the new model \(job #\d+\)|Re-index job #\d+ finished/)).toBeInTheDocument()
  })

  it('highlights the field named by error.field', async () => {
    const { user } = renderApp('/projects?new=1')
    const dialog = await screen.findByRole('dialog', { name: 'New project' })
    await user.type(within(dialog).getByLabelText('Name'), 'Quipu')
    await user.click(within(dialog).getByRole('button', { name: 'Create' }))
    const name = within(dialog).getByLabelText('Name')
    await waitFor(() => expect(name).toHaveAttribute('aria-invalid', 'true'))
    expect(name).toHaveAccessibleDescription('project "Quipu" already exists')
  })

  it('offers a team option to team owners and admins when creating a project', async () => {
    const { user } = renderApp('/projects?new=1')
    const dialog = await screen.findByRole('dialog', { name: 'New project' })
    await user.click(await within(dialog).findByRole('radio', { name: /Team/ }))
    expect(within(dialog).getByLabelText('Team')).toHaveDisplayValue('platform')
  })
})

describe('users (admin)', () => {
  it('creates, disables, enables, promotes and resets passwords', async () => {
    const { user } = renderApp('/users')
    const table = await screen.findByRole('table', { name: 'Users' })
    expect(within(table).getByText('Carol')).toBeInTheDocument()
    // Admins cannot disable or demote themselves.
    expect(within(table).getByRole('button', { name: 'Disable admin' })).toBeDisabled()

    await user.click(screen.getByRole('button', { name: 'New user' }))
    const dialog = await screen.findByRole('dialog', { name: 'New user' })
    await user.type(within(dialog).getByLabelText('Username'), 'erin')
    await user.type(within(dialog).getByLabelText(/Password/), 'erin-password')
    await user.click(within(dialog).getByRole('button', { name: 'Create' }))
    expect(await screen.findByText('User erin created')).toBeInTheDocument()

    await user.click(await within(table).findByRole('button', { name: 'Disable erin' }))
    let confirm = await screen.findByRole('dialog', { name: 'Disable erin?' })
    await user.click(within(confirm).getByRole('button', { name: 'Disable' }))
    expect(await screen.findByText('erin disabled')).toBeInTheDocument()
    await user.click(await within(table).findByRole('button', { name: 'Enable erin' }))
    expect(await screen.findByText('erin enabled')).toBeInTheDocument()

    await user.click(within(table).getByRole('button', { name: 'Make erin an administrator' }))
    confirm = await screen.findByRole('dialog', { name: 'Make erin an administrator?' })
    await user.click(within(confirm).getByRole('button', { name: 'Make admin' }))
    await waitFor(() => expect(testDB.users.find((u) => u.username === 'erin')!.is_admin).toBe(true))

    await user.click(within(table).getByRole('button', { name: 'Reset the password of erin' }))
    confirm = await screen.findByRole('dialog', { name: 'Set a new password for erin?' })
    const submit = within(confirm).getByRole('button', { name: 'Reset password' })
    expect(submit).toBeDisabled()
    await user.type(within(confirm).getByLabelText('New password'), 'another-password')
    await user.click(submit)
    expect(await screen.findByText('Password of erin changed')).toBeInTheDocument()
    expect(testDB.passwords[testDB.users.find((u) => u.username === 'erin')!.id]).toBe('another-password')
  })

  it('is admin-only', async () => {
    testDB.user.is_admin = false
    renderApp('/users')
    expect(await screen.findByText('Only administrators can manage users.')).toBeInTheDocument()
    const nav = screen.getByRole('navigation', { name: 'Main navigation' })
    expect(within(nav).queryByRole('link', { name: 'Users' })).toBeNull()
  })
})

describe('audit log', () => {
  it('shows actor names and meta as a diff, and filters through the API', async () => {
    const urls: string[] = []
    server.events.on('request:start', ({ request }) => {
      if (new URL(request.url).pathname === '/v1/audit') urls.push(request.url)
    })
    const { user } = renderApp('/audit')
    const table = await screen.findByRole('table', { name: 'Audit log' })
    const archive = within(table).getByText('memory.archive').closest('tr')!
    expect(within(archive).getByText('You')).toBeInTheDocument()
    expect(archive.querySelector('del')).toHaveTextContent('active')
    expect(archive.querySelector('ins')).toHaveTextContent('archived')
    // Settings diffs are flattened: settings.extraction on → review.
    const settings = within(table).getByText('project.settings').closest('tr')!
    expect(within(settings).getByText('settings.extraction')).toBeInTheDocument()
    expect(within(table).getAllByText('codex@build-box').length).toBeGreaterThan(0)

    await user.type(screen.getByLabelText('Action'), 'team.')
    await user.click(screen.getByRole('button', { name: 'Apply' }))
    await waitFor(() => expect(within(screen.getByRole('table', { name: 'Audit log' })).queryByText('memory.archive')).toBeNull())
    expect(within(screen.getByRole('table', { name: 'Audit log' })).getAllByText(/^team\./).length).toBe(3)

    await user.selectOptions(screen.getByLabelText('Actor'), 'codex@build-box')
    expect(await screen.findByText('No entries match these filters.')).toBeInTheDocument()
    const q = new URL(urls.at(-1)!).searchParams
    expect(q.get('action')).toBe('team.')
    expect(q.get('actor_type')).toBe('agent')

    await user.click(screen.getByRole('button', { name: 'Clear filters' }))
    await screen.findByRole('table', { name: 'Audit log' })
    fireEvent.change(screen.getByLabelText('To'), { target: { value: '2000-01-01' } })
    expect(await screen.findByText('No entries match these filters.')).toBeInTheDocument()
    // "To" is inclusive in the UI: the API gets the next day (until is exclusive).
    expect(new URL(urls.at(-1)!).searchParams.get('until')).toBe('2000-01-02')
  })
})
