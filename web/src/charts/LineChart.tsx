import { type KeyboardEvent, type PointerEvent, useCallback, useEffect, useId, useMemo, useRef, useState } from 'react'
import type { Values } from '../api.ts'
import { span, tickTime, type Unit, withUnit } from '../format.ts'
import { localOffset, peak, runs, timeTicks, valueTicks } from './scale.ts'

export interface Series {
  name: string
  values: Values
}

export interface Limit {
  name: string
  value: number
}

interface Props {
  title: string
  times: number[]
  pointSeconds: number
  series: Series[]
  /** Chooses one unit for the whole chart from its largest value. */
  unit: (max: number) => Unit
  /** The top of the axis when the values have a natural limit. */
  max?: number
  /** A dashed line, such as the installed memory. */
  limit?: Limit
  /** Shown in place of the chart when there are no values. */
  empty?: string
  /** The point under the pointer, shared by all charts of a page. */
  cursor: number | null
  onCursor: (index: number | null) => void
}

const height = 176
const top = 8
const bottom = 22
const right = 8
const tickWidth = 64
const labelWidth = 36
const colors = ['var(--series-1)', 'var(--series-2)', 'var(--series-3)', 'var(--series-4)']

function useWidth() {
  const ref = useRef<HTMLDivElement>(null)
  const [width, setWidth] = useState(0)
  useEffect(() => {
    const element = ref.current
    if (!element) return
    const observer = new ResizeObserver(([entry]) => setWidth(entry?.contentRect.width ?? 0))
    observer.observe(element)
    return () => observer.disconnect()
  }, [])
  return { ref, width }
}

export function LineChart(props: Props) {
  const { title, series, times, pointSeconds, limit } = props
  const [table, setTable] = useState(false)
  const id = useId()
  const highest = Math.max(limit?.value ?? 0, props.max ?? 0, ...series.map((s) => peak(s.values) ?? 0))
  const unit = props.unit(highest)
  const hasData = series.some((s) => peak(s.values) !== null)

  return (
    <figure className="card min-w-0 p-4" aria-labelledby={id}>
      <figcaption className="flex min-h-7 items-baseline justify-between gap-3">
        <span id={id} className="text-sm font-medium">{title}</span>
        {hasData && (
          <button
            type="button"
            className="shrink-0 text-xs text-quiet underline-offset-2 hover:underline"
            aria-label={table ? `Show ${title} as chart` : `Show ${title} as table`}
            onClick={() => setTable(!table)}
          >
            {table ? 'Chart' : 'Table'}
          </button>
        )}
      </figcaption>
      {!hasData ? (
        <p className="flex items-center justify-center text-sm text-quiet" style={{ height: height + 24 }}>
          {props.empty ?? 'No data'}
        </p>
      ) : table ? (
        <ValueTable times={times} pointSeconds={pointSeconds} series={series} unit={unit} />
      ) : (
        <>
          <Legend series={series} unit={unit} />
          <Plot {...props} unit={unit} top={highest} />
        </>
      )}
    </figure>
  )
}

function Legend({ series, unit }: { series: Series[]; unit: Unit }) {
  return (
    <ul className="mb-1 flex min-h-5 flex-wrap gap-x-4 gap-y-1 text-xs text-quiet">
      {series.map((s, i) => {
        const latest = s.values.findLast((v) => v !== null)
        return (
          <li key={s.name} className="flex min-w-0 items-center gap-1.5">
            {series.length > 1 && <LineKey index={i} />}
            {series.length > 1 && <span className="truncate">{s.name}</span>}
            {typeof latest === 'number' && <span className="whitespace-nowrap font-medium text-ink">{withUnit(latest, unit)}</span>}
          </li>
        )
      })}
    </ul>
  )
}

function LineKey({ index }: { index: number }) {
  return <span aria-hidden className="h-0.5 w-3 shrink-0 rounded" style={{ background: colors[index] }} />
}

