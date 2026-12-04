import '@testing-library/jest-dom/vitest'
import { cleanup, configure } from '@testing-library/react'
import { afterAll, afterEach, beforeAll, beforeEach } from 'vitest'
import { setCsrfToken, setReauthHandler, setUnauthenticatedHandler } from '../api/client'
import { resetDB, server } from './server'

// Pages are lazy-loaded; the first import of a page in a cold worker can take
// longer than the default 1 s of findBy*/waitFor.
configure({ asyncUtilTimeout: 3000 })

beforeAll(() => server.listen({ onUnhandledRequest: 'error' }))
beforeEach(() => {
  resetDB()
  localStorage.clear()
  sessionStorage.clear()
  window.history.replaceState(null, '', '/')
  setCsrfToken(null)
  setUnauthenticatedHandler(null)
  setReauthHandler(null)
})
afterEach(() => {
  cleanup()
  server.resetHandlers()
})
afterAll(() => server.close())
