const byteUnits = ['B', 'KiB', 'MiB', 'GiB', 'TiB', 'PiB']

/** A unit for a whole chart or for one value. */
export interface Unit {
  divide: number
  suffix: string
}

export function byteUnit(max: number): Unit {
  let step = 0
  while (step < byteUnits.length - 1 && max >= 1024 ** (step + 1)) step++
  return { divide: 1024 ** step, suffix: ` ${byteUnits[step]}` }
}

export function byteRateUnit(max: number): Unit {
  const unit = byteUnit(max)
  return { ...unit, suffix: `${unit.suffix}/s` }
}

export function durationUnit(maxMs: number): Unit {
  return maxMs >= 1000 ? { divide: 1000, suffix: ' s' } : { divide: 1, suffix: ' ms' }
}

export const percent: Unit = { divide: 1, suffix: ' %' }
export const perSecond: Unit = { divide: 1, suffix: ' /s' }
export const plain: Unit = { divide: 1, suffix: '' }

/** Three significant digits, without cutting whole numbers. */
export function number(value: number): string {
  const size = Math.abs(value)
  const digits = size >= 100 || size === 0 ? 0 : size >= 10 ? 1 : 2
  if (size > 0 && size < 0.01) return '< 0.01'
  return value.toLocaleString('en-US', { maximumFractionDigits: digits })
}

export function withUnit(value: number, unit: Unit): string {
  return number(value / unit.divide) + unit.suffix
}

export function usage(used: number, total: number): string {
  const unit = byteUnit(total)
  return `${number(used / unit.divide)} of ${withUnit(total, unit)}`
}

/** "3 min", for the time between two moments in milliseconds. */
export function age(ms: number): string {
  const seconds = Math.max(0, Math.round(ms / 1000))
  if (seconds < 60) return `${seconds} s`
  if (seconds < 3600) return `${Math.floor(seconds / 60)} min`
  if (seconds < 48 * 3600) return `${Math.floor(seconds / 3600)} h`
  return `${Math.floor(seconds / 86400)} days`
}

const clock = new Intl.DateTimeFormat('en-GB', { hour: '2-digit', minute: '2-digit' })
const day = new Intl.DateTimeFormat('en-GB', { day: 'numeric', month: 'short' })

/** A tick label: the date at midnight, the time otherwise. */
export function tickTime(seconds: number): string {
  const date = new Date(seconds * 1000)
  return date.getHours() === 0 && date.getMinutes() === 0 ? day.format(date) : clock.format(date)
}

/** "28 Dec, 14:05" */
export function moment(time: string): string {
  const date = new Date(time)
  return `${day.format(date)}, ${clock.format(date)}`
}

/** "28 Dec, 14:05 – 14:10": a point covers a span of time. */
export function span(seconds: number, length: number): string {
  const from = new Date(seconds * 1000)
  const to = new Date((seconds + length) * 1000)
  return `${day.format(from)}, ${clock.format(from)} – ${clock.format(to)}`
}
