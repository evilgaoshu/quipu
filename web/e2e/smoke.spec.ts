// Smoke test of the mock build in a real browser. Screenshots go to
// test-results/screens/ for manual review; they are not committed.
import { expect, test, type Page } from '@playwright/test'

const shot = (page: Page, name: string) => page.screenshot({ path: `test-results/screens/${name}.png`, fullPage: true })

async function login(page: Page) {
  await page.goto('/')
  await expect(page.getByRole('heading', { name: 'Sign in to Quipu' })).toBeVisible()
  await page.getByLabel('Username').fill('admin')
  await page.getByLabel('Password').fill('quipu')
  await page.getByRole('button', { name: 'Sign in' }).click()
  await expect(page.getByRole('table', { name: 'Memories in quipu' })).toBeVisible()
}

test.beforeEach(async ({ page }) => {
  await page.addInitScript(() => {
    if (!localStorage.getItem('quipu-lang')) localStorage.setItem('quipu-lang', 'en')
  })
})

test('walks every page in mock mode', async ({ page }) => {
  const errors: string[] = []
  page.on('pageerror', (e) => errors.push(String(e)))
  page.on('console', (m) => {
    // Non-2xx responses (the 401 session probe, the simulated 409) are logged
    // by the browser as "Failed to load resource"; those are expected.
    if (m.type() === 'error' && !m.text().startsWith('Failed to load resource')) errors.push(m.text())
  })

  await page.goto('/login')
  await shot(page, '01-login')
  await login(page)
  await expect(page.getByText('claude-code@laptop').first()).toBeVisible()
  await shot(page, '02-memories')

  await page.getByRole('searchbox', { name: 'Search memories' }).fill('remote build')
  await page.getByRole('button', { name: 'Search', exact: true }).click()
  await expect(page.getByText('Hybrid (keyword + vector)')).toBeVisible()
  await shot(page, '03-search')
  await page.getByRole('button', { name: 'Clear search' }).click()

  await page.getByRole('link', { name: /Heavy work/ }).click()
  const source = page.getByRole('region', { name: 'Source' })
  await expect(source.getByText('a1b2c3d')).toBeVisible()
  await expect(source.getByText(/\[REDACTED:openai_key\]/)).toBeVisible()
  await expect(source.getByRole('link', { name: 'Open session' })).toBeVisible()
  const history = page.getByRole('region', { name: 'Version history' })
  await expect(history.getByText('v2 → v3')).toBeVisible()
  await shot(page, '04-memory-detail')

  // Clicking the provenance session link opens the session detail page with commit.
  await source.getByRole('link', { name: 'Open session' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'Session of claude-code@laptop' })).toBeVisible()
  await expect(page.getByRole('region', { name: 'Session' }).getByText('a1b2c3d')).toBeVisible()
  await page.goBack()
  await expect(page.getByRole('region', { name: 'Version history' })).toBeVisible()

  // Simulate a concurrent edit through the mock DB, then save.
  await page.evaluate(() => {
    const db = (window as unknown as Record<string, { memories: { content: string; version: number }[] }>).QUIPU_MOCK_DB!
    db.memories[0]!.version += 1
    db.memories[0]!.content = 'Someone else changed this.'
  })
  await page.getByLabel('Content').fill('My edit.')
  await page.getByRole('button', { name: 'Save changes' }).click()
  await expect(page.getByText('This memory changed while you were editing')).toBeVisible()
  await page.getByRole('button', { name: 'Compare with latest' }).click()
  await shot(page, '05-conflict')
  await page.getByRole('button', { name: 'Discard my edits' }).click()

  await page.getByRole('button', { name: 'Delete permanently' }).click()
  await expect(page.getByRole('dialog')).toBeVisible()
  await shot(page, '06-delete-dialog')
  await page.keyboard.press('Escape')

  await page.getByRole('link', { name: /^Review/ }).click()
  await expect(page.getByRole('article')).toHaveCount(4)
  await shot(page, '07-reviews')

  await page.getByRole('link', { name: 'Agents' }).click()
  await page.getByRole('link', { name: 'claude-code@laptop' }).click()
  await expect(page.getByRole('checkbox', { name: 'Delete in quipu' })).toBeChecked()
  await shot(page, '08-agent')
  await page.getByRole('button', { name: 'Generate key' }).click()
  await page.getByRole('dialog').getByRole('button', { name: 'Generate key' }).click()
  await expect(page.getByLabel('API key', { exact: true })).toHaveValue(/^qp_/)
  await shot(page, '09-new-key')
  await page.getByRole('button', { name: 'I have saved the key' }).click()

  await page.getByRole('link', { name: 'Projects' }).click()
  await page.getByRole('link', { name: 'quipu' }).click()
  await expect(page.getByLabel('Session-start budget (tokens)')).toHaveValue('1500')
  await shot(page, '10-project')

  await page.getByRole('link', { name: 'Settings' }).click()
  await expect(page.getByRole('region', { name: 'Search index' }).getByText('Total')).toBeVisible()
  await page.getByRole('region', { name: 'LLM' }).getByRole('button', { name: 'Test connection' }).click()
  await expect(page.getByText(/Connected in \d+ ms/)).toBeVisible()
  await shot(page, '11-settings')

  expect(errors).toEqual([])
})

