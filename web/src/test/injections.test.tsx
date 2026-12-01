import { screen, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import type { InjectionItem } from '../api/types'
import { translate } from '../i18n'
import { budgetSegments, explainItem } from '../lib/injection'
import { testDB } from './server'
import { renderApp } from './utils'

const item = (over: Partial<InjectionItem>): InjectionItem => ({ id: 'm1', project_id: 'p1', mode: 'auto', tokens: 30, score: 1, reason: '', ...over })
const say = (lines: ReturnType<typeof explainItem>) => lines.map((l) => translate('en', l.key, l.vars) + (l.points ? ` ${l.points}` : ''))

describe('explainItem', () => {
  it('explains pinned memories', () => {
    expect(say(explainItem('session-start', item({ mode: 'pinned', signals: { bound_project: true } })))).toEqual([
      'Pinned: injected at every session start where its scope matches.',
      'Its project is bound to this repository, so it comes first.',
    ])
    expect(say(explainItem('session-start', item({ mode: 'pinned', signals: { bound_project: false } })))[1]).toBe('From a global project (no binding rules).')
  })

  it('turns session-start signals into sentences with their score contribution', () => {
    const lines = explainItem('session-start', item({ signals: { scope_repo: true, bound_project: true, source_repo: true, context_rank: 2, human: true, use_count: 17, score: 2.9 } }))
    expect(say(lines)).toEqual([
      'Its scope names this repository. +1',
      'Matched the session’s repository, branch and directory (search result #2). +0.4',
      'Its project is bound to this repository. +0.5',
      'It was learned in this repository. +0.3',
      'Verified by a person. +0.2',
      'Used 17 times before.',
    ])
    expect(lines[0]!.tone).toBe('strong')
  })

  it('falls back to recency when there is no repository signal', () => {
    expect(say(explainItem('session-start', item({ signals: { score: 0.3 } })))).toEqual(['Recently updated or often used; no repository-specific signal.'])
  })

  it('explains prompt matches by cosine similarity and keywords', () => {
    expect(say(explainItem('prompt', item({ signals: { rank: 1, vector_score: 0.83, fts_rank: 2 } })))).toEqual([
      'Semantically similar to the prompt: cosine similarity 0.83 (83%), above the injection threshold.',
      'Also matches the prompt’s keywords (keyword rank #2).',
      'Search result #1 for this prompt.',
    ])
    expect(say(explainItem('prompt', item({ signals: { rank: 1, fts_rank: 1 } })))[0]).toBe('Contains every keyword of the prompt (keyword rank #1); no vector match.')
  })

  it('splits the budget bar into memories and framing', () => {
    const { segments, usedPct, overhead } = budgetSegments({ budget: 1000, tokens: 250, chars: 0, items: [item({ tokens: 100, mode: 'pinned' }), item({ id: 'm2', tokens: 100 })] })
    expect(segments.map((s) => [s.mode, s.pct])).toEqual([
      ['pinned', 10],
      ['auto', 10],
      ['overhead', 5],
    ])
    expect(usedPct).toBe(25)
    expect(overhead).toBe(50)
  })
})

describe('injection log', () => {
  it('lists sessions with repository, counts and extraction state', async () => {
    renderApp('/injections')
    const table = await screen.findByRole('table', { name: 'Agent sessions' })
    const rows = within(table).getAllByRole('row').slice(1)
    expect(rows).toHaveLength(3)
    const first = rows[0]!
    expect(within(first).getByRole('link', { name: /Session of claude-code@laptop/ })).toBeInTheDocument()
    expect(first).toHaveTextContent('github.com/evilgaoshu/quipu@feat/web-ui')
    expect(first).toHaveTextContent('6 messages waiting')
    expect(within(rows[1]!).getByText('Extracted')).toBeInTheDocument()
    expect(within(rows[2]!).getByText('No messages')).toBeInTheDocument()
  })

  it('filters sessions by agent', async () => {
    const { user } = renderApp('/injections')
    await screen.findByRole('table', { name: 'Agent sessions' })
    await user.selectOptions(screen.getByLabelText('Agent'), 'codex@build-box')
    const table = await screen.findByRole('table', { name: 'Agent sessions' })
    await within(table).findByText('codex')
    expect(within(table).getAllByRole('row')).toHaveLength(2)
  })

  it('shows each injection with budget, memories and why they were selected', async () => {
    const s = testDB.sessions[0]!
    const { user } = renderApp('/injections')
    await user.click(await screen.findByRole('link', { name: /Session of claude-code@laptop/ }))
    expect(await screen.findByRole('heading', { level: 1, name: 'Session of claude-code@laptop' })).toBeInTheDocument()
    const facts = screen.getByRole('region', { name: 'Session' })
    expect(within(facts).getByText('a1b2c3d')).toHaveAttribute('title', 'a1b2c3d4e5f60718293a4b5c6d7e8f9012345678')
    const section = screen.getByRole('region', { name: 'Injections' })
    const entries = within(section).getAllByRole('heading', { level: 3 })
    expect(entries.map((h) => h.textContent)).toEqual([
      expect.stringContaining('Session start4 memories · 214 tokens'),
      expect.stringContaining('Prompt2 memories · 118 tokens'),
      expect.stringContaining('Prompt1 memory · 62 tokens'),
    ])
    expect(within(section).getByText(/214 of 1,500 tokens used \(14%\)/)).toBeInTheDocument()
    expect(within(section).getByText('2 more candidates were left out by the token budget or the auto-inject limit.')).toBeInTheDocument()
    // Memory content is resolved and linked.
    const heavy = await within(section).findByRole('link', { name: /Heavy work \(builds, tests/ })
    expect(heavy).toHaveAttribute('href', `/memories/${testDB.memories[0]!.id}`)
    // Reasons in plain language.
    expect(within(section).getAllByText('Pinned: injected at every session start where its scope matches.')).toHaveLength(2)
    expect(within(section).getByText('Matched the session’s repository, branch and directory (search result #1).')).toBeInTheDocument()
    expect(within(section).getByText('Semantically similar to the prompt: cosine similarity 0.83 (83%), above the injection threshold.')).toBeInTheDocument()
    expect(within(section).getByText('Contains every keyword of the prompt (keyword rank #1); no vector match.')).toBeInTheDocument()
    expect(within(section).getByText('how do I add a new REST endpoint for teams?')).toBeInTheDocument()

    // Extraction run: tokens, duration and where each result went.
    const runs = screen.getByRole('region', { name: 'Extraction runs' })
    expect(within(runs).getByText('15,820 in / 2,210 out tokens')).toBeInTheDocument()
    expect(within(runs).getByText('8.4 s')).toBeInTheDocument()
    for (const outcome of ['Pending review', 'Edit proposed', 'Duplicate', 'Skipped']) expect(within(runs).getByText(outcome)).toBeInTheDocument()
    expect(within(runs).getByText(/possible duplicate of m:/)).toBeInTheDocument()
    expect(within(runs).getByText('Redacted: openai_key')).toBeInTheDocument()
    expect(s.id).toBeTruthy()
  })

  it('warns about pinned memories over budget and shows failed runs', async () => {
    renderApp(`/injections/${testDB.sessions[1]!.id}`)
    expect(await screen.findByText(/1 pinned memory did not fit the budget/)).toBeInTheDocument()
    const runs = screen.getByRole('region', { name: 'Extraction runs' })
    expect(within(runs).getByText('Failed')).toBeInTheDocument()
    expect(within(runs).getByText('llm: context deadline exceeded (retrying)')).toBeInTheDocument()
  })

  it('explains an empty session', async () => {
    renderApp(`/injections/${testDB.sessions[2]!.id}`)
    expect(await screen.findByText(/Nothing was injected in this session/)).toBeInTheDocument()
    expect(screen.getByText('This session has not been extracted yet.')).toBeInTheDocument()
  })

  it('renders the reasons in Chinese', async () => {
    renderApp(`/injections/${testDB.sessions[0]!.id}`, { lang: 'zh' })
    expect(await screen.findByRole('heading', { level: 1, name: 'claude-code@laptop 的会话' })).toBeInTheDocument()
    expect(screen.getAllByText('常驻：每次会话开始、scope 匹配时都会注入。')).toHaveLength(2)
    expect(screen.getByText('与提问语义相近：余弦相似度 0.83（83%），高于注入阈值。')).toBeInTheDocument()
  })

  it('shows a not-found state', async () => {
    renderApp('/injections/nope')
    expect(await screen.findByText('This session does not exist or belongs to someone else’s agent.')).toBeInTheDocument()
  })
})
