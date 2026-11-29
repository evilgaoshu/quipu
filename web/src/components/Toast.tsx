import { createContext, useCallback, useContext, useRef, useState, type ReactNode } from 'react'
import { useI18n } from '../i18n'

type Tone = 'ok' | 'error' | 'info'
interface ToastItem {
  id: number
  text: string
  tone: Tone
}

type ToastFn = (text: string, tone?: Tone) => void
const Ctx = createContext<ToastFn | null>(null)

export function ToastProvider({ children }: { children: ReactNode }) {
  const { t } = useI18n()
  const [items, setItems] = useState<ToastItem[]>([])
  const seq = useRef(0)

  const dismiss = useCallback((id: number) => setItems((xs) => xs.filter((x) => x.id !== id)), [])
  const toast = useCallback<ToastFn>(
    (text, tone = 'ok') => {
      const id = ++seq.current
      setItems((xs) => [...xs.slice(-3), { id, text, tone }])
      setTimeout(() => dismiss(id), tone === 'error' ? 8000 : 4000)
    },
    [dismiss],
  )

  return (
    <Ctx.Provider value={toast}>
      {children}
      <div className="toasts" role="region" aria-label={t('toast.region')}>
        <div aria-live="polite" aria-atomic="false">
          {items.map((x) => (
            <div key={x.id} className={`toast toast-${x.tone}`} role={x.tone === 'error' ? 'alert' : 'status'}>
              <span>{x.text}</span>
              <button type="button" className="toast-x" onClick={() => dismiss(x.id)} aria-label={t('toast.dismiss')}>
                ×
              </button>
            </div>
          ))}
        </div>
      </div>
    </Ctx.Provider>
  )
}

export function useToast(): ToastFn {
  const v = useContext(Ctx)
  if (!v) throw new Error('useToast outside ToastProvider')
  return v
}
