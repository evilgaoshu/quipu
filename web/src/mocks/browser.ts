// Starts the MSW service worker in `--mode mock`. Only reachable through the
// @mocks/entry alias, so production builds never include it.
import { setupWorker } from 'msw/browser'
import { createDB, QUIPU_MOCK_DB } from './db'
import { createHandlers } from './handlers'

const SESSION_KEY = 'quipu-mock-session'

export async function startMocks(): Promise<void> {
  let loggedIn = false
  try {
    loggedIn = sessionStorage.getItem(SESSION_KEY) === '1'
  } catch {
    /* ignore */
  }
  const db = createDB({ loggedIn })
  // Persist only the login flag across reloads; data resets on reload.
  const session = db.session
  db.session = new Proxy(session, {
    set(target, prop, value) {
      ;(target as Record<string | symbol, unknown>)[prop] = value
      if (prop === 'loggedIn') {
        try {
          sessionStorage.setItem(SESSION_KEY, value ? '1' : '0')
        } catch {
          /* ignore */
        }
      }
      return true
    },
  })
  // Exposed for manual poking and e2e tests (e.g. simulating a concurrent edit).
  ;(window as unknown as Record<string, unknown>)[QUIPU_MOCK_DB] = db
  const worker = setupWorker(...createHandlers({ db, latency: 180 }))
  await worker.start({ onUnhandledRequest: 'bypass', quiet: true })
}
