import type { ReactNode } from 'react'
import { formatMoneyInput, parseMoney } from '../format'

/** Shared look for text inputs, selects and textareas. */
export function inputClass(invalid: boolean) {
  // scroll-m-*: when a field gets focus, keep it clear of the fixed header
  // and the fixed "Salvar" bar.
  return `block w-full scroll-mt-28 scroll-mb-36 rounded-xl border-0 bg-white px-3 py-3 text-base outline-none ring-1 focus:ring-2 disabled:bg-stone-50 disabled:text-stone-800 ${
    invalid ? 'ring-red-500 focus:ring-red-600' : 'ring-stone-300 focus:ring-brand'
  }`
}

interface FieldProps {
  id: string
  label: string
  required?: boolean
  error?: string
  /** Something to show at the right of the label, like a "limpar" link. */
  action?: ReactNode
  children: ReactNode
}

/** A label, the input passed as children, and the field's error message. */
export function Field({ id, label, required, error, action, children }: FieldProps) {
  return (
    <div>
      <div className="mb-1 flex items-baseline justify-between">
        <label htmlFor={id} className="font-medium text-stone-700">
          {label}
          {required && <span className="text-brand"> *</span>}
        </label>
        {action}
      </div>
      {children}
      {error && (
        <p id={`${id}-error`} className="mt-1 text-sm text-red-700">
          {error}
        </p>
      )}
    </div>
  )
}

interface MoneyInputProps {
  id: string
  value: string
  onChange: (value: string) => void
  invalid: boolean
}

/** Free text with a decimal keyboard; tidied to "1.200,00" when the field loses focus. */
export function MoneyInput({ id, value, onChange, invalid }: MoneyInputProps) {
  return (
    <div className="relative">
      <span className="pointer-events-none absolute top-1/2 left-3 -translate-y-1/2 text-stone-500">R$</span>
      <input
        id={id}
        inputMode="decimal"
        autoComplete="off"
        placeholder="0,00"
        value={value}
        onChange={(e) => onChange(e.target.value)}
        onBlur={() => {
          const cents = parseMoney(value)
          if (cents !== null && value.trim() !== '') onChange(formatMoneyInput(cents))
        }}
        aria-invalid={invalid || undefined}
        aria-describedby={invalid ? `${id}-error` : undefined}
        className={`${inputClass(invalid)} pl-11`}
      />
    </div>
  )
}

interface SwitchProps {
  id: string
  label: string
  checked: boolean
  onChange: (checked: boolean) => void
}

/** An on/off switch; underneath it's a normal checkbox. */
export function Switch({ id, label, checked, onChange }: SwitchProps) {
  return (
    <label htmlFor={id} className="flex min-h-12 cursor-pointer items-center justify-between rounded-xl bg-white px-3 ring-1 ring-stone-300">
      <span className="font-medium text-stone-700">{label}</span>
      <span className="relative inline-flex">
        <input
          id={id}
          type="checkbox"
          role="switch"
          checked={checked}
          onChange={(e) => onChange(e.target.checked)}
          className="peer sr-only"
        />
        <span className="h-7 w-12 rounded-full bg-stone-300 transition peer-checked:bg-brand peer-focus-visible:ring-2 peer-focus-visible:ring-brand peer-focus-visible:ring-offset-2" />
        <span className="absolute top-0.5 left-0.5 size-6 rounded-full bg-white shadow transition peer-checked:translate-x-5" />
      </span>
    </label>
  )
}
