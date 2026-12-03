import type { Status } from './types'

export const statusLabel: Record<Status, string> = {
  waiting: 'Aguardando',
  in_progress: 'Em produção',
  ready: 'Pronto',
  delivered: 'Entregue',
  cancelled: 'Cancelado',
}

export const allStatuses: Status[] = ['waiting', 'in_progress', 'ready', 'delivered', 'cancelled']

/** Where a tap on the status chip moves the order; null means it stays. */
export function nextStatus(status: Status): Status | null {
  switch (status) {
    case 'waiting':
      return 'in_progress'
    case 'in_progress':
      return 'ready'
    case 'ready':
      return 'delivered'
    default:
      return null
  }
}

/** Orders that still need work, and can therefore be late. */
export function isOpen(status: Status): boolean {
  return status === 'waiting' || status === 'in_progress' || status === 'ready'
}

/**
 * Chip styles. The dot uses the same Google Calendar colour the order's event
 * gets (Banana, Peacock, Basil, Graphite), so the app and the calendar look
 * alike.
 */
export const statusStyle: Record<Status, { chip: string; dot: string }> = {
  waiting: { chip: 'bg-amber-100 text-amber-900', dot: '#f6bf26' },
  in_progress: { chip: 'bg-sky-100 text-sky-900', dot: '#039be5' },
  ready: { chip: 'bg-green-100 text-green-900', dot: '#0b8043' },
  delivered: { chip: 'bg-stone-200 text-stone-700', dot: '#616161' },
  cancelled: { chip: 'bg-stone-100 text-stone-500 line-through', dot: '#a8a29e' },
}
