interface Props {
  message: string
  onRetry?: () => void
}

export function ErrorBar({ message, onRetry }: Props) {
  return (
    <div role="alert" className="flex items-center justify-between gap-3 rounded-xl bg-red-50 py-2 pr-2 pl-4 text-red-800 ring-1 ring-red-200">
      <span>{message}</span>
      {onRetry && (
        <button type="button" onClick={onRetry} className="min-h-10 shrink-0 rounded-lg px-3 font-semibold active:bg-red-100">
          Tentar de novo
        </button>
      )}
    </div>
  )
}

/** The message to show for anything an API call threw. */
export function errorMessage(err: unknown): string {
  return err instanceof Error ? err.message : 'Algo deu errado. Tente de novo.'
}
