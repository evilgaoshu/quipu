// Real-backend Playwright E2E for issue #63: Web session management (self +
// admin) and step-up re-authentication dialog with transparent auto-retry.
// Skipped unless QUIPU_E2E_URL is set. To also exercise step-up window expiry
// against a real server, start `quipu serve` with QUIPU_REAUTH_WINDOW=2s.
import { createHmac } from 'node:crypto'
import { expect, test, type Page } from '@playwright/test'

const base = process.env.QUIPU_E2E_URL ?? ''
const admin = process.env.QUIPU_E2E_USER ?? 'admin'
const adminPassword = process.env.QUIPU_E2E_PASSWORD ?? ''

test.skip(!base, 'QUIPU_E2E_URL not set')

function base32(s: string): Buffer {
  const alphabet = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567'
  let bits = 0
  let value = 0
  const out: number[] = []
  for (const ch of s.replace(/[\s=]/g, '').toUpperCase()) {
    value = (value << 5) | alphabet.indexOf(ch)
    bits += 5
    if (bits >= 8) {
      out.push((value >>> (bits - 8)) & 0xff)
      bits -= 8
    }
  }
  return Buffer.from(out)
}

function totp(secret: string, offset = 0): string {
  const step = Math.floor(Date.now() / 1000 / 30) + offset
  const msg = Buffer.alloc(8)
  msg.writeBigUInt64BE(BigInt(step))
  const mac = createHmac('sha1', base32(secret)).update(msg).digest()
  const off = mac[mac.length - 1]! & 0x0f
  const bin = mac.readUInt32BE(off) & 0x7fffffff
  return String(bin % 1_000_000).padStart(6, '0')
}

async function signIn(page: Page, username: string, password: string) {
  await page.goto(`${base}/memories`)
  await expect(page.getByRole('heading', { name: 'Sign in to Quipu' })).toBeVisible()
  await page.getByLabel('Username').fill(username)
  await page.getByLabel('Password', { exact: true }).fill(password)
  await page.getByRole('button', { name: 'Sign in' }).click()
}

async function createAndActivateUser(browser: import('@playwright/test').Browser, prefix: string) {
  const username = `${prefix}-${Date.now().toString(36)}`
  const initial = `init-${Math.random().toString(36).slice(2)}`
  const password = `own-${Math.random().toString(36).slice(2)}-pw`

  const adminCtx = await browser.newContext()
  const adminPage = await adminCtx.newPage()
  await adminPage.addInitScript(() => localStorage.setItem('quipu-lang', 'en'))
  await signIn(adminPage, admin, adminPassword)
  await expect(adminPage.getByRole('heading', { level: 1, name: 'Memories' })).toBeVisible()

  const created = await adminPage.evaluate(
    async ([u, pw]) => {
      const me = await (await fetch('/v1/auth/me')).json()
      const res = await fetch('/v1/users', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': me.csrf_token },
        body: JSON.stringify({ username: u, password: pw }),
      })
      return { status: res.status, json: await res.json() }
    },
    [username, initial] as const,
  )
  expect(created.status).toBe(201)

  // Complete forced password change once so the account can sign in normally.
  const ctx = await browser.newContext({ userAgent: 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) Chrome/131.0.0.0 Safari/537.36' })
  const page = await ctx.newPage()
  await page.addInitScript(() => localStorage.setItem('quipu-lang', 'en'))
  await signIn(page, username, initial)
  await expect(page.getByRole('heading', { name: 'Choose a new password' })).toBeVisible()
  await page.getByLabel('Current password').fill(initial)
  await page.getByLabel('New password', { exact: true }).fill(password)
  await page.getByLabel('Repeat the new password').fill(password)
  await page.getByRole('button', { name: 'Change password' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'Memories' })).toBeVisible()

  return { username, password, adminCtx, adminPage, ctx, page }
}

