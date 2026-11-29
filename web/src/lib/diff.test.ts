import { describe, expect, it } from 'vitest'
import { diffText, hasChanges, side, tokenize } from './diff'

describe('diffText', () => {
  it('returns a single equal segment for identical text', () => {
    expect(diffText('same', 'same')).toEqual([{ op: 'equal', text: 'same' }])
    expect(hasChanges(diffText('same', 'same'))).toBe(false)
  })

  it('finds a word-level insertion', () => {
    const segs = diffText('builds and tests run remotely', 'builds, tests and benchmarks run remotely')
    expect(side(segs, 'old')).toBe('builds and tests run remotely')
    expect(side(segs, 'new')).toBe('builds, tests and benchmarks run remotely')
    expect(segs.some((s) => s.op === 'insert' && s.text.includes('benchmarks'))).toBe(true)
  })

  it('tokenises CJK per character', () => {
    expect(tokenize('代码注释')).toEqual(['代', '码', '注', '释'])
    const segs = diffText('代码注释用英文', '代码注释和标识符用英文')
    expect(segs.filter((s) => s.op === 'insert').map((s) => s.text).join('')).toBe('和标识符')
    expect(segs.some((s) => s.op === 'delete')).toBe(false)
  })

  it('handles empty sides', () => {
    expect(diffText('', 'new text')).toEqual([{ op: 'insert', text: 'new text' }])
    expect(diffText('old', '')).toEqual([{ op: 'delete', text: 'old' }])
  })

  it('always reassembles both sides', () => {
    const pairs: [string, string][] = [
      ['a b c d e', 'a x c y e'],
      ['The server listens on 0.0.0.0:8080.', 'The server listens on 127.0.0.1:7737 by default.'],
      ['line one\nline two\n', 'line one\nline 2\nline three\n'],
    ]
    for (const [a, b] of pairs) {
      const segs = diffText(a, b)
      expect(side(segs, 'old')).toBe(a)
      expect(side(segs, 'new')).toBe(b)
    }
  })
})
