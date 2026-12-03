// Safe i18n label helpers for API/domain enum values. Every helper looks up
// a prefixed translation key and gracefully falls back to the raw server value
// when an unknown future value appears.

import { hasMessageKey, type I18n } from './index'

type Translate = I18n['t']

/** Translates a candidate key if it exists in the dictionary, otherwise returns undefined. */
function tryKey(t: Translate, key: string): string | undefined {
  return hasMessageKey(key) ? t(key) : undefined
}

/** Translates `${prefix}.${value}` when defined, otherwise returns `value`. */
export function labelByPrefix(t: Translate, prefix: string, value: string | undefined | null): string {
  if (!value) return ''
  return tryKey(t, `${prefix}.${value}`) ?? value
}

export const labelKind = (t: Translate, v: string): string => labelByPrefix(t, 'kind', v)
export const labelMode = (t: Translate, v: string): string => labelByPrefix(t, 'mode', v)
export const labelModeHelp = (t: Translate, v: string): string | undefined => {
  const key = `mode.${v}.help`
  return hasMessageKey(key) ? t(key) : undefined
}
export const labelTrust = (t: Translate, v: string): string => labelByPrefix(t, 'trust', v)
export const labelTrustTitle = (t: Translate, v: string): string | undefined => {
  const key = `trust.${v}.title`
  return hasMessageKey(key) ? t(key) : undefined
}
export const labelStatus = (t: Translate, v: string): string => labelByPrefix(t, 'status', v)
export const labelPerm = (t: Translate, v: string): string => labelByPrefix(t, 'perm', v)
export const labelRole = (t: Translate, v: string): string => labelByPrefix(t, 'role', v)
export const labelProjectKind = (t: Translate, v: string): string => labelByPrefix(t, 'projectKind', v)
export const labelActorType = (t: Translate, v: string): string => labelByPrefix(t, 'actor', v)
export const labelVersionOp = (t: Translate, v: string): string => labelByPrefix(t, 'op', v)
export const labelReviewAction = (t: Translate, v: string): string => labelByPrefix(t, 'review.action', v)
export const labelReviewStatus = (t: Translate, v: string): string => labelByPrefix(t, 'review.status', v)
export const labelDecayMode = (t: Translate, v: string): string => labelByPrefix(t, 'decay', v)
export const labelInviteState = (t: Translate, v: string): string => labelByPrefix(t, 'invites.state', v)
export const labelBindingType = (t: Translate, v: string): string => labelByPrefix(t, 'binding.type', v)
export const labelImportFormat = (t: Translate, v: string): string => labelByPrefix(t, 'io.format', v)
export const labelImportStatus = (t: Translate, v: string): string => labelByPrefix(t, 'io.status', v)
export const labelExtractionStatus = (t: Translate, v: string): string => labelByPrefix(t, 'run.status', v)
export const labelExtractionAction = (t: Translate, v: string): string => labelByPrefix(t, 'run.action', v)
export const labelExtractionOp = (t: Translate, v: string): string => labelByPrefix(t, 'run.op', v)
export const labelProviderName = (t: Translate, v: string): string => labelByPrefix(t, 'provider', v)
export const labelProviderSource = (t: Translate, v: string): string => labelByPrefix(t, 'provider.source', v)
export const labelIndexSpaceStatus = (t: Translate, v: string): string => labelByPrefix(t, 'index.space', v)
export const labelSearchMode = (t: Translate, v: string): string => labelByPrefix(t, 'search.mode', v)
export const labelHitVia = (t: Translate, v: string): string => labelByPrefix(t, 'hit.via', v)
export const labelRedactionType = (t: Translate, v: string): string => labelByPrefix(t, 'redact', v)
export const labelAuditTargetType = (t: Translate, v: string): string => labelByPrefix(t, 'audit.targetType', v)
export const labelAuditAction = (t: Translate, v: string): string => labelByPrefix(t, 'audit.action', v)
export const labelAuditMetaKey = (t: Translate, v: string): string => labelByPrefix(t, 'audit.meta', v)

/** Translates known server-generated extraction policy notes, falling back to the raw note. */
export function labelExtractionNote(t: Translate, raw: string): string {
  const parts = raw.split(/;\s*/).map((part) => {
    const s = part.trim()
    if (s === 'project reviews extracted memories') return t('run.note.projectReviews')
    if (s === 'contains a secret') return t('run.note.containsSecret')
    if (s === 'identical memory exists') return t('run.note.identical')
    if (s === 'update does not change the content') return t('run.note.noChange')
    const dup = /^possible duplicate of m:(\S+) \(similarity ([^)]+)\)$/.exec(s)
    if (dup) return t('run.note.duplicate', { id: dup[1]!, score: dup[2]! })
    const near = /^near-duplicate of m:(\S+) \(similarity ([^)]+)\)$/.exec(s)
    if (near) return t('run.note.nearDuplicate', { id: near[1]!, score: near[2]! })
    const conf = /^possible conflict with m:(\S+) \(similarity ([^)]+)\)$/.exec(s)
    if (conf) return t('run.note.possibleConflict', { id: conf[1]!, score: conf[2]! })
    const withIds = /^conflicts with (.+)$/.exec(s)
    if (withIds) return t('run.note.conflictsWith', { ids: withIds[1]! })
    const poison = /^suspected poisoning \((.+)\)$/.exec(s)
    if (poison) return t('run.note.poisoning', { flags: poison[1]! })
    return part
  })
  return parts.join('; ')
}

/** Translates known enum/boolean values inside audit metadata entries, falling back to stringified raw value. */
export function labelAuditMetaValue(t: Translate, key: string, v: unknown): string {
  if (v === null || v === undefined || v === '') return '∅'
  if (typeof v === 'boolean') return v ? t('common.yes') : t('common.no')
  if (Array.isArray(v)) {
    if (key === 'perms' && v.every((x) => typeof x === 'string')) return v.map((x) => labelPerm(t, x as string)).join(', ')
    return JSON.stringify(v)
  }
  if (typeof v === 'object') return JSON.stringify(v)
  const s = String(v)
  switch (key) {
    case 'status':
      return labelStatus(t, s)
    case 'kind':
      return tryKey(t, `kind.${s}`) ?? labelProjectKind(t, s)
    case 'mode':
      return labelMode(t, s)
    case 'trust':
      return labelTrust(t, s)
    case 'role':
      return labelRole(t, s)
    case 'op':
      return tryKey(t, `review.action.${s}`) ?? labelVersionOp(t, s)
    case 'provider':
      return labelProviderName(t, s)
    case 'format':
      return labelImportFormat(t, s)
    case 'type':
      return tryKey(t, `binding.type.${s}`) ?? tryKey(t, `rel.type.${s}`) ?? s
    case 'settings.extraction':
      return labelByPrefix(t, 'extraction', s)
    case 'settings.inject_trust':
      return labelByPrefix(t, 'project.injectTrust', s)
    case 'settings.decay':
      return labelDecayMode(t, s)
    default:
      return s
  }
}
