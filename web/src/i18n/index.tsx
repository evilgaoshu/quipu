import { createContext, useCallback, useContext, useEffect, useMemo, useState, type ReactNode } from 'react'
import { en, type MessageKey } from './en'
import { zh } from './zh'

export type Lang = 'en' | 'zh'
export type { MessageKey }
export type Vars = Record<string, string | number>

const dictionaries: Record<Lang, Record<MessageKey, string>> = { en, zh }
const STORAGE_KEY = 'quipu-lang'

export function detectLang(): Lang {
  try {
    const stored = localStorage.getItem(STORAGE_KEY)
    if (stored === 'en' || stored === 'zh') return stored
  } catch {
    /* storage unavailable */
  }
  const nav = typeof navigator !== 'undefined' ? navigator.language || '' : ''
  return /^zh\b/i.test(nav) ? 'zh' : 'en'
}

export function hasMessageKey(key: string): key is MessageKey {
  return Object.prototype.hasOwnProperty.call(en, key)
}

export function translate(lang: Lang, key: MessageKey, vars?: Vars): string {
  const s = dictionaries[lang][key] ?? en[key] ?? key
  if (!vars) return s
  return s.replace(/\{(\w+)\}/g, (m, name: string) => (name in vars ? String(vars[name]) : m))
}

export interface I18n {
  lang: Lang
  locale: string
  setLang: (l: Lang) => void
  t: (key: MessageKey, vars?: Vars) => string
  formatDate: (iso: string | undefined) => string
  formatRelative: (iso: string | undefined) => string
  formatNumber: (n: number) => string
}

const Ctx = createContext<I18n | null>(null)

const UNITS: [Intl.RelativeTimeFormatUnit, number][] = [
  ['year', 365 * 24 * 3600],
  ['month', 30 * 24 * 3600],
  ['week', 7 * 24 * 3600],
  ['day', 24 * 3600],
  ['hour', 3600],
  ['minute', 60],
  ['second', 1],
]

export function I18nProvider({ children, initial }: { children: ReactNode; initial?: Lang }) {
  const [lang, setLangState] = useState<Lang>(() => initial ?? detectLang())

  useEffect(() => {
    document.documentElement.setAttribute('lang', lang === 'zh' ? 'zh-CN' : 'en')
  }, [lang])

  const setLang = useCallback((l: Lang) => {
    setLangState(l)
    try {
      localStorage.setItem(STORAGE_KEY, l)
    } catch {
      /* ignore */
    }
  }, [])

  const value = useMemo<I18n>(() => {
    const locale = lang === 'zh' ? 'zh-CN' : 'en'
    const dateFmt = new Intl.DateTimeFormat(locale, { dateStyle: 'medium', timeStyle: 'short' })
    const rel = new Intl.RelativeTimeFormat(locale, { numeric: 'auto' })
    const num = new Intl.NumberFormat(locale)
    return {
      lang,
      locale,
      setLang,
      t: (key, vars) => translate(lang, key, vars),
      formatDate: (iso) => {
        if (!iso) return ''
        const d = new Date(iso)
        return Number.isNaN(d.getTime()) ? iso : dateFmt.format(d)
      },
      formatRelative: (iso) => {
        if (!iso) return ''
        const d = new Date(iso)
        if (Number.isNaN(d.getTime())) return iso
        const diff = (d.getTime() - Date.now()) / 1000
        const abs = Math.abs(diff)
        for (const [unit, secs] of UNITS) {
          if (abs >= secs || unit === 'second') return rel.format(Math.round(diff / secs), unit)
        }
        return dateFmt.format(d)
      },
      formatNumber: (n) => num.format(n),
    }
  }, [lang, setLang])

  return <Ctx.Provider value={value}>{children}</Ctx.Provider>
}

export function useI18n(): I18n {
  const v = useContext(Ctx)
  if (!v) throw new Error('useI18n outside I18nProvider')
  return v
}
