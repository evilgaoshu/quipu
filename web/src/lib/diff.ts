// Small word-level diff (LCS) for memory content. Memories are at most 4000
// characters, so an O(n*m) table is fine; above a size cap we fall back to a
// line diff. CJK characters are separate tokens so Chinese text diffs well.

export type DiffOp = 'equal' | 'insert' | 'delete'
export interface DiffSegment {
  op: DiffOp
  text: string
}

const TOKEN = /[\p{Script=Han}\p{Script=Hiragana}\p{Script=Katakana}\p{Script=Hangul}]|[\p{L}\p{N}_]+|\s+|[^\s\p{L}\p{N}_]/gu
const MAX_CELLS = 4_000_000

export function tokenize(s: string): string[] {
  return s.match(TOKEN) ?? []
}

function lcsDiff(a: string[], b: string[]): DiffSegment[] {
  // Trim common prefix and suffix first; most edits are local.
  let start = 0
  while (start < a.length && start < b.length && a[start] === b[start]) start++
  let endA = a.length
  let endB = b.length
  while (endA > start && endB > start && a[endA - 1] === b[endB - 1]) {
    endA--
    endB--
  }
  const out: DiffSegment[] = []
  if (start > 0) out.push({ op: 'equal', text: a.slice(0, start).join('') })

  const A = a.slice(start, endA)
  const B = b.slice(start, endB)
  const n = A.length
  const m = B.length
  if ((n + 1) * (m + 1) > MAX_CELLS) {
    if (n) out.push({ op: 'delete', text: A.join('') })
    if (m) out.push({ op: 'insert', text: B.join('') })
  } else if (n || m) {
    const w = m + 1
    const table = new Uint32Array((n + 1) * w)
    for (let i = n - 1; i >= 0; i--) {
      for (let j = m - 1; j >= 0; j--) {
        table[i * w + j] =
          A[i] === B[j] ? table[(i + 1) * w + j + 1]! + 1 : Math.max(table[(i + 1) * w + j]!, table[i * w + j + 1]!)
      }
    }
    let i = 0
    let j = 0
    while (i < n && j < m) {
      if (A[i] === B[j]) {
        push(out, 'equal', A[i]!)
        i++
        j++
      } else if (table[(i + 1) * w + j]! >= table[i * w + j + 1]!) {
        push(out, 'delete', A[i]!)
        i++
      } else {
        push(out, 'insert', B[j]!)
        j++
      }
    }
    while (i < n) push(out, 'delete', A[i++]!)
    while (j < m) push(out, 'insert', B[j++]!)
  }

  if (endA < a.length) push(out, 'equal', a.slice(endA).join(''))
  return cleanup(out)
}

function push(out: DiffSegment[], op: DiffOp, text: string) {
  const last = out[out.length - 1]
  if (last && last.op === op) last.text += text
  else out.push({ op, text })
}

// Absorb whitespace-only equal runs between changes so "a b c" -> "x y z"
// reads as one replacement instead of alternating fragments.
function cleanup(segs: DiffSegment[]): DiffSegment[] {
  const out: DiffSegment[] = []
  for (let k = 0; k < segs.length; k++) {
    const s = segs[k]!
    const prev = segs[k - 1]
    const next = segs[k + 1]
    if (s.op === 'equal' && /^\s+$/.test(s.text) && prev && next && prev.op !== 'equal' && next.op !== 'equal') {
      push(out, 'delete', s.text)
      push(out, 'insert', s.text)
      continue
    }
    push(out, s.op, s.text)
  }
  // Re-order so deletes come before inserts inside each changed run.
  const result: DiffSegment[] = []
  let del = ''
  let ins = ''
  const flush = () => {
    if (del) result.push({ op: 'delete', text: del })
    if (ins) result.push({ op: 'insert', text: ins })
    del = ''
    ins = ''
  }
  for (const s of out) {
    if (s.op === 'delete') del += s.text
    else if (s.op === 'insert') ins += s.text
    else {
      flush()
      result.push(s)
    }
  }
  flush()
  return result
}

export function diffText(a: string, b: string): DiffSegment[] {
  if (a === b) return a ? [{ op: 'equal', text: a }] : []
  return lcsDiff(tokenize(a), tokenize(b))
}

export function hasChanges(segs: DiffSegment[]): boolean {
  return segs.some((s) => s.op !== 'equal')
}

/** Reassembles one side of a diff (for tests and sanity checks). */
export function side(segs: DiffSegment[], which: 'old' | 'new'): string {
  return segs
    .filter((s) => s.op === 'equal' || s.op === (which === 'old' ? 'delete' : 'insert'))
    .map((s) => s.text)
    .join('')
}
