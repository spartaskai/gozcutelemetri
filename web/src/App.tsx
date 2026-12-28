import { useCallback, useEffect, useState } from 'react'
import { BrowserRouter, Navigate, NavLink, Route, Routes, useSearchParams } from 'react-router-dom'
import { ApiError, checkSession, signOut } from './api.ts'
import { Errors } from './pages/Errors.tsx'
import { Metrics } from './pages/Metrics.tsx'
import { SignIn } from './pages/SignIn.tsx'
import { Status } from './pages/Status.tsx'

type Session = 'unknown' | 'in' | 'out'

const shared = ['server', 'range', 'source']

export function App() {
  const [session, setSession] = useState<Session>('unknown')
  const onSignedOut = useCallback(() => setSession('out'), [])

  useEffect(() => {
    const abort = new AbortController()
    checkSession(abort.signal).then(
      () => setSession('in'),
      (error: unknown) => {
        // Without an answer the pages say themselves that the panel cannot be reached.
        if (!abort.signal.aborted) setSession(error instanceof ApiError && error.status === 401 ? 'out' : 'in')
      },
    )
    return () => abort.abort()
  }, [])

  if (session === 'unknown') return null
  if (session === 'out') return <SignIn onSignedIn={() => setSession('in')} />
  return (
    <BrowserRouter>
      <Header onSignedOut={onSignedOut} />
      <main className="mx-auto max-w-7xl p-4">
        <Routes>
          <Route path="/" element={<Status onSignedOut={onSignedOut} />} />
          <Route path="/metrics" element={<Metrics onSignedOut={onSignedOut} />} />
          <Route path="/errors" element={<Errors onSignedOut={onSignedOut} />} />
          <Route path="*" element={<Navigate to="/" replace />} />
        </Routes>
      </main>
    </BrowserRouter>
  )
}

function Header({ onSignedOut }: { onSignedOut: () => void }) {
  const [failed, setFailed] = useState(false)
  const [params] = useSearchParams()
  // The pages about one server keep what they have in common.
  const search = new URLSearchParams([...params].filter(([name]) => shared.includes(name))).toString()
  const link = ({ isActive }: { isActive: boolean }) =>
    `border-b-2 py-3 text-sm ${isActive ? 'border-ink font-medium' : 'border-transparent text-quiet hover:text-ink'}`

  async function leave() {
    try {
      await signOut()
      onSignedOut()
    } catch (error) {
      if (error instanceof ApiError && error.status === 401) onSignedOut()
      else setFailed(true)
    }
  }

  return (
    <header className="border-b border-line bg-surface">
      <nav className="mx-auto flex max-w-7xl items-center gap-5 px-4">
        <span className="hidden font-semibold sm:block">gozcutelemetri</span>
        <NavLink to="/" end className={link}>Status</NavLink>
        <NavLink to={{ pathname: '/metrics', search }} className={link}>Metrics</NavLink>
        <NavLink to={{ pathname: '/errors', search }} className={link}>Errors</NavLink>
        <button type="button" className="ml-auto py-3 text-sm text-quiet hover:text-ink" onClick={leave}>
          {failed ? 'Sign-out failed, try again' : 'Sign out'}
        </button>
      </nav>
    </header>
  )
}
