import { screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { testDB } from './server'
import { renderApp } from './utils'

describe('review queue', () => {
  it('shows the current → proposed diff and approves an edited proposal with a note', async () => {
    const { user } = renderApp('/reviews')
    const cards = await screen.findAllByRole('article')
    expect(cards).toHaveLength(4)
    const card = cards.find((c) => within(c).queryByText(/benchmarks also go/))!
    expect(card.querySelector('ins')).toHaveTextContent('benchmarks')

    await user.click(within(card).getByRole('checkbox', { name: 'Edit before approving' }))
    const editor = within(card).getByLabelText('Content to approve')
    await user.clear(editor)
    await user.type(editor, 'Builds, tests and benchmarks run remotely.')
    await user.type(within(card).getByLabelText(/Note/), 'tightened')
    await user.click(within(card).getByRole('button', { name: 'Approve edited' }))

    expect(await screen.findByText('Approved', { ignore: 'option, script, style' })).toBeInTheDocument()
    await waitFor(() => expect(screen.getAllByRole('article')).toHaveLength(3))
    expect(testDB.memories[0]!.content).toBe('Builds, tests and benchmarks run remotely.')
    expect(testDB.versions.filter((v) => v.memory_id === testDB.memories[0]!.id).at(-1)).toMatchObject({ reason: 'tightened' })
    expect(testDB.reviews[0]).toMatchObject({ status: 'approved', decision_note: 'tightened' })
  })

  it('approves a new memory as proposed', async () => {
    const { user } = renderApp('/reviews')
    const cards = await screen.findAllByRole('article')
    const card = cards.find((c) => within(c).queryByText(/make web/))!
    expect(within(card).getByRole('heading')).toHaveTextContent('New memory')
    expect(within(card).getByText('Procedure')).toBeInTheDocument()
    await user.click(within(card).getByRole('button', { name: 'Approve' }))
    await waitFor(() => expect(testDB.memories[8]).toMatchObject({ status: 'active', trust: 'human' }))
  })

  it('rejecting a new memory soft-deletes it', async () => {
    const { user } = renderApp('/reviews')
    const cards = await screen.findAllByRole('article')
    const card = cards.find((c) => within(c).queryByText(/make web/))!
    await user.click(within(card).getByRole('button', { name: 'Reject' }))
    await waitFor(() => expect(testDB.memories[8]!.status).toBe('deleted'))
  })

  it('warns when the memory changed after the proposal', async () => {
    testDB.memories[0]!.version += 1
    renderApp('/reviews')
    const cards = await screen.findAllByRole('article')
    const card = cards.find((c) => within(c).queryByText(/benchmarks also go/))!
    expect(within(card).getByText(/The memory changed after this was proposed/)).toBeInTheDocument()
  })

  it('rejects a proposal', async () => {
    const { user } = renderApp('/reviews')
    const cards = await screen.findAllByRole('article')
    const card = cards.find((c) => within(c).queryByText(/Superseded/))!
    expect(within(card).getByText('Approving archives this memory.')).toBeInTheDocument()
    await user.click(within(card).getByRole('button', { name: 'Reject' }))
    expect(await screen.findByText('Rejected', { ignore: 'option, script, style' })).toBeInTheDocument()
    expect(testDB.reviews.find((r) => r.reason.includes('Superseded'))!.status).toBe('rejected')
    expect(testDB.memories[3]!.status).toBe('active')
  })

  it('shows mode changes in a proposal', async () => {
    renderApp('/reviews')
    const cards = await screen.findAllByRole('article')
    const card = cards.find((c) => within(c).queryByText(/no need to pin/))!
    expect(within(card).getByText('Pinned')).toBeInTheDocument()
    expect(within(card).getByText('Auto')).toBeInTheDocument()
  })

  it('shows an empty state', async () => {
    testDB.reviews = []
    renderApp('/reviews')
    expect(await screen.findByText('Nothing to review')).toBeInTheDocument()
  })
})
