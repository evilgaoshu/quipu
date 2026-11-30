import { screen, waitFor, within } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { server, testDB } from './server'
import { renderApp } from './utils'

const MD = `# notes

## Decisions

- Releases are cut from main every Friday.
- Releases are cut from main every Friday.

## Facts

- The staging key is AKIAIOSFODNN7EXAMPLE, rotate monthly.
- Heavy work (builds, tests, npm install, docker build) runs on the remote build machine; the laptop only edits code and runs git.
`

afterEach(() => {
  vi.restoreAllMocks()
  server.events.removeAllListeners()
})

describe('import', () => {
  it('previews with a dry run, then imports exactly what the preview showed', async () => {
    const p0 = testDB.projects[0]!
    const before = testDB.memories.length
    const { user } = renderApp('/import-export')
    const section = await screen.findByRole('region', { name: 'Import' })
    await user.upload(within(section).getByLabelText('File'), new File([MD], 'notes.md', { type: 'text/markdown' }))
    await user.selectOptions(within(section).getByLabelText('Format'), 'markdown')
    await user.selectOptions(within(section).getByLabelText('Import into'), p0.id)
    await user.click(within(section).getByRole('button', { name: 'Preview import' }))

    await within(section).findByText('Records', { selector: 'dt' })
    const stat = (name: string) => within(section).getByText(name, { selector: 'dt' }).nextElementSibling!.textContent
    expect(stat('Records')).toBe('4')
    expect(stat('New')).toBe('2')
    expect(stat('Duplicates')).toBe('2')
    expect(stat('Redacted')).toBe('1')
    expect(within(section).getByText(/1 records contained secrets/)).toBeInTheDocument()
    expect(within(section).getByText('Redacted: aws_access_key')).toBeInTheDocument()
    // Nothing saved yet.
    expect(testDB.memories.length).toBe(before)

    await user.click(within(section).getByRole('button', { name: 'Import 2 memories' }))
    expect(await screen.findByText('2 memories imported')).toBeInTheDocument()
    expect(within(section).getByRole('heading', { name: 'Import finished' })).toBeInTheDocument()
    expect(testDB.memories.length).toBe(before + 2)
    const stored = testDB.memories.slice(-2)
    expect(stored.map((m) => m.kind)).toEqual(['decision', 'fact'])
    expect(stored[1]!.content).toBe('The staging key is [REDACTED:aws_access_key], rotate monthly.')
    expect(stored.every((m) => m.project_id === p0.id)).toBe(true)
  })

  it('creates Mem0 projects only when confirmed and shows per-line errors', async () => {
    const mem0 = JSON.stringify({ results: [{ id: 'a1', memory: 'Prefers tabs', app: 'cursor' }, { id: 'a2', app: 'cursor' }, { id: 'a3', memory: 'Gone', state: 'deleted' }] })
    const { user } = renderApp('/import-export')
    const section = await screen.findByRole('region', { name: 'Import' })
    await user.upload(within(section).getByLabelText('File'), new File([mem0], 'memories.json', { type: 'application/json' }))
    await user.click(within(section).getByRole('button', { name: 'Preview import' }))
    expect(await within(section).findByText('Will create projects:')).toBeInTheDocument()
    expect(within(section).getByText('mem0-cursor')).toBeInTheDocument()
    expect(within(section).getByText('record has no memory text')).toBeInTheDocument()
    expect(within(section).getByText('deleted in Mem0')).toBeInTheDocument()
    expect(testDB.projects.some((p) => p.name === 'mem0-cursor')).toBe(false)
    await user.click(within(section).getByRole('button', { name: 'Import 1 memories' }))
    await screen.findByText('1 memories imported')
    const p = testDB.projects.find((x) => x.name === 'mem0-cursor')!
    expect(testDB.memories.find((m) => m.project_id === p.id)).toMatchObject({ content: 'Prefers tabs', mode: 'manual', trust: 'agent' })
  })

  it('reports an undetectable format on the format field', async () => {
    const { user } = renderApp('/import-export')
    const section = await screen.findByRole('region', { name: 'Import' })
    await user.upload(within(section).getByLabelText('File'), new File(['hello'], 'x.json', { type: 'application/json' }))
    await user.click(within(section).getByRole('button', { name: 'Preview import' }))
    expect(await within(section).findByText(/cannot detect the format/)).toBeInTheDocument()
    expect(within(section).getByLabelText('Format')).toHaveAttribute('aria-invalid', 'true')
  })
})

describe('export', () => {
  it('downloads the selected projects in the chosen format', async () => {
    const urls: string[] = []
    server.events.on('request:start', ({ request }) => {
      if (new URL(request.url).pathname === '/v1/export') urls.push(request.url)
    })
    const create = vi.fn(() => 'blob:mock')
    Object.assign(URL, { createObjectURL: create, revokeObjectURL: vi.fn() })
    const click = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})
    const p1 = testDB.projects[1]!
    const { user } = renderApp('/import-export')
    const section = await screen.findByRole('region', { name: 'Export' })
    await user.click(await within(section).findByRole('checkbox', { name: p1.name }))
    await user.click(within(section).getByRole('radio', { name: /Markdown/ }))
    await user.click(within(section).getByRole('checkbox', { name: /Include archived/ }))
    await user.click(within(section).getByRole('button', { name: 'Download export' }))
    expect(await screen.findByText(/Downloaded quipu-export-\d{8}\.md/)).toBeInTheDocument()
    await waitFor(() => expect(click).toHaveBeenCalled())
    const q = new URL(urls[0]!).searchParams
    expect(q.get('format')).toBe('markdown')
    expect(q.get('project_id')).toBe(p1.id)
    expect(q.get('status')).toBe('all')
    expect(create).toHaveBeenCalled()
    expect(testDB.audit[0]).toMatchObject({ action: 'export', project_id: p1.id })
  })
})