function ValueTable({ times, pointSeconds, series, unit }: Pick<Props, 'times' | 'pointSeconds' | 'series'> & { unit: Unit }) {
  const rows = times.map((time, i) => ({ time, values: series.map((s) => s.values[i] ?? null) })).reverse()
  return (
    <div className="overflow-auto" style={{ height: height + 24 }} tabIndex={0} role="region" aria-label="Values">
      <table className="w-full text-xs tabular-nums">
        <thead className="sticky top-0 bg-surface text-left text-quiet">
          <tr>
            <th scope="col" className="py-1 pr-3 font-normal">Time</th>
            {series.map((s) => <th key={s.name} scope="col" className="py-1 pr-3 text-right font-normal">{s.name}</th>)}
          </tr>
        </thead>
        <tbody>
          {rows.map((row) => (
            <tr key={row.time} className="border-t border-line">
              <th scope="row" className="whitespace-nowrap py-1 pr-3 text-left font-normal">{span(row.time, pointSeconds)}</th>
              {row.values.map((v, i) => (
                <td key={series[i]?.name} className="whitespace-nowrap py-1 pr-3 text-right">{v === null ? 'No data' : withUnit(v, unit)}</td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}

function Plot({ title, times, pointSeconds, series, limit, max, cursor, onCursor, unit, top: highest }: Omit<Props, 'unit'> & { unit: Unit; top: number }) {
  const { ref, width } = useWidth()
  const ticks = useMemo(
    () => valueTicks((max ?? highest) / unit.divide).map((t) => ({ value: t * unit.divide, text: withUnit(t * unit.divide, unit) })),
    [max, highest, unit],
  )
  const left = Math.max(...ticks.map((t) => t.text.length)) * 6.4 + 10
  const inner = Math.max(0, width - left - right)
  const roof = ticks.at(-1)?.value ?? 1
  // A point stands for the time that starts there, so it is drawn in the middle of it.
  const x = useCallback((index: number) => left + ((index + 0.5) / times.length) * inner, [left, inner, times.length])
  const y = useCallback((value: number) => top + (1 - value / roof) * (height - top - bottom), [roof])
  const from = times[0] ?? 0
  const to = from + times.length * pointSeconds
  const marks = timeTicks(from, to, Math.max(2, Math.floor(inner / tickWidth)), localOffset)

  const lines = useMemo(
    () => series.map((s) => runs(s.values).map((run) => run.map(([i, v]) => [x(i), y(v)] as const))),
    [series, x, y],
  )

  function follow(event: PointerEvent<SVGSVGElement>) {
    const place = event.clientX - event.currentTarget.getBoundingClientRect().left - left
    onCursor(Math.min(times.length - 1, Math.max(0, Math.floor((place / inner) * times.length))))
  }

  function step(event: KeyboardEvent) {
    const last = times.length - 1
    const target = { ArrowLeft: (cursor ?? times.length) - 1, ArrowRight: (cursor ?? -1) + 1, Home: 0, End: last }[event.key]
    if (event.key === 'Escape') onCursor(null)
    if (target === undefined) return
    event.preventDefault()
    onCursor(Math.min(last, Math.max(0, target)))
  }

  const [active, setActive] = useState(false)
  const leave = () => {
    setActive(false)
    onCursor(null)
  }
  const at = cursor !== null && cursor < times.length ? cursor : null

  return (
    <div ref={ref} className="relative" style={{ height }}>
      {inner > 0 && (
        <svg
          width={width}
          height={height}
          className="block touch-pan-y"
          tabIndex={0}
          role="application"
          aria-roledescription="chart"
          aria-label={`${title}. Use the arrow keys to read values.`}
          onPointerMove={(e) => { setActive(true); follow(e) }}
          onPointerDown={(e) => { setActive(true); follow(e) }}
          onPointerLeave={leave}
          onKeyDown={(e) => { setActive(true); step(e) }}
          onBlur={leave}
        >
          {ticks.map((t) => (
            <g key={t.value}>
              <line x1={left} x2={width - right} y1={y(t.value)} y2={y(t.value)} stroke={t.value === 0 ? 'var(--axis)' : 'var(--line)'} />
              <text x={left - 8} y={y(t.value)} dy="0.32em" textAnchor="end" className="fill-quiet text-[11px] tabular-nums">{t.text}</text>
            </g>
          ))}
          {marks.map((m) => {
            const place = left + ((m - from) / (to - from)) * inner
            return (
              <text key={m} x={Math.min(place, width - labelWidth / 2)} y={height - 6} textAnchor="middle" className="fill-quiet text-[11px] tabular-nums">
                {tickTime(m)}
              </text>
            )
          })}
          {limit && (
            <g>
              <line x1={left} x2={width - right} y1={y(limit.value)} y2={y(limit.value)} stroke="var(--quiet)" strokeWidth={1.5} strokeDasharray="6 4" />
              <text x={width - right} y={y(limit.value) + 14} textAnchor="end" className="fill-quiet text-[11px]">
                {limit.name} {withUnit(limit.value, unit)}
              </text>
            </g>
          )}
          {at !== null && <line x1={x(at)} x2={x(at)} y1={top} y2={height - bottom} stroke="var(--axis)" />}
          {lines.map((parts, i) => (
            <g key={series[i]?.name} stroke={colors[i]} fill="none" strokeWidth={2} strokeLinejoin="round" strokeLinecap="round">
              {parts.map((points) => (
                <path key={points[0]?.[0]} d={points.length > 1 ? `M${points.map((p) => p.join(',')).join('L')}` : `M${points[0]?.join(',')}h0.01`} strokeWidth={points.length > 1 ? 2 : 4} />
              ))}
            </g>
          ))}
          {at !== null && series.map((s, i) => {
            const value = s.values[at] ?? null
            return value !== null && <circle key={s.name} cx={x(at)} cy={y(value)} r={4} fill={colors[i]} stroke="var(--surface)" strokeWidth={2} />
          })}
        </svg>
      )}
      {active && at !== null && (
        <div
          className="card pointer-events-none absolute top-0 z-10 max-w-60 px-3 py-2 text-xs shadow-sm"
          style={x(at) > width / 2 ? { right: width - x(at) + 12 } : { left: x(at) + 12 }}
          role="status"
        >
          <div className="mb-1 whitespace-nowrap text-quiet">{span(times[at] ?? 0, pointSeconds)}</div>
          {series.map((s, i) => {
            const value = s.values[at] ?? null
            return (
              <div key={s.name} className="flex items-center gap-1.5">
                {series.length > 1 && <LineKey index={i} />}
                <span className="whitespace-nowrap font-medium">{value === null ? 'No data' : withUnit(value, unit)}</span>
                {series.length > 1 && <span className="truncate text-quiet">{s.name}</span>}
              </div>
            )
          })}
        </div>
      )}
    </div>
  )
}