test('dark theme and Chinese', async ({ page }) => {
  await login(page)
  await page.getByLabel('Theme').selectOption('dark')
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark')
  await shot(page, '12-memories-dark')
  await page.getByLabel('Language').selectOption('zh')
  await expect(page.getByRole('heading', { name: '记忆' })).toBeVisible()
  await expect(page.locator('html')).toHaveAttribute('lang', 'zh-CN')
  await shot(page, '13-memories-zh-dark')
  await page.getByRole('link', { name: /^审核/ }).click()
  await expect(page.getByRole('article').first()).toBeVisible()
  await shot(page, '14-reviews-zh-dark')
  // Preferences survive a reload (theme-init.js runs before paint).
  await page.reload()
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark')
  await expect(page.getByRole('heading', { name: '审核队列' })).toBeVisible()
})

test('keyboard: skip link, focus on navigation, dialog focus trap', async ({ page }) => {
  await login(page)
  // Fresh page load so focus starts at the top of the document.
  await page.reload()
  await expect(page.getByRole('table', { name: 'Memories in quipu' })).toBeVisible()
  await page.keyboard.press('Tab')
  await expect(page.getByRole('link', { name: 'Skip to content' })).toBeFocused()
  await page.keyboard.press('Enter')
  await expect(page.locator('#main')).toBeFocused()

  await page.getByRole('link', { name: 'Projects' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'Projects' })).toBeFocused()

  await page.getByRole('button', { name: 'New project' }).click()
  const dialog = page.getByRole('dialog', { name: 'New project' })
  await expect(dialog.getByLabel('Name')).toBeFocused()
  for (let i = 0; i < 8; i++) await page.keyboard.press('Tab')
  expect(await dialog.evaluate((d) => d.contains(document.activeElement))).toBe(true)
  await page.keyboard.press('Escape')
  await expect(dialog).toBeHidden()
})

test('narrow viewport', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  await login(page)
  await shot(page, '15-mobile-memories')
})

