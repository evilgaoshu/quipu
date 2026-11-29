import { render } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter, useLocation } from 'react-router'
import { AppRoutes, createQueryClient, Providers } from '../App'
import type { Lang } from '../i18n'

export let currentLocation = ''

function LocationSpy() {
  const loc = useLocation()
  currentLocation = loc.pathname + loc.search
  return null
}

/** Renders the whole app at `route` against the MSW fake backend. */
export function renderApp(route: string, opts: { lang?: Lang } = {}) {
  const client = createQueryClient()
  client.setDefaultOptions({ queries: { ...client.getDefaultOptions().queries, retry: false } })
  const user = userEvent.setup()
  const utils = render(
    <Providers client={client} lang={opts.lang ?? 'en'}>
      <MemoryRouter initialEntries={[route]}>
        <LocationSpy />
        <AppRoutes />
      </MemoryRouter>
    </Providers>,
  )
  return { user, client, ...utils }
}
