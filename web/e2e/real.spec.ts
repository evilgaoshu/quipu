// Integration test against a real `quipu serve` with the embedded UI.
// Skipped unless QUIPU_E2E_URL (and QUIPU_E2E_PASSWORD) are set, e.g.:
//   QUIPU_E2E_URL=http://127.0.0.1:7799 QUIPU_E2E_PASSWORD=... npx playwright test real
// Uses a fresh data directory: it creates projects, agents and memories.
import { expect, test, type Page } from '@playwright/test'

const base = process.env.QUIPU_E2E_URL ?? ''
const user = process.env.QUIPU_E2E_USER ?? 'admin'
const password = process.env.QUIPU_E2E_PASSWORD ?? ''
const shot = (page: Page, name: string) => page.screenshot({ path: `test-results/screens/real-${name}.png`, fullPage: true })

test.skip(!base, 'QUIPU_E2E_URL not set')
test.describe.configure({ mode: 'serial' })

async function login(page: Page) {
  await page.goto(`${base}/memories`)
  await expect(page.getByRole('heading', { name: 'Sign in to Quipu' })).toBeVisible()
  await page.getByLabel('Username').fill(user)
  await page.getByLabel('Password').fill(password)
  await page.getByRole('button', { name: 'Sign in' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'Memories' })).toBeVisible()
}

/** Calls the API with the page's session cookie and CSRF token. */
async function api(page: Page, method: string, path: string, body?: unknown) {
  return page.evaluate(
    async ([method, path, body]) => {
      const me = await (await fetch('/v1/auth/me')).json()
      const res = await fetch(path as string, {
        method: method as string,
        headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': me.csrf_token },
        ...(body === undefined ? {} : { body: JSON.stringify(body) }),
      })
      return { status: res.status, json: res.status === 204 ? null : await res.json() }
    },
    [method, path, body] as const,
  )
}

