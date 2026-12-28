import type { ReactNode } from 'react'
import { useSearchParams } from 'react-router-dom'
import { getServers, type Range, ranges, type Server } from '../api.ts'
import { usePolling } from '../usePolling.ts'
import { StaleNotice } from './LoadState.tsx'
import { Segments } from './Segments.tsx'
import { ServerFindings, ServerStateLabel } from './ServerHealth.tsx'

const refresh = 30_000

/** What the address of the page selects. */
export interface View {
  server: Server
  range: Range
  /** The chosen access log, empty for all. */
  source: string
  param: (name: string) => string
  /** Changes the address; an empty value removes the name. */
  choose: (changes: Record<string, string>) => void
}

interface Props {
  title: string
  skeleton: ReactNode
  /** Names in the address that belong to one server only. */
  ofServer?: string[]
  controls?: (view: View) => ReactNode
  children: (view: View) => ReactNode
  onSignedOut: () => void
}

/** The frame of a page about one server: it loads the servers and offers server, time range and access log. */
export function ServerPage({ title, skeleton, ofServer = [], controls, children, onSignedOut }: Props) {
  const servers = usePolling('servers', getServers, refresh, onSignedOut)
  const [params, setParams] = useSearchParams()
  if (!servers.data) return servers.failed ? <StaleNotice hasData={false} /> : skeleton
  const byName = servers.data.servers.toSorted((a, b) => a.name.localeCompare(b.name))
  const server = byName.find((s) => String(s.id) === params.get('server')) ?? byName[0]
  if (!server) {
    return <p className="card p-6 text-sm">No servers yet. Add one with <code>gozcutelemetri add-server -name web-1</code></p>
  }
  const view: View = {
    server,
    range: ranges.find((r) => r === params.get('range')) ?? '1h',
    source: server.logs.find((name) => name === params.get('source')) ?? '',
    param: (name) => params.get(name) ?? '',
    choose: (changes) => setParams((previous) => {
      const next = new URLSearchParams(previous)
      for (const [name, value] of Object.entries(changes)) {
        if (value) next.set(name, value)
        else next.delete(name)
      }
      return next
    }, { replace: true }),
  }
  const forgotten = Object.fromEntries(['source', ...ofServer].map((name) => [name, '']))
  return (
    <>
      <div className="mb-4 flex flex-wrap items-center gap-3">
        <h1 className="sr-only">{title}</h1>
        <select aria-label="Server" className="control w-56 font-medium" value={server.id} onChange={(e) => view.choose({ ...forgotten, server: e.target.value })}>
          {byName.map((s) => <option key={s.id} value={s.id}>{s.name}</option>)}
        </select>
        <Segments label="Time range" options={ranges.map((r) => ({ value: r, text: r }))} value={view.range} onChange={(range) => view.choose({ range })} />
        {server.logs.length > 1 && (
          <select aria-label="Access log" className="control" value={view.source} onChange={(e) => view.choose({ source: e.target.value })}>
            <option value="">All access logs</option>
            {server.logs.map((name) => <option key={name} value={name}>{name}</option>)}
          </select>
        )}
        {controls?.(view)}
        <ServerStateLabel server={server} now={servers.data.now} />
      </div>
      <div className="mb-4 empty:hidden"><ServerFindings server={server} /></div>
      {server.state === 'new' ? <p className="card p-6 text-sm">No data yet. Start the agent on this server.</p> : children(view)}
    </>
  )
}
