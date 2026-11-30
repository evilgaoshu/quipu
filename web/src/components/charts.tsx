// Small hand-drawn SVG/HTML charts for the statistics page. No chart library:
// the bundle stays small and the marks follow the dataviz rules (thin 2px
// lines, hairline grid, a legend for two or more series, a crosshair tooltip
// that also works from the keyboard, and a data table for every chart).
//
// Series colours are the --viz-N tokens (validated categorical steps of the
// Andean palette, see styles/tokens.css). A chart's series list is static, so
// a series keeps its colour whatever the data.

import { useEffect, useId, useLayoutEffect, useMemo, useRef, useState, type KeyboardEvent, type PointerEvent, type ReactNode } from 'react'
import { useI18n } from '../i18n'

// ---- number formatting --------------------------------------------------------

export function useFormatters() {
  const { locale, formatNumber } = useI18n()
  return useMemo(() => {
    const compact = new Intl.NumberFormat(locale, { notation: 'compact', maximumFractionDigits: 1 })
    const pct = new Intl.NumberFormat(locale, { style: 'percent', maximumFractionDigits: 1 })
    const day = new Intl.DateTimeFormat(locale, { month: 'short', day: 'numeric', timeZone: 'UTC' })
    const fullDay = new Intl.DateTimeFormat(locale, { dateStyle: 'medium', timeZone: 'UTC' })
    const parse = (d: string) => new Date(`${d.slice(0, 10)}T00:00:00Z`)
    return {
      number: formatNumber,
      /** 1,284 / 12.9K: full below 10,000. */
      compact: (n: number) => (Math.abs(n) < 10_000 ? formatNumber(Math.round(n * 10) / 10) : compact.format(n)),
      pct: (r: number) => pct.format(Number.isFinite(r) ? r : 0),
      day: (d: string) => day.format(parse(d)),
      fullDay: (d: string) => fullDay.format(parse(d)),
    }
  }, [locale, formatNumber])
}

/** A round upper bound and 3–5 ticks from 0 for a value axis. */
export function niceTicks(max: number): number[] {
  if (!(max > 0)) return [0, 1]
  const raw = max / 4
  const mag = 10 ** Math.floor(Math.log10(raw))
  const step = [1, 2, 5, 10].map((m) => m * mag).find((s) => s >= raw) ?? 10 * mag
  const unit = Math.max(step, max < 4 ? 1 : step)
  const ticks: number[] = []
  for (let v = 0; v < max + unit; v += unit) {
    ticks.push(Math.round(v * 1e6) / 1e6)
    if (v >= max) break
  }
  return ticks
}

function useWidth<T extends HTMLElement>(fallback = 640) {
  const ref = useRef<T>(null)
  const [width, setWidth] = useState(fallback)
  useLayoutEffect(() => {
    const el = ref.current
    if (!el) return
    if (el.clientWidth) setWidth(el.clientWidth)
    if (typeof ResizeObserver === 'undefined') return
    const ro = new ResizeObserver((entries) => {
      const w = entries[0]?.contentRect.width
      if (w) setWidth(Math.round(w))
    })
    ro.observe(el)
    return () => ro.disconnect()
  }, [])
  return [ref, width] as const
}

// ---- data table toggle --------------------------------------------------------

/**
 * The table twin of a chart. Screen readers always get it; sighted users can
 * open it with the toggle.
 */
