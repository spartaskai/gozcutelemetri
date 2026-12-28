import type { ReactNode } from 'react'
import { Link } from 'react-router-dom'
import { getServers, type Server, type Usage } from '../api.ts'
import { Skeleton, StaleNotice } from '../components/LoadState.tsx'
import { count, Findings, ServerFindings, ServerStateLabel } from '../components/ServerHealth.tsx'
import { age, durationUnit, percent, perSecond, usage, withUnit } from '../format.ts'
import { usePolling } from '../usePolling.ts'

const refresh = 10_000
const grid = 'md:grid md:grid-cols-[minmax(12rem,2fr)_minmax(4rem,.7fr)_minmax(8rem,1.2fr)_minmax(8rem,1.2fr)_repeat(3,minmax(5rem,.8fr))] md:gap-4'

export function Status({ onSignedOut }: { onSignedOut: () => void }) {
  const { data, failed } = usePolling('servers', getServers, refresh, onSignedOut)
  return (
    <>
      <h1 className="mb-4 text-lg font-semibold">Status</h1>
      {failed && <StaleNotice hasData={data !== null} />}
      {data?.refused_alerts && (
        <div className="card mb-4 px-4 py-3">
          <Findings texts={[`Webhook fails: ${count(data.refused_alerts.count, 'alert')} waiting for up to ${age(Date.parse(data.now) - Date.parse(data.refused_alerts.oldest_at))}. The reason is in the log of the server.`]} />
        </div>
      )}
      {!data ? (
        !failed && <Skeleton className="h-40" />
      ) : data.servers.length === 0 ? (
        <p className="card p-6 text-sm">
          No servers yet. Add one with <code className="rounded bg-page px-1 py-0.5">gozcutelemetri add-server -name web-1</code>
        </p>
      ) : (
        <div className="card">
          <div aria-hidden className={`hidden border-b border-line px-4 py-2 text-xs text-quiet ${grid}`}>
            <span>Server</span><span>CPU</span><span>Memory</span><span>Fullest disk</span><span>Requests</span><span>5xx</span><span title="95 of 100 requests were faster">p95</span>
          </div>
          <ul>
            {data.servers.map((s) => <ServerRow key={s.id} server={s} now={data.now} />)}
          </ul>
        </div>
      )}
    </>
  )
}

function ServerRow({ server, now }: { server: Server; now: string }) {
  const { traffic, cpu, memory } = server
  const disk = server.disks.toSorted((a, b) => b.used / b.total - a.used / a.total)[0] ?? null
  const online = server.state === 'online'
  return (
    <li className="border-b border-line last:border-b-0">
      <Link to={`/metrics?server=${server.id}`} className="group block px-4 py-3 hover:bg-page">
        <div className={`items-start ${grid}`}>
          <div className="min-w-0">
            <div className="truncate font-medium underline-offset-2 group-hover:underline" title={server.name}>{server.name}</div>
            <ServerStateLabel server={server} now={now} />
          </div>
          {online && (
            <>
              <Cell label="CPU">{cpu === null ? null : withUnit(cpu, percent)}</Cell>
              <Cell label="Memory">{memory && <Meter usage={memory} />}</Cell>
              <Cell label="Fullest disk">{disk && <Meter usage={disk} />}</Cell>
              <Cell label="Requests">{traffic && withUnit(traffic.requests_per_second, perSecond)}</Cell>
              <Cell label="5xx">{traffic && traffic.server_error_share !== null ? withUnit(traffic.server_error_share * 100, percent) : null}</Cell>
              <Cell label="p95">{traffic && traffic.p95_ms !== null ? withUnit(traffic.p95_ms, durationUnit(traffic.p95_ms)) : null}</Cell>
            </>
          )}
        </div>
        <div className="mt-1 empty:hidden"><ServerFindings server={server} /></div>
      </Link>
    </li>
  )
}

function Cell({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="mt-2 flex items-baseline justify-between gap-4 text-sm md:mt-0 md:block">
      <span className="text-quiet md:sr-only">{label}</span>
      {children ?? <span className="text-quiet" title="No data">–<span className="sr-only"> No data</span></span>}
    </div>
  )
}

function Meter({ usage: { label, used, total } }: { usage: Usage }) {
  return (
    <span className="block w-40 max-w-full text-right md:text-left">
      <span className="whitespace-nowrap">{usage(used, total)}</span>
      <span aria-hidden className="mt-1 block h-1 overflow-hidden rounded-full" style={{ background: 'var(--track)' }}>
        <span className="block h-full rounded-full bg-accent" style={{ width: `${total > 0 ? (100 * used) / total : 0}%` }} />
      </span>
      {label && label !== '/' && <span className="block truncate text-xs text-quiet" title={label}>{label}</span>}
    </span>
  )
}
