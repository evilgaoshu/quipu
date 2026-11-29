import '@testing-library/jest-dom/vitest'
import { cleanup } from '@testing-library/react'
import { afterAll, afterEach, beforeAll, beforeEach } from 'vitest'
import { setCsrfToken, setUnauthenticatedHandler } from '../api/client'
import { resetDB, server } from './server'

beforeAll(() => server.listen({ onUnhandledRequest: 'error' }))
beforeEach(() => {
  resetDB()
  localStorage.clear()
  setCsrfToken(null)
  setUnauthenticatedHandler(null)
})
afterEach(() => {
  cleanup()
  server.resetHandlers()
})
afterAll(() => server.close())