test('full flow against the real server', async ({ page, request }) => {
  test.setTimeout(120_000)
  const errors: string[] = []
  page.on('pageerror', (e) => errors.push(String(e)))
  page.on('console', (m) => {
    if (m.type() === 'error' && !m.text().startsWith('Failed to load resource')) errors.push(m.text())
  })
  await page.addInitScript(() => localStorage.setItem('quipu-lang', 'en'))

  // SPA fallback and reserved prefixes.
  expect((await request.get(`${base}/projects/deep/link`)).status()).toBe(200)
  // Content-Security-Policy: no inline scripts, no framing. Violations show
  // up as console errors, which fail this test at the end.
  const csp = (await request.get(`${base}/`)).headers()['content-security-policy'] ?? ''
  expect(csp).toContain("script-src 'self';")
  expect(csp).toContain("frame-ancestors 'none'")
  expect(csp).not.toContain('unsafe-inline')
  expect((await request.get(`${base}/mcp/nope`)).status()).toBe(404)
  expect((await request.get(`${base}/v1/nope`)).headers()['content-type']).toContain('json')

  await login(page)
  await shot(page, '01-memories-empty')

  // Project: create, settings, bindings.
  await page.getByRole('link', { name: 'Projects' }).click()
  await page.getByRole('button', { name: 'New project' }).click()
  await page.getByRole('dialog').getByLabel('Name').fill('itest')
  await page.getByRole('dialog').getByRole('button', { name: 'Create' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'itest' })).toBeVisible()
  const settings = page.getByRole('region', { name: 'Injection and extraction' })
  await settings.getByLabel(/Per-prompt budget/).fill('600')
  await settings.getByRole('checkbox', { name: 'Review memories that agents add' }).check()
  await settings.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByText('Settings saved')).toBeVisible()
  const projectId = page.url().split('/').pop()!
  const saved = await api(page, 'GET', `/v1/projects/${projectId}/settings`)
  expect(saved.json).toMatchObject({ prompt_budget_tokens: 600, agent_write_review: true })
  const bindings = page.getByRole('region', { name: 'Binding rules' })
  await bindings.getByLabel('Value').fill('git@github.com:example/itest.git')
  await bindings.getByRole('button', { name: 'Add rule' }).click()
  await expect(bindings.getByText('github.com/example/itest')).toBeVisible()
  await bindings.getByRole('button', { name: 'Remove rule github.com/example/itest' }).click()
  await expect(bindings.getByText('github.com/example/itest')).toBeHidden()
  await bindings.getByLabel('Value').fill('git@github.com:example/itest.git')
  await bindings.getByRole('button', { name: 'Add rule' }).click()
  await shot(page, '02-project')
  await page.getByRole('button', { name: 'Open memories' }).click()

  // Memory: create, edit, conflict, history, restore.
  await page.getByRole('link', { name: 'New memory' }).first().click()
  await page.getByLabel('Content').fill('Integration tests run against a fresh data directory.')
  await page.getByRole('button', { name: 'Create memory' }).click()
  await expect(page.getByText('Memory created')).toBeVisible()
  const memoryId = page.url().split('/').pop()!
  await page.getByLabel('Content').fill('Integration tests always run against a fresh data directory.')
  await page.getByRole('button', { name: 'Save changes' }).click()
  await expect(page.getByText('Saved as v2')).toBeVisible()

  const bumped = await api(page, 'PATCH', `/v1/memories/${memoryId}`, { content: 'Changed in another tab.', reason: 'itest' })
  expect(bumped.status).toBe(200)
  await page.getByLabel('Content').fill('My conflicting edit.')
  await page.getByRole('button', { name: 'Save changes' }).click()
  await expect(page.getByText('This memory changed while you were editing')).toBeVisible()
  await page.getByRole('button', { name: 'Compare with latest' }).click()
  await shot(page, '03-conflict')
  await page.getByRole('button', { name: 'Save mine over v3' }).click()
  await expect(page.getByText('Saved as v4')).toBeVisible()
  const history = page.getByRole('region', { name: 'Version history' })
  await history.getByRole('button', { name: 'Restore v1' }).click()
  await page.getByRole('dialog').getByRole('button', { name: 'Restore' }).click()
  await expect(page.getByText('Restored v1')).toBeVisible()
  await expect(page.getByLabel('Content')).toHaveValue('Integration tests run against a fresh data directory.')
  await shot(page, '04-memory')

  // Agent: create, key, grants.
  await page.getByRole('link', { name: 'Agents' }).click()
  await page.getByRole('button', { name: 'New agent' }).first().click()
  await page.getByRole('dialog').getByLabel('Name').fill('itest-agent')
  await page.getByRole('dialog').getByRole('button', { name: 'Create' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'itest-agent' })).toBeVisible()
  await page.getByRole('button', { name: 'Generate key' }).click()
  await page.getByRole('dialog').getByRole('button', { name: 'Generate key' }).click()
  const key = await page.getByLabel('API key', { exact: true }).inputValue()
  expect(key).toMatch(/^qp_/)
  await page.getByRole('button', { name: 'I have saved the key' }).click()
  await page.getByRole('checkbox', { name: 'All permissions in itest' }).check()
  await page.getByRole('button', { name: 'Save access' }).click()
  await expect(page.getByText('Access saved')).toBeVisible()
  await shot(page, '05-agent')

  // The agent edits the human memory -> review; agent_write_review -> add review too.
  const auth = { Authorization: `Bearer ${key}` }
  const edit = await request.patch(`${base}/v1/memories/${memoryId}`, { headers: auth, data: { content: 'Integration tests run against a fresh, throwaway data directory.', reason: 'clarify' } })
  expect(edit.status()).toBe(202)
  const add = await request.post(`${base}/v1/projects/${projectId}/memories`, { headers: auth, data: { content: 'The itest project is created by e2e/real.spec.ts.', kind: 'note' } })
  expect(add.status()).toBe(202)

  await page.getByRole('link', { name: /^Review/ }).click()
  await expect(page.getByRole('article')).toHaveCount(2)
  await shot(page, '06-reviews')
  const editCard = page.getByRole('article').filter({ hasText: 'clarify' })
  await expect(editCard.locator('ins').first()).toContainText('throwaway')
  await editCard.getByRole('button', { name: 'Approve' }).click()
  await expect(page.getByRole('region', { name: 'Notifications' }).getByText('Approved')).toBeVisible()
  const addCard = page.getByRole('article').filter({ hasText: 'e2e/real.spec.ts' })
  await addCard.getByRole('button', { name: 'Reject' }).click()
  await expect(page.getByText('Nothing to review')).toBeVisible()

  // Search (hybrid if an embedding provider is configured, keyword otherwise).
  await page.getByRole('link', { name: 'Memories' }).click()
  await page.getByRole('searchbox', { name: 'Search memories' }).fill('throwaway data directory')
  await page.getByRole('button', { name: 'Search', exact: true }).click()
  await expect(page.getByText(/Hybrid \(keyword \+ vector\)|Keyword only/)).toBeVisible()
  await expect(page.getByRole('link', { name: /throwaway/ })).toBeVisible()
  await shot(page, '07-search')
  await page.getByRole('button', { name: 'Clear search' }).click()

  // Archive, soft delete, restore, hard delete.
  await page.getByRole('link', { name: /throwaway/ }).click()
  await page.getByRole('button', { name: 'Archive' }).click()
  await page.getByRole('dialog').getByRole('button', { name: 'Archive' }).click()
  await page.getByRole('button', { name: 'Unarchive' }).click()
  await expect(page.getByRole('button', { name: 'Archive', exact: true })).toBeVisible()
  await page.getByRole('button', { name: 'Delete (recoverable)' }).click()
  await page.getByRole('dialog').getByRole('button', { name: 'Delete (recoverable)' }).click()
  await page.getByRole('button', { name: 'Restore', exact: true }).click()
  await expect(page.getByRole('button', { name: 'Archive', exact: true })).toBeVisible()
  await page.getByRole('button', { name: 'Delete permanently' }).click()
  await page.getByRole('dialog').getByRole('checkbox').check()
  await page.getByRole('dialog').getByRole('button', { name: 'Delete forever' }).click()
  await expect(page).toHaveURL(/\/memories$/)

  // Settings and index.
  await page.getByRole('link', { name: 'Settings' }).click()
  await expect(page.getByRole('region', { name: 'Search index' }).getByText('Total')).toBeVisible()
  await shot(page, '08-settings')

  // Sign out clears the session.
  await page.getByRole('button', { name: 'Sign out', exact: true }).click()
  await expect(page.getByRole('heading', { name: 'Sign in to Quipu' })).toBeVisible()
  expect(errors).toEqual([])
})
