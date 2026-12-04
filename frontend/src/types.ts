// Mirrors orderJSON and orderInput in internal/api/orders.go.

export type Status = 'waiting' | 'in_progress' | 'ready' | 'delivered' | 'cancelled'

export interface Order {
  id: string // 24 hex characters (a MongoDB ObjectId)
  clientName: string
  clientContact: string
  piece: string
  recipe: string // free text (may be a link); '' when there's none
  priceCents: number
  depositCents: number
  depositPaid: boolean
  status: Status
  startDate: string | null // 'YYYY-MM-DD', null until known
  dueDate: string // 'YYYY-MM-DD'
  notes: string
  createdAt: string
  updatedAt: string
  syncState: 'pending' | 'synced' | 'error'
  syncError: string
  owner?: string // the owner's email; only in the admin's view
}

export type OrderInput = Omit<Order, 'id' | 'createdAt' | 'updatedAt' | 'syncState' | 'syncError' | 'owner'>

export type ListView = 'active' | 'done'

/** GET /api/me. calendar is "reconnect" when Google access stopped working. */
export interface Me {
  role: 'user' | 'admin' // admin: signed in with ADMIN_USER/ADMIN_PASSWORD; reads every user's orders
  email: string // the user's Google account; empty for the admin
  calendar: 'ok' | 'reconnect'
}
