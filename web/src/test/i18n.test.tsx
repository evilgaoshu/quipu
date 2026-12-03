import { screen, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { en } from '../i18n/en'
import { translate, type MessageKey } from '../i18n'
import {
  labelAuditAction,
  labelAuditMetaKey,
  labelAuditMetaValue,
  labelAuditTargetType,
  labelExtractionNote,
  labelImportFormat,
  labelKind,
  labelMode,
  labelRedactionType,
} from '../i18n/labels'
import { zh } from '../i18n/zh'
import { testDB } from './server'
import { renderApp } from './utils'

const placeholders = (s: string) => (s.match(/\{\w+\}/g) ?? []).sort().join(',')

describe('i18n dictionaries', () => {
  it('en.ts and zh.ts have identical keys and matching {param} tokens', () => {
    const enKeys = Object.keys(en).sort()
    const zhKeys = Object.keys(zh).sort()
    expect(zhKeys).toEqual(enKeys)

    for (const k of enKeys as MessageKey[]) {
      expect(en[k], `en[${k}]`).toBeTruthy()
      expect(zh[k], `zh[${k}]`).toBeTruthy()
      expect(placeholders(zh[k]), `placeholders for ${k}`).toBe(placeholders(en[k]))
    }
  })

  it('zh.ts does not leak untranslated English UI terms or secret typos', () => {
    const banned = [
      /\bProject\b/,
      /\bAgent\b/i,
      /\bHarness\b/i,
      /\bProvider\b/i,
      /\bEmbedding\b/i,
      /\bCommit\b/,
      /\bscope\b/i,
      /\bhooks\b/i,
      /\bTranscript\b/i,
      /\bBase URL\b/i,
      /\b2FA\b/,
      /\bApp\b/,
      /\bUser id\b/i,
      /\bAgent id\b/i,
      /秘钥/,
    ]
    for (const [k, raw] of Object.entries(zh)) {
      const text = raw.replace(/\{[^}]+\}/g, '').replace(/AGENTS\.md/g, '')
      for (const re of banned) {
        expect(text, `zh[${k}] matched ${re}: ${raw}`).not.toMatch(re)
      }
    }
  })
})

describe('i18n enum label helpers', () => {
  const tEn = (k: MessageKey, v?: Record<string, string | number>) => translate('en', k, v)
  const tZh = (k: MessageKey, v?: Record<string, string | number>) => translate('zh', k, v)

  it('translates known enums in both locales and falls back gracefully for unknown values', () => {
    expect(labelKind(tEn, 'fact')).toBe('Fact')
    expect(labelKind(tZh, 'fact')).toBe('事实')
    expect(labelKind(tZh, 'future_kind')).toBe('future_kind')

    expect(labelMode(tZh, 'pinned')).toBe('常驻')
    expect(labelMode(tZh, 'future_mode')).toBe('future_mode')

    expect(labelImportFormat(tZh, 'quipu-jsonl')).toBe('Quipu JSONL')
    expect(labelImportFormat(tZh, 'custom-fmt')).toBe('custom-fmt')

    expect(labelRedactionType(tEn, 'openai_key')).toBe('OpenAI key')
    expect(labelRedactionType(tZh, 'openai_key')).toBe('OpenAI 密钥')
    expect(labelRedactionType(tZh, 'custom_secret')).toBe('custom_secret')

    expect(labelAuditTargetType(tEn, 'memory')).toBe('Memory')
    expect(labelAuditTargetType(tZh, 'memory')).toBe('记忆')
    expect(labelAuditTargetType(tZh, 'future_target')).toBe('future_target')

    expect(labelAuditAction(tEn, 'memory.archive')).toBe('Archive memory')
    expect(labelAuditAction(tZh, 'memory.archive')).toBe('归档记忆')
    expect(labelAuditAction(tZh, 'future.action')).toBe('future.action')

    expect(labelAuditMetaKey(tZh, 'settings.extraction')).toBe('会话提炼')
    expect(labelAuditMetaKey(tZh, 'unknown_key')).toBe('unknown_key')

    expect(labelAuditMetaValue(tZh, 'status', 'archived')).toBe('已归档')
    expect(labelAuditMetaValue(tZh, 'settings.extraction', 'review')).toBe('审核')
    expect(labelAuditMetaValue(tZh, 'api_key_changed', true)).toBe('是')
    expect(labelAuditMetaValue(tZh, 'api_key_changed', false)).toBe('否')
    expect(labelAuditMetaValue(tZh, 'unknown_key', 'raw-val')).toBe('raw-val')
  })

  it('translates known extraction policy notes and preserves unknown ones', () => {
    expect(labelExtractionNote(tZh, 'project reviews extracted memories')).toBe('项目要求审核提炼出的记忆')
    expect(labelExtractionNote(tZh, 'contains a secret')).toBe('包含敏感密钥')
    expect(labelExtractionNote(tZh, 'possible duplicate of m:01ABC (similarity 0.91)')).toBe('疑似与 m:01ABC 重复（相似度 0.91）')
    expect(labelExtractionNote(tZh, 'custom server message')).toBe('custom server message')
  })
})

describe('Chinese UI rendering', () => {
  it('renders localized Chinese navigation, audit log, session log and settings', async () => {
    const { unmount } = renderApp('/audit', { lang: 'zh' })
    const nav = await screen.findByRole('navigation', { name: '主导航' })
    expect(within(nav).getByRole('link', { name: '项目' })).toBeInTheDocument()
    expect(within(nav).getByRole('link', { name: '智能体' })).toBeInTheDocument()
    expect(within(nav).queryByRole('link', { name: 'Project' })).toBeNull()
    expect(within(nav).queryByRole('link', { name: 'Agent' })).toBeNull()

    const table = await screen.findByRole('table', { name: '审计日志' })
    const archiveRow = within(table).getByText('归档记忆').closest('tr')!
    expect(archiveRow.querySelector('del')).toHaveTextContent('有效')
    expect(archiveRow.querySelector('ins')).toHaveTextContent('已归档')
    expect(within(table).getByText('更新项目设置')).toBeInTheDocument()
    expect(within(table).getByText('会话提炼')).toBeInTheDocument()
    expect(within(table).getAllByText('记忆').length).toBeGreaterThan(0)
    unmount()

    const { unmount: unmountSession } = renderApp(`/injections/${testDB.sessions[0]!.id}`, { lang: 'zh' })
    const runs = await screen.findByRole('region', { name: '提炼记录' })
    expect(within(runs).getByText('项目要求审核提炼出的记忆')).toBeInTheDocument()
    expect(within(runs).getByText('包含敏感密钥')).toBeInTheDocument()
    expect(within(runs).getByText('已脱敏：OpenAI 密钥')).toBeInTheDocument()
    expect(within(runs).getByText(/疑似与 m:.*重复（相似度 0\.91）/)).toBeInTheDocument()
    unmountSession()

    renderApp('/settings', { lang: 'zh' })
    expect(await screen.findByRole('heading', { name: '模型服务商' })).toBeInTheDocument()
    expect(await screen.findByRole('region', { name: '大语言模型' })).toBeInTheDocument()
    expect(screen.getByRole('region', { name: '向量模型' })).toBeInTheDocument()
    expect(await screen.findByText(/768 维/)).toBeInTheDocument()
  })
})
