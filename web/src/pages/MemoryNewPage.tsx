import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useState, type FormEvent } from 'react'
import { Link, useNavigate } from 'react-router'
import { memories } from '../api/endpoints'
import { qk } from '../api/queries'
import { MemoryFields, validateDraft, type MemoryDraft } from '../components/MemoryFields'
import { useToast } from '../components/Toast'
import { Empty, ErrorState, PageHeader } from '../components/ui'
import { useI18n } from '../i18n'
import { useCurrentProject } from '../lib/currentProject'
import { cleanScope, fieldError, isFieldError } from '../lib/util'
import { useTitle } from '../lib/useTitle'

export function MemoryNewPage() {
  const { t } = useI18n()
  useTitle(t('memoryNew.title'))
  const { project, projectId } = useCurrentProject()
  const navigate = useNavigate()
  const qc = useQueryClient()
  const toast = useToast()
  const [draft, setDraft] = useState<MemoryDraft>({ content: '', kind: 'fact', mode: 'auto', repos: '', paths: '', tags: '' })
  const [touched, setTouched] = useState(false)

  const create = useMutation({
    mutationFn: () => {
      const scope = cleanScope(draft)
      return memories.create(projectId!, {
        content: draft.content.trim(),
        kind: draft.kind,
        mode: draft.mode,
        ...(Object.keys(scope).length ? { scope } : {}),
      })
    },
    onSuccess: (res) => {
      const m = res.memory
      void qc.invalidateQueries({ queryKey: qk.memoriesAll })
      qc.setQueryData(qk.memory(m.id), m)
      if (res.kind === 'review') {
        void qc.invalidateQueries({ queryKey: qk.reviewsAll })
        toast(t('memoryNew.pendingReview'), 'info')
      } else {
        toast(t('memoryNew.created'))
      }
      navigate(`/memories/${m.id}`)
    },
  })

  if (!project) {
    return (
      <>
        <PageHeader title={t('memoryNew.title')} />
        <Empty title={t('memories.noProject.title')}>{t('memories.noProject.body')}</Empty>
      </>
    )
  }

  const error = (touched ? validateDraft(t, draft) : undefined) ?? fieldError(t, create.error, 'content')
  function submit(e: FormEvent) {
    e.preventDefault()
    setTouched(true)
    if (validateDraft(t, draft)) return
    create.mutate()
  }

  return (
    <>
      <PageHeader title={t('memoryNew.title')}>
        <p className="muted">{t('memoryNew.inProject', { project: project.name })}</p>
      </PageHeader>
      <form className="card form-card" onSubmit={submit} noValidate>
        <MemoryFields draft={draft} onChange={setDraft} contentError={error} autoFocus disabled={Boolean(project.archived_at)} />
        {create.isError && !isFieldError(create.error, ['content']) ? <ErrorState error={create.error} /> : null}
        <div className="form-actions">
          <Link to="/memories" className="btn">
            {t('common.cancel')}
          </Link>
          <button type="submit" className="btn btn-primary" disabled={create.isPending || Boolean(project.archived_at)}>
            {create.isPending ? t('common.creating') : t('memoryNew.submit')}
          </button>
        </div>
      </form>
    </>
  )
}
