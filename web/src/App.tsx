import { QueryClient, QueryClientProvider, useQueryClient } from '@tanstack/react-query'
import { useEffect, type ReactNode } from 'react'
import { BrowserRouter, Navigate, Route, Routes, useLocation, useNavigate } from 'react-router'
import { isApiError, setUnauthenticatedHandler } from './api/client'
import { qk, useMe } from './api/queries'
import { Layout, SOON } from './components/Layout'
import { ToastProvider } from './components/Toast'
import { ErrorState, Loading } from './components/ui'
import { I18nProvider, type Lang } from './i18n'
import { CurrentProjectProvider } from './lib/currentProject'
import { ThemeProvider } from './lib/theme'
import { AgentDetailPage } from './pages/AgentDetailPage'
import { AgentsPage } from './pages/AgentsPage'
import { AuditPage } from './pages/AuditPage'
import { ImportExportPage } from './pages/ImportExportPage'
import { InjectionsPage } from './pages/InjectionsPage'
import { InvitePage } from './pages/InvitePage'
import { ComingSoonPage, NotFoundPage } from './pages/MiscPages'
import { LoginPage } from './pages/LoginPage'
import { MemoriesPage } from './pages/MemoriesPage'
import { MemoryDetailPage } from './pages/MemoryDetailPage'
import { MemoryNewPage } from './pages/MemoryNewPage'
import { ProjectDetailPage } from './pages/ProjectDetailPage'
import { ProjectsPage } from './pages/ProjectsPage'
import { ReviewsPage } from './pages/ReviewsPage'
import { SessionPage } from './pages/SessionPage'
import { SettingsPage } from './pages/SettingsPage'
import { TeamDetailPage } from './pages/TeamDetailPage'
import { TeamsPage } from './pages/TeamsPage'
import { UsersPage } from './pages/UsersPage'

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
  return <>{children}</>
}

export function AppRoutes() {
  return (
    <>
      <AuthBridge />
      <Routes>
        <Route path="/login" element={<LoginPage />} />
        <Route path="/invite/:code" element={<InvitePage />} />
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
          {SOON.map((s) => (
            <Route key={s.slug} path={s.slug} element={<ComingSoonPage feature={s.key} />} />
          ))}
          <Route path="*" element={<NotFoundPage />} />
        </Route>
      </Routes>
    </>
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
