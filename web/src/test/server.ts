import { setupServer } from 'msw/node'
import { createDB } from '../mocks/db'
import { createHandlers } from '../mocks/handlers'

/** Shared fake backend for tests. Reset in place before each test (setup.ts). */
export const testDB = createDB({ loggedIn: true })
export const server = setupServer(...createHandlers({ db: testDB, latency: 0 }))

export function resetDB(opts: { loggedIn?: boolean } = { loggedIn: true }): void {
  Object.assign(testDB, createDB(opts))
}
