import { useMemo, useState } from 'react'
import { getHistory, type History } from '../api.ts'
import { LineChart, type Series } from '../charts/LineChart.tsx'
import { peak, sum } from '../charts/scale.ts'
import { ContainerTable } from '../components/ContainerTable.tsx'
import { Skeleton, StaleNotice } from '../components/LoadState.tsx'
import { ServerPage, type View } from '../components/ServerPage.tsx'
import { byteRateUnit, byteUnit, durationUnit, percent, perSecond, plain } from '../format.ts'
import { usePolling } from '../usePolling.ts'

const refresh = 30_000
/** More lines than this cannot be told apart; the table of the chart still lists what is drawn. */
const maxLines = 4

export function Metrics({ onSignedOut }: { onSignedOut: () => void }) {
  return (
    <ServerPage title="Metrics" skeleton={<ChartSkeletons />} onSignedOut={onSignedOut}>
      {(view) => <ServerMetrics view={view} onSignedOut={onSignedOut} />}
    </ServerPage>
  )
}

function ServerMetrics({ view: { server, range, source }, onSignedOut }: { view: View; onSignedOut: () => void }) {
  const key = `${server.id} ${range} ${source}`
  const history = usePolling(key, (signal) => getHistory(server.id, range, source, signal), refresh, onSignedOut)
  return (
    <>
      {history.failed && <StaleNotice hasData={history.data !== null} />}
      {!history.data ? !history.failed && <ChartSkeletons /> : (
        <div className={history.dataKey === key ? '' : 'opacity-50'}>
          <Charts history={history.data} hasLog={server.logs.length > 0} />
        </div>
      )}
    </>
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
