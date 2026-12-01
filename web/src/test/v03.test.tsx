import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { afterEach, describe, expect, it } from 'vitest'
import { LineChart, niceTicks } from '../components/charts'
import { I18nProvider } from '../i18n'
import { server, testDB } from './server'
import { currentLocation, renderApp } from './utils'

afterEach(() => server.events.removeAllListeners())

/** Query strings of GET requests to `path`. */
function captureQueries(path: string): URLSearchParams[] {
  const seen: URLSearchParams[] = []
  server.events.on('request:start', ({ request }) => {
    const url = new URL(request.url)
    if (request.method === 'GET' && url.pathname === path) seen.push(url.searchParams)
  })
  return seen
}
function captureJSON(method: string, path: string): unknown[] {
  const bodies: unknown[] = []
  server.events.on('request:start', async ({ request }) => {
    if (request.method === method && new URL(request.url).pathname === path) bodies.push(await request.clone().json())
  })
  return bodies
}

const m = (i: number) => testDB.memories[i]!

describe('charts', () => {
  it('picks round ticks from zero', () => {
    expect(niceTicks(0)).toEqual([0, 1])
    expect(niceTicks(3)).toEqual([0, 1, 2, 3])
    expect(niceTicks(7)).toEqual([0, 2, 4, 6, 8])
    expect(niceTicks(9)).toEqual([0, 5, 10])
    expect(niceTicks(1234)).toEqual([0, 500, 1000, 1500])
  })

  it('reads days from the keyboard and always has a data table', async () => {
    render(
      <I18nProvider initial="en">
        <LineChart
          title="Runs"
          rows={[
            { day: '2026-11-28', a: 1, b: 0 },
            { day: '2026-11-29', a: 4, b: 2 },
            { day: '2026-11-30', a: 2, b: 1 },
          ]}
          series={[
            { key: 'a', label: 'Alpha' },
            { key: 'b', label: 'Beta' },
          ]}
        />
      </I18nProvider>,
    )
    const plot = screen.getByRole('img', { name: /Runs: line chart over 3 days/ })
    fireEvent.focus(plot)
    expect(plot).toHaveAccessibleDescription(/Nov 30, 2026: Alpha 2, Beta 1/)
    fireEvent.keyDown(plot, { key: 'ArrowLeft' })
    expect(plot).toHaveAccessibleDescription(/Nov 29, 2026: Alpha 4, Beta 2/)
    // The table is there for screen readers even before it is shown.
    const table = screen.getByRole('table', { name: 'Runs' })
    expect(within(table).getAllByRole('row')).toHaveLength(4)
    fireEvent.click(screen.getByRole('button', { name: 'Show data table' }))
    expect(screen.getByRole('button', { name: 'Hide data table' })).toHaveAttribute('aria-expanded', 'true')
  })

  it('shows an empty state instead of a flat line', () => {
    render(
      <I18nProvider initial="en">
        <LineChart title="Nothing" rows={[{ day: '2026-11-30', a: 0 }]} series={[{ key: 'a', label: 'A' }]} emptyText="Nothing here." />
      </I18nProvider>,
    )
    expect(screen.getByText('Nothing here.')).toBeInTheDocument()
    expect(screen.queryByRole('img')).toBeNull()
  })
})

