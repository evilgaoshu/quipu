// v0.2 pages against a real `quipu serve` (run by scripts/e2e-real.sh).
// Simulates a Claude Code session through POST /v1/hooks/claude-code (session
// start + prompt), so the injection log shows real injections, then walks the
// team, invitation, user, import/export, promotion and audit pages.
import { expect, test, type Page } from '@playwright/test'

const base = process.env.QUIPU_E2E_URL ?? ''
const password = process.env.QUIPU_E2E_PASSWORD ?? ''
const user = process.env.QUIPU_E2E_USER ?? 'admin'
const embedding = Boolean(process.env.QUIPU_E2E_EMBEDDING)
const REPO = 'github.com/example/hooks-e2e'
const shot = (page: Page, name: string) => page.screenshot({ path: `test-results/screens/real-v02-${name}.png`, fullPage: true })

test.skip(!base, 'QUIPU_E2E_URL not set')
test.describe.configure({ mode: 'serial' })

async function login(page: Page) {
  await page.goto(`${base}/memories`)
  await page.getByLabel('Username').fill(user)
  await page.getByLabel('Password').fill(password)
  await page.getByRole('button', { name: 'Sign in' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'Memories' })).toBeVisible()
}

/** Calls the API with the page's session cookie and CSRF token. */
async function api<T = any>(page: Page, method: string, path: string, body?: unknown): Promise<{ status: number; json: T }> {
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

test('injection log, teams, invitations, users, import/export and audit against the real server', async ({ page, request, browser }) => {
  test.setTimeout(240_000)
  const errors: string[] = []
  page.on('pageerror', (e) => errors.push(String(e)))
  page.on('console', (m) => {
    if (m.type() === 'error' && !m.text().startsWith('Failed to load resource')) errors.push(m.text())
  })
  await page.addInitScript(() => localStorage.setItem('quipu-lang', 'en'))
  await login(page)

  // ---- set up a bound project, memories and an agent through the API --------
  const proj = await api(page, 'POST', '/v1/projects', { name: 'hooks-e2e', bindings: [{ type: 'git_remote', pattern: REPO }] })
  expect(proj.status).toBe(201)
  const projectId: string = proj.json.project.id
  // One auto memory at session start, so the other one is left for the prompt.
  const settings = await api(page, 'PUT', `/v1/projects/${projectId}/settings`, {
    inject_budget_tokens: 1500, prompt_budget_tokens: 800, auto_inject_limit: 1, extraction: 'on', agent_write_review: false, inject_trust: 'any',
  })
  expect(settings.status).toBe(200)
  const mem = async (content: string, kind: string, mode: string, scope?: unknown) => {
    const r = await api(page, 'POST', `/v1/projects/${projectId}/memories`, { content, kind, mode, ...(scope ? { scope } : {}) })
    expect(r.status).toBe(201)
    return r.json.id as string
  }
  await mem('Never commit directly to main; open a pull request and wait for CI.', 'preference', 'pinned')
  await mem('The hooks-e2e service reads its configuration from config/hooks.toml.', 'fact', 'auto', { repos: [REPO] })
  const migrateId = await mem('Run database migrations with make migrate against a throwaway Postgres container.', 'procedure', 'auto')

  const agent = await api(page, 'POST', '/v1/agents', { name: 'hooks-agent', harness: 'claude-code' })
  expect(agent.status).toBe(201)
  const key = await api(page, 'POST', `/v1/agents/${agent.json.id}/keys`, { name: 'e2e' })
  expect(key.status).toBe(201)
  const grants = await api(page, 'PUT', `/v1/agents/${agent.json.id}/grants`, { grants: [{ project_id: projectId, perms: ['read', 'inject', 'write', 'update'] }] })
  expect(grants.status).toBe(200)

  if (embedding) {
    // Wait for the new memories to be embedded so the prompt search is hybrid.
    await expect
      .poll(async () => (await api(page, 'GET', '/v1/index/status')).json.pending, { timeout: 90_000, intervals: [500, 1000, 2000] })
      .toBe(0)
  }

  // ---- simulate a Claude Code session through the hooks endpoint ---------------
  const hook = async (body: Record<string, unknown>) => {
    const res = await request.post(`${base}/v1/hooks/claude-code`, {
      headers: { Authorization: `Bearer ${key.json.key}` },
      data: { session_id: 'e2e-session-1', transcript_path: '', cwd: '/work/hooks-e2e', ...body, quipu: { client: 'e2e', repo: REPO, branch: 'main', root: '/work/hooks-e2e', ...((body.quipu as object) ?? {}) } },
    })
    expect(res.status()).toBe(200)
    return res.json()
  }
  const start = await hook({ hook_event_name: 'SessionStart', source: 'startup' })
  expect(start.injected).toBeGreaterThan(0)
  expect(JSON.stringify(start.output)).toContain('quipu-memories')
  const prompt = await hook({ hook_event_name: 'UserPromptSubmit', prompt: 'run database migrations with make migrate' })
  expect(prompt.injected).toBeGreaterThan(0)
  expect(JSON.stringify(prompt.output)).toContain(migrateId)
  await hook({
    hook_event_name: 'SessionEnd',
    reason: 'exit',
    quipu: {
      transcript: true,
      offset_from: 0,
      offset_to: 200,
      messages: [
        { role: 'user', content: 'From now on, always run make lint before committing in this repository.' },
        { role: 'assistant', content: 'Understood: I will run make lint before every commit here.' },
      ],
    },
  })

  // ---- the injection log in the UI ----------------------------------------------
  await page.getByRole('link', { name: 'Injection log', exact: true }).click()
  const sessions = page.getByRole('table', { name: 'Agent sessions' })
  await expect(sessions.getByText(`${REPO}@main`)).toBeVisible()
  await shot(page, '01-sessions')
  await sessions.getByRole('link', { name: /Session of hooks-agent/ }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'Session of hooks-agent' })).toBeVisible()
  const log = page.getByRole('region', { name: 'Injections' })
  await expect(log.getByRole('heading', { level: 3 }).filter({ hasText: 'Session start' })).toContainText('2 memories')
  await expect(log.getByText('Pinned: injected at every session start where its scope matches.')).toBeVisible()
  await expect(log.getByText('Its project is bound to this repository, so it comes first.')).toBeVisible()
  await expect(log.getByText('Its scope names this repository.')).toBeVisible()
  await expect(log.getByText('1 more candidate was left out by the token budget or the auto-inject limit.')).toBeVisible()
  await expect(log.getByText(/tokens used/).first()).toBeVisible()
  await expect(log.locator('blockquote', { hasText: 'run database migrations with make migrate' })).toBeVisible()
  await expect(log.getByText(embedding ? /Semantically similar to the prompt: cosine similarity 0\.\d+|Contains every keyword of the prompt/ : /Contains every keyword of the prompt/)).toBeVisible()
  await shot(page, '02-session')
  await log.getByRole('link', { name: /Run database migrations with make migrate/ }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'Memory' })).toBeVisible()
  await expect(page.getByLabel('Content')).toHaveValue(/make migrate/)

  // ---- teams, team project, invitation ------------------------------------------
  await page.getByRole('link', { name: 'Teams' }).click()
  await page.getByRole('button', { name: 'New team' }).first().click()
  await page.getByRole('dialog').getByLabel('Name').fill('e2e-team')
  await page.getByRole('dialog').getByRole('button', { name: 'Create' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'e2e-team' })).toBeVisible()
  await expect(page.getByText('The last owner cannot be demoted or removed. Make someone else an owner first.')).toBeVisible()
  await page.getByRole('button', { name: 'Invite someone' }).click()
  await page.getByRole('dialog').getByLabel('Role').selectOption('member')
  await page.getByRole('dialog').getByRole('button', { name: 'Create invitation' }).click()
  const inviteURL = await page.getByLabel('Invitation link').inputValue()
  expect(inviteURL).toMatch(/\/invite\/qi_/)
  await shot(page, '03-invite')
  await page.getByRole('button', { name: 'Done' }).click()
  await page.getByRole('link', { name: 'New team project' }).click()
  await page.getByRole('dialog').getByLabel('Name').fill('e2e-handbook')
  await page.getByRole('dialog').getByRole('button', { name: 'Create' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'e2e-handbook' })).toBeVisible()
  await shot(page, '04-team-project')

  // ---- promotion -----------------------------------------------------------------
  await page.goto(`${base}/memories/${migrateId}`)
  await page.getByRole('button', { name: 'Promote to a team' }).click()
  await page.getByRole('dialog').getByRole('button', { name: 'Promote' }).click()
  await expect(page.getByText('Promoted to e2e-handbook')).toBeVisible()
  await expect(page.getByRole('link', { name: 'memory in hooks-e2e' })).toBeVisible()
  await shot(page, '05-promoted')

  // ---- users -----------------------------------------------------------------------
  await page.getByRole('link', { name: 'Users' }).click()
  await page.getByRole('button', { name: 'New user' }).click()
  await page.getByRole('dialog').getByLabel('Username').fill('e2e-user')
  await page.getByRole('dialog').getByLabel(/Password/).fill('e2e-user-password')
  await page.getByRole('dialog').getByRole('button', { name: 'Create' }).click()
  await expect(page.getByText('User e2e-user created')).toBeVisible()
  await page.getByRole('button', { name: 'Disable e2e-user' }).click()
  await page.getByRole('dialog').getByRole('button', { name: 'Disable' }).click()
  await expect(page.getByRole('button', { name: 'Enable e2e-user' })).toBeVisible()
  await page.getByRole('button', { name: 'Enable e2e-user' }).click()
  await expect(page.getByRole('button', { name: 'Disable e2e-user' })).toBeVisible()
  await shot(page, '06-users')

  // ---- import (dry run, then confirm) and export ----------------------------------------
  await page.getByRole('link', { name: 'Import / export' }).click()
  const imp = page.getByRole('region', { name: 'Import' })
  const md = '# notes\n\n## Decisions\n\n- Releases are cut from main every Friday.\n\n## Facts\n\n- The staging key is AKIAIOSFODNN7EXAMPLE and rotates monthly.\n- Run database migrations with make migrate against a throwaway Postgres container.\n'
  await imp.getByLabel('File').setInputFiles({ name: 'notes.md', mimeType: 'text/markdown', buffer: Buffer.from(md) })
  await imp.getByLabel('Format').selectOption('markdown')
  await imp.getByLabel('Import into').selectOption({ label: 'hooks-e2e (Personal)' })
  await imp.getByRole('button', { name: 'Preview import' }).click()
  await expect(imp.getByText('Nothing has been saved yet.', { exact: false })).toBeVisible()
  const stat = (name: string) => imp.locator('dt', { hasText: new RegExp(`^${name}$`) }).locator('xpath=following-sibling::dd[1]')
  await expect(stat('Records')).toHaveText('3')
  await expect(stat('New')).toHaveText('2')
  await expect(stat('Duplicates')).toHaveText('1')
  await expect(stat('Redacted')).toHaveText('1')
  await shot(page, '07-import-preview')
  await imp.getByRole('button', { name: 'Import 2 memories' }).click()
  await expect(page.getByText('2 memories imported')).toBeVisible()
  const listed = await api(page, 'GET', `/v1/projects/${projectId}/memories?q=staging`)
  expect(listed.json.items[0].content).toContain('[REDACTED:aws_access_key]')
  expect(listed.json.items[0].content).not.toContain('AKIAIOSFODNN7EXAMPLE')

  const exp = page.getByRole('region', { name: 'Export' })
  await exp.getByRole('checkbox', { name: 'hooks-e2e', exact: true }).check()
  await exp.getByRole('radio', { name: /Markdown/ }).check()
  const [download] = await Promise.all([page.waitForEvent('download'), exp.getByRole('button', { name: 'Download export' }).click()])
  expect(download.suggestedFilename()).toMatch(/\.md$/)

  // ---- audit log --------------------------------------------------------------------
  await page.getByRole('link', { name: 'Audit log' }).click()
  await page.getByLabel('Action').fill('team.')
  await page.getByRole('button', { name: 'Apply' }).click()
  const audit = page.getByRole('table', { name: 'Audit log' })
  await expect(audit.getByText('Create team').first()).toBeVisible()
  await expect(audit.getByText('Create invitation')).toBeVisible()
  await expect(audit.getByText('Promote memory')).toBeHidden()
  await shot(page, '08-audit')
  await page.getByLabel('Action').fill('import')
  await page.getByRole('button', { name: 'Apply' }).click()
  await expect(audit.getByText('Import', { exact: true })).toBeVisible()

  // ---- extraction (needs the LLM; reported when the run finished in time) ------------
  if (embedding) {
    const sid = (await api(page, 'GET', '/v1/sessions')).json.items.find((s: { agent_name: string }) => s.agent_name === 'hooks-agent').id
    let runs = 0
    for (let i = 0; i < 30 && !runs; i++) {
      runs = (await api(page, 'GET', `/v1/sessions/${sid}`)).json.extraction_runs.length
      if (!runs) await page.waitForTimeout(2000)
    }
    if (runs) {
      await page.goto(`${base}/injections/${sid}`)
      const ex = page.getByRole('region', { name: 'Extraction runs' })
      await expect(ex.getByText(/^(Done|Failed|Skipped)$/).first()).toBeVisible()
      await shot(page, '09-extraction')
    } else {
      test.info().annotations.push({ type: 'note', description: 'extraction run did not finish within 60 s' })
    }
  }

  // ---- the public invitation page, signed out -------------------------------------
  const guest = await browser.newContext()
  const invitee = await guest.newPage()
  await invitee.addInitScript(() => localStorage.setItem('quipu-lang', 'en'))
  await invitee.goto(`${base}${new URL(inviteURL).pathname}`)
  await expect(invitee.getByRole('heading', { name: 'Join e2e-team' })).toBeVisible()
  await expect(invitee.getByText(user, { exact: true })).toBeVisible()
  await invitee.screenshot({ path: 'test-results/screens/real-v02-10-invite-page.png', fullPage: true })
  await invitee.getByLabel('Username').fill('e2e-invitee')
  await invitee.getByLabel('Password', { exact: true }).fill('invitee-password')
  await invitee.getByLabel('Confirm password').fill('invitee-password')
  await invitee.getByRole('button', { name: 'Create account and join' }).click()
  await expect(invitee.getByRole('heading', { level: 1, name: 'e2e-team' })).toBeVisible()
  await expect(invitee.getByText('You: Member')).toBeVisible()
  // The invitation is used up.
  await invitee.goto(`${base}${new URL(inviteURL).pathname}`)
  await expect(invitee.getByRole('heading', { name: 'This invitation cannot be used' })).toBeVisible()
  await guest.close()

  expect(errors).toEqual([])
})
