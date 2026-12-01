import { http, HttpResponse } from 'msw'
import { describe, expect, it, vi } from 'vitest'
import { server, testDB } from '../test/server'
import { ApiError, buildURL, getAll, getCsrfToken, request, setCsrfToken, setReauthHandler, setUnauthenticatedHandler, toPage } from './client'
import { auth, importExport, memories, normalizeProject, projects, settings } from './endpoints'

describe('api client', () => {
  it('builds query strings, skipping empty values', () => {
    expect(buildURL('/v1/x', { a: 'b', c: undefined, d: '', e: 3 })).toBe('/v1/x?a=b&e=3')
    expect(buildURL('/v1/x', {})).toBe('/v1/x')
  })

  it('stores the CSRF token from login and sends it on mutations', async () => {
    testDB.session.loggedIn = false
    let seen: string | null = null
    server.events.on('request:start', ({ request }) => {
      if (request.method === 'POST' && request.url.endsWith('/confirm')) seen = request.headers.get('X-CSRF-Token')
    })
    await auth.login({ username: 'admin', password: 'quipu' })
    const id = testDB.memories[2]!.id
    await memories.confirm(id)
    expect(seen).toBe('csrf-mock-token')
    server.events.removeAllListeners()
  })

  it('recovers from csrf_failed by refreshing the token once', async () => {
    setCsrfToken('stale-token')
    const seen: (string | null)[] = []
    server.events.on('request:start', ({ request }) => {
      if (request.url.endsWith('/confirm')) seen.push(request.headers.get('X-CSRF-Token'))
    })
    await expect(memories.confirm(testDB.memories[2]!.id)).resolves.toMatchObject({ trust: 'human' })
    expect(seen).toEqual(['stale-token', 'csrf-mock-token'])
    expect(getCsrfToken()).toBe('csrf-mock-token')
    server.events.removeAllListeners()
  })

  it('surfaces csrf_failed when the token cannot be refreshed', async () => {
    setCsrfToken('stale-token')
    server.use(http.get('/v1/auth/me', () => HttpResponse.json({ principal: {} })))
    await expect(memories.confirm(testDB.memories[2]!.id)).rejects.toMatchObject({ status: 403, code: 'csrf_failed' })
  })

  it('parses Retry-After on 429', async () => {
    server.use(http.post('/v1/auth/login', () => HttpResponse.json({ error: { code: 'rate_limited', message: 'slow down' } }, { status: 429, headers: { 'Retry-After': '12' } })))
    const err = (await auth.login({ username: 'a', password: 'b' }).catch((e: unknown) => e)) as ApiError
    expect(err.isRateLimited).toBe(true)
    expect(err.retryAfter).toBe(12)
  })

  it('maps the error envelope to ApiError', async () => {
    const err = await request('GET', '/v1/memories/nope').catch((e: unknown) => e)
    expect(err).toBeInstanceOf(ApiError)
    expect(err).toMatchObject({ status: 404, code: 'not_found', message: 'memory not found' })
  })

  it('exposes error.field for validation errors', async () => {
    server.use(http.post('/v1/teams', () => HttpResponse.json({ error: { code: 'invalid_argument', message: 'name must not be empty', field: 'name' } }, { status: 400 })))
    const err = (await request('POST', '/v1/teams', { body: { name: '' } }).catch((e: unknown) => e)) as ApiError
    expect(err.field).toBe('name')
    const plain = (await request('GET', '/v1/memories/nope').catch((e: unknown) => e)) as ApiError
    expect(plain.field).toBeUndefined()
  })

  it('uploads imports as the raw body with options in the query, and builds export URLs', async () => {
    setCsrfToken('csrf-mock-token')
    const report = { format: 'mem0', dry_run: true, total: 0, created: 0, updated: 0, unchanged: 0, duplicates: 0, skipped: 0, errors: 0, redacted: 0, projects_created: [], items: [] }
    const spy = vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response(JSON.stringify(report), { status: 200, headers: { 'Content-Type': 'application/json' } }))
    try {
      const rep = await importExport.importFile(new Blob(['[]'], { type: 'application/json' }), { format: 'mem0', dry_run: true }, 'memories.json')
      expect(rep.dry_run).toBe(true)
      const [url, init] = spy.mock.calls[0]!
      const u = new URL(String(url))
      expect(u.pathname).toBe('/v1/import')
      expect(u.searchParams.get('format')).toBe('mem0')
      expect(u.searchParams.get('dry_run')).toBe('true')
      expect(u.searchParams.get('filename')).toBe('memories.json')
      const headers = init?.headers as Record<string, string>
      expect(headers['Content-Type']).toBe('application/json')
      expect(headers['X-CSRF-Token']).toBe('csrf-mock-token')
      expect(new TextDecoder().decode(init?.body as ArrayBuffer)).toBe('[]')
    } finally {
      spy.mockRestore()
    }
    expect(importExport.exportURL({ format: 'markdown', project_ids: ['a', 'b'] })).toBe('/v1/export?format=markdown&project_id=a%2Cb')
  })

  it('falls back to a status-derived code when the body is not the envelope', async () => {
    server.use(http.get('/v1/broken', () => new HttpResponse('upstream exploded', { status: 502 })))
    const err = (await request('GET', '/v1/broken').catch((e: unknown) => e)) as ApiError
    expect(err.status).toBe(502)
    expect(err.code).toBe('internal')
  })

  it('calls the unauthenticated handler on 401, except for opted-out calls', async () => {
    const onAuth = vi.fn()
    setUnauthenticatedHandler(onAuth)
    testDB.session.loggedIn = false
    await expect(auth.me()).resolves.toBeNull()
    expect(onAuth).not.toHaveBeenCalled()
    await expect(projects.list()).rejects.toMatchObject({ status: 401 })
    expect(onAuth).toHaveBeenCalledTimes(1)
  })

  it('follows next_cursor across pages', async () => {
    let calls = 0
    server.use(
      http.get('/v1/things', ({ request }) => {
        calls++
        const cursor = new URL(request.url).searchParams.get('cursor')
        return HttpResponse.json(cursor ? { items: [3], next_cursor: '' } : { items: [1, 2], next_cursor: 'c1' })
      }),
    )
    await expect(getAll<number>('/v1/things')).resolves.toEqual([1, 2, 3])
    expect(calls).toBe(2)
  })

  it('normalises list envelopes and flattens ProjectAccess', async () => {
    expect(toPage({ items: [1], next_cursor: 'x' })).toEqual({ items: [1], next_cursor: 'x' })
    expect(toPage({ items: [1] })).toEqual({ items: [1] })
    expect(normalizeProject({ project: { id: 'p', name: 'n' } as never, perms: ['read'], can_manage: false })).toMatchObject({
      id: 'p',
      name: 'n',
      perms: ['read'],
      can_manage: false,
    })
    const list = await projects.list()
    expect(list[0]).toMatchObject({ name: 'quipu', can_manage: true })
  })

  it('reports 202 writes as pending review', async () => {
    setCsrfToken('csrf-mock-token')
    const m = testDB.memories[0]!
    const review = { id: 'r1', project_id: m.project_id, op: 'update', proposer: { type: 'agent', id: 'a' }, reason: '', status: 'pending', created_at: '' }
    server.use(http.patch('/v1/memories/:id', () => HttpResponse.json({ memory: m, review }, { status: 202 })))
    await expect(memories.update(m.id, { content: 'x' })).resolves.toMatchObject({ kind: 'review', memory: { id: m.id }, review: { id: 'r1' } })
  })

  it('reports 409 on a stale expected_version', async () => {
    setCsrfToken('csrf-mock-token')
    const m = testDB.memories[0]!
    const err = (await memories.update(m.id, { content: 'x', reason: '', expected_version: m.version - 1 }).catch((e: unknown) => e)) as ApiError
    expect(err.isConflict).toBe(true)
  })

  it('intercepts 403 reauth_required, runs handler once for concurrent requests, and retries transparently', async () => {
    setCsrfToken('csrf-mock-token')
    const cur = testDB.webSessions.find((s) => s.id === testDB.currentWebSessionId)!
    delete cur.reauthenticated_at
    const handler = vi.fn(async (methods: string[]) => {
      expect(methods).toEqual(['password'])
      await auth.reauth({ password: 'quipu' })
      return true
    })
    setReauthHandler(handler)
    const [prov, sec] = await Promise.all([settings.getProviders(), request<{ require_2fa: boolean }>('GET', '/v1/settings/security')])
    expect(handler).toHaveBeenCalledTimes(1)
    expect(prov.llm.provider).toBe('openai')
    expect(sec.require_2fa).toBe(false)
  })

  it('rejects cleanly without hanging when reauth is cancelled, and distinguishes isReauthRequired from isForbidden', async () => {
    const cur = testDB.webSessions.find((s) => s.id === testDB.currentWebSessionId)!
    delete cur.reauthenticated_at
    const handler = vi.fn(async () => false)
    setReauthHandler(handler)
    const err = (await settings.getProviders().catch((e: unknown) => e)) as ApiError
    expect(handler).toHaveBeenCalledTimes(1)
    expect(err).toBeInstanceOf(ApiError)
    expect(err.status).toBe(403)
    expect(err.code).toBe('reauth_required')
    expect(err.isReauthRequired).toBe(true)
    expect(err.isForbidden).toBe(false)
    expect(err.methods).toEqual(['password'])
  })

  it('does not loop infinitely if the server still answers reauth_required after retry', async () => {
    const cur = testDB.webSessions.find((s) => s.id === testDB.currentWebSessionId)!
    delete cur.reauthenticated_at
    const handler = vi.fn(async () => true) // claims success without calling /v1/auth/reauth
    setReauthHandler(handler)
    await expect(settings.getProviders()).rejects.toMatchObject({ status: 403, code: 'reauth_required' })
    expect(handler).toHaveBeenCalledTimes(1)
  })

  it('intercepts 403 reauth_required on requestBlob (export download) and retries', async () => {
    setCsrfToken('csrf-mock-token')
    const cur = testDB.webSessions.find((s) => s.id === testDB.currentWebSessionId)!
    delete cur.reauthenticated_at
    const handler = vi.fn(async () => {
      await auth.reauth({ password: 'quipu' })
      return true
    })
    setReauthHandler(handler)
    const res = await importExport.download({ format: 'quipu-jsonl' })
    expect(handler).toHaveBeenCalledTimes(1)
    expect(res.filename).toMatch(/^quipu-export-.*\.jsonl$/)
    expect(res.blob.size).toBeGreaterThan(0)
  })
})
