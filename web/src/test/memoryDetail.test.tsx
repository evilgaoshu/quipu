import { screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { testDB } from './server'
import { currentLocation, renderApp } from './utils'

describe('memory detail', () => {
  it('edits content, kind and mode and records a new version', async () => {
    const m = testDB.memories[2]!
    const { user } = renderApp(`/memories/${m.id}`)
    const content = await screen.findByLabelText('Content')
    expect(screen.getByRole('button', { name: 'Save changes' })).toBeDisabled()
    await user.clear(content)
    await user.type(content, 'Commit messages follow Conventional Commits.')
    await user.selectOptions(screen.getByLabelText('Kind'), 'procedure')
    await user.click(screen.getByRole('radio', { name: /Manual/ }))
    await user.type(screen.getByLabelText(/^Reason/), 'shorter')
    await user.click(screen.getByRole('button', { name: 'Save changes' }))
    expect(await screen.findByText('Saved as v3')).toBeInTheDocument()
    expect(testDB.memories[2]).toMatchObject({ version: 3, kind: 'procedure', mode: 'manual', trust: 'human' })
    expect(testDB.versions.find((v) => v.memory_id === m.id && v.version === 3)?.reason).toBe('shorter')
  })

  it('surfaces an optimistic-concurrency conflict and can overwrite', async () => {
    const m = testDB.memories[2]!
    const { user } = renderApp(`/memories/${m.id}`)
    const content = await screen.findByLabelText('Content')
    // Someone else edits the memory meanwhile.
    m.content = 'Edited elsewhere.'
    m.version = 3
    await user.clear(content)
    await user.type(content, 'My version.')
    await user.click(screen.getByRole('button', { name: 'Save changes' }))

    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('This memory changed while you were editing')
    expect(alert).toHaveTextContent('It is now at v3')
    expect(content).toHaveValue('My version.')

    await user.click(within(alert).getByRole('button', { name: 'Compare with latest' }))
    expect(alert.querySelector('del')).toHaveTextContent('Edited elsewhere')
    expect(alert.querySelector('ins')).toHaveTextContent('My version')

    await user.click(within(alert).getByRole('button', { name: 'Save mine over v3' }))
    expect(await screen.findByText('Saved as v4')).toBeInTheDocument()
    expect(testDB.memories[2]).toMatchObject({ content: 'My version.', version: 4 })
    expect(screen.queryByText('This memory changed while you were editing')).toBeNull()
  })

  it('discards edits after a conflict', async () => {
    const m = testDB.memories[2]!
    const { user } = renderApp(`/memories/${m.id}`)
    const content = await screen.findByLabelText('Content')
    m.content = 'Edited elsewhere.'
    m.version = 3
    await user.type(content, ' mine')
    await user.click(screen.getByRole('button', { name: 'Save changes' }))
    await user.click(await screen.findByRole('button', { name: 'Discard my edits' }))
    expect(content).toHaveValue('Edited elsewhere.')
  })

  it('shows history, diffs any two versions and restores one', async () => {
    const m = testDB.memories[0]!
    const { user } = renderApp(`/memories/${m.id}`)
    const history = await screen.findByRole('region', { name: 'Version history' })
    await within(history).findByText('v3')
    expect(within(history).getAllByRole('listitem')).toHaveLength(3)
    // Default comparison is v2 -> v3.
    expect(within(history).getByText('v2 → v3')).toBeInTheDocument()
    expect(history.querySelector('ins')).toHaveTextContent('docker build')

    await user.click(within(history).getByRole('radio', { name: 'Compare from v1' }))
    expect(within(history).getByText('v1 → v3')).toBeInTheDocument()

    await user.click(within(history).getByRole('button', { name: 'Restore v1' }))
    const dialog = await screen.findByRole('dialog', { name: 'Restore v1?' })
    await user.click(within(dialog).getByRole('button', { name: 'Restore' }))
    expect(await screen.findByText('Restored v1')).toBeInTheDocument()
    expect(testDB.memories[0]).toMatchObject({ version: 4, content: 'Builds and tests run on the remote build machine, not locally.' })
    await waitFor(() => expect(screen.getByLabelText('Content')).toHaveValue('Builds and tests run on the remote build machine, not locally.'))
  })

  it('archives with a reason and unarchives', async () => {
    const m = testDB.memories[1]!
    const { user } = renderApp(`/memories/${m.id}`)
    await user.click(await screen.findByRole('button', { name: 'Archive' }))
    const dialog = await screen.findByRole('dialog', { name: 'Archive this memory?' })
    await user.type(within(dialog).getByLabelText(/Reason/), 'obsolete')
    await user.click(within(dialog).getByRole('button', { name: 'Archive' }))
    expect(await screen.findByRole('button', { name: 'Unarchive' })).toBeInTheDocument()
    expect(testDB.memories[1]!.status).toBe('archived')
    expect(testDB.versions.find((v) => v.memory_id === m.id && v.op === 'archive')?.reason).toBe('obsolete')
    await user.click(screen.getByRole('button', { name: 'Unarchive' }))
    expect(await screen.findByRole('button', { name: 'Archive' })).toBeInTheDocument()
    expect(testDB.memories[1]!.status).toBe('active')
  })

  it('soft-deletes and restores', async () => {
    const m = testDB.memories[1]!
    const { user } = renderApp(`/memories/${m.id}`)
    await user.click(await screen.findByRole('button', { name: 'Delete (recoverable)' }))
    const dialog = await screen.findByRole('dialog', { name: 'Delete this memory?' })
    await user.click(within(dialog).getByRole('button', { name: 'Delete (recoverable)' }))
    expect(await screen.findByRole('button', { name: 'Restore' })).toBeInTheDocument()
    expect(testDB.memories[1]!.status).toBe('deleted')
    await user.click(screen.getByRole('button', { name: 'Restore' }))
    expect(await screen.findByText('Memory restored')).toBeInTheDocument()
    expect(testDB.memories[1]!.status).toBe('active')
  })

  it('shows that a pending memory waits for review', async () => {
    renderApp(`/memories/${testDB.memories[8]!.id}`)
    expect(await screen.findByText('This memory is waiting for review.')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Open the review queue' })).toHaveAttribute('href', '/reviews')
    expect(screen.queryByRole('button', { name: /Mark as verified/ })).toBeNull()
  })

  it('marks an agent memory as verified', async () => {
    const m = testDB.memories[2]!
    const { user } = renderApp(`/memories/${m.id}`)
    await user.click(await screen.findByRole('button', { name: /Mark as verified/ }))
    expect(await screen.findByText('Marked as verified')).toBeInTheDocument()
    expect(testDB.memories[2]!.trust).toBe('human')
    expect(screen.queryByRole('button', { name: /Mark as verified/ })).toBeNull()
  })

  it('requires an explicit acknowledgement before hard delete', async () => {
    const m = testDB.memories[4]!
    const { user } = renderApp(`/memories/${m.id}`)
    await user.click(await screen.findByRole('button', { name: 'Delete permanently' }))
    const dialog = await screen.findByRole('dialog', { name: 'Delete this memory permanently?' })
    const confirm = within(dialog).getByRole('button', { name: 'Delete forever' })
    expect(confirm).toBeDisabled()
    await user.click(within(dialog).getByRole('checkbox', { name: 'I understand this cannot be undone' }))
    expect(confirm).toBeEnabled()
    await user.click(confirm)
    await waitFor(() => expect(currentLocation).toBe('/memories'))
    expect(testDB.memories.some((x) => x.id === m.id)).toBe(false)
  })

  it('can cancel the delete dialog with Escape', async () => {
    const m = testDB.memories[4]!
    const { user } = renderApp(`/memories/${m.id}`)
    await user.click(await screen.findByRole('button', { name: 'Delete permanently' }))
    await screen.findByRole('dialog')
    await user.keyboard('{Escape}')
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(testDB.memories.some((x) => x.id === m.id)).toBe(true)
  })

  it('shows a not-found state', async () => {
    renderApp('/memories/01NOPE')
    expect(await screen.findByText('This memory does not exist or was deleted.')).toBeInTheDocument()
  })

  it('displays full provenance with session link, commit and redacted excerpt', async () => {
    const m = testDB.memories[0]!
    const { user } = renderApp(`/memories/${m.id}`)
    const src = await screen.findByRole('region', { name: 'Source' })
    expect(await within(src).findByRole('link', { name: 'claude-code@laptop' })).toHaveAttribute('href', `/agents/${testDB.agents[0]!.id}`)
    expect(within(src).getByText('claude-code')).toBeInTheDocument()
    expect(within(src).getByText('github.com/evilgaoshu/quipu')).toBeInTheDocument()
    expect(within(src).getByText('main')).toBeInTheDocument()
    expect(within(src).getByText('a1b2c3d')).toHaveAttribute('title', 'a1b2c3d4e5f60718293a4b5c6d7e8f9012345678')
    expect(within(src).getByText(/\[REDACTED:openai_key\]/)).toBeInTheDocument()
    expect(within(src).getByText('Sensitive values were redacted.')).toBeInTheDocument()
    const sessionLink = within(src).getByRole('link', { name: 'Open session' })
    expect(sessionLink).toHaveAttribute('href', `/injections/${testDB.sessions[0]!.id}`)
    await user.click(sessionLink)
    expect(await screen.findByRole('heading', { level: 1, name: 'Session of claude-code@laptop' })).toBeInTheDocument()
  })

  it('explains when a verbatim excerpt expired under session retention', async () => {
    const m = testDB.memories[1]!
    renderApp(`/memories/${m.id}`)
    const src = await screen.findByRole('region', { name: 'Source' })
    expect(within(src).getByRole('link', { name: 'Open session' })).toHaveAttribute('href', `/injections/${testDB.sessions[1]!.id}`)
    expect(within(src).getByText('9f8e7d6')).toHaveAttribute('title', '9f8e7d6c5b4a39281706f5e4d3c2b1a098765432')
    expect(within(src).getByText('Original excerpt expired under the session retention policy.')).toBeInTheDocument()
    expect(src.querySelector('blockquote')).toBeNull()
  })

  it('hides session link and excerpt when the caller lacks session permission', async () => {
    const m = testDB.memories.find((x) => x.source.excerpt_status === 'restricted')!
    renderApp(`/memories/${m.id}`)
    const src = await screen.findByRole('region', { name: 'Source' })
    expect(within(src).getByText('claude-code@alice')).toBeInTheDocument()
    // Another user's agent and session must not be dead links.
    expect(within(src).queryByRole('link', { name: 'claude-code@alice' })).toBeNull()
    expect(within(src).queryByRole('link', { name: 'Open session' })).toBeNull()
    expect(within(src).getByText('restricted')).toBeInTheDocument()
    expect(within(src).getByText('7c6b5a4')).toHaveAttribute('title', '7c6b5a4938271605f4e3d2c1b0a9f8e7d6c5b4a3')
    expect(within(src).getByText('Original excerpt is hidden because you do not have access to the source session.')).toBeInTheDocument()
  })

  it('shows empty provenance state when no source is recorded', async () => {
    const m = testDB.memories[3]!
    renderApp(`/memories/${m.id}`)
    const src = await screen.findByRole('region', { name: 'Source' })
    expect(within(src).getByText('No source recorded.')).toBeInTheDocument()
  })

  it('renders provenance states in Chinese', async () => {
    const m = testDB.memories[1]!
    renderApp(`/memories/${m.id}`, { lang: 'zh' })
    const src = await screen.findByRole('region', { name: '来源' })
    expect(within(src).getByRole('link', { name: '查看会话' })).toHaveAttribute('href', `/injections/${testDB.sessions[1]!.id}`)
    expect(within(src).getByText('Commit')).toBeInTheDocument()
    expect(within(src).getByText('原文摘录已按会话保留策略过期清理。')).toBeInTheDocument()
  })
})
