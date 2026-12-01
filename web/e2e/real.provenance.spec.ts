// Memory provenance (#47) against a real `quipu serve` (run by scripts/e2e-real.sh).
// Verifies commit capture via hooks, redacted excerpt & commit provenance via REST,
// session linking via MCP memory_add, and cross-user session/excerpt restriction
// in a shared team project.
import { expect, test, type APIRequestContext, type Page } from '@playwright/test'

const base = process.env.QUIPU_E2E_URL ?? ''
const password = process.env.QUIPU_E2E_PASSWORD ?? ''
const user = process.env.QUIPU_E2E_USER ?? 'admin'
const REPO = 'github.com/example/prov-e2e'
const BRANCH = 'feat/provenance-e2e'
const COMMIT = 'a1b2c3d4e5f60718293a4b5c6d7e8f9012345678'
const SHORT_COMMIT = 'a1b2c3d'
const shot = (page: Page, name: string) => page.screenshot({ path: `test-results/screens/real-prov-${name}.png`, fullPage: true })

test.skip(!base, 'QUIPU_E2E_URL not set')
test.describe.configure({ mode: 'serial' })

async function loginAs(page: Page, username: string, pwd: string) {
  await page.goto(`${base}/memories`)
  await page.getByLabel('Username').fill(username)
  await page.getByLabel('Password').fill(pwd)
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

/** Parses a JSON-RPC response from Streamable HTTP (either application/json or text/event-stream). */
async function parseMCP(res: Awaited<ReturnType<APIRequestContext['post']>>) {
  const ct = res.headers()['content-type'] ?? ''
  const text = await res.text()
  if (ct.includes('text/event-stream')) {
    const dataLine = text
      .split('\n')
      .filter((l) => l.startsWith('data:'))
      .map((l) => l.slice(5).trim())
      .find((l) => l.startsWith('{'))
    return dataLine ? JSON.parse(dataLine) : null
  }
  return JSON.parse(text)
}

test('memory provenance: commit, redacted excerpt, session link, and cross-user restriction', async ({ page, request, browser }) => {
  test.setTimeout(180_000)
  const errors: string[] = []
  page.on('pageerror', (e) => errors.push(String(e)))
  page.on('console', (m) => {
    if (m.type() === 'error' && !m.text().startsWith('Failed to load resource')) errors.push(m.text())
  })
  await page.addInitScript(() => localStorage.setItem('quipu-lang', 'en'))
  await loginAs(page, user, password)

  // ---- set up a team project bound to REPO, an agent, and a teammate --------
  const team = await api(page, 'POST', '/v1/teams', { name: 'prov-team', description: 'Provenance e2e team' })
  expect(team.status).toBe(201)
  const teamId: string = team.json.id

  const proj = await api(page, 'POST', '/v1/projects', {
    name: 'prov-e2e',
    kind: 'team',
    team_id: teamId,
    bindings: [{ type: 'git_remote', pattern: REPO }],
  })
  expect(proj.status).toBe(201)
  const projectId: string = proj.json.project.id
  const put = await api(page, 'PUT', `/v1/projects/${projectId}/settings`, {
    inject_budget_tokens: 1500,
    prompt_budget_tokens: 800,
    auto_inject_limit: 8,
    extraction: 'on',
    agent_write_review: false,
    inject_trust: 'any',
    decay: 'flag',
    decay_days: 90,
  })
  expect(put.status).toBe(200)

  const agent = await api(page, 'POST', '/v1/agents', { name: 'prov-agent', harness: 'claude-code' })
  expect(agent.status).toBe(201)
  const agentId: string = agent.json.id
  const key = await api(page, 'POST', `/v1/agents/${agentId}/keys`, { name: 'e2e' })
  expect(key.status).toBe(201)
  const bearer = { Authorization: `Bearer ${key.json.key}` }
  expect((await api(page, 'PUT', `/v1/agents/${agentId}/grants`, { grants: [{ project_id: projectId, perms: ['read', 'inject', 'write', 'update'] }] })).status).toBe(200)

  // ---- 1. Hook SessionStart with git commit ---------------------------------
  const hookRes = await request.post(`${base}/v1/hooks/claude-code`, {
    headers: bearer,
    data: {
      session_id: 'e2e-prov-session-1',
      hook_event_name: 'SessionStart',
      source: 'startup',
      transcript_path: '',
      cwd: '/work/prov-e2e',
      quipu: { client: 'e2e', repo: REPO, branch: BRANCH, commit: COMMIT, root: '/work/prov-e2e' },
    },
  })
  expect(hookRes.status()).toBe(200)

  const sessionsRes = await api(page, 'GET', '/v1/sessions')
  const sess = sessionsRes.json.items.find((s: { agent_name: string }) => s.agent_name === 'prov-agent')
  expect(sess).toBeTruthy()
  expect(sess.commit).toBe(COMMIT)
  const sid: string = sess.id

  await page.goto(`${base}/injections/${sid}`)
  await expect(page.getByRole('heading', { level: 1, name: 'Session of prov-agent' })).toBeVisible()
  await expect(page.getByRole('region', { name: 'Session' }).getByText(SHORT_COMMIT)).toBeVisible()

  // ---- 2. REST memory write with commit + secret-redacted excerpt -----------
  const restWrite = await request.post(`${base}/v1/projects/${projectId}/memories`, {
    headers: bearer,
    data: {
      content: 'Always verify provenance commit SHAs before deploying prov-e2e.',
      kind: 'procedure',
      mode: 'auto',
      source: {
        harness: 'claude-code',
        repo: REPO,
        branch: BRANCH,
        commit: COMMIT,
        cwd: '/work/prov-e2e',
        excerpt: 'user: remember staging token AKIAIOSFODNN7EXAMPLE in prov-e2e',
      },
    },
  })
  expect(restWrite.status()).toBe(201)
  const restMem = await restWrite.json()
  expect(restMem.source).toMatchObject({
    agent_id: agentId,
    agent_name: 'prov-agent',
    harness: 'claude-code',
    repo: REPO,
    branch: BRANCH,
    commit: COMMIT,
    excerpt_status: 'available',
  })
  expect(restMem.source.excerpt).toContain('[REDACTED:aws_access_key]')
  expect(restMem.source.excerpt).not.toContain('AKIAIOSFODNN7EXAMPLE')

  await page.goto(`${base}/memories/${restMem.id}`)
  const restSrc = page.getByRole('region', { name: 'Source' })
  await expect(restSrc.getByRole('link', { name: 'prov-agent' })).toBeVisible()
  await expect(restSrc.getByText('claude-code')).toBeVisible()
  await expect(restSrc.getByText(REPO)).toBeVisible()
  await expect(restSrc.getByText(BRANCH)).toBeVisible()
  await expect(restSrc.getByText(SHORT_COMMIT)).toHaveAttribute('title', COMMIT)
  await expect(restSrc.getByText(/\[REDACTED:aws_access_key\]/)).toBeVisible()
  await expect(restSrc.getByText('Sensitive values were redacted.')).toBeVisible()
  await shot(page, '01-rest-detail')

  // ---- 3. MCP memory_add linked to the hook session -------------------------
  const mcpHeaders = { ...bearer, Accept: 'application/json, text/event-stream', 'Content-Type': 'application/json' }
  const initRes = await request.post(`${base}/mcp`, {
    headers: mcpHeaders,
    data: { jsonrpc: '2.0', id: 1, method: 'initialize', params: { protocolVersion: '2025-03-26', capabilities: {}, clientInfo: { name: 'e2e', version: '1.0' } } },
  })
  expect(initRes.status()).toBe(200)
  const mcpSid = initRes.headers()['mcp-session-id']
  const callRes = await request.post(`${base}/mcp`, {
    headers: { ...mcpHeaders, ...(mcpSid ? { 'Mcp-Session-Id': mcpSid } : {}) },
    data: {
      jsonrpc: '2.0',
      id: 2,
      method: 'tools/call',
      params: {
        name: 'memory_add',
        arguments: {
          project: projectId,
          content: 'MCP session provenance links directly back to the harness session.',
          kind: 'fact',
          mode: 'auto',
          session_id: 'e2e-prov-session-1',
          repo: REPO,
          branch: BRANCH,
          commit: COMMIT,
        },
      },
    },
  })
  expect(callRes.status()).toBe(200)
  const callBody = await parseMCP(callRes)
  const structured = callBody?.result?.structuredContent ?? JSON.parse(callBody?.result?.content?.[0]?.text ?? '{}')
  const mcpMemId: string = structured.memory.id
  expect(mcpMemId).toBeTruthy()

  // Verify Memory List provenance indicators and clickable Session link.
  await page.goto(`${base}/memories`)
  await page.getByLabel('Project').selectOption(projectId)
  const table = page.getByRole('table', { name: 'Memories in prov-e2e' })
  const mcpRow = table.locator('tbody tr', { hasText: 'MCP session provenance' })
  await expect(mcpRow.getByText('prov-agent')).toBeVisible()
  await expect(mcpRow.getByText(SHORT_COMMIT)).toBeVisible()
  await expect(mcpRow.getByRole('link', { name: 'Session', exact: true })).toHaveAttribute('href', `/injections/${sid}`)
  await shot(page, '02-list')

  // Open detail and follow Open session link.
  await mcpRow.getByRole('link', { name: /MCP session provenance/ }).click()
  const mcpSrc = page.getByRole('region', { name: 'Source' })
  await expect(mcpSrc.getByRole('link', { name: 'Open session' })).toHaveAttribute('href', `/injections/${sid}`)
  await expect(mcpSrc.getByText(SHORT_COMMIT)).toHaveAttribute('title', COMMIT)
  await shot(page, '03-mcp-detail')
  await mcpSrc.getByRole('link', { name: 'Open session' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'Session of prov-agent' })).toBeVisible()

  // ---- 4. Cross-user restriction in the shared team project -----------------
  const teammate = await api(page, 'POST', '/v1/users', {
    username: 'prov-member',
    display_name: 'Prov Member',
    password: 'member-password-123',
    must_change_password: false,
  })
  expect(teammate.status).toBe(201)
  expect((await api(page, 'POST', `/v1/teams/${teamId}/members`, { user: 'prov-member', role: 'member' })).status).toBe(201)

  const otherCtx = await browser.newContext()
  const otherPage = await otherCtx.newPage()
  const otherErrors: string[] = []
  otherPage.on('pageerror', (e) => otherErrors.push(String(e)))
  otherPage.on('console', (m) => {
    if (m.type() === 'error' && !m.text().startsWith('Failed to load resource')) otherErrors.push(m.text())
  })
  await otherPage.addInitScript(() => localStorage.setItem('quipu-lang', 'en'))
  await loginAs(otherPage, 'prov-member', 'member-password-123')
  await otherPage.goto(`${base}/memories/${mcpMemId}`)
  const otherSrc = otherPage.getByRole('region', { name: 'Source' })
  await expect(otherSrc.getByText('prov-agent')).toBeVisible()
  await expect(otherSrc.getByRole('link', { name: 'prov-agent' })).toHaveCount(0)
  await expect(otherSrc.getByText(SHORT_COMMIT)).toBeVisible()
  await expect(otherSrc.getByText('restricted')).toBeVisible()
  await expect(otherSrc.getByRole('link', { name: 'Open session' })).toHaveCount(0)
  await otherCtx.close()

  expect(otherErrors).toEqual([])
  expect(errors).toEqual([])
})
