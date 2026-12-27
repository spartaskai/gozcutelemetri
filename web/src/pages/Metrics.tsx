import { useMemo, useState } from 'react'
import { useSearchParams } from 'react-router-dom'
import { getHistory, getServers, type History, type Range, ranges, type Server } from '../api.ts'
import { LineChart, type Series } from '../charts/LineChart.tsx'
import { peak, sum } from '../charts/scale.ts'
import { ContainerTable } from '../components/ContainerTable.tsx'
import { Skeleton, StaleNotice } from '../components/LoadState.tsx'
import { ServerFindings, ServerStateLabel } from '../components/ServerHealth.tsx'
import { byteRateUnit, byteUnit, durationUnit, percent, perSecond, plain } from '../format.ts'
import { usePolling } from '../usePolling.ts'

const refresh = 30_000
/** More lines than this cannot be told apart; the table of the chart still lists what is drawn. */
const maxLines = 4

export function Metrics({ onSignedOut }: { onSignedOut: () => void }) {
  const servers = usePolling('servers', getServers, refresh, onSignedOut)
  if (!servers.data) return servers.failed ? <StaleNotice hasData={false} /> : <ChartSkeletons />
  if (servers.data.servers.length === 0) {
    return <p className="card p-6 text-sm">No servers yet. Add one with <code>gozcutelemetri add-server -name web-1</code></p>
  }
  return <ServerMetrics servers={servers.data.servers} now={servers.data.now} onSignedOut={onSignedOut} />
}

function ServerMetrics({ servers, now, onSignedOut }: { servers: Server[]; now: string; onSignedOut: () => void }) {
  const [params, setParams] = useSearchParams()
  const byName = servers.toSorted((a, b) => a.name.localeCompare(b.name))
  const server = byName.find((s) => String(s.id) === params.get('server')) ?? byName[0]!
  const range = ranges.find((r) => r === params.get('range')) ?? '1h'
  const logs = server.logs
  const source = logs.find((name) => name === params.get('source')) ?? ''

  const key = `${server.id} ${range} ${source}`
  const history = usePolling(key, (signal) => getHistory(server.id, range, source, signal), refresh, onSignedOut)

  function choose(name: string, value: string) {
    setParams((previous) => {
      const next = new URLSearchParams(previous)
      if (value) next.set(name, value)
      else next.delete(name)
      if (name === 'server') next.delete('source')
      return next
    }, { replace: true })
  }

  return (
    <>
      <div className="mb-4 flex flex-wrap items-center gap-3">
        <h1 className="sr-only">Metrics</h1>
        <select aria-label="Server" className="control w-56 font-medium" value={server.id} onChange={(e) => choose('server', e.target.value)}>
          {byName.map((s) => <option key={s.id} value={s.id}>{s.name}</option>)}
        </select>
        <RangePicker range={range} onChange={(r) => choose('range', r)} />
        {logs.length > 1 && (
          <select aria-label="Access log" className="control" value={source} onChange={(e) => choose('source', e.target.value)}>
            <option value="">All access logs</option>
            {logs.map((name) => <option key={name} value={name}>{name}</option>)}
          </select>
        )}
        <ServerStateLabel server={server} now={now} />
      </div>
      <div className="mb-4 empty:hidden"><ServerFindings server={server} /></div>
      {history.failed && <StaleNotice hasData={history.data !== null} />}
      {server.state === 'new' ? (
        <p className="card p-6 text-sm">No data yet. Start the agent on this server.</p>
      ) : !history.data ? !history.failed && <ChartSkeletons /> : (
        <div className={history.dataKey === key ? '' : 'opacity-50'}>
          <Charts history={history.data} hasLog={logs.length > 0} />
        </div>
      )}
    </>
  )
}

