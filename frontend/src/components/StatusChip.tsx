import type { Status } from '../types'
import { nextStatus, statusLabel, statusStyle } from '../status'

interface Props {
  status: Status
  /** When given, and the status has a next step, the chip is a button. */
  onAdvance?: () => void
  disabled?: boolean
}

export function StatusChip({ status, onAdvance, disabled }: Props) {
  const style = statusStyle[status]
  const next = nextStatus(status)
  const className = `inline-flex min-h-9 shrink-0 items-center gap-1.5 rounded-full px-3 text-sm font-medium whitespace-nowrap ${style.chip}`
  const content = (
    <>
      <span className="size-2.5 rounded-full" style={{ backgroundColor: style.dot }} aria-hidden />
      {statusLabel[status]}
    </>
  )

  if (!onAdvance || !next) {
    // Not tappable, but swallow the click so it doesn't open the card either.
    return (
      <span className={className} onClick={onAdvance ? (e) => e.stopPropagation() : undefined}>
        {content}
      </span>
    )
  }

  return (
    <button
      type="button"
      className={`${className} active:scale-95 disabled:opacity-60`}
      onClick={(e) => {
        e.stopPropagation() // don't also open the order card
        onAdvance()
      }}
      disabled={disabled}
      aria-label={`${statusLabel[status]}. Toque para mudar para ${statusLabel[next]}`}
    >
      {content}
      <span aria-hidden className="text-base leading-none opacity-60">›</span>
    </button>
  )
}
