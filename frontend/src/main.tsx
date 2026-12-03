import { StrictMode, useCallback, useEffect, useRef, useState } from 'react'
import { createRoot } from 'react-dom/client'
import './index.css'
import { AUTH_REQUIRED, ApiError, api } from './api'
import type { Me } from './types'
import { replace, useRoute } from './router'
import { OrderList } from './pages/OrderList'
import { OrderForm } from './pages/OrderForm'
import { Login } from './pages/Login'
import { AdminLogin } from './pages/AdminLogin'
import { ErrorBar, errorMessage } from './components/ErrorBar'

type AuthState =
  | { kind: 'loading' }
  | { kind: 'out' }
  | { kind: 'error'; message: string }
  | { kind: 'in'; me: Me }

function App() {
  const route = useRoute()
  const [auth, setAuth] = useState<AuthState>({ kind: 'loading' })
  // Remembered so that, when a session ends, the admin goes back to the
  // admin sign-in and the user to the Google one.
  const role = useRef<Me['role'] | null>(null)

  // Ask the server who is signed in; a 401 means nobody.
  const loadMe = useCallback(async () => {
    try {
      const me = await api.me()
      role.current = me.role
      setAuth({ kind: 'in', me })
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) setAuth({ kind: 'out' })
      else setAuth({ kind: 'error', message: errorMessage(err) })
    }
  }, [])

  useEffect(() => {
    loadMe()
    // Any API call that gets a 401 later (expired session) signs out.
    const onAuthRequired = () => {
      if (role.current === 'admin') replace('#/admin')
      setAuth({ kind: 'out' })
    }
    window.addEventListener(AUTH_REQUIRED, onAuthRequired)
    return () => window.removeEventListener(AUTH_REQUIRED, onAuthRequired)
  }, [loadMe])

  async function logout() {
    const wasAdmin = role.current === 'admin'
    try {
      await api.logout()
    } finally {
      // Also drops any old ?erro= so the sign-in screen starts clean.
      replace(wasAdmin ? '/#/admin' : '/#/')
      setAuth({ kind: 'out' })
    }
  }

  switch (auth.kind) {
    case 'loading':
      return <p className="py-16 text-center text-stone-500">Carregando…</p>
    case 'out':
      return route.name === 'admin' ? (
        <AdminLogin
          onSignedIn={async () => {
            replace('#/')
            await loadMe()
          }}
        />
      ) : (
        <Login />
      )
    case 'error':
      return (
        <div className="p-4">
          <ErrorBar message={auth.message} onRetry={loadMe} />
        </div>
      )
  }

  const readOnly = auth.me.role === 'admin'
  switch (route.name) {
    case 'list':
      return <OrderList view={route.view} me={auth.me} onLogout={logout} />
    case 'admin': // already signed in: just show the list
      return <OrderList view="active" me={auth.me} onLogout={logout} />
    case 'new':
      // The admin can't create orders; show the list instead.
      return readOnly ? <OrderList view="active" me={auth.me} onLogout={logout} /> : <OrderForm key="new" />
    case 'edit':
      return <OrderForm key={route.id} id={route.id} readOnly={readOnly} />
  }
}

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <App />
  </StrictMode>,
)