describe('statistics page', () => {
  it('is in the navigation and shows memory, injection and usage figures', async () => {
    const { user } = renderApp('/memories')
    const nav = await screen.findByRole('navigation', { name: 'Main navigation' })
    await user.click(within(nav).getByRole('link', { name: 'Statistics' }))
    expect(await screen.findByRole('heading', { level: 1, name: 'Statistics' })).toBeInTheDocument()

    const overview = await screen.findByRole('region', { name: 'Memories' })
    const stale = testDB.memories.filter((x) => x.stale)
    expect(stale.length).toBe(2)
    const staleTile = within(overview).getByText('Stale', { selector: 'dt' }).closest('.tile')!
    expect(within(staleTile as HTMLElement).getByText('2')).toBeInTheDocument()
    expect(within(staleTile as HTMLElement).getByRole('link', { name: 'List stale memories' })).toHaveAttribute('href', '/memories?stale=true')
    expect(within(overview).getByRole('link', { name: 'Open the review queue' })).toHaveAttribute('href', '/reviews')
    expect(within(overview).getByRole('table', { name: 'Kind' })).toBeInTheDocument()
    expect(within(overview).getByRole('table', { name: 'Daily changes' })).toBeInTheDocument()
    const projects = within(overview).getByRole('table', { name: 'Projects' })
    expect(within(projects).getByRole('link', { name: 'Decay settings of quipu' })).toHaveAttribute('href', `/projects/${testDB.projects[0]!.id}`)

    const inj = screen.getByRole('region', { name: 'Injections' })
    expect(within(inj).getByText(/through MCP within 2 hours/)).toBeInTheDocument()
    expect(within(inj).getByRole('table', { name: 'Session start vs prompt' })).toBeInTheDocument()
    const top = within(inj).getByRole('table', { name: 'Most injected memories' })
    expect(within(top).getByRole('link', { name: /Heavy work/ })).toHaveAttribute('href', `/memories/${m(0).id}`)
    expect(within(inj).getByText(/active auto memories have never been injected/)).toBeInTheDocument()

    const usage = screen.getByRole('region', { name: 'Extraction and model usage' })
    expect(within(usage).getByRole('table', { name: 'What happened to proposals' })).toBeInTheDocument()
    // Administrators without a project filter see instance-wide provider calls.
    const prov = within(usage).getByRole('region', { name: 'Provider calls (whole instance)' })
    expect(within(prov).getAllByText('estimated').length).toBeGreaterThan(0)
  })

  it('filters by projects and window through the URL and the API', async () => {
    const seen = captureQueries('/v1/stats/overview')
    const { user } = renderApp('/stats')
    await screen.findByRole('region', { name: 'Memories' })
    await user.click(screen.getByRole('radio', { name: '7 days' }))
    await waitFor(() => expect(seen.at(-1)?.get('days')).toBe('7'))
    expect(currentLocation).toBe('/stats?days=7')

    await user.click(screen.getByText('All projects', { selector: 'span' }))
    await user.click(screen.getByRole('checkbox', { name: 'dotfiles' }))
    const id = testDB.projects[1]!.id
    await waitFor(() => expect(seen.at(-1)?.get('project_id')).toBe(id))
    expect(currentLocation).toBe(`/stats?days=7&project=${id}`)
    // Provider usage is instance-wide: hidden while a project filter is set.
    expect(await screen.findByText(/clear the project filter to see them/)).toBeInTheDocument()
    await user.click(screen.getByRole('checkbox', { name: 'All projects' }))
    await waitFor(() => expect(currentLocation).toBe('/stats?days=7'))
    expect(screen.getByText('All projects', { selector: 'span' })).toBeInTheDocument()
  })

  it('shows an error with a retry', async () => {
    server.use(http.get('/v1/stats/usage', () => HttpResponse.json({ error: { code: 'internal', message: 'boom' } }, { status: 500 })))
    renderApp('/stats')
    expect(await screen.findByText('boom')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Try again' })).toBeInTheDocument()
  })

  it('renders in Chinese', async () => {
    renderApp('/stats', { lang: 'zh' })
    expect(await screen.findByRole('heading', { level: 1, name: '统计' })).toBeInTheDocument()
    expect(await screen.findByText(/通过 MCP 读取、修改或归档了它/)).toBeInTheDocument()
    expect(screen.getByRole('radio', { name: '365 天' })).toBeInTheDocument()
  })
})

describe('memory detail (v0.3)', () => {
  it('shows superseded and stale badges', async () => {
    renderApp(`/memories/${m(9).id}`)
    expect(await screen.findByText('Superseded')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Open the replacement' })).toHaveAttribute('href', `/memories/${m(11).id}`)
    const rel = screen.getByRole('region', { name: 'Relations' })
    expect(await within(rel).findByText('Replaced by')).toBeInTheDocument()
    expect(within(rel).getByText('“listen address changed”', { exact: false })).toBeInTheDocument()
  })

  it('marks stale memories', async () => {
    renderApp(`/memories/${m(14).id}`)
    expect(await screen.findByText(/has not been injected, found or changed for a long time/)).toBeInTheDocument()
  })

  it('adds a relation through search and removes it', async () => {
    const bodies = captureJSON('POST', `/v1/memories/${m(2).id}/relations`)
    const { user } = renderApp(`/memories/${m(2).id}`)
    const rel = await screen.findByRole('region', { name: 'Relations' })
    expect(await within(rel).findByText('No relations.')).toBeInTheDocument()
    await user.selectOptions(within(rel).getByLabelText('Relation'), 'contradicts')
    await user.type(within(rel).getByLabelText('Find a memory'), 'loopback')
    await user.click(within(rel).getByRole('button', { name: 'Find' }))
    await user.click(await within(rel).findByRole('radio', { name: /127\.0\.0\.1:7737/ }))
    await user.type(within(rel).getByLabelText(/Note/), 'check this')
    await user.click(within(rel).getByRole('button', { name: 'Mark as contradicting' }))
    expect(await within(rel).findByText('Contradicts')).toBeInTheDocument()
    expect(bodies[0]).toEqual({ to_id: m(11).id, type: 'contradicts', note: 'check this' })
    expect(testDB.relations.some((r) => r.from_id === m(2).id && r.to_id === m(11).id && r.type === 'contradicts')).toBe(true)

    await user.click(within(rel).getByRole('button', { name: /Remove relation "Contradicts"/ }))
    expect(await within(rel).findByText('No relations.')).toBeInTheDocument()
    expect(testDB.relations.some((r) => r.from_id === m(2).id && r.type === 'contradicts')).toBe(false)
  })

  it('finds the target by id', async () => {
    const { user } = renderApp(`/memories/${m(2).id}`)
    const rel = await screen.findByRole('region', { name: 'Relations' })
    await user.type(within(rel).getByLabelText('Find a memory'), m(5).id)
    await user.click(within(rel).getByRole('button', { name: 'Find' }))
    expect(await within(rel).findByRole('radio', { name: /reciprocal rank fusion/ })).toBeChecked()
  })

  it('lists the injection history with hits', async () => {
    renderApp(`/memories/${m(1).id}`)
    const hist = await screen.findByRole('region', { name: 'Injection history' })
    expect(within(hist).getByText(/your own agents/)).toBeInTheDocument()
    expect(await within(hist).findByText('Used (MCP)')).toBeInTheDocument()
    expect(within(hist).getByRole('link', { name: 'Session of claude-code@laptop' })).toHaveAttribute('href', `/injections/${testDB.sessions[0]!.id}`)
  })
})

describe('reviews (v0.3)', () => {
  it('shows proposed relations and approves without superseding', async () => {
    const bodies = captureJSON('POST', `/v1/reviews/${testDB.reviews[1]!.id}/approve`)
    const { user } = renderApp('/reviews')
    const cards = await screen.findAllByRole('article')
    const card = cards.find((c) => within(c).queryByText(/make web/))!
    expect(within(card).getByText('Approving replaces:')).toBeInTheDocument()
    expect(await within(card).findByRole('link', { name: /copy web\/dist into internal\/webui\/dist by hand/ })).toBeInTheDocument()
    await user.click(within(card).getByRole('checkbox', { name: 'Do not replace; only link them as related' }))
    expect(within(card).queryByText('Approving replaces:')).toBeNull()
    await user.click(within(card).getByRole('button', { name: 'Approve' }))
    await waitFor(() => expect(bodies[0]).toEqual({ supersede: false }))
    await waitFor(() => expect(testDB.relations.filter((r) => r.from_id === m(8).id).map((r) => r.type)).toEqual(['related', 'related']))
    // The handled item shows the recorded decision (#34).
    await waitFor(() => expect(testDB.reviews[1]!.supersede).toBe(false))
    await user.selectOptions(screen.getByLabelText('Status'), 'approved')
    const handled = await waitFor(() => screen.getAllByRole('article').find((c) => within(c).queryByText(/make web/))!)
    expect(within(handled).getByText('Approved without replacing: the older memories stay in use.')).toBeInTheDocument()
    expect(within(handled).getByText('Linked as related:')).toBeInTheDocument()
    expect(within(handled).queryByText('Replaced:')).toBeNull()
    expect(within(handled).queryByText('Proposed to replace:')).toBeNull()
  })

  it('records the supersedes relation by default', async () => {
    const { user } = renderApp('/reviews')
    const cards = await screen.findAllByRole('article')
    const card = cards.find((c) => within(c).queryByText(/make web/))!
    await user.click(within(card).getByRole('button', { name: 'Approve' }))
    await waitFor(() => expect(testDB.relations.some((r) => r.from_id === m(8).id && r.to_id === m(14).id && r.type === 'supersedes')).toBe(true))
    await user.selectOptions(screen.getByLabelText('Status'), 'approved')
    const handled = await waitFor(() => screen.getAllByRole('article').find((c) => within(c).queryByText(/make web/))!)
    expect(within(handled).getByText('Replaced:')).toBeInTheDocument()
    expect(within(handled).queryByText('Approved without replacing: the older memories stay in use.')).toBeNull()
  })

  it('falls back to the proposal for approvals without a recorded decision', async () => {
    const r = testDB.reviews[1]!
    Object.assign(r, { status: 'approved', decided_by: testDB.user.id, decided_at: new Date().toISOString() })
    delete r.supersede
    const { user } = renderApp('/reviews')
    await user.selectOptions(await screen.findByLabelText('Status'), 'approved')
    const handled = await waitFor(() => screen.getAllByRole('article').find((c) => within(c).queryByText(/make web/))!)
    expect(within(handled).getByText('Proposed to replace:')).toBeInTheDocument()
    expect(within(handled).getByText('Proposed as related:')).toBeInTheDocument()
  })
})

describe('project decay settings', () => {
  it('edits decay and decay_days', async () => {
    const p = testDB.projects[0]!
    const { user } = renderApp(`/projects/${p.id}`)
    const section = await screen.findByRole('region', { name: 'Injection and extraction' })
    await user.click(await within(section).findByRole('radio', { name: /^Demote/ }))
    expect(within(section).getByText(/Memories confirmed by people are only marked, never demoted/)).toBeInTheDocument()
    const days = within(section).getByLabelText('Stale after (days)')
    await user.clear(days)
    await user.type(days, '4000')
    expect(within(section).getByText('Enter a whole number from 1 to 3650.')).toBeInTheDocument()
    await user.clear(days)
    await user.type(days, '60')
    await user.click(within(section).getByRole('button', { name: 'Save' }))
    expect(await screen.findByText('Settings saved')).toBeInTheDocument()
    expect(testDB.settings[p.id]).toMatchObject({ decay: 'demote', decay_days: 60 })
    await user.click(within(section).getByRole('radio', { name: /Memories never become stale/ }))
    expect(within(section).queryByLabelText('Stale after (days)')).toBeNull()
  })
})

describe('memory list (v0.3)', () => {
  it('filters stale memories and badges them', async () => {
    const { user } = renderApp('/memories')
    const table = await screen.findByRole('table', { name: 'Memories in quipu' })
    expect(within(table).getAllByText('Stale')).toHaveLength(2)
    await user.selectOptions(screen.getByLabelText('Stale'), 'true')
    expect(currentLocation).toBe('/memories?stale=true')
    await waitFor(() => expect(screen.getAllByRole('row').slice(1)).toHaveLength(2))
    expect(screen.getByRole('link', { name: /release checklist/ })).toBeInTheDocument()
  })

  it('hides stale memories with ?stale=false', async () => {
    renderApp('/memories?stale=false')
    const table = await screen.findByRole('table', { name: 'Memories in quipu' })
    expect(within(table).queryByText('Stale')).toBeNull()
  })
})

describe('injection log (v0.3)', () => {
  it('explains dropped candidates, the prompt threshold and hits, from the log itself', async () => {
    const memoryGets = captureQueries(`/v1/memories/${m(0).id}`)
    const batchGets = captureQueries('/v1/memories')
    const { user } = renderApp(`/injections/${testDB.sessions[0]!.id}`)
    const section = await screen.findByRole('region', { name: 'Injections' })
    // Summaries come from injection.memories, not one request per memory.
    expect(await within(section).findByRole('link', { name: /Heavy work \(builds, tests/ })).toBeInTheDocument()
    expect(memoryGets).toHaveLength(0)
    await user.click(within(section).getByText('2 more candidates were left out by the token budget or the auto-inject limit.'))
    expect(within(section).getByText("Over the project's limit on auto memories per injection.")).toBeInTheDocument()
    expect(within(section).getByText('Did not fit the remaining token budget (1,240 tokens).')).toBeInTheDocument()
    expect(await within(section).findByRole('link', { name: /by hand/ })).toBeInTheDocument()
    // Dropped candidates are summarised in injection.memories too (#34):
    // no batch request asks for them.
    const dropped = (testDB.injections[0]!.details.dropped ?? []).map((d) => d.id)
    expect(dropped).toHaveLength(2)
    for (const q of batchGets) expect((q.get('ids') ?? '').split(',').filter((id) => dropped.includes(id))).toEqual([])
    expect(within(section).getAllByText(/at least 0\.55 \(55%\)/)).toHaveLength(2)
    expect(within(section).getByText('Used (MCP)')).toBeInTheDocument()
    expect(within(section).getByText('Used (transcript)')).toBeInTheDocument()
  })

  it('flags sessions whose last extraction failed', async () => {
    renderApp('/injections')
    const table = await screen.findByRole('table', { name: 'Agent sessions' })
    const row = within(table).getByRole('link', { name: /Session of codex@build-box/ }).closest('tr')!
    expect(within(row).getByText('Last extraction failed')).toBeInTheDocument()
    expect(within(row).getByText('llm: context deadline exceeded (retrying)')).toBeInTheDocument()
  })
})
