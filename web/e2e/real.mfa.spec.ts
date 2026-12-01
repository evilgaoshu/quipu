// Account security against a real `quipu serve` (see real.spec.ts for how to
// run): a user created by an administrator must change the initial password,
// enrols in two-factor authentication from Settings, and then signs in with a
// TOTP code and with a recovery code. Works on its own user, so the admin
// account the other specs use is not affected.
import { createHmac } from 'node:crypto'
import { expect, test, type Page } from '@playwright/test'

const base = process.env.QUIPU_E2E_URL ?? ''
const admin = process.env.QUIPU_E2E_USER ?? 'admin'
const adminPassword = process.env.QUIPU_E2E_PASSWORD ?? ''
const shot = (page: Page, name: string) => page.screenshot({ path: `test-results/screens/mfa-${name}.png`, fullPage: true })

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

/** RFC 6238 TOTP (SHA-1, 6 digits, 30 s) for the step `offset` steps from now. */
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

test('forced password change, 2FA enrolment and 2FA sign-in', async ({ browser }) => {
  test.setTimeout(120_000)
  const username = `mfa-${Date.now().toString(36)}`
  const initial = `initial-${Math.random().toString(36).slice(2)}`
  const own = `own-${Math.random().toString(36).slice(2)}-pw`

  // The administrator creates the user with an initial password.
  const adminCtx = await browser.newContext()
  const adminPage = await adminCtx.newPage()
  await adminPage.addInitScript(() => localStorage.setItem('quipu-lang', 'en'))
  await signIn(adminPage, admin, adminPassword)
  await expect(adminPage.getByRole('heading', { level: 1, name: 'Memories' })).toBeVisible()
  const created = await adminPage.evaluate(
    async ([username, password]) => {
      const me = await (await fetch('/v1/auth/me')).json()
      const res = await fetch('/v1/users', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': me.csrf_token },
        body: JSON.stringify({ username, password }),
      })
      return { status: res.status, json: await res.json() }
    },
    [username, initial] as const,
  )
  expect(created.status).toBe(201)
  expect(created.json.must_change_password).toBe(true)

  const ctx = await browser.newContext()
  const page = await ctx.newPage()
  const errors: string[] = []
  page.on('pageerror', (e) => errors.push(String(e)))
  await page.addInitScript(() => localStorage.setItem('quipu-lang', 'en'))

  // First sign-in: only the password change is possible.
  await signIn(page, username, initial)
  await expect(page.getByRole('heading', { name: 'Choose a new password' })).toBeVisible()
  await shot(page, '01-forced-change')
  const blocked = await page.evaluate(async () => (await fetch('/v1/projects')).status)
  expect(blocked).toBe(403)
  await page.getByLabel('Current password').fill(initial)
  await page.getByLabel('New password', { exact: true }).fill(own)
  await page.getByLabel('Repeat the new password').fill(own)
  await page.getByRole('button', { name: 'Change password' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'Memories' })).toBeVisible()

  // Enrol from Settings.
  await page.getByRole('link', { name: 'Settings' }).click()
  const card = page.getByRole('region', { name: 'Two-factor authentication' })
  await card.getByRole('button', { name: 'Set up two-factor authentication' }).click()
  await card.getByLabel('Current password').fill(own)
  await card.getByRole('button', { name: 'Continue' }).click()
  await expect(card.getByRole('img', { name: 'QR code for your authenticator app' })).toBeVisible()
  await shot(page, '02-enrol')
  const secret = ((await card.getByTestId('totp-secret').textContent()) ?? '').replace(/\s/g, '')
  expect(secret).toMatch(/^[A-Z2-7]{32}$/)
  await card.getByLabel('Code from the app').fill(totp(secret))
  await card.getByRole('button', { name: 'Turn on' }).click()
  const codes = await card.getByRole('list', { name: 'Recovery codes' }).getByRole('listitem').allTextContents()
  expect(codes).toHaveLength(10)
  await shot(page, '03-recovery-codes')
  await card.getByRole('checkbox', { name: 'I have saved my recovery codes' }).check()
  await card.getByRole('button', { name: 'Done' }).click()
  await expect(card.getByText('On', { exact: true })).toBeVisible()

  // Sign out and back in with a TOTP code. The enrolment code's time step
  // cannot be used again (replay protection), so use the next step's code,
  // which the server accepts as clock drift.
  await page.getByRole('button', { name: 'Sign out', exact: true }).click()
  await signIn(page, username, own)
  await expect(page.getByRole('heading', { name: 'Two-factor authentication' })).toBeVisible()
  await page.getByLabel('Authentication code').fill('000000')
  await page.getByRole('button', { name: 'Verify' }).click()
  await expect(page.getByRole('alert')).toContainText('That code is not valid')
  await page.getByLabel('Authentication code').fill(totp(secret, 1))
  await page.getByRole('button', { name: 'Verify' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'Memories' })).toBeVisible()

  // And with a recovery code (once).
  await page.getByRole('button', { name: 'Sign out', exact: true }).click()
  await signIn(page, username, own)
  await page.getByLabel('Authentication code').fill(codes[0]!)
  await page.getByRole('button', { name: 'Verify' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'Memories' })).toBeVisible()
  await shot(page, '04-signed-in')

  // The administrator sees the 2FA badge and can reset it.
  await adminPage.goto(`${base}/users`)
  const row = adminPage.getByRole('row').filter({ hasText: username })
  await expect(row.getByText('2FA', { exact: true })).toBeVisible()
  await row.getByRole('button', { name: `Reset two-factor authentication of ${username}` }).click()
  await adminPage.getByRole('dialog').getByRole('button', { name: 'Reset 2FA' }).click()
  await expect(row.getByText('2FA', { exact: true })).toBeHidden()

  expect(errors).toEqual([])
  await ctx.close()
  await adminCtx.close()
})
