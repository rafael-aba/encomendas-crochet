import { useState, type FormEvent } from 'react'
import { api } from '../api'
import { errorMessage } from '../components/ErrorBar'
import { inputClass } from '../components/Field'

/**
 * #/admin: sign-in with ADMIN_USER and ADMIN_PASSWORD, linked from the
 * Google sign-in screen. The admin reads every user's orders; the session
 * is read-only.
 */
export function AdminLogin({ onSignedIn }: { onSignedIn: () => void }) {
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [error, setError] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)

  async function submit(e: FormEvent) {
    e.preventDefault()
    setError(null)
    setBusy(true)
    try {
      await api.adminLogin(username, password)
      onSignedIn()
    } catch (err) {
      // The server's own message: wrong credentials, too many attempts, or
      // admin sign-in turned off.
      setError(errorMessage(err))
      setPassword('')
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="flex min-h-dvh flex-col items-center justify-center gap-6 px-6">
      <img src="/icon.svg" alt="" className="size-20" />
      <div className="text-center">
        <h1 className="text-2xl font-semibold">Administrador</h1>
        <p className="mt-1 text-stone-500">Acesso somente leitura.</p>
      </div>

      <form onSubmit={submit} className="w-full max-w-sm space-y-4">
        <div>
          <label htmlFor="admin-user" className="mb-1 block font-medium text-stone-700">
            Usuário
          </label>
          <input id="admin-user" className={inputClass(false)} autoComplete="username" autoCapitalize="none"
            required value={username} onChange={(e) => setUsername(e.target.value)} />
        </div>
        <div>
          <label htmlFor="admin-password" className="mb-1 block font-medium text-stone-700">
            Senha
          </label>
          <input id="admin-password" type="password" className={inputClass(false)} autoComplete="current-password"
            required value={password} onChange={(e) => setPassword(e.target.value)} />
        </div>

        {error && (
          <p role="alert" className="rounded-xl bg-red-50 p-3 text-red-800 ring-1 ring-red-200">
            {error}
          </p>
        )}

        <button type="submit" disabled={busy}
          className="min-h-12 w-full rounded-xl bg-brand text-lg font-semibold text-white shadow active:bg-brand-dark disabled:opacity-60">
          {busy ? 'Entrando…' : 'Entrar'}
        </button>
      </form>

      <a href="#/" className="min-h-10 content-center px-3 text-stone-500 underline">
        Entrar com Google
      </a>
    </div>
  )
}
