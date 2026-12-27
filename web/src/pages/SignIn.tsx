import { type FormEvent, useState } from 'react'
import { ApiError, signIn } from '../api.ts'

const messages: Record<string, string> = {
  wrong_password: 'Wrong password.',
  too_many_attempts: 'Too many attempts. Try again in a few minutes.',
  no_password_set: 'No password is set yet. Run "gozcutelemetri set-password" on the panel’s host.',
}

export function SignIn({ onSignedIn }: { onSignedIn: () => void }) {
  const [password, setPassword] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)

  async function submit(event: FormEvent) {
    event.preventDefault()
    setBusy(true)
    setError('')
    try {
      await signIn(password)
      onSignedIn()
    } catch (e) {
      setError((e instanceof ApiError && messages[e.code]) || 'Sign-in failed. The panel cannot be reached.')
      setBusy(false)
    }
  }

  return (
    <main className="mx-auto flex min-h-screen max-w-sm flex-col justify-center p-4">
      <form onSubmit={submit} className="card space-y-4 p-6">
        <h1 className="text-lg font-semibold">gozcutelemetri</h1>
        <label className="block text-sm">
          Password
          <input
            type="password"
            autoComplete="current-password"
            autoFocus
            required
            value={password}
            onChange={(e) => setPassword(e.target.value)}
            aria-invalid={error !== ''}
            aria-describedby="sign-in-error"
            className="control mt-1 w-full"
          />
        </label>
        <button type="submit" disabled={busy} className="h-9 w-full rounded-md bg-ink text-sm font-medium text-surface disabled:opacity-60">
          Sign in
        </button>
        <p id="sign-in-error" role="alert" className="min-h-5 text-sm">{error}</p>
      </form>
    </main>
  )
}