function DataTable({ caption, head, rows, open, id }: { caption: string; head: string[]; rows: ReactNode[][]; open: boolean; id: string }) {
  return (
    <div id={id} className={open ? 'table-wrap chart-table' : 'sr-only'}>
      <table className="table">
        <caption className="sr-only">{caption}</caption>
        <thead>
          <tr>
            {head.map((h, i) => (
              <th key={i} scope="col" className={i ? 'num' : undefined}>
                {h}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {rows.map((r, i) => (
            <tr key={i}>
              {r.map((c, j) =>
                j === 0 ? (
                  <th key={j} scope="row" className="nowrap">
                    {c}
                  </th>
                ) : (
                  <td key={j} className="num">
                    {c}
                  </td>
                ),
              )}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}

function TableToggle({ open, onToggle, controls }: { open: boolean; onToggle: () => void; controls: string }) {
  const { t } = useI18n()
  return (
    <button type="button" className="btn btn-sm btn-ghost chart-toggle" aria-expanded={open} aria-controls={controls} onClick={onToggle}>
      {open ? t('chart.hideTable') : t('chart.showTable')}
    </button>
  )
}

// ---- line chart -----------------------------------------------------------------

export interface LineSeries<K extends string> {
  key: K
  label: string
}

interface LineChartProps<K extends string> {
  /** Names the chart (aria-label, table caption). */
  title: string
  rows: ({ day: string } & Record<K, number>)[]
  /** Fixed list: the n-th series always takes --viz-n. At most 4. */
  series: LineSeries<K>[]
  height?: number
  format?: (n: number) => string
  /** Shown instead of the plot when every value is zero. */
  emptyText?: string
}

const M = { top: 10, right: 14, bottom: 26, left: 46 }

export function LineChart<K extends string>({ title, rows, series, height = 200, format, emptyText }: LineChartProps<K>) {
  const { t } = useI18n()
  const f = useFormatters()
  const fmt = format ?? f.number
  const [wrapRef, width] = useWidth<HTMLDivElement>()
  const [active, setActive] = useState<number | null>(null)
  const [focused, setFocused] = useState(false)
  const [tableOpen, setTableOpen] = useState(false)
  const tableId = useId()
  const liveId = useId()

  const max = Math.max(0, ...rows.flatMap((r) => series.map((s) => r[s.key] ?? 0)))
  const ticks = niceTicks(max)
  const top = ticks[ticks.length - 1] || 1
  const plotW = Math.max(40, width - M.left - M.right)
  const plotH = height - M.top - M.bottom
  const n = rows.length
  const x = (i: number) => M.left + (n <= 1 ? plotW / 2 : (i / (n - 1)) * plotW)
  const y = (v: number) => M.top + plotH - (v / top) * plotH
  const empty = n === 0 || max === 0

  useEffect(() => {
    if (active !== null && active >= n) setActive(null)
  }, [n, active])

  function onMove(e: PointerEvent<SVGRectElement>) {
    const rect = e.currentTarget.getBoundingClientRect()
    const px = e.clientX - rect.left
    const i = n <= 1 ? 0 : Math.round((px / rect.width) * (n - 1))
    setActive(Math.min(n - 1, Math.max(0, i)))
  }
  function onKey(e: KeyboardEvent) {
    if (!n) return
    const cur = active ?? n - 1
    const next = e.key === 'ArrowLeft' ? cur - 1 : e.key === 'ArrowRight' ? cur + 1 : e.key === 'Home' ? 0 : e.key === 'End' ? n - 1 : null
    if (next === null) return
    e.preventDefault()
    setActive(Math.min(n - 1, Math.max(0, next)))
  }

  const xLabels = n ? [...new Set([0, Math.floor((n - 1) / 2), n - 1])] : []
  const cur = active !== null ? rows[active] : undefined
  const readout = cur ? `${f.fullDay(cur.day)}: ${series.map((s) => `${s.label} ${fmt(cur[s.key] ?? 0)}`).join(', ')}` : ''
  const single = series.length === 1

  return (
    <figure className="chart">
      {series.length > 1 ? (
        <ul className="legend" aria-hidden="true">
          {series.map((s, i) => (
            <li key={s.key}>
              <span className={`legend-line viz-${i + 1}`} />
              {s.label}
            </li>
          ))}
        </ul>
      ) : null}
      <div ref={wrapRef} className="chart-plot">
        {empty ? (
          <p className="chart-empty muted">{emptyText ?? t('chart.empty')}</p>
        ) : (
          <div
            className="chart-focus"
            role="img"
            tabIndex={0}
            aria-label={t('chart.lineLabel', { title, n })}
            aria-describedby={liveId}
            onKeyDown={onKey}
            onFocus={() => {
              setFocused(true)
              setActive((a) => a ?? n - 1)
            }}
            onBlur={() => {
              setFocused(false)
              setActive(null)
            }}
          >
            <svg width={width} height={height} className="chart-svg" aria-hidden="true" focusable="false">
              {ticks.map((v) => (
                <g key={v}>
                  <line className={v === 0 ? 'chart-axis' : 'chart-grid'} x1={M.left} x2={M.left + plotW} y1={y(v)} y2={y(v)} />
                  <text className="chart-tick" x={M.left - 6} y={y(v)} dy="0.32em" textAnchor="end">
                    {f.compact(v)}
                  </text>
                </g>
              ))}
              {xLabels.map((i) => (
                <text key={i} className="chart-tick" x={x(i)} y={height - 8} textAnchor={n > 1 && i === 0 ? 'start' : n > 1 && i === n - 1 ? 'end' : 'middle'}>
                  {f.day(rows[i]!.day)}
                </text>
              ))}
              {single ? (
                <path
                  className="chart-area viz-1"
                  d={`M${x(0)},${y(0)} ${rows.map((r, i) => `L${x(i)},${y(r[series[0]!.key] ?? 0)}`).join(' ')} L${x(n - 1)},${y(0)} Z`}
                />
              ) : null}
              {series.map((s, si) => (
                <path key={s.key} className={`chart-line viz-${si + 1}`} d={rows.map((r, i) => `${i ? 'L' : 'M'}${x(i)},${y(r[s.key] ?? 0)}`).join(' ')} />
              ))}
              {n === 1
                ? series.map((s, si) => <circle key={s.key} className={`chart-dot viz-${si + 1}`} cx={x(0)} cy={y(rows[0]![s.key] ?? 0)} r={4} />)
                : null}
              {active !== null && cur ? (
                <g>
                  <line className="chart-crosshair" x1={x(active)} x2={x(active)} y1={M.top} y2={M.top + plotH} />
                  {series.map((s, si) => (
                    <circle key={s.key} className={`chart-dot viz-${si + 1}`} cx={x(active)} cy={y(cur[s.key] ?? 0)} r={4} />
                  ))}
                </g>
              ) : null}
              <rect
                className="chart-hit"
                x={M.left}
                y={M.top}
                width={plotW}
                height={plotH}
                onPointerMove={onMove}
                onPointerDown={onMove}
                onPointerLeave={() => !focused && setActive(null)}
              />
            </svg>
            {active !== null && cur ? (
              <div
                className="chart-tip"
                aria-hidden="true"
                style={{ left: x(active), top: M.top, transform: x(active) > width / 2 ? 'translateX(calc(-100% - 10px))' : 'translateX(10px)' }}
              >
                <p className="chart-tip-day">{f.fullDay(cur.day)}</p>
                <ul>
                  {series.map((s, si) => (
                    <li key={s.key}>
                      <span className={`legend-line viz-${si + 1}`} />
                      <strong>{fmt(cur[s.key] ?? 0)}</strong> <span className="muted">{s.label}</span>
                    </li>
                  ))}
                </ul>
              </div>
            ) : null}
            <span id={liveId} className="sr-only" aria-live="polite">
              {focused ? readout : ''}
            </span>
          </div>
        )}
      </div>
      <figcaption className="chart-foot">
        <TableToggle open={tableOpen} onToggle={() => setTableOpen((o) => !o)} controls={tableId} />
      </figcaption>
      <DataTable
        id={tableId}
        open={tableOpen}
        caption={title}
        head={[t('chart.day'), ...series.map((s) => s.label)]}
        rows={rows.map((r) => [f.fullDay(r.day), ...series.map((s) => fmt(r[s.key] ?? 0))])}
      />
    </figure>
  )
}

// ---- bar list -------------------------------------------------------------------

export interface BarRow {
  key: string
  label: ReactNode
  value: number
  /** Extra text after the value (e.g. a hint). */
  note?: ReactNode
}

/**
 * Ranked horizontal bars as a table: each row names a category, draws its bar
 * (one hue: the categories are nominal) and prints the value and share at the
 * tip. The table itself is the accessible view.
 */
export function BarList({
  caption,
  hideCaption = false,
  rows,
  format,
  sort = false,
  showShare = true,
  emptyText,
}: {
  caption: string
  /** The surrounding section already shows the caption as its heading. */
  hideCaption?: boolean
  rows: BarRow[]
  format?: (n: number) => string
  sort?: boolean
  showShare?: boolean
  emptyText?: string
}) {
  const { t } = useI18n()
  const f = useFormatters()
  const fmt = format ?? f.number
  const list = sort ? [...rows].sort((a, b) => b.value - a.value) : rows
  const total = rows.reduce((n, r) => n + r.value, 0)
  const max = Math.max(0, ...rows.map((r) => r.value))
  return (
    <div className="bar-list">
      <table className="bar-table">
        <caption className={hideCaption ? 'sr-only' : undefined}>{caption}</caption>
        <tbody>
          {total === 0 ? (
            <tr>
              <td className="muted small">{emptyText ?? t('chart.none')}</td>
            </tr>
          ) : (
            list.map((r) => {
              const share = total ? r.value / total : 0
              const tip = `${fmt(r.value)}${showShare ? ` · ${f.pct(share)}` : ''}`
              return (
                <tr key={r.key} title={tip}>
                  <th scope="row">{r.label}</th>
                  <td className="bar-cell" aria-hidden="true">
                    <span className="bar-track">
                      {r.value > 0 ? <span className="bar-fill" style={{ width: `${Math.max(1.5, (r.value / max) * 100)}%` }} /> : null}
                    </span>
                  </td>
                  <td className="num bar-value">
                    {fmt(r.value)}
                    {showShare ? <span className="muted small"> {f.pct(share)}</span> : null}
                    {r.note ? <span className="muted small"> {r.note}</span> : null}
                  </td>
                </tr>
              )
            })
          )}
        </tbody>
      </table>
    </div>
  )
}

// ---- figures --------------------------------------------------------------------

export function StatTile({ label, value, sub, children }: { label: ReactNode; value: ReactNode; sub?: ReactNode; children?: ReactNode }) {
  return (
    <div className="tile">
      <dt>{label}</dt>
      <dd className="tile-value">{value}</dd>
      {sub ? <dd className="tile-sub small muted">{sub}</dd> : null}
      {children ? <dd className="tile-sub small">{children}</dd> : null}
    </div>
  )
}

/** A ratio against its whole: a thin bar next to text that gives the figures. */
export function Meter({ value, max }: { value: number; max: number }) {
  const pct = max > 0 ? Math.min(100, (value / max) * 100) : 0
  return (
    <div className="ratio" aria-hidden="true">
      <span className="ratio-track">
        <span className="ratio-fill" style={{ width: `${pct}%` }} />
      </span>
    </div>
  )
}
