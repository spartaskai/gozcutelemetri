import type { Values } from '../api.ts'
import { peak, runs } from './scale.ts'

const width = 120
const height = 24

/** The course of one value, without axis. The numbers stand beside it. */
export function Sparkline({ values }: { values: Values }) {
  const roof = peak(values) || 1
  const x = (index: number) => 1 + (index / Math.max(1, values.length - 1)) * (width - 2)
  const y = (value: number) => 2 + (1 - value / roof) * (height - 4)
  return (
    <svg width={width} height={height} aria-hidden className="block">
      {runs(values).map((run) => (
        <path
          key={run[0]?.[0]}
          d={run.length > 1 ? `M${run.map(([i, v]) => `${x(i)},${y(v)}`).join('L')}` : `M${x(run[0]?.[0] ?? 0)},${y(run[0]?.[1] ?? 0)}h0.01`}
          fill="none"
          stroke="var(--series-1)"
          strokeWidth={run.length > 1 ? 1.5 : 3}
          strokeLinejoin="round"
          strokeLinecap="round"
        />
      ))}
    </svg>
  )
}
