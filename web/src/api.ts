// The panel API. The Go side of this contract is internal/httpapi/view.go.

export type ServerState = 'online' | 'offline' | 'new'
export type SourceState = 'ok' | 'waiting' | 'error'

export interface Source {
  name: string
  kind: string
  state: SourceState
  error?: string
  skipped: number
}

export interface Usage {
  label: string
  used: number
  total: number
}

export interface Server {
  id: number
  name: string
  state: ServerState
  hostname: string
  version: string
  last_seen_at: string | null
  newest_record_at: string | null
  clock_offset_ms: number
  metrics_dropped: number
  batches_rejected: number
  out_of_range: number
  series_refused: number
  sources: Source[]
  /** Names of the sources that produce requests. */
  logs: string[]
  traffic: { requests_per_second: number; server_error_share: number | null; p95_ms: number | null } | null
  cpu: number | null
  load1: number | null
  memory: Usage | null
  disks: Usage[]
  containers: { name: string; cpu: number | null; memory: number | null }[]
}

export interface ServerList {
  now: string
  servers: Server[]
  /** null when the webhook takes the alerts. */
  refused_alerts: { count: number; oldest_at: string } | null
}

/** One value per entry of History.times; null means that there is no data. */
export type Values = (number | null)[]

export interface History {
  times: number[]
  point_seconds: number
  requests: { class: number; values: Values }[]
  latency_p50_ms: Values
  latency_p95_ms: Values
  metrics: { name: string; label: string; values: Values }[]
}

export interface ErrorCount {
  requests: number
  /** The most frequent one first. */
  statuses: { status: number; requests: number }[]
  first_at: string
  last_at: string
}

/** The items with the most errors; total counts the others too. */
export interface ErrorList<T> {
  total: number
  items: T[]
}

export interface ErrorClient extends ErrorCount {
  /** null when the log does not contain it, and for others: clients over the limit of the server. */
  address: string | null
  others: boolean
  /** null when the log does not contain them. */
  urls: number | null
  more_urls: boolean
}

export interface ErrorURL extends ErrorCount {
  /** null when the log does not contain it, and for others: URLs over the limit of the server. */
  url: { method: string; host: string; path: string } | null
  others: boolean
  /** null when the log does not contain them. */
  clients: number | null
  more_clients: boolean
}

/** Empty texts select everything. Method, host and path belong together. */
export interface ErrorFilter {
  source: string
  class: '' | '4' | '5'
  client: string
  method: string
  host: string
  path: string
}

export type Range = '1h' | '6h' | '24h' | '7d' | '30d'
export const ranges: Range[] = ['1h', '6h', '24h', '7d', '30d']

export class ApiError extends Error {
  readonly status: number
  readonly code: string

  constructor(status: number, code: string) {
    super(code)
    this.status = status
    this.code = code
  }
}

async function request(path: string, init?: RequestInit): Promise<Response> {
  const response = await fetch(path, init)
  if (!response.ok) {
    const body: unknown = await response.json().catch(() => null)
    const code = body && typeof body === 'object' && 'code' in body ? String(body.code) : 'unknown'
    throw new ApiError(response.status, code)
  }
  return response
}

export async function checkSession(signal: AbortSignal): Promise<void> {
  await request('/api/session', { signal })
}

export async function signIn(password: string): Promise<void> {
  await request('/api/session', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ password }),
  })
}

export async function signOut(): Promise<void> {
  await request('/api/session', { method: 'DELETE' })
}

export async function getServers(signal: AbortSignal): Promise<ServerList> {
  return (await request('/api/servers', { signal })).json()
}

export async function getHistory(id: number, range: Range, source: string, signal: AbortSignal): Promise<History> {
  const query = new URLSearchParams({ range })
  if (source) query.set('source', source)
  return (await request(`/api/servers/${id}/metrics?${query}`, { signal })).json()
}

export async function getErrors(
  id: number, range: Range, filter: ErrorFilter, signal: AbortSignal,
): Promise<{ clients: ErrorList<ErrorClient>; urls: ErrorList<ErrorURL> }> {
  const query = new URLSearchParams({ range, ...filter })
  return (await request(`/api/servers/${id}/errors?${query}`, { signal })).json()
}