test('v0.2 pages in mock mode', async ({ page }) => {
  const errors: string[] = []
  page.on('pageerror', (e) => errors.push(String(e)))
  page.on('console', (m) => {
    if (m.type() === 'error' && !m.text().startsWith('Failed to load resource')) errors.push(m.text())
  })
  await login(page)

  // Injection log: sessions -> one session -> why each memory was injected.
  await page.getByRole('link', { name: 'Injection log' }).click()
  await expect(page.getByRole('table', { name: 'Agent sessions' })).toBeVisible()
  await shot(page, '20-injections')
  await page.getByRole('link', { name: /Session of claude-code@laptop/ }).click()
  const injections = page.getByRole('region', { name: 'Injections' })
  await expect(injections.getByText(/214 of 1,500 tokens used/)).toBeVisible()
  await expect(injections.getByText('Semantically similar to the prompt: cosine similarity 0.83 (83%), above the injection threshold.')).toBeVisible()
  await expect(injections.getByRole('link', { name: /Heavy work/ })).toBeVisible()
  await expect(page.getByRole('region', { name: 'Extraction runs' }).getByText('Pending review')).toBeVisible()
  await shot(page, '21-session')

  // Teams: detail, invitation shown once.
  await page.getByRole('link', { name: 'Teams' }).click()
  await page.getByRole('link', { name: 'platform', exact: true }).click()
  await expect(page.getByText('The last owner cannot be demoted or removed. Make someone else an owner first.')).toBeVisible()
  await shot(page, '22-team')
  await page.getByRole('button', { name: 'Invite someone' }).click()
  await page.getByRole('dialog').getByRole('button', { name: 'Create invitation' }).click()
  await expect(page.getByLabel('Invitation code')).toHaveValue(/^qi_/)
  await shot(page, '23-invite-created')
  expect(await page.getByLabel('Invitation link').inputValue()).toMatch(/\/invite\/qi_/)
  await page.getByRole('button', { name: 'Done' }).click()

  // Users, audit, import/export.
  await page.getByRole('link', { name: 'Users' }).click()
  await expect(page.getByRole('table', { name: 'Users' }).getByText('Alice Chen')).toBeVisible()
  await shot(page, '24-users')
  await page.getByRole('link', { name: 'Audit log' }).click()
  await expect(page.getByRole('table', { name: 'Audit log' }).getByText('memory.archive')).toBeVisible()
  await shot(page, '25-audit')
  await page.getByRole('link', { name: 'Import / export' }).click()
  const imp = page.getByRole('region', { name: 'Import' })
  await imp.getByLabel('File').setInputFiles({ name: 'notes.md', mimeType: 'text/markdown', buffer: Buffer.from('## Decisions\n\n- Ship on Fridays.\n- The key is AKIAIOSFODNN7EXAMPLE.\n') })
  await imp.getByRole('button', { name: 'Preview import' }).click()
  await expect(imp.getByText(/1 record contained a secret/)).toBeVisible()
  await shot(page, '26-import-preview')
  await imp.getByRole('button', { name: 'Import 2 memories' }).click()
  await expect(page.getByText('2 memories imported')).toBeVisible()

  // Promote a personal memory into the team project (and verify expired excerpt notice first).
  await page.getByRole('link', { name: 'Memories', exact: true }).click()
  await page.getByRole('link', { name: /SQLite \(modernc/ }).click()
  await expect(page.getByRole('region', { name: 'Source' }).getByText('Original excerpt expired under the session retention policy.')).toBeVisible()
  await page.getByRole('button', { name: 'Promote to a team' }).click()
  await shot(page, '27-promote')
  await page.getByRole('dialog').getByRole('button', { name: 'Promote' }).click()
  await expect(page.getByText('Promoted to platform-handbook')).toBeVisible()
  await expect(page.getByRole('link', { name: 'memory in quipu' })).toBeVisible()

  // Verify restricted provenance on another teammate's memory in platform-handbook.
  await page.getByRole('link', { name: 'Memories', exact: true }).click()
  await page.getByLabel('Project').selectOption({ label: 'platform-handbook' })
  await page.getByRole('link', { name: /Every public endpoint/ }).click()
  const restrictedSource = page.getByRole('region', { name: 'Source' })
  await expect(restrictedSource.getByText('claude-code@alice')).toBeVisible()
  await expect(restrictedSource.getByText('7c6b5a4')).toBeVisible()
  await expect(restrictedSource.getByText('restricted')).toBeVisible()
  await expect(restrictedSource.getByText('Original excerpt is hidden because you do not have access to the source session.')).toBeVisible()
  await expect(restrictedSource.getByRole('link', { name: 'Open session' })).toHaveCount(0)

  // Public invitation page after signing out (a reload resets mock data, so
  // use the seeded invitation).
  await page.getByRole('button', { name: 'Sign out', exact: true }).click()
  await expect(page.getByRole('heading', { name: 'Sign in to Quipu' })).toBeVisible()
  await page.goto('/invite/qi_demo-invite-code')
  await expect(page.getByRole('heading', { name: 'Join platform' })).toBeVisible()
  await shot(page, '28-invite-page')
  await page.getByLabel('Username').fill('dana')
  await page.getByLabel('Password', { exact: true }).fill('correct horse')
  await page.getByLabel('Confirm password').fill('correct horse')
  await page.getByRole('button', { name: 'Create account and join' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'platform' })).toBeVisible()
  await expect(page.getByText('You: Member')).toBeVisible()

  expect(errors).toEqual([])
})

