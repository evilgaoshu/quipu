// Mock-mode Playwright E2E for Web session management and step-up
// re-authentication. Captures full-window screenshots under test-results/screens/.
import { expect, test, type Page } from '@playwright/test'

test.skip(Boolean(process.env.QUIPU_E2E_URL), 'mock mode only')

const shot = (page: Page, name: string) => page.screenshot({ path: `test-results/screens/sessions-${name}.png`, fullPage: false })

async function login(page: Page) {
  await page.setViewportSize({ width: 1280, height: 800 })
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

test('active sessions in Settings and admin sessions in Users (mock)', async ({ page }) => {
  const errors: string[] = []
  page.on('pageerror', (e) => errors.push(String(e)))
  page.on('console', (m) => {
    if (m.type() === 'error' && !m.text().startsWith('Failed to load resource')) errors.push(m.text())
  })

  await login(page)

  // Settings -> Active sessions.
  await page.getByRole('link', { name: 'Settings' }).click()
  const card = page.getByRole('region', { name: 'Active sessions' })
  await expect(card.getByText('198.51.100.42')).toBeVisible()
  await expect(card.getByText('Current', { exact: true })).toBeVisible()
  await card.scrollIntoViewIfNeeded()
  await shot(page, '01-settings-sessions')

  // Revoke a single non-current session.
  const ffRow = card.getByRole('row').filter({ hasText: '198.51.100.42' })
  await ffRow.getByRole('button', { name: /Revoke/ }).click()
  await page.getByRole('dialog', { name: 'Revoke this session?' }).getByRole('button', { name: 'Revoke' }).click()
  await expect(card.getByText('198.51.100.42')).toBeHidden()

  // Sign out all other devices.
  await card.getByRole('button', { name: 'Sign out all other devices' }).click()
  await page.getByRole('dialog', { name: 'Sign out all other devices?' }).getByRole('button', { name: 'Sign out all other devices' }).click()
  await expect(card.getByText('203.0.113.19')).toBeHidden()
  await expect(card.getByRole('button', { name: 'Sign out all other devices' })).toBeDisabled()

  // Admin: Users page -> view and revoke Alice's sessions.
  await page.getByRole('link', { name: 'Users' }).click()
  const aliceRow = page.getByRole('row').filter({ hasText: 'Alice Chen' })
  await aliceRow.getByRole('button', { name: 'Manage sessions of alice' }).click()
  const modal = page.getByRole('dialog', { name: 'Active sessions of alice' })
  await expect(modal.getByText('198.51.100.12')).toBeVisible()
  await expect(modal.getByText('203.0.113.8')).toBeVisible()
  await shot(page, '02-admin-user-sessions')

  await modal.getByRole('button', { name: 'Revoke all sessions' }).click()
  await page.getByRole('dialog', { name: 'Revoke all sessions of alice?' }).getByRole('button', { name: 'Revoke all sessions' }).click()
  await expect(modal.getByText('No active sessions.')).toBeVisible()
  await modal.getByRole('button', { name: 'Close' }).first().click()

  expect(errors).toEqual([])
})

test('step-up re-authentication modal and transparent auto-retry (password & TOTP)', async ({ page }) => {
  const errors: string[] = []
  page.on('pageerror', (e) => errors.push(String(e)))
  page.on('console', (m) => {
    if (m.type() === 'error' && !m.text().startsWith('Failed to load resource')) errors.push(m.text())
  })

  await login(page)

  // Expire step-up window in the mock DB and open Settings (triggers Providers + Security).
  await page.evaluate(() => {
    const db = (window as unknown as Record<string, { webSessions: { id: string; reauthenticated_at?: string }[]; currentWebSessionId: string }>).QUIPU_MOCK_DB!
    const cur = db.webSessions.find((s) => s.id === db.currentWebSessionId)
    if (cur) delete cur.reauthenticated_at
  })

  await page.getByRole('link', { name: 'Settings' }).click()
  const reauth = page.getByRole('dialog', { name: 'Confirm your identity' })
  await expect(reauth).toBeVisible()
  await shot(page, '03-reauth-password')

  // Wrong password stays in dialog with inline error.
  await reauth.getByLabel('Current password').fill('wrong')
  await reauth.getByRole('button', { name: 'Confirm' }).click()
  await expect(reauth.getByText('password is incorrect')).toBeVisible()

  // Correct password closes modal and transparently loads Providers + Security.
  await reauth.getByLabel('Current password').fill('quipu')
  await reauth.getByRole('button', { name: 'Confirm' }).click()
  await expect(reauth).toBeHidden()
  await expect(page.getByRole('region', { name: 'LLM' })).toBeVisible()

  // Enable 2FA in mock DB, expire reauth again, and trigger key generation (TOTP mode).
  await page.evaluate(() => {
    const db = (
      window as unknown as Record<
        string,
        {
          user: { id: string; totp_enabled?: boolean }
          mfa: Record<string, { enabled: boolean; enabled_at?: string; recovery: string[] }>
          webSessions: { id: string; reauthenticated_at?: string }[]
          currentWebSessionId: string
        }
      >
    ).QUIPU_MOCK_DB!
    db.mfa[db.user.id] = { enabled: true, enabled_at: new Date().toISOString(), recovery: [] }
    db.user.totp_enabled = true
    const cur = db.webSessions.find((s) => s.id === db.currentWebSessionId)
    if (cur) delete cur.reauthenticated_at
  })

  await page.getByRole('link', { name: 'Agents' }).click()
  await page.getByRole('link', { name: 'claude-code@laptop' }).click()
  await page.getByRole('button', { name: 'Generate key' }).click()
  await page.getByRole('dialog', { name: 'Generate key' }).getByRole('button', { name: 'Generate key' }).click()

  const totpDialog = page.getByRole('dialog', { name: 'Confirm your identity' })
  await expect(totpDialog.getByLabel('Authentication code')).toBeVisible()
  await totpDialog.getByLabel('Authentication code').fill('123456')
  await totpDialog.getByRole('button', { name: 'Confirm' }).click()
  await expect(totpDialog).toBeHidden()
  await expect(page.getByLabel('API key', { exact: true })).toHaveValue(/^qp_/)

  expect(errors).toEqual([])
})
