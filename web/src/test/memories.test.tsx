import { screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { testDB } from './server'
import { currentLocation, renderApp } from './utils'

const rows = () => screen.getAllByRole('row').slice(1)

describe('memory list', () => {
  it('lists active memories of the current project with badges and source', async () => {
    renderApp('/memories')
    const table = await screen.findByRole('table', { name: 'Memories in quipu' })
    const active = testDB.memories.filter((m) => m.project_id === testDB.projects[0]!.id && m.status === 'active')
    expect(within(table).getAllByRole('row')).toHaveLength(active.length + 1)
    const first = within(table).getByRole('link', { name: /Heavy work/ }).closest('tr')!
    expect(within(first).getByText('Pinned')).toBeInTheDocument()
    expect(within(first).getByText('Human')).toBeInTheDocument()
    expect(within(first).getByText('Fact')).toBeInTheDocument()
    expect(await within(first).findByText('claude-code@laptop')).toBeInTheDocument()
    expect(within(first).getByText('github.com/evilgaoshu/quipu @ main')).toBeInTheDocument()
    expect(within(first).getByText('claude-code')).toBeInTheDocument()
    expect(within(first).getByText('a1b2c3d')).toHaveAttribute('title', 'a1b2c3d4e5f60718293a4b5c6d7e8f9012345678')
    expect(within(first).getByRole('link', { name: 'Session' })).toHaveAttribute('href', `/injections/${testDB.sessions[0]!.id}`)
    expect(within(first).getByText('41')).toBeInTheDocument()
    // Archived and pending memories are not in the default (active) view.
    expect(screen.queryByText(/0\.0\.0\.0:8080/)).toBeNull()
  })

  it('shows non-linked provenance indicators for another user’s session in a team project', async () => {
    const handbook = testDB.projects.find((p) => p.name === 'platform-handbook')!
    const { user } = renderApp('/memories')
    await screen.findByRole('table', { name: 'Memories in quipu' })
    await user.selectOptions(screen.getByLabelText('Project'), handbook.id)
    const table = await screen.findByRole('table', { name: 'Memories in platform-handbook' })
    const row = within(table).getByRole('link', { name: /Every public endpoint/ }).closest('tr')!
    expect(within(row).getByText('claude-code@alice')).toBeInTheDocument()
    expect(within(row).getByText('7c6b5a4')).toHaveAttribute('title', '7c6b5a4938271605f4e3d2c1b0a9f8e7d6c5b4a3')
    expect(within(row).getByText('Session')).toBeInTheDocument()
    expect(within(row).queryByRole('link', { name: 'Session' })).toBeNull()
  })

  it('filters by kind, trust and status through the URL', async () => {
    const { user } = renderApp('/memories')
    await screen.findByRole('table')
    await user.selectOptions(screen.getByLabelText('Kind'), 'decision')
    await waitFor(() => expect(rows()).toHaveLength(2))
    expect(currentLocation).toBe('/memories?kind=decision')
    await user.selectOptions(screen.getByLabelText('Trust'), 'agent')
    await waitFor(() => expect(rows()).toHaveLength(1))
    expect(screen.getByRole('link', { name: /reciprocal rank fusion/ })).toBeInTheDocument()

    await user.selectOptions(screen.getByLabelText('Kind'), '')
    await user.selectOptions(screen.getByLabelText('Trust'), '')
    await user.selectOptions(screen.getByLabelText('Status'), 'archived')
    expect(await screen.findByRole('link', { name: /0\.0\.0\.0:8080/ })).toBeInTheDocument()
  })

  it('shows a friendly empty state for filters with no match', async () => {
    const { user } = renderApp('/memories?kind=note&mode=pinned')
    expect(await screen.findByText('No memories match these filters.')).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Clear filters' }))
    expect(await screen.findByRole('table')).toBeInTheDocument()
  })

  it('searches through /v1/search and shows mode and signals', async () => {
    const { user } = renderApp('/memories')
    await screen.findByRole('table')
    await user.type(screen.getByRole('searchbox', { name: 'Search memories' }), 'remote build')
    await user.click(screen.getByRole('button', { name: 'Search' }))
    expect(await screen.findByText('Hybrid (keyword + vector)')).toBeInTheDocument()
    expect(screen.getByText(/Results for “remote build”/, { selector: 'p' })).toBeInTheDocument()
    expect(screen.getAllByText(/^Keyword #1$/)).toHaveLength(1)
    expect(screen.getAllByText(/^Vector #\d+/).length).toBeGreaterThan(0)
    expect(currentLocation).toBe('/memories?q=remote+build')

    await user.click(screen.getByRole('button', { name: 'Clear search' }))
    expect(await screen.findByRole('table', { name: 'Memories in quipu' })).toBeInTheDocument()
  })

  it('reports keyword-only search when no embedding provider is set', async () => {
    testDB.providers.embedding.provider = 'none'
    renderApp('/memories?q=SQLite')
    expect(await screen.findByText('Keyword only')).toBeInTheDocument()
    expect(screen.getByText(/No embedding provider is configured/)).toBeInTheDocument()
    expect(screen.queryByText(/^Vector #/)).toBeNull()
  })

  it('shows a keyword fallback notice and partial matches', async () => {
    testDB.providers.embedding.provider = 'none'
    testDB.searchNotice = 'embedding timed out'
    renderApp('/memories?q=remote+build')
    expect(await screen.findByText('Note: embedding timed out', { exact: false })).toBeInTheDocument()
    expect(screen.getAllByText('Partial match').length).toBeGreaterThan(0)
  })

  it('lists every status with status=all', async () => {
    renderApp('/memories?status=all')
    expect(await screen.findByRole('link', { name: /0\.0\.0\.0:8080/ })).toBeInTheDocument()
    expect(screen.getByRole('link', { name: /make web/ })).toBeInTheDocument()
  })

  it('shows an empty search result', async () => {
    renderApp('/memories?q=kubernetes')
    expect(await screen.findByText('Nothing found for “kubernetes”.')).toBeInTheDocument()
  })

  it('switches project', async () => {
    const { user } = renderApp('/memories')
    await screen.findByRole('table', { name: 'Memories in quipu' })
    await user.selectOptions(screen.getByLabelText('Project'), testDB.projects[1]!.id)
    expect(await screen.findByRole('table', { name: 'Memories in dotfiles' })).toBeInTheDocument()
    expect(screen.getByRole('link', { name: /ripgrep/ })).toBeInTheDocument()
  })

  it('creates a memory', async () => {
    const { user } = renderApp('/memories/new')
    const content = await screen.findByLabelText('Content')
    await user.click(screen.getByRole('button', { name: 'Create memory' }))
    expect(screen.getByText('Content must not be empty.')).toBeInTheDocument()
    await user.type(content, 'Run go vet before committing.')
    await user.selectOptions(screen.getByLabelText('Kind'), 'procedure')
    await user.click(screen.getByRole('radio', { name: /Pinned/ }))
    await user.click(screen.getByRole('button', { name: 'Create memory' }))
    expect(await screen.findByText('Memory created')).toBeInTheDocument()
    const created = testDB.memories.at(-1)!
    expect(created).toMatchObject({ content: 'Run go vet before committing.', kind: 'procedure', mode: 'pinned', trust: 'human' })
    expect(currentLocation).toBe(`/memories/${created.id}`)
  })
})
