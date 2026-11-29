import { createContext, useCallback, useContext, useMemo, useState, type ReactNode } from 'react'
import type { ProjectWithPerms } from '../api/types'
import { useProjects } from '../api/queries'

const STORAGE_KEY = 'quipu-project'

interface CurrentProject {
  projectId: string | undefined
  project: ProjectWithPerms | undefined
  projects: ProjectWithPerms[]
  loading: boolean
  setProjectId: (id: string) => void
}

const Ctx = createContext<CurrentProject | null>(null)

function readStored(): string | undefined {
  try {
    return localStorage.getItem(STORAGE_KEY) ?? undefined
  } catch {
    return undefined
  }
}

export function CurrentProjectProvider({ children }: { children: ReactNode }) {
  const { data, isLoading } = useProjects()
  const [chosen, setChosen] = useState<string | undefined>(readStored)

  const setProjectId = useCallback((id: string) => {
    setChosen(id)
    try {
      localStorage.setItem(STORAGE_KEY, id)
    } catch {
      /* ignore */
    }
  }, [])

  const value = useMemo<CurrentProject>(() => {
    const projects = data ?? []
    const valid = projects.find((p) => p.id === chosen)
    const fallback = projects.find((p) => !p.archived_at) ?? projects[0]
    const project = valid ?? fallback
    return { projectId: project?.id, project, projects, loading: isLoading, setProjectId }
  }, [data, chosen, isLoading, setProjectId])

  return <Ctx.Provider value={value}>{children}</Ctx.Provider>
}

export function useCurrentProject(): CurrentProject {
  const v = useContext(Ctx)
  if (!v) throw new Error('useCurrentProject outside CurrentProjectProvider')
  return v
}
