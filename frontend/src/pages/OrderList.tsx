import { useCallback, useEffect, useState } from 'react'
import { api } from '../api'
import type { ListView, Me, Order, Status } from '../types'
import { isOpen, statusLabel } from '../status'
import { navigate, replace } from '../router'
import { OrderCard } from '../components/OrderCard'
import { Toast } from '../components/Toast'
import { ErrorBar, errorMessage } from '../components/ErrorBar'

const tabs: { view: ListView; label: string; href: string }[] = [
  { view: 'active', label: 'Em andamento', href: '#/' },
  { view: 'done', label: 'Concluídas', href: '#/concluidas' },
]

interface Undo {
  message: string
  run: () => void
}

interface Props {
  view: ListView
  me: Me
  onLogout: () => void
}

export function OrderList({ view, me, onLogout }: Props) {
  // The admin sees every user's orders but changes nothing (the server
  // enforces it too).
  const readOnly = me.role === 'admin'
  const [orders, setOrders] = useState<Order[] | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [busyId, setBusyId] = useState<string | null>(null)
  const [undo, setUndo] = useState<Undo | null>(null)

  const load = useCallback(async () => {
    setError(null)
    try {
      setOrders(await api.listOrders(view))
    } catch (err) {
      setError(errorMessage(err))
    }
  }, [view])

  useEffect(() => {
    setOrders(null)
    load()
  }, [load])

  // The undo bar disappears after 5 seconds.
  useEffect(() => {
    if (!undo) return
    const timer = setTimeout(() => setUndo(null), 5000)
    return () => clearTimeout(timer)
  }, [undo])

  async function changeStatus(order: Order, next: Status) {
    if (next === order.status) return
    setBusyId(order.id)
    try {
      const updated = await api.setStatus(order.id, next)
      // An order moving between open and done leaves the current tab straight away.
      setOrders((list) =>
        (list ?? [])
          .map((o) => (o.id === updated.id ? updated : o))
          .filter((o) => (view === 'active' ? isOpen(o.status) : !isOpen(o.status))),
      )
      setUndo({
        message: `Movida para ${statusLabel[next]}`,
        run: async () => {
          setUndo(null)
          try {
            await api.setStatus(order.id, order.status)
            await load()
          } catch (err) {
            setError(errorMessage(err))
          }
        },
      })
    } catch (err) {
      setError(errorMessage(err))
    } finally {
      setBusyId(null)
    }
  }

  return (
    <div className="min-h-dvh">
      <header className="sticky top-0 z-10 bg-brand text-white shadow">
        <div className="flex items-center justify-between pt-2 pr-2 pl-4">
          <div className="flex items-baseline gap-2">
            <h1 className="text-xl font-semibold">Encomendas</h1>
            {readOnly && (
              <span className="rounded-full bg-white/20 px-2 py-0.5 text-xs font-medium">Administrador · somente leitura</span>
            )}
          </div>
          <button type="button" onClick={onLogout} className="min-h-10 rounded-lg px-3 text-rose-100 active:bg-brand-dark">
            Sair
          </button>
        </div>
        <nav className="flex" aria-label="Filtro">
          {tabs.map((tab) => (
            <button
              key={tab.view}
              type="button"
              onClick={() => replace(tab.href)}
              aria-current={tab.view === view ? 'page' : undefined}
              className={`min-h-12 flex-1 border-b-4 font-medium ${
                tab.view === view ? 'border-white text-white' : 'border-transparent text-rose-200'
              }`}
            >
              {tab.label}
            </button>
          ))}
        </nav>
      </header>

      <main className="space-y-3 p-4 pb-28">
        {me.calendar === 'reconnect' && (
          <div role="alert" className="flex items-center justify-between gap-3 rounded-xl bg-orange-50 py-2 pr-2 pl-4 text-orange-900 ring-1 ring-orange-200">
            <span>O Google Agenda foi desconectado.</span>
            {/* Signs in again with the consent screen, which renews access.
                Only the user can do that, not the admin. */}
            {!readOnly && (
              <a href="/auth/login?reconnect=1" className="min-h-10 shrink-0 content-center rounded-lg px-3 font-semibold active:bg-orange-100">
                Reconectar
              </a>
            )}
          </div>
        )}
        {error && <ErrorBar message={error} onRetry={load} />}

        {orders === null && !error && <p className="py-8 text-center text-stone-500">Carregando…</p>}

        {orders?.length === 0 && (
          <p className="px-6 py-12 text-center text-stone-500">
            {view === 'active'
              ? readOnly
                ? 'Nenhuma encomenda em andamento.'
                : 'Nenhuma encomenda em andamento. Toque em + para adicionar.'
              : 'Nenhuma encomenda concluída ainda.'}
          </p>
        )}

        {orders && orders.length > 0 && (
          <ul className="space-y-3">
            {orders.map((order) => (
              <OrderCard
                key={order.id}
                order={order}
                busy={busyId === order.id}
                onOpen={() => navigate(`#/encomendas/${order.id}`)}
                onStatusChange={readOnly ? undefined : (s) => changeStatus(order, s)}
              />
            ))}
          </ul>
        )}
      </main>

      {undo && <Toast message={undo.message} actionLabel="Desfazer" onAction={undo.run} />}

      {!readOnly && (
      <button
        type="button"
        onClick={() => navigate('#/nova')}
        aria-label="Nova encomenda"
        className="fixed right-5 z-20 flex size-16 items-center justify-center rounded-full bg-brand text-4xl leading-none text-white shadow-lg active:bg-brand-dark"
        style={{ bottom: 'calc(1.25rem + env(safe-area-inset-bottom))' }}
      >
        +
      </button>
      )}
    </div>
  )
}
