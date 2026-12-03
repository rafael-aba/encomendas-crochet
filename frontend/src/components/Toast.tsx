interface Props {
  message: string
  actionLabel: string
  onAction: () => void
}

/** A bar at the bottom of the screen, left of the "+" button. */
export function Toast({ message, actionLabel, onAction }: Props) {
  return (
    <div
      role="status"
      className="fixed left-4 right-24 z-20 flex items-center justify-between gap-3 rounded-xl bg-stone-800 py-2 pr-2 pl-4 text-white shadow-lg"
      style={{ bottom: 'calc(1.5rem + env(safe-area-inset-bottom))' }}
    >
      <span className="text-sm">{message}</span>
      <button type="button" onClick={onAction} className="min-h-10 rounded-lg px-3 font-semibold text-rose-200 active:bg-stone-700">
        {actionLabel}
      </button>
    </div>
  )
}
