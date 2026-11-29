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
  const history = page.getByRole('region', { name: 'Version history' })
  await expect(history.getByText('v2 → v3')).toBeVisible()
  await shot(page, '04-memory-detail')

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
