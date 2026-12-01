import { QueryClient, QueryClientProvider, useQueryClient } from '@tanstack/react-query'
import { lazy, Suspense, useEffect, type ComponentType, type ReactNode } from 'react'
import { BrowserRouter, Navigate, Route, Routes, useLocation, useNavigate } from 'react-router'
import { isApiError, setUnauthenticatedHandler } from './api/client'
import { qk, useMe } from './api/queries'
import { DemoBanner } from './components/DemoBanner'
import { Layout } from './components/Layout'
import { ReauthBridge } from './components/ReauthDialog'
import { ToastProvider } from './components/Toast'
import { ErrorState, Loading } from './components/ui'
import { I18nProvider, type Lang } from './i18n'
import { CurrentProjectProvider } from './lib/currentProject'
import { ThemeProvider } from './lib/theme'
import { LoginPage } from './pages/LoginPage'
import { NotFoundPage } from './pages/MiscPages'

// Pages load on demand so the first paint only needs the shell (the login
// page and the 404 page stay in the main chunk).
const page = <K extends string>(load: () => Promise<Record<K, ComponentType>>, name: K) =>
  lazy(() => load().then((m) => ({ default: m[name] })))
const AccountSetupPage = page(() => import('./pages/AccountSecurity'), 'AccountSetupPage')
const AgentDetailPage = page(() => import('./pages/AgentDetailPage'), 'AgentDetailPage')
const AgentsPage = page(() => import('./pages/AgentsPage'), 'AgentsPage')
const AuditPage = page(() => import('./pages/AuditPage'), 'AuditPage')
const ImportExportPage = page(() => import('./pages/ImportExportPage'), 'ImportExportPage')
const InjectionsPage = page(() => import('./pages/InjectionsPage'), 'InjectionsPage')
const InvitePage = page(() => import('./pages/InvitePage'), 'InvitePage')
const MemoriesPage = page(() => import('./pages/MemoriesPage'), 'MemoriesPage')
const MemoryDetailPage = page(() => import('./pages/MemoryDetailPage'), 'MemoryDetailPage')
const MemoryNewPage = page(() => import('./pages/MemoryNewPage'), 'MemoryNewPage')
const ProjectDetailPage = page(() => import('./pages/ProjectDetailPage'), 'ProjectDetailPage')
const ProjectsPage = page(() => import('./pages/ProjectsPage'), 'ProjectsPage')
const ReviewsPage = page(() => import('./pages/ReviewsPage'), 'ReviewsPage')
const SessionPage = page(() => import('./pages/SessionPage'), 'SessionPage')
const SettingsPage = page(() => import('./pages/SettingsPage'), 'SettingsPage')
const StatsPage = page(() => import('./pages/StatsPage'), 'StatsPage')
const TeamDetailPage = page(() => import('./pages/TeamDetailPage'), 'TeamDetailPage')
const TeamsPage = page(() => import('./pages/TeamsPage'), 'TeamsPage')
const UsersPage = page(() => import('./pages/UsersPage'), 'UsersPage')

export function createQueryClient(): QueryClient {
  return new QueryClient({
    defaultOptions: {
      queries: {
        staleTime: 10_000,
        refetchOnWindowFocus: false,
        retry: (count, err) => !(isApiError(err) && err.status >= 400 && err.status < 500) && count < 2,
      },
      mutations: { retry: false },
    },
  })
}

/** Sends the user to /login whenever any request answers 401. */
function AuthBridge() {
  const qc = useQueryClient()
  const navigate = useNavigate()
  const location = useLocation()
  useEffect(() => {
    setUnauthenticatedHandler(() => {
      qc.setQueryData(qk.me, null)
      if (location.pathname !== '/login' && !location.pathname.startsWith('/invite/')) {
        const next = location.pathname + location.search
        navigate(`/login?next=${encodeURIComponent(next)}`, { replace: true })
      }
    })
    return () => setUnauthenticatedHandler(null)
  }, [qc, navigate, location.pathname, location.search])
  return null
}

function RequireAuth({ children }: { children: ReactNode }) {
  const me = useMe()
  const location = useLocation()
  if (me.isPending) return <Loading />
  if (me.isError) {
    return (
      <div className="center-page">
        <ErrorState error={me.error} onRetry={() => void me.refetch()} />
      </div>
    )
  }
  if (!me.data) {
    const next = location.pathname + location.search
    return <Navigate to={`/login?next=${encodeURIComponent(next)}`} replace />
  }
  // Forced password change / two-factor enrolment: nothing else until done.
  if (me.data.required_actions?.length) {
    return (
      <Suspense fallback={<Loading />}>
        <AccountSetupPage />
      </Suspense>
    )
  }
  return <>{children}</>
}

export function AppRoutes() {
  return (
    <div className="app-frame">
      <AuthBridge />
      <DemoBanner />
      <Routes>
        <Route path="/login" element={<LoginPage />} />
        <Route
          path="/invite/:code"
          element={
            <Suspense fallback={<Loading />}>
              <InvitePage />
            </Suspense>
          }
        />
        <Route
          element={
            <RequireAuth>
              <CurrentProjectProvider>
                <Layout />
              </CurrentProjectProvider>
            </RequireAuth>
          }
        >
          <Route index element={<Navigate to="/memories" replace />} />
          <Route path="memories" element={<MemoriesPage />} />
          <Route path="memories/new" element={<MemoryNewPage />} />
          <Route path="memories/:id" element={<MemoryDetailPage />} />
          <Route path="reviews" element={<ReviewsPage />} />
          <Route path="agents" element={<AgentsPage />} />
          <Route path="agents/:id" element={<AgentDetailPage />} />
          <Route path="projects" element={<ProjectsPage />} />
          <Route path="projects/:id" element={<ProjectDetailPage />} />
          <Route path="injections" element={<InjectionsPage />} />
          <Route path="injections/:id" element={<SessionPage />} />
          <Route path="teams" element={<TeamsPage />} />
          <Route path="teams/:id" element={<TeamDetailPage />} />
          <Route path="users" element={<UsersPage />} />
          <Route path="audit" element={<AuditPage />} />
          <Route path="import-export" element={<ImportExportPage />} />
          <Route path="settings" element={<SettingsPage />} />
          <Route path="stats" element={<StatsPage />} />
          <Route path="*" element={<NotFoundPage />} />
        </Route>
      </Routes>
      <ReauthBridge />
    </div>
  )
}

export function Providers({ children, client, lang }: { children: ReactNode; client: QueryClient; lang?: Lang }) {
  return (
    <QueryClientProvider client={client}>
      <ThemeProvider>
        <I18nProvider {...(lang ? { initial: lang } : {})}>
          <ToastProvider>{children}</ToastProvider>
        </I18nProvider>
      </ThemeProvider>
    </QueryClientProvider>
  )
}

const queryClient = createQueryClient()

export function App() {
  return (
    <Providers client={queryClient}>
      <BrowserRouter>
        <AppRoutes />
      </BrowserRouter>
    </Providers>
  )
}
