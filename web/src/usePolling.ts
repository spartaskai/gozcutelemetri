import { useEffect, useRef, useState } from 'react'
import { ApiError } from './api.ts'

export interface Polled<T> {
  data: T | null
  /** The key that data belongs to; it lags behind while the next answer is on its way. */
  dataKey: string
  failed: boolean
}

/**
 * Loads now, whenever key changes, and every interval while the page is visible. The last answer stays
 * until the next one arrives. A lost session is reported through onSignedOut. The key stands for
 * everything that load depends on; a new function alone does not load again.
 */
export function usePolling<T>(
  key: string,
  load: (signal: AbortSignal) => Promise<T>,
  interval: number,
  onSignedOut: () => void,
): Polled<T> {
  const [state, setState] = useState<Polled<T>>({ data: null, dataKey: '', failed: false })
  const latest = useRef({ load, onSignedOut })

  useEffect(() => {
    latest.current = { load, onSignedOut }
  })

  useEffect(() => {
    const abort = new AbortController()
    let timer: number | undefined

    async function run() {
      window.clearTimeout(timer)
      if (!document.hidden) {
        try {
          const data = await latest.current.load(abort.signal)
          if (abort.signal.aborted) return
          setState({ data, dataKey: key, failed: false })
        } catch (error) {
          if (abort.signal.aborted) return
          if (error instanceof ApiError && error.status === 401) {
            latest.current.onSignedOut()
            return
          }
          setState((previous) => ({ ...previous, failed: true }))
        }
        timer = window.setTimeout(run, interval)
      }
    }

    const onVisible = () => {
      if (!document.hidden) void run()
    }
    void run()
    document.addEventListener('visibilitychange', onVisible)
    return () => {
      abort.abort()
      window.clearTimeout(timer)
      document.removeEventListener('visibilitychange', onVisible)
    }

  }, [key, interval])

  return state
}
