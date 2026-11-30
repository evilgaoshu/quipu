// v0.3 pages against a real `quipu serve` (run by scripts/e2e-real.sh).
// Simulates a Claude Code session through the hooks endpoint so the server
// logs injections (with dropped candidates and the prompt threshold), a
// transcript hit and an extraction run, then checks the statistics page, the
// injection log, relations, decay settings and the stale filter.
import { expect, test, type Page } from '@playwright/test'

const base = process.env.QUIPU_E2E_URL ?? ''
const password = process.env.QUIPU_E2E_PASSWORD ?? ''
const user = process.env.QUIPU_E2E_USER ?? 'admin'
const llm = Boolean(process.env.QUIPU_E2E_EMBEDDING)
const REPO = 'github.com/example/stats-e2e'
const shot = (page: Page, name: string) => page.screenshot({ path: `test-results/screens/real-v03-${name}.png`, fullPage: true })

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

/** The figure of a stat tile. */
const tile = (page: Page, region: string, label: string) =>
  page.getByRole('region', { name: region, exact: true }).locator('.tile').filter({ has: page.locator('dt', { hasText: new RegExp(`^${label}$`) }) }).locator('.tile-value')

test('statistics, injection details, relations and decay against the real server', async ({ page, request }) => {
  test.setTimeout(240_000)
  const errors: string[] = []
  page.on('pageerror', (e) => errors.push(String(e)))
  page.on('console', (m) => {
    if (m.type() === 'error' && !m.text().startsWith('Failed to load resource')) errors.push(m.text())
  })
  await page.addInitScript(() => localStorage.setItem('quipu-lang', 'en'))
  await login(page)

  // ---- a bound project with one auto slot, so a session start drops candidates ----
  const proj = await api(page, 'POST', '/v1/projects', { name: 'stats-e2e', bindings: [{ type: 'git_remote', pattern: REPO }] })
  expect(proj.status).toBe(201)
  const projectId: string = proj.json.project.id
  const put = await api(page, 'PUT', `/v1/projects/${projectId}/settings`, {
    inject_budget_tokens: 1500, prompt_budget_tokens: 800, auto_inject_limit: 1, extraction: 'on', agent_write_review: false, inject_trust: 'any', decay: 'flag', decay_days: 90,
  })
  expect(put.status).toBe(200)
  const mem = async (content: string, kind: string, mode: string, scope?: unknown) => {
    const r = await api(page, 'POST', `/v1/projects/${projectId}/memories`, { content, kind, mode, ...(scope ? { scope } : {}) })
    expect(r.status).toBe(201)
    return r.json.id as string
  }
  const configId = await mem('The stats-e2e service reads its settings from config/stats.toml.', 'fact', 'auto', { repos: [REPO] })
  const deployId = await mem('Deploy stats-e2e with make deploy after the canary has been green for an hour.', 'procedure', 'auto', { repos: [REPO] })
  const lintId = await mem('Run make lint in stats-e2e before opening a pull request.', 'procedure', 'auto', { repos: [REPO] })

  const agent = await api(page, 'POST', '/v1/agents', { name: 'stats-agent', harness: 'claude-code' })
  const key = await api(page, 'POST', `/v1/agents/${agent.json.id}/keys`, { name: 'e2e' })
  expect(key.status).toBe(201)
  expect((await api(page, 'PUT', `/v1/agents/${agent.json.id}/grants`, { grants: [{ project_id: projectId, perms: ['read', 'inject', 'write', 'update'] }] })).status).toBe(200)
  if (llm) {
    await expect.poll(async () => (await api(page, 'GET', '/v1/index/status')).json.pending, { timeout: 90_000, intervals: [500, 1000, 2000] }).toBe(0)
  }

  // ---- the simulated session ----------------------------------------------------------
  const hook = async (body: Record<string, unknown>) => {
    const res = await request.post(`${base}/v1/hooks/claude-code`, {
      headers: { Authorization: `Bearer ${key.json.key}` },
      data: { session_id: 'e2e-stats-1', transcript_path: '', cwd: '/work/stats-e2e', ...body, quipu: { client: 'e2e', repo: REPO, branch: 'main', root: '/work/stats-e2e', ...((body.quipu as object) ?? {}) } },
    })
    expect(res.status()).toBe(200)
    return res.json()
  }
  const start = await hook({ hook_event_name: 'SessionStart', source: 'startup' })
  expect(start.injected).toBeGreaterThan(0)
  const injectedAtStart = [configId, deployId, lintId].find((id) => JSON.stringify(start.output).includes(id))!
  expect(injectedAtStart).toBeTruthy()
  const prompt = await hook({ hook_event_name: 'UserPromptSubmit', prompt: 'how do we deploy stats-e2e with make deploy' })
  // The assistant cites the memory injected at session start: a transcript hit.
  await hook({
    hook_event_name: 'Stop',
    quipu: {
      transcript: true,
      offset_from: 0,
      offset_to: 300,
      messages: [
        { role: 'user', content: 'how do we deploy stats-e2e with make deploy' },
        { role: 'assistant', content: `Following [m:${injectedAtStart}], I will check the configuration first and then deploy.` },
      ],
    },
  })
  await hook({
    hook_event_name: 'SessionEnd',
    reason: 'exit',
    quipu: {
      transcript: true,
      offset_from: 300,
      offset_to: 600,
      messages: [
        { role: 'user', content: 'From now on, always tag stats-e2e releases with a v prefix, like v1.2.3.' },
        { role: 'assistant', content: 'Understood: release tags for stats-e2e get a v prefix.' },
      ],
    },
  })

  // ---- injection log: dropped candidates, threshold, hit, summaries ---------------------------
  const sid = (await api(page, 'GET', '/v1/sessions')).json.items.find((s: { agent_name: string }) => s.agent_name === 'stats-agent').id as string
  const detail = (await api(page, 'GET', `/v1/sessions/${sid}`)).json
  const startLog = detail.injection_log.find((i: { event: string }) => i.event === 'session-start')
  expect(startLog.details.dropped.map((d: { reason: string }) => d.reason)).toContain('limit')
  expect(startLog.memories[injectedAtStart].hit.via).toBe('transcript')
  await page.goto(`${base}/injections/${sid}`)
  const log = page.getByRole('region', { name: 'Injections' })
  await expect(log.getByRole('link', { name: /stats-e2e/ }).first()).toBeVisible()
  await expect(log.getByText('Used (transcript)')).toBeVisible()
  await log.getByText(/more candidates? (was|were) left out/).first().click()
  await expect(log.getByText("Over the project's limit on auto memories per injection.").first()).toBeVisible()
  if (prompt.injected) await expect(log.getByText(/Vector matches needed a cosine similarity of at least 0\.\d+/).first()).toBeVisible()
  await shot(page, '01-session')

  // ---- extraction (needs the LLM) ----------------------------------------------------------
  let runs = 0
  if (llm) {
    for (let i = 0; i < 40 && !runs; i++) {
      runs = (await api(page, 'GET', `/v1/sessions/${sid}`)).json.extraction_runs.length
      if (!runs) await page.waitForTimeout(2000)
    }
    if (!runs) test.info().annotations.push({ type: 'note', description: 'extraction run did not finish within 80 s' })
  }

  // ---- statistics page --------------------------------------------------------------------------
  await page.getByRole('link', { name: 'Statistics' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'Statistics' })).toBeVisible()
  await expect(tile(page, 'Memories', 'Memories')).not.toHaveText('0')
  await expect(tile(page, 'Injections', 'Injections')).not.toHaveText('0')
  await expect(tile(page, 'Injections', 'Hit rate')).not.toHaveText('0%')
  await expect(page.getByText(/through MCP within 2 hours/)).toBeVisible()
  const top = page.getByRole('table', { name: 'Most injected memories' })
  await expect(top.getByRole('link', { name: /stats-e2e/ }).first()).toBeVisible()
  if (runs) await expect(tile(page, 'Extraction and model usage', 'Extraction runs')).not.toHaveText('0')
  // Admin without a project filter: provider calls (embedding queries at least, when configured).
  if (llm) await expect(page.getByRole('region', { name: 'Provider calls (whole instance)' })).toBeVisible()
  await shot(page, '02-stats')

  // Filter to the project: the URL and the numbers follow.
  await page.locator('.project-picker summary').click()
  // click, not check: the box follows the URL, which updates in a transition.
  await page.getByRole('checkbox', { name: 'stats-e2e', exact: true }).click()
  await expect(page).toHaveURL(new RegExp(`project=${projectId}`))
  await expect(page.getByRole('checkbox', { name: 'stats-e2e', exact: true })).toBeChecked()
  await expect(tile(page, 'Memories', 'Memories')).toHaveText(/^[1-9]/)
  await page.keyboard.press('Escape')
  await page.getByRole('radio', { name: '7 days' }).click()
  await expect(page).toHaveURL(/days=7/)
  await shot(page, '03-stats-filtered')

  // ---- relations ---------------------------------------------------------------------------------
  await page.goto(`${base}/memories/${deployId}`)
  const rel = page.getByRole('region', { name: 'Relations' })
  await rel.getByLabel('Relation', { exact: true }).selectOption('supersedes')
  await rel.getByLabel('Find a memory', { exact: true }).fill(lintId)
  await rel.getByRole('button', { name: 'Find' }).click()
  await expect(rel.getByRole('radio', { name: /make lint/ })).toBeChecked()
  await rel.getByRole('button', { name: 'Replace it' }).click()
  await expect(rel.getByText('Replaces', { exact: true })).toBeVisible()
  await page.goto(`${base}/memories/${lintId}`)
  await expect(page.getByText('Superseded', { exact: true })).toBeVisible()
  await expect(page.getByRole('region', { name: 'Relations' }).getByText('Replaced by', { exact: true })).toBeVisible()
  await shot(page, '04-relations')

  // ---- decay settings and the stale filter -------------------------------------------------------
  await page.goto(`${base}/projects/${projectId}`)
  const settings = page.getByRole('region', { name: 'Injection and extraction' })
  await settings.getByRole('radio', { name: /^Demote/ }).check()
  await settings.getByLabel('Stale after (days)').fill('30')
  await settings.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByText('Settings saved')).toBeVisible()
  expect((await api(page, 'GET', `/v1/projects/${projectId}/settings`)).json).toMatchObject({ decay: 'demote', decay_days: 30 })
  await page.goto(`${base}/memories?stale=true`)
  await expect(page.getByLabel('Stale', { exact: true })).toHaveValue('true')

  expect(errors).toEqual([])
})
