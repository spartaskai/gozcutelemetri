import { useMemo, useState } from 'react'
import type { History, Values } from '../api.ts'
import { Sparkline } from '../charts/Sparkline.tsx'
import { mean, peak } from '../charts/scale.ts'
import { byteUnit, percent, withUnit } from '../format.ts'

interface Row {
  name: string
  cpu: Values
  memory: Values
  cpuMean: number | null
  cpuPeak: number | null
  memoryMean: number | null
  memoryPeak: number | null
}

type Column = 'name' | 'cpuMean' | 'cpuPeak' | 'memoryMean' | 'memoryPeak'

const columns: { id: Column; text: string }[] = [
  { id: 'name', text: 'Container' },
  { id: 'cpuMean', text: 'CPU, average' },
  { id: 'cpuPeak', text: 'CPU, peak' },
  { id: 'memoryMean', text: 'Memory, average' },
  { id: 'memoryPeak', text: 'Memory, peak' },
]

export function ContainerTable({ history }: { history: History }) {
  const [sort, setSort] = useState<Column>('memoryMean')
  const rows = useMemo(() => collect(history), [history])
  if (!rows.length) return null
  const sorted = rows.toSorted((a, b) => (sort === 'name' ? a.name.localeCompare(b.name) : (b[sort] ?? -1) - (a[sort] ?? -1)))
  const bytes = byteUnit(Math.max(...rows.map((r) => r.memoryPeak ?? 0)))
  return (
    <section className="card overflow-x-auto" aria-label="Containers">
      <table className="w-full min-w-[44rem] text-sm">
        <thead className="text-left text-xs text-quiet">
          <tr className="border-b border-line">
            {columns.map((c) => (
              <th key={c.id} scope="col" className={`px-4 py-2 font-normal ${c.id === 'name' ? '' : 'text-right'}`} aria-sort={sort === c.id ? (c.id === 'name' ? 'ascending' : 'descending') : undefined}>
                <button
                  type="button"
                  className={`hover:text-ink ${sort === c.id ? 'font-medium text-ink' : ''}`}
                  title={c.id.startsWith('cpu') ? '100 % is one core' : undefined}
                  onClick={() => setSort(c.id)}
                >
                  {c.text}{sort === c.id && <span aria-hidden> {c.id === 'name' ? '↑' : '↓'}</span>}
                </button>
              </th>
            ))}
          </tr>
        </thead>
        <tbody className="tabular-nums">
          {sorted.map((r) => (
            <tr key={r.name} className="border-b border-line last:border-b-0">
              <th scope="row" className="max-w-64 truncate px-4 py-2 text-left font-normal" title={r.name}>{r.name}</th>
              <td className="px-4 py-2"><div className="flex items-center justify-end gap-3"><Sparkline values={r.cpu} />{cell(r.cpuMean, percent)}</div></td>
              <td className="px-4 py-2 text-right">{cell(r.cpuPeak, percent)}</td>
              <td className="px-4 py-2"><div className="flex items-center justify-end gap-3"><Sparkline values={r.memory} />{cell(r.memoryMean, bytes)}</div></td>
              <td className="px-4 py-2 text-right">{cell(r.memoryPeak, bytes)}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </section>
  )
}

function cell(value: number | null, unit: typeof percent) {
  return <span className="inline-block min-w-16 whitespace-nowrap text-right">{value === null ? 'No data' : withUnit(value, unit)}</span>
}

function collect(h: History): Row[] {
  const values = (name: string, label: string) => h.metrics.find((m) => m.name === name && m.label === label)?.values ?? []
  const names = new Set(h.metrics.filter((m) => m.name.startsWith('container.')).map((m) => m.label))
  return [...names].map((name) => {
    const cpu = values('container.cpu.usage', name)
    const memory = values('container.memory.used', name)
    return { name, cpu, memory, cpuMean: mean(cpu), cpuPeak: peak(cpu), memoryMean: mean(memory), memoryPeak: peak(memory) }
  })
}