test('Web session management: self revoke, revoke others, and admin revocation', async ({ browser }) => {
  test.setTimeout(120_000)
  const { username, password, adminCtx, adminPage, ctx: ctx1, page: page1 } = await createAndActivateUser(browser, 'sess')
  const errors: string[] = []
  page1.on('pageerror', (e) => errors.push(String(e)))

  // Open two additional sessions for the same user with distinct user agents.
  const ctx2 = await browser.newContext({ userAgent: 'Mozilla/5.0 (X11; Linux x86_64; rv:133.0) Gecko/20100101 Firefox/133.0' })
  const page2 = await ctx2.newPage()
  await page2.addInitScript(() => localStorage.setItem('quipu-lang', 'en'))
  await signIn(page2, username, password)
  await expect(page2.getByRole('heading', { level: 1, name: 'Memories' })).toBeVisible()

  const ctx3 = await browser.newContext({ userAgent: 'Mozilla/5.0 (iPhone; CPU iPhone OS 17_6 like Mac OS X) Safari/604.1' })
  const page3 = await ctx3.newPage()
  await page3.addInitScript(() => localStorage.setItem('quipu-lang', 'en'))
  await signIn(page3, username, password)
  await expect(page3.getByRole('heading', { level: 1, name: 'Memories' })).toBeVisible()

  // Settings -> Active sessions shows all 3 sessions; revoke the Firefox session.
  await page1.getByRole('link', { name: 'Settings' }).click()
  const card = page1.getByRole('region', { name: 'Active sessions' })
  await expect(card.getByText('Chrome · macOS')).toBeVisible()
  await expect(card.getByText('Firefox · Linux')).toBeVisible()
  await expect(card.getByText('Safari · iPhone')).toBeVisible()

  const ffRow = card.getByRole('row').filter({ hasText: 'Firefox · Linux' })
  await ffRow.getByRole('button', { name: /Revoke/ }).click()
  await page1.getByRole('dialog', { name: 'Revoke this session?' }).getByRole('button', { name: 'Revoke' }).click()
  await expect(card.getByText('Firefox · Linux')).toBeHidden()

  // Session 2 is now revoked (401 on /v1/auth/me).
  const s2Status = await page2.evaluate(async () => (await fetch('/v1/auth/me')).status)
  expect(s2Status).toBe(401)

  // Sign out all other devices revokes Session 3 while keeping Session 1 alive.
  await card.getByRole('button', { name: 'Sign out all other devices' }).click()
  await page1.getByRole('dialog', { name: 'Sign out all other devices?' }).getByRole('button', { name: 'Sign out all other devices' }).click()
  await expect(card.getByText('Safari · iPhone')).toBeHidden()
  await expect(card.getByRole('button', { name: 'Sign out all other devices' })).toBeDisabled()
  expect(await page3.evaluate(async () => (await fetch('/v1/auth/me')).status)).toBe(401)
  expect(await page1.evaluate(async () => (await fetch('/v1/auth/me')).status)).toBe(200)

  // Admin views and revokes Session 1 from Users page.
  await adminPage.goto(`${base}/users`)
  const userRow = adminPage.getByRole('row').filter({ hasText: username })
  await userRow.getByRole('button', { name: `Manage sessions of ${username}` }).click()
  // If running with a short QUIPU_REAUTH_WINDOW, confirm step-up prompt.
  const maybeReauth = adminPage.getByRole('dialog', { name: 'Confirm your identity' })
  const modal = adminPage.getByRole('dialog', { name: `Active sessions of ${username}` })
  await expect(maybeReauth.or(modal.getByRole('table'))).toBeVisible()
  if (await maybeReauth.isVisible()) {
    await maybeReauth.getByLabel('Current password').fill(adminPassword)
    await maybeReauth.getByRole('button', { name: 'Confirm' }).click()
    await expect(maybeReauth).toBeHidden()
  }
  await expect(modal.getByText('Chrome · macOS')).toBeVisible()
  await modal.getByRole('button', { name: 'Revoke all sessions' }).click()
  await adminPage.getByRole('dialog', { name: `Revoke all sessions of ${username}?` }).getByRole('button', { name: 'Revoke all sessions' }).click()
  await expect(maybeReauth.or(modal.getByText('No active sessions.'))).toBeVisible()
  if (await maybeReauth.isVisible()) {
    await maybeReauth.getByLabel('Current password').fill(adminPassword)
    await maybeReauth.getByRole('button', { name: 'Confirm' }).click()
    await expect(maybeReauth).toBeHidden()
  }
  await expect(modal.getByText('No active sessions.')).toBeVisible()

  // Session 1 is now revoked.
  expect(await page1.evaluate(async () => (await fetch('/v1/auth/me')).status)).toBe(401)

  expect(errors).toEqual([])
  await ctx3.close()
  await ctx2.close()
  await ctx1.close()
  await adminCtx.close()
})

