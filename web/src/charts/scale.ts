import type { Values } from '../api.ts'

/** Round tick values from zero to at least max. */
export function valueTicks(max: number, count = 4): number[] {
  if (!(max > 0)) return [0, 1]
  const rough = max / count
  const magnitude = 10 ** Math.floor(Math.log10(rough))
  const step = [1, 2, 2.5, 5, 10].map((m) => m * magnitude).find((s) => s >= rough * 0.999999) ?? rough
  const ticks = []
  for (let i = 0; i === 0 || (ticks[i - 1] ?? 0) < max * 0.999999; i++) ticks.push(step * i)
  return ticks
}

const minute = 60
const hour = 60 * minute
const day = 24 * hour
const timeSteps = [5 * minute, 10 * minute, 15 * minute, 30 * minute, hour, 2 * hour, 3 * hour, 6 * hour, 12 * hour,
  day, 2 * day, 5 * day, 10 * day]

/** Local times on round steps between from and to, at most count of them. offsetAt is the difference to UTC in seconds. */
export function timeTicks(from: number, to: number, count: number, offsetAt: (seconds: number) => number): number[] {
  const step = timeSteps.find((s) => (to - from) / s <= count) ?? to - from
  const ticks = []
  for (let local = Math.ceil((from + offsetAt(from)) / step) * step; ; local += step) {
    // The offset can change inside the range when the clocks go forward or back.
    const at = local - offsetAt(local - offsetAt(from))
    if (at > to) return ticks
    ticks.push(at)
  }
}

export function localOffset(seconds: number): number {
  return -new Date(seconds * 1000).getTimezoneOffset() * 60
}

/** Runs of neighbouring values, as pairs of index and value. A missing value ends a run. */
export function runs(values: Values): [number, number][][] {
  const found: [number, number][][] = []
  let open: [number, number][] | null = null
  values.forEach((value, index) => {
    if (value === null) {
      open = null
      return
    }
    if (!open) {
      open = []
      found.push(open)
    }
    open.push([index, value])
  })
  return found
}

export function present(values: Values): number[] {
  return values.filter((v) => v !== null)
}

export function peak(values: Values): number | null {
  const all = present(values)
  return all.length ? all.reduce((a, b) => Math.max(a, b)) : null
}

export function mean(values: Values): number | null {
  const all = present(values)
  return all.length ? all.reduce((a, b) => a + b, 0) / all.length : null
}

/** Adds up lists of the same length. A place is missing only when it is missing in all of them. */
export function sum(lists: Values[], length: number): Values {
  return Array.from({ length }, (_, i) => {
    const all = present(lists.map((list) => list[i] ?? null))
    return all.length ? all.reduce((a, b) => a + b, 0) : null
  })
}