function RangePicker({ range, onChange }: { range: Range; onChange: (range: Range) => void }) {
  return (
    <div role="group" aria-label="Time range" className="flex rounded-md border border-line bg-surface p-0.5">
      {ranges.map((r) => (
        <button
          key={r}
          type="button"
          aria-pressed={r === range}
          className={`h-8 rounded px-3 text-sm ${r === range ? 'bg-ink font-medium text-surface' : 'text-quiet hover:text-ink'}`}
          onClick={() => onChange(r)}
        >
          {r}
        </button>
      ))}
    </div>
  )
}

function ChartSkeletons() {
  return (
    <div className="grid gap-4 lg:grid-cols-2">
      {Array.from({ length: 4 }, (_, i) => <Skeleton key={i} className="h-60" />)}
    </div>
  )
}

function Charts({ history, hasLog }: { history: History; hasLog: boolean }) {
  const [cursor, setCursor] = useState<number | null>(null)
  const v = useMemo(() => prepare(history), [history])
  const shared = { times: history.times, pointSeconds: history.point_seconds, cursor, onCursor: setCursor }
  return (
    <div className="space-y-4">
      <div className="grid gap-4 lg:grid-cols-2">
        {hasLog && (
          <>
            <LineChart title="Requests" series={v.requests} unit={() => perSecond} {...shared} />
            <LineChart title="Errors" series={v.errors} unit={() => perSecond} {...shared} />
            <LineChart title="Response time" series={v.latency} unit={durationUnit} empty={v.hasRequests ? 'This log has no response times' : undefined} {...shared} />
          </>
        )}
        <LineChart title="CPU" series={v.cpu} unit={() => percent} max={100} {...shared} />
        <LineChart title="Memory" series={v.memory} unit={byteUnit} limit={v.memoryTotal === null ? undefined : { name: 'Installed', value: v.memoryTotal }} {...shared} />
        <LineChart title="Disk" series={v.disks} unit={() => percent} max={100} {...shared} />
        <LineChart title="Network" series={v.network} unit={byteRateUnit} {...shared} />
        <LineChart title="Load, one-minute average" series={v.load} unit={() => plain} {...shared} />
      </div>
      <ContainerTable history={history} />
    </div>
  )
}

function prepare(h: History) {
  const length = h.times.length
  const metric = (name: string, label = '') => h.metrics.find((m) => m.name === name && m.label === label)?.values ?? []
  const total = (name: string) => sum(h.metrics.filter((m) => m.name === name).map((m) => m.values), length)
  const status = (code: number) => h.requests.find((r) => r.class === code)?.values
  const all = sum(h.requests.map((r) => r.values), length)
  // Without a single error there is no series for it, but the requests show that it was zero.
  const none = all.map((v) => (v === null ? null : 0))
  const disks = h.metrics.filter((m) => m.name === 'host.disk.used').map((m): Series => {
    const size = metric('host.disk.total', m.label)
    return { name: m.label, values: m.values.map((used, i) => (used !== null && size[i] ? (100 * used) / size[i] : null)) }
  })
  return {
    hasRequests: h.requests.length > 0,
    requests: [{ name: 'Requests', values: all }],
    errors: [{ name: '4xx', values: status(4) ?? none }, { name: '5xx', values: status(5) ?? none }],
    latency: [{ name: 'p50', values: h.latency_p50_ms }, { name: 'p95', values: h.latency_p95_ms }],
    cpu: [{ name: 'CPU', values: metric('host.cpu.usage') }],
    memory: [{ name: 'Used', values: metric('host.memory.used') }],
    memoryTotal: peak(metric('host.memory.total')),
    disks: disks.toSorted((a, b) => (peak(b.values) ?? 0) - (peak(a.values) ?? 0)).slice(0, maxLines).toSorted((a, b) => a.name.localeCompare(b.name)),
    network: [{ name: 'Received', values: total('host.network.receive') }, { name: 'Sent', values: total('host.network.transmit') }],
    load: [{ name: 'Load', values: metric('host.load1') }],
  }
}
