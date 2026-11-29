import { useMemo } from 'react'
import { useI18n } from '../i18n'
import { diffText, hasChanges } from '../lib/diff'

/** Inline word diff of two texts. Deleted text is struck through, inserted text underlined. */
export function DiffView({ before, after, label }: { before: string; after: string; label?: string }) {
  const { t } = useI18n()
  const segs = useMemo(() => diffText(before, after), [before, after])
  if (!hasChanges(segs)) return <p className="muted">{t('history.noChanges')}</p>
  return (
    <div className="diff" role="group" aria-label={label}>
      {segs.map((s, i) =>
        s.op === 'equal' ? (
          <span key={i}>{s.text}</span>
        ) : s.op === 'delete' ? (
          <del key={i}>
            <span className="sr-only">{t('diff.removed')} </span>
            {s.text}
            <span className="sr-only"> ({t('diff.end')})</span>
          </del>
        ) : (
          <ins key={i}>
            <span className="sr-only">{t('diff.added')} </span>
            {s.text}
            <span className="sr-only"> ({t('diff.end')})</span>
          </ins>
        ),
      )}
    </div>
  )
}