test('v0.2 pages in Chinese', async ({ page }) => {
  await login(page)
  await page.getByLabel('Language').selectOption('zh')
  await page.getByRole('link', { name: '注入日志' }).click()
  await page.getByRole('link', { name: /claude-code@laptop 的会话/ }).click()
  await expect(page.getByText('常驻：每次会话开始、scope 匹配时都会注入。').first()).toBeVisible()
  await shot(page, '29-session-zh')
  await page.getByRole('link', { name: '团队' }).click()
  await expect(page.getByRole('heading', { level: 1, name: '团队' })).toBeVisible()
})

test('v0.3 statistics, relations and injection details in mock mode', async ({ page }) => {
  const errors: string[] = []
  page.on('pageerror', (e) => errors.push(String(e)))
  page.on('console', (m) => {
    if (m.type() === 'error' && !m.text().startsWith('Failed to load resource')) errors.push(m.text())
  })
  await login(page)

  await page.getByRole('link', { name: 'Statistics' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'Statistics' })).toBeVisible()
  const overview = page.getByRole('region', { name: 'Memories', exact: true })
  await expect(overview.getByRole('link', { name: 'List stale memories' })).toBeVisible()
  await expect(page.getByText(/through MCP within 2 hours/)).toBeVisible()
  await expect(page.getByRole('region', { name: 'Provider calls (whole instance)' })).toBeVisible()
  // Crosshair tooltip from the keyboard.
  await page.getByRole('img', { name: /Daily changes: line chart/ }).focus()
  await page.keyboard.press('ArrowLeft')
  await expect(page.locator('.chart-tip').first()).toBeVisible()
  await shot(page, '30-stats')
  await page.getByRole('radio', { name: '7 days' }).check()
  await expect(page).toHaveURL(/days=7/)

  await overview.getByRole('link', { name: 'List stale memories' }).click()
  await expect(page).toHaveURL(/\/memories\?stale=true/)
  await expect(page.getByRole('link', { name: /release checklist/ })).toBeVisible()
  await shot(page, '31-memories-stale')

  // Relations on a superseded memory.
  await page.getByLabel('Stale').selectOption('')
  await page.getByLabel('Status').selectOption('all')
  await page.getByRole('link', { name: /0\.0\.0\.0:8080/ }).click()
  await expect(page.getByRole('region', { name: 'Relations' }).getByText('Replaced by')).toBeVisible()
  await shot(page, '32-memory-relations')

  // Injection log: dropped candidates, threshold, hits.
  await page.getByRole('link', { name: 'Injection log' }).click()
  await expect(page.getByText('Last extraction failed').first()).toBeVisible()
  await page.getByRole('link', { name: /Session of claude-code@laptop/ }).click()
  const log = page.getByRole('region', { name: 'Injections' })
  await log.getByText('2 more candidates were left out by the token budget or the auto-inject limit.').click()
  await expect(log.getByText('Did not fit the remaining token budget (1,240 tokens).')).toBeVisible()
  await expect(log.getByText(/at least 0\.55 \(55%\)/).first()).toBeVisible()
  await shot(page, '33-session-dropped')

  // Review: proposed supersedes and the link-only option.
  await page.getByRole('link', { name: /^Review/ }).click()
  const card = page.getByRole('article').filter({ hasText: 'make web' })
  await expect(card.getByText('Approving replaces:')).toBeVisible()
  await shot(page, '34-review-relations')

  expect(errors).toEqual([])
})

for (const theme of ['light', 'dark'] as const) {
  test(`statistics in Chinese, ${theme}`, async ({ page }) => {
    await login(page)
    await page.getByLabel('Theme').selectOption(theme)
    await page.getByLabel('Language').selectOption('zh')
    await page.getByRole('link', { name: '统计' }).click()
    await expect(page.getByRole('heading', { level: 1, name: '统计' })).toBeVisible()
    await expect(page.getByText(/通过 MCP 读取、修改或归档了它/)).toBeVisible()
    await page.getByRole('img', { name: /每日变化/ }).hover({ position: { x: 300, y: 80 } })
    await expect(page.locator('.chart-tip').first()).toBeVisible()
    await shot(page, `35-stats-zh-${theme}`)
    await page.getByRole('link', { name: /^审核/ }).click()
    await expect(page.getByText('批准后将取代：')).toBeVisible()
  })
}
