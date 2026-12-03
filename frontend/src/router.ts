// A tiny hash router. Routes:
//   #/               list, "Em andamento" tab
//   #/concluidas     list, "Concluídas" tab
//   #/nova           new order
//   #/admin          admin sign-in (linked from the Google sign-in screen)
//   #/encomendas/<id>  edit an order; the id is 24 hex characters (the
//                      calendar event's "Abrir no app" link points here)
//
// Hash URLs mean the Go server only ever serves "/", so it needs no
// fallback route for the app's pages.

import { useSyncExternalStore } from 'react'
import type { ListView } from './types'

export type Route =
  | { name: 'list'; view: ListView }
  | { name: 'new' }
  | { name: 'edit'; id: string }
  | { name: 'admin' }

export function parseRoute(hash: string): Route {
  const path = hash.replace(/^#/, '') || '/'
  if (path === '/concluidas') return { name: 'list', view: 'done' }
  if (path === '/nova') return { name: 'new' }
  if (path === '/admin') return { name: 'admin' }
  const m = /^\/encomendas\/([0-9a-f]{24})$/.exec(path)
  if (m) return { name: 'edit', id: m[1] }
  return { name: 'list', view: 'active' }
}

const listeners = new Set<() => void>()

function subscribe(listener: () => void) {
  listeners.add(listener)
  // popstate covers Android's back button and history.back().
  window.addEventListener('popstate', listener)
  window.addEventListener('hashchange', listener)
  return () => {
    listeners.delete(listener)
    window.removeEventListener('popstate', listener)
    window.removeEventListener('hashchange', listener)
  }
}

function notify() {
  listeners.forEach((l) => l())
}

export function useRoute(): Route {
  const hash = useSyncExternalStore(subscribe, () => window.location.hash)
  return parseRoute(hash)
}

/** Go to a page, adding a history entry so the back button returns here. */
export function navigate(to: string) {
  window.history.pushState({ inApp: true, from: window.location.hash || '#/' }, '', to)
  notify()
}

/** Change the page without a history entry (switching tabs). */
export function replace(to: string) {
  window.history.replaceState(window.history.state, '', to)
  notify()
}

/**
 * Leave the current page. If we got here from inside the app, step back in
 * history (so the right list tab comes back); if this page was opened
 * directly, from a calendar link for example, go to the list instead of
 * leaving the app.
 */
export function goBack() {
  if (window.history.state?.inApp) window.history.back()
  else replace('#/')
}

/**
 * Leave the current page for a specific one. Steps back in history when
 * that is where we came from (so the back button doesn't show the list
 * twice); otherwise replaces the current page with it.
 */
export function leaveTo(target: string) {
  const state = window.history.state
  if (state?.inApp && state.from === target) window.history.back()
  else replace(target)
}
