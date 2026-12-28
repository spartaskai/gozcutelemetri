import type { Server } from '../api.ts'
import { age } from '../format.ts'

const states = {
  online: { color: 'bg-good', text: 'Online' },
  offline: { color: 'bg-critical', text: 'Offline' },
  new: { color: 'bg-quiet', text: 'Not connected yet' },
}

/** The state as a word and a colour, with the age of the last contact when it is lost. */
export function ServerStateLabel({ server, now }: { server: Server; now: string }) {
  const state = states[server.state]
  const problem = server.state === 'online' && server.sources.some((s) => s.state !== 'ok')
  return (
    <span className="inline-flex items-center gap-1.5 whitespace-nowrap text-sm">
      <span aria-hidden className={`size-2 rounded-full ${problem ? 'bg-warning' : state.color}`} />
      {problem ? 'Source problem' : state.text}
      {server.state === 'offline' && server.last_seen_at && (
        <span className="text-quiet">· last contact {age(Date.parse(now) - Date.parse(server.last_seen_at))} ago</span>
      )}
    </span>
  )
}

const minute = 60_000

/** Everything that makes the numbers of a server incomplete or late. */
function findings(server: Server): string[] {
  const found: string[] = []
  for (const s of server.sources) {
    if (s.state === 'error') found.push(`${s.name}: ${s.error || 'cannot be read'}`)
    if (s.state === 'waiting') found.push(`${s.name}: waiting, the queue on the server is full`)
    if (s.skipped > 0) found.push(`${s.name}: ${count(s.skipped, 'line')} could not be read`)
  }
  if (server.metrics_dropped > 0) found.push(`${count(server.metrics_dropped, 'measurement')} lost while the queue was full`)
  if (server.batches_rejected > 0) found.push(`${count(server.batches_rejected, 'batch', 'batches')} lost: damaged or refused`)
  if (server.out_of_range > 0) found.push(`${count(server.out_of_range, 'record')} refused: too old or in the future`)
  if (server.series_refused > 0) found.push(`${count(server.series_refused, 'measurement')} refused: too many different ones`)
  // Minutes are the smallest unit on record, so a smaller difference changes nothing.
  if (Math.abs(server.clock_offset_ms) >= minute) {
    found.push(`Clock is ${age(Math.abs(server.clock_offset_ms))} ${server.clock_offset_ms > 0 ? 'ahead' : 'behind'}`)
  }
  const measures = server.sources.some((s) => s.kind === 'host' && s.state === 'ok')
  if (measures && server.last_seen_at && server.newest_record_at) {
    const behind = Date.parse(server.last_seen_at) - Date.parse(server.newest_record_at)
    if (behind >= 2 * minute) found.push(`Catching up: data is ${age(behind)} behind`)
  }
  return found
}

export function count(n: number, one: string, many = `${one}s`): string {
  return `${n.toLocaleString('en-US')} ${n === 1 ? one : many}`
}

export function ServerFindings({ server }: { server: Server }) {
  const found = findings(server)
  return found.length ? <Findings texts={found} /> : null
}

export function Findings({ texts }: { texts: string[] }) {
  return (
    <ul className="space-y-0.5 text-sm">
      {texts.map((text) => (
        <li key={text} className="flex gap-1.5 break-words [overflow-wrap:anywhere]">
          <span aria-hidden className="mt-1.5 size-2 shrink-0 rounded-sm bg-warning" />
          {text}
        </li>
      ))}
    </ul>
  )
}
