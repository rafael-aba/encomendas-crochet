import type { Status } from '../types'
import { allStatuses, statusLabel, statusStyle } from '../status'

interface Props {
  status: Status
  /** When given, the chip is a dropdown that can pick any status. */
  onChange?: (status: Status) => void
  disabled?: boolean
}

export function StatusChip({ status, onChange, disabled }: Props) {
  const style = statusStyle[status]
  const className = `inline-flex min-h-9 shrink-0 items-center gap-1.5 rounded-full px-3 text-sm font-medium whitespace-nowrap ${style.chip}`
  const content = (
    <>
      <span className="size-2.5 rounded-full" style={{ backgroundColor: style.dot }} aria-hidden />
      {statusLabel[status]}
    </>
  )

  if (!onChange) return <span className={className}>{content}</span>

  // A native <select> laid invisibly over the chip, so phones show their own
  // picker. Clicks stop here so they don't also open the order card.
  return (
    <label
      className={`${className} relative cursor-pointer focus-within:ring-2 focus-within:ring-stone-400 has-disabled:opacity-60`}
      onClick={(e) => e.stopPropagation()}
    >
      {content}
      <span aria-hidden className="text-xs leading-none opacity-60">▾</span>
      <select
        className="absolute inset-0 cursor-pointer appearance-none opacity-0"
        value={status}
        disabled={disabled}
        aria-label="Status"
        onChange={(e) => onChange(e.target.value as Status)}
      >
        {allStatuses.map((s) => (
          <option key={s} value={s}>
            {statusLabel[s]}
          </option>
        ))}
      </select>
    </label>
  )
}