test('step-up re-authentication dialog and transparent retry against real server', async ({ browser }) => {
  test.setTimeout(120_000)
  const { username, password, adminCtx, ctx, page } = await createAndActivateUser(browser, 'reauth')
  const errors: string[] = []
  page.on('pageerror', (e) => errors.push(String(e)))

  // Check if the server is configured with a short QUIPU_REAUTH_WINDOW (<= 15s).
  const me = await page.evaluate(async () => (await fetch('/v1/auth/me')).json())
  const remainingMs = me.reauth_expires_at ? Date.parse(me.reauth_expires_at) - Date.now() : 0
  if (remainingMs > 15_000) {
    await ctx.close()
    await adminCtx.close()
    test.skip(true, 'set QUIPU_REAUTH_WINDOW<=10s to test step-up expiry against real server')
  }

  // Create an agent first while we can, then wait for step-up window to expire.
  await page.getByRole('link', { name: 'Agents', exact: true }).click()
  await page.getByRole('button', { name: 'New agent' }).first().click()
  const newAgentDialog = page.getByRole('dialog', { name: 'New agent' })
  await newAgentDialog.getByLabel('Name').fill(`reauth-agent-${username}`)
  await newAgentDialog.getByRole('button', { name: 'Create' }).click()
  await expect(page.getByRole('heading', { level: 1, name: `reauth-agent-${username}` })).toBeVisible()

  // Wait for step-up window to expire.
  const waitPassword = Math.max(0, (me.reauth_expires_at ? Date.parse(me.reauth_expires_at) : 0) - Date.now()) + 400
  if (waitPassword > 0) await page.waitForTimeout(waitPassword)

  // Trigger a step-up-gated operation: creating an agent API key (password mode).
  await page.getByRole('button', { name: 'Generate key' }).click()
  await page.getByRole('dialog', { name: 'Generate key' }).getByRole('button', { name: 'Generate key' }).click()
  const reauthDialog = page.getByRole('dialog', { name: 'Confirm your identity' })
  await expect(reauthDialog.getByLabel('Current password')).toBeVisible()
  await reauthDialog.getByLabel('Current password').fill('wrong-password')
  await reauthDialog.getByRole('button', { name: 'Confirm' }).click()
  await expect(reauthDialog.locator('.field-error')).toBeVisible()
  await reauthDialog.getByLabel('Current password').fill(password)
  await reauthDialog.getByRole('button', { name: 'Confirm' }).click()
  await expect(reauthDialog).toBeHidden()
  await expect(page.getByLabel('API key', { exact: true })).toHaveValue(/^qp_/)
  await page.getByRole('button', { name: 'I have saved the key' }).click()

  // Now enrol 2FA, wait for step-up expiry, and verify TOTP step-up mode.
  await page.getByRole('link', { name: 'Settings' }).click()
  const mfaCard = page.getByRole('region', { name: 'Two-factor authentication' })
  await mfaCard.getByRole('button', { name: 'Set up two-factor authentication' }).click()
  await mfaCard.getByLabel('Current password').fill(password)
  await mfaCard.getByRole('button', { name: 'Continue' }).click()
  const secret = ((await mfaCard.getByTestId('totp-secret').textContent()) ?? '').replace(/\s/g, '')
  await mfaCard.getByLabel('Code from the app').fill(totp(secret))
  await mfaCard.getByRole('button', { name: 'Turn on' }).click()
  await mfaCard.getByRole('checkbox', { name: 'I have saved my recovery codes' }).check()
  await mfaCard.getByRole('button', { name: 'Done' }).click()
  await expect(mfaCard.getByText('On', { exact: true })).toBeVisible()

  const me2 = await page.evaluate(async () => (await fetch('/v1/auth/me')).json())
  const waitTotp = Math.max(0, (me2.reauth_expires_at ? Date.parse(me2.reauth_expires_at) : 0) - Date.now()) + 400
  if (waitTotp > 0) await page.waitForTimeout(waitTotp)

  // Trigger export download (GET /v1/export via requestBlob) -> TOTP step-up dialog!
  await page.getByRole('link', { name: 'Import / export' }).click()
  const exp = page.getByRole('region', { name: 'Export' })
  const dlPromise = page.waitForEvent('download')
  await exp.getByRole('button', { name: 'Download export' }).click()
  const totpDialog = page.getByRole('dialog', { name: 'Confirm your identity' })
  await expect(totpDialog.getByLabel('Authentication code')).toBeVisible()
  // Use next time step to avoid TOTP replay protection from enrolment.
  await totpDialog.getByLabel('Authentication code').fill(totp(secret, 1))
  await totpDialog.getByRole('button', { name: 'Confirm' }).click()
  await expect(totpDialog).toBeHidden()
  const dl = await dlPromise
  expect(dl.suggestedFilename()).toMatch(/^quipu-export-/)

  expect(errors).toEqual([])
  await ctx.close()
  await adminCtx.close()
})
