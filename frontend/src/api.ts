import type { ListView, Me, Order, OrderInput, Status } from './types'

/** Event fired on window whenever the server answers 401. */
export const AUTH_REQUIRED = 'auth:required'

/**
 * A failed API call. `message` is already in Portuguese (the server writes
 * it), and `fields` maps a field name to what is wrong with it.
 * status 0 means the server could not be reached at all.
 */
export class ApiError extends Error {
  status: number
  fields: Record<string, string>

  constructor(status: number, message: string, fields: Record<string, string> = {}) {
    super(message)
    this.status = status
    this.fields = fields
  }
}

async function request<T>(method: string, path: string, body?: unknown): Promise<T> {
  let res: Response
  try {
    res = await fetch(path, {
      method,
      headers: body === undefined ? undefined : { 'Content-Type': 'application/json' },
      body: body === undefined ? undefined : JSON.stringify(body),
    })
  } catch {
    throw new ApiError(0, 'Não foi possível conectar.')
  }

  if (res.status === 204) return undefined as T
  const data = await res.json().catch(() => null)
  if (res.status === 401) {
    // The session expired (or never existed): main.tsx shows the login screen.
    window.dispatchEvent(new Event(AUTH_REQUIRED))
  }
  if (!res.ok) {
    throw new ApiError(res.status, data?.error ?? 'Algo deu errado. Tente de novo.', data?.fields ?? {})
  }
  return data as T
}

export const api = {
  me: () => request<Me>('GET', '/api/me'),
  logout: () => request<void>('POST', '/auth/logout', {}),
  adminEnabled: () => request<{ enabled: boolean }>('GET', '/auth/admin-login'),
  adminLogin: (username: string, password: string) =>
    request<void>('POST', '/auth/admin-login', { username, password }),
  retrySync: (id: string) => request<void>('POST', `/api/orders/${id}/sync`, {}),
  listOrders: (view: ListView) => request<Order[]>('GET', `/api/orders?view=${view}`),
  getOrder: (id: string) => request<Order>('GET', `/api/orders/${id}`),
  createOrder: (input: OrderInput) => request<Order>('POST', '/api/orders', input),
  updateOrder: (id: string, input: OrderInput) => request<Order>('PUT', `/api/orders/${id}`, input),
  setStatus: (id: string, status: Status) => request<Order>('PATCH', `/api/orders/${id}/status`, { status }),
  deleteOrder: (id: string) => request<void>('DELETE', `/api/orders/${id}`),
}
