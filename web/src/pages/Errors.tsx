import type { ReactNode } from 'react'
import { type ErrorCount, type ErrorFilter, type ErrorList, type ErrorURL, getErrors, type Range } from '../api.ts'
import { Skeleton, StaleNotice } from '../components/LoadState.tsx'
import { Segments } from '../components/Segments.tsx'
import { ServerPage, type View } from '../components/ServerPage.tsx'
import { moment, number } from '../format.ts'
import { usePolling } from '../usePolling.ts'

/** A month of errors takes longer to read and changes less. */
const refresh: Record<Range, number> = { '1h': 30_000, '6h': 30_000, '24h': 30_000, '7d': 300_000, '30d': 300_000 }

const classes: { value: ErrorFilter['class']; text: string }[] = [
  { value: '', text: 'All' }, { value: '4', text: '4xx' }, { value: '5', text: '5xx' },
]
const shownStatuses = 3

const chosenClass = (view: View) => classes.find((c) => c.value === view.param('class'))?.value ?? ''

export function Errors({ onSignedOut }: { onSignedOut: () => void }) {
  return (
    <ServerPage
      title="Errors"
      skeleton={<ListSkeletons />}
      ofServer={['client', 'method', 'host', 'path']}
      controls={(view) => view.server.logs.length > 0 && (
        <Segments label="Status" options={classes} value={chosenClass(view)} onChange={(value) => view.choose({ class: value })} />
      )}
      onSignedOut={onSignedOut}
    >
      {(view) => view.server.logs.length > 0
        ? <ServerErrors view={view} onSignedOut={onSignedOut} />
        : <p className="card p-6 text-sm">The agent on this server reads no access log.</p>}
    </ServerPage>
  )
}

function ListSkeletons() {
  return <div className="grid gap-4 lg:grid-cols-2"><Skeleton className="h-96" /><Skeleton className="h-96" /></div>
}

function ServerErrors({ view, onSignedOut }: { view: View; onSignedOut: () => void }) {
  const { server, range, source, param, choose } = view
  const filter: ErrorFilter = {
    source, class: chosenClass(view), client: param('client'), method: param('method'), host: param('host'), path: param('path'),
  }
  const key = JSON.stringify([server.id, range, filter])
  const errors = usePolling(key, (signal) => getErrors(server.id, range, filter, signal), refresh[range], onSignedOut)
  if (!errors.data) return errors.failed ? <StaleNotice hasData={false} /> : <ListSkeletons />
  const { clients, urls } = errors.data
  const chooseURL = (url: ErrorURL['url']) => choose({ method: url?.method ?? '', host: url?.host ?? '', path: url?.path ?? '' })
  return (
    <>
      {errors.failed && <StaleNotice hasData />}
      <div className={`grid items-start gap-4 lg:grid-cols-2 ${errors.dataKey === key ? '' : 'opacity-50'}`}>
        <List
          title="Clients" heading="Address" list={clients} related="URLs" chosen={filter.client !== ''} onShowAll={() => choose({ client: '' })}
          row={(c) => ({
            key: c.address ?? `${c.others}`,
            name: c.address && <span className="break-all">{c.address}</span>,
            missing: c.others ? 'Other clients' : 'No address in the log',
            related: count(c.urls, c.more_urls),
            onChoose: () => choose({ client: c.address ?? '' }),
          })}
        />
        <List
          title="URLs" heading="URL" list={urls} related="Clients" chosen={filter.path !== ''} onShowAll={() => chooseURL(null)}
          row={(u) => ({
            key: JSON.stringify([u.url, u.others]),
            name: u.url && (
              <>
                <span className="break-all">{u.url.path}</span>
                <span className="block break-all text-xs text-quiet">{u.url.method} {u.url.host}</span>
              </>
            ),
            missing: u.others ? 'Other URLs' : 'No URL in the log',
            related: count(u.clients, u.more_clients),
            onChoose: () => chooseURL(u.url),
          })}
        />
      </div>
    </>
  )
}

interface Row {
  key: string
  /** What the row is about; null when it is not known, then missing says why. */
  name: ReactNode | null
  missing: string
  related: ReactNode
  onChoose: () => void
}

function List<T extends ErrorCount>({ title, heading, list, related, chosen, onShowAll, row }: {
  title: string
  /** The heading of the names. */
  heading: string
  list: ErrorList<T>
  /** The heading of the last count. */
  related: string
  /** One item is chosen, so the list holds nothing else. */
  chosen: boolean
  onShowAll: () => void
  row: (item: T) => Row
}) {
  const hidden = list.total > list.items.length
  return (
    <section className="card" aria-label={title}>
      <div className="flex h-11 items-center gap-2 border-b border-line px-4 text-sm">
        <h2 className="font-medium">{title}</h2>
        {!chosen && list.total > 0 && <span className="text-quiet">{hidden ? `${number(list.items.length)} of ${number(list.total)}` : number(list.total)}</span>}
        {chosen && <button type="button" className="control ml-auto h-7 px-2 sm:text-xs" onClick={onShowAll}>Show all</button>}
      </div>
      {list.items.length === 0 ? <p className="p-4 text-sm">No errors in this time.</p> : (
        <table className="w-full table-fixed text-sm">
          <thead className="text-left text-xs text-quiet">
            <tr className="border-b border-line">
              <th scope="col" className="py-2 pl-4 font-normal">{heading}</th>
              <th scope="col" className="w-16 py-2 text-right font-normal">Errors</th>
              <th scope="col" className="w-24 py-2 pl-4 font-normal">Status</th>
              <th scope="col" className="hidden w-16 py-2 text-right font-normal sm:table-cell">{related}</th>
              <th scope="col" className="hidden w-32 py-2 pr-4 text-right font-normal sm:table-cell">Last seen</th>
            </tr>
          </thead>
          <tbody className="tabular-nums">
            {list.items.map((item) => {
              const r = row(item)
              const link = r.name !== null && !chosen
              return (
                <tr key={r.key} className={`relative border-b border-line align-top last:border-b-0 ${link ? 'group hover:bg-page' : ''}`}>
                  <th scope="row" className="py-2 pl-4 text-left font-normal">
                    {link
                      ? <button type="button" className="text-left underline-offset-2 after:absolute after:inset-0 group-hover:underline" onClick={r.onChoose}>{r.name}</button>
                      : r.name ?? <span className="text-quiet">{r.missing}</span>}
                  </th>
                  <td className="py-2 text-right">{number(item.requests)}</td>
                  <td className="py-2 pl-4"><Statuses item={item} /></td>
                  <td className="hidden py-2 text-right sm:table-cell">{r.related}</td>
                  <td className="hidden whitespace-nowrap py-2 pr-4 text-right sm:table-cell" title={`First seen ${moment(item.first_at)}`}>{moment(item.last_at)}</td>
                </tr>
              )
            })}
          </tbody>
        </table>
      )}
    </section>
  )
}

function Statuses({ item: { statuses } }: { item: ErrorCount }) {
  if (statuses.length === 1) return statuses[0]!.status
  const more = statuses.length - shownStatuses
  return (
    <>
      {statuses.slice(0, shownStatuses).map((s) => (
        <span key={s.status} className="block whitespace-nowrap">{s.status} <span className="text-quiet">× {number(s.requests)}</span></span>
      ))}
      {more > 0 && <span className="text-quiet">{more} more</span>}
    </>
  )
}

/** "100+" when there were more than the server keeps. */
function count(value: number | null, more: boolean) {
  if (value === null) return <span className="text-quiet" title="No data">–<span className="sr-only"> No data</span></span>
  return more ? `${number(value)}+` : number(value)
}
