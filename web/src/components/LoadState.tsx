/** Shown above the last data when it could not be refreshed. */
export function StaleNotice({ hasData }: { hasData: boolean }) {
  return (
    <p role="alert" className="card mb-4 border-l-4 border-l-critical px-4 py-3 text-sm">
      {hasData ? 'The panel cannot be reached. The data below is not current.' : 'The panel cannot be reached. Trying again.'}
    </p>
  )
}

export function Skeleton({ className }: { className: string }) {
  return <div aria-hidden className={`card animate-pulse ${className}`} />
}
