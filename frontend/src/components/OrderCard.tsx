import type { Order, Status } from '../types'
import { daysFromToday, describeDue, formatMoney, formatShortDate } from '../format'
import { isOpen } from '../status'
import { StatusChip } from './StatusChip'

interface Props {
  order: Order
  onOpen: () => void
  /** Sets a new status; absent when read-only. */
  onStatusChange?: (status: Status) => void
  busy: boolean
}

export function OrderCard({ order, onOpen, onStatusChange, busy }: Props) {
  const open = isOpen(order.status)
  const days = daysFromToday(order.dueDate)
  const late = open && days < 0

  const money: string[] = []
  if (order.priceCents > 0) money.push(formatMoney(order.priceCents))
  if (order.depositCents > 0) {
    money.push(`sinal ${formatMoney(order.depositCents)} ${order.depositPaid ? 'pago' : 'pendente'}`)
  } else if (order.depositPaid) {
    money.push('sinal pago')
  }

  // The whole card opens the order. The name is a real button so the card
  // can be reached with the keyboard; its click bubbles up to the card. The
  // status dropdown stops its click from bubbling, so tapping it only opens the picker.
  return (
    <li onClick={onOpen} className="cursor-pointer rounded-2xl bg-white p-4 shadow-sm ring-1 ring-stone-200 active:bg-stone-50">
      <div className="flex items-start gap-2">
        <div className="min-w-0 flex-1">
          <button type="button" className="block max-w-full truncate text-left text-lg font-semibold">
            {order.clientName}
          </button>
          <p className="truncate text-stone-600">{order.piece}</p>
        </div>
        <StatusChip status={order.status} onChange={onStatusChange} disabled={busy} />
      </div>

      <p className="mt-3 flex flex-wrap items-center gap-x-2 gap-y-1 text-sm">
        <span>Entrega: {formatShortDate(order.dueDate)}</span>
        {late ? (
          <span className="rounded-full bg-red-100 px-2 py-0.5 font-medium text-red-800">{describeDue(days)}</span>
        ) : open ? (
          <span className="text-stone-500">· {describeDue(days)}</span>
        ) : null}
        {order.syncState === 'error' && (
          <span className="rounded-full bg-orange-100 px-2 py-0.5 font-medium text-orange-800">não sincronizado</span>
        )}
      </p>
      {order.startDate && <p className="text-sm text-stone-500">Início: {formatShortDate(order.startDate)}</p>}
      {money.length > 0 && <p className="mt-1 text-sm text-stone-500">{money.join(' · ')}</p>}
      {order.owner && <p className="mt-1 truncate text-xs text-stone-400">Conta: {order.owner}</p>}
    </li>
  )
}
