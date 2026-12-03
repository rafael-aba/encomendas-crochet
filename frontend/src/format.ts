// Money and date formatting in pt-BR, using only the browser's Intl.

const brl = new Intl.NumberFormat('pt-BR', { style: 'currency', currency: 'BRL' })
const plain = new Intl.NumberFormat('pt-BR', { minimumFractionDigits: 2, maximumFractionDigits: 2 })

/** 12000 -> "R$ 120,00" */
export function formatMoney(cents: number): string {
  return brl.format(cents / 100)
}

/** 120000 -> "1.200,00", for showing a value back in an input. */
export function formatMoneyInput(cents: number): string {
  return plain.format(cents / 100)
}

/**
 * Reads what was typed into a money field and returns centavos, or null if
 * it isn't a valid amount. Empty means zero.
 *
 * Accepts "120", "120,5", "120,50", "1.200,00", "1200.50" and "R$ 120".
 * A comma is always the decimal separator. Without a comma, a dot followed
 * by exactly three digits is a thousands separator ("1.200"); any other
 * dot is a decimal point ("12.5").
 */
export function parseMoney(text: string): number | null {
  let s = text.replace(/R\$/g, '').replace(/\s/g, '')
  if (s === '') return 0

  if (s.includes(',')) {
    s = s.replace(/\./g, '').replace(',', '.')
  } else if (/^\d{1,3}(\.\d{3})+$/.test(s)) {
    s = s.replace(/\./g, '')
  }

  const m = /^(\d+)(?:\.(\d{1,2}))?$/.exec(s)
  if (!m) return null
  const whole = Number(m[1])
  const fraction = Number((m[2] ?? '').padEnd(2, '0'))
  const cents = whole * 100 + fraction
  return Number.isSafeInteger(cents) ? cents : null
}

/** Days from today to an ISO date: 0 today, 1 tomorrow, -2 two days ago. */
export function daysFromToday(iso: string, today = new Date()): number {
  const [y, m, d] = iso.split('-').map(Number)
  // Compare calendar days in UTC so a daylight-saving change can't make a
  // "day" 23 or 25 hours long.
  const target = Date.UTC(y, m - 1, d)
  const now = Date.UTC(today.getFullYear(), today.getMonth(), today.getDate())
  return Math.round((target - now) / 86_400_000)
}

const dayMonth = new Intl.DateTimeFormat('pt-BR', { day: '2-digit', month: '2-digit', timeZone: 'UTC' })
const dayMonthYear = new Intl.DateTimeFormat('pt-BR', { day: '2-digit', month: '2-digit', year: 'numeric', timeZone: 'UTC' })
const weekday = new Intl.DateTimeFormat('pt-BR', { weekday: 'short', timeZone: 'UTC' })

/** "2026-12-15" -> "15/12 (ter)"; the year is added when it isn't this year. */
export function formatShortDate(iso: string, today = new Date()): string {
  const [y, m, d] = iso.split('-').map(Number)
  const date = new Date(Date.UTC(y, m - 1, d))
  const day = (y === today.getFullYear() ? dayMonth : dayMonthYear).format(date)
  return `${day} (${weekday.format(date).replace('.', '')})`
}

const relativeAuto = new Intl.RelativeTimeFormat('pt-BR', { numeric: 'auto' })
const relativeAlways = new Intl.RelativeTimeFormat('pt-BR', { numeric: 'always' })

/** 0 -> "hoje", 1 -> "amanhã", 5 -> "em 5 dias", -2 -> "atrasada há 2 dias". */
export function describeDue(days: number): string {
  if (days < 0) return `atrasada ${relativeAlways.format(days, 'day')}`
  return relativeAuto.format(days, 'day')
}
