import { useEffect, useState, type FormEvent, type ReactNode } from 'react'
import { api, ApiError } from '../api'
import type { Order, OrderInput, Status } from '../types'
import { formatMoneyInput, parseMoney } from '../format'
import { allStatuses, statusLabel } from '../status'
import { goBack, leaveTo, replace } from '../router'
import { Field, MoneyInput, Switch, inputClass } from '../components/Field'
import { ErrorBar, errorMessage } from '../components/ErrorBar'

// What the inputs hold. Money stays as the typed text until saving.
interface FormState {
  clientName: string
  clientContact: string
  piece: string
  recipeUrl: string
  price: string
  deposit: string
  depositPaid: boolean
  startDate: string
  dueDate: string
  status: Status
  notes: string
}

const emptyForm: FormState = {
  clientName: '',
  clientContact: '',
  piece: '',
  recipeUrl: '',
  price: '',
  deposit: '',
  depositPaid: false,
  startDate: '',
  dueDate: '',
  status: 'waiting',
  notes: '',
}

function fromOrder(o: Order): FormState {
  return {
    clientName: o.clientName,
    clientContact: o.clientContact,
    piece: o.piece,
    recipeUrl: o.recipeUrl,
    price: o.priceCents ? formatMoneyInput(o.priceCents) : '',
    deposit: o.depositCents ? formatMoneyInput(o.depositCents) : '',
    depositPaid: o.depositPaid,
    startDate: o.startDate ?? '',
    dueDate: o.dueDate,
    status: o.status,
    notes: o.notes,
  }
}

// Error keys are the API's field names; inputs use the same names as ids,
// so the first invalid one can be focused. In screen order:
const fieldOrder = [
  'clientName', 'clientContact', 'piece', 'recipeUrl', 'priceCents', 'depositCents',
  'startDate', 'dueDate', 'status', 'notes',
]

/** Same rule as the server: only http(s) links are shown as links. */
function isWebURL(value: string): boolean {
  try {
    const u = new URL(value.trim())
    return (u.protocol === 'http:' || u.protocol === 'https:') && u.host !== ''
  } catch {
    return false
  }
}

function focusFirstError(errors: Record<string, string>) {
  const first = fieldOrder.find((f) => errors[f])
  if (first) requestAnimationFrame(() => document.getElementById(first)?.focus())
}

/** readOnly (the admin): everything is shown, nothing can be changed. */
export function OrderForm({ id, readOnly = false }: { id?: string; readOnly?: boolean }) {
  const editing = id !== undefined
  const [form, setForm] = useState<FormState>(emptyForm)
  const [order, setOrder] = useState<Order | null>(null)
  const [loading, setLoading] = useState(editing)
  const [notFound, setNotFound] = useState(false)
  const [errors, setErrors] = useState<Record<string, string>>({})
  const [formError, setFormError] = useState<string | null>(null)
  const [saving, setSaving] = useState(false)

  async function load() {
    if (id === undefined) return
    setLoading(true)
    setFormError(null)
    try {
      const o = await api.getOrder(id)
      setOrder(o)
      setForm(fromOrder(o))
    } catch (err) {
      if (err instanceof ApiError && err.status === 404) setNotFound(true)
      else setFormError(errorMessage(err))
    } finally {
      setLoading(false)
    }
  }

  // Runs once: main.tsx remounts the form (key={id}) when the id changes.
  useEffect(() => {
    load()
  }, [])

  /** Updates one field and clears its error. */
  function set<K extends keyof FormState>(key: K, errorKey: string = key) {
    return (value: FormState[K]) => {
      setForm((f) => ({ ...f, [key]: value }))
      if (errors[errorKey]) setErrors(({ [errorKey]: _, ...rest }) => rest)
    }
  }

  async function submit(e: FormEvent) {
    e.preventDefault()
    setFormError(null)

    const priceCents = parseMoney(form.price)
    const depositCents = parseMoney(form.deposit)
    const local: Record<string, string> = {}
    if (priceCents === null) local.priceCents = 'Valor inválido. Exemplo: 120,00'
    if (depositCents === null) local.depositCents = 'Valor inválido. Exemplo: 60,00'
    if (priceCents === null || depositCents === null) {
      setErrors(local)
      focusFirstError(local)
      return
    }

    const input: OrderInput = {
      clientName: form.clientName,
      clientContact: form.clientContact,
      piece: form.piece,
      recipeUrl: form.recipeUrl.trim(),
      priceCents,
      depositCents,
      depositPaid: form.depositPaid,
      status: form.status,
      startDate: form.startDate || null,
      dueDate: form.dueDate,
      notes: form.notes,
    }

    setSaving(true)
    try {
      if (id === undefined) {
        await api.createOrder(input)
        leaveTo('#/') // a new order is always "em andamento"
      } else {
        await api.updateOrder(id, input)
        goBack()
      }
    } catch (err) {
      if (err instanceof ApiError && Object.keys(err.fields).length > 0) {
        setErrors(err.fields)
        focusFirstError(err.fields)
      } else {
        setFormError(errorMessage(err))
      }
    } finally {
      setSaving(false)
    }
  }

  // "Tentar sincronizar agora": wake the worker, then re-read the order a
  // moment later to show the outcome. Only syncState is refreshed, so
  // unsaved edits in the form are kept.
  const [retry, setRetry] = useState<'idle' | 'sending' | 'sent'>('idle')
  async function retrySync() {
    if (id === undefined) return
    setRetry('sending')
    try {
      await api.retrySync(id)
      setRetry('sent')
      setTimeout(async () => {
        try {
          const fresh = await api.getOrder(id)
          setOrder((o) => (o ? { ...o, syncState: fresh.syncState, syncError: fresh.syncError } : fresh))
        } finally {
          setRetry('idle')
        }
      }, 3000)
    } catch (err) {
      setRetry('idle')
      setFormError(errorMessage(err))
    }
  }

  async function remove() {
    if (id === undefined || !window.confirm('Excluir esta encomenda?')) return
    try {
      await api.deleteOrder(id)
      goBack()
    } catch (err) {
      setFormError(errorMessage(err))
    }
  }

  const header = (
    <header className="sticky top-0 z-10 flex items-center gap-1 bg-brand px-2 py-2 text-white shadow">
      <button type="button" onClick={goBack} aria-label="Voltar" className="flex size-12 items-center justify-center rounded-full text-2xl active:bg-brand-dark">
        ←
      </button>
      <h1 className="text-xl font-semibold">{editing ? 'Encomenda' : 'Nova encomenda'}</h1>
      {readOnly && <span className="ml-auto pr-2 text-sm text-rose-100">somente leitura</span>}
    </header>
  )

  if (notFound) {
    return (
      <div className="min-h-dvh">
        {header}
        <div className="space-y-4 p-6 text-center">
          <p className="text-lg">Encomenda não encontrada.</p>
          <button type="button" onClick={() => replace('#/')} className="font-semibold text-brand underline">
            Voltar para a lista
          </button>
        </div>
      </div>
    )
  }

  if (loading) {
    return (
      <div className="min-h-dvh">
        {header}
        <p className="py-8 text-center text-stone-500">Carregando…</p>
      </div>
    )
  }

  if (editing && !order) {
    // Loading failed for a reason other than "not found".
    return (
      <div className="min-h-dvh">
        {header}
        <div className="p-4">
          <ErrorBar message={formError ?? 'Algo deu errado.'} onRetry={load} />
        </div>
      </div>
    )
  }

  const err = (key: string) => errors[key]
  const textProps = (key: keyof FormState & keyof typeof errors) => ({
    id: key,
    'aria-invalid': err(key) ? true : undefined,
    'aria-describedby': err(key) ? `${key}-error` : undefined,
    className: inputClass(!!err(key)),
  })

  return (
    <div className="min-h-dvh">
      {header}

      {/* noValidate: the browser's own error bubbles are skipped so every
          error looks the same, in pt-BR under its field, from the server. */}
      <form onSubmit={submit} noValidate>
        {/* A disabled fieldset disables every control inside it at once. */}
        <fieldset disabled={readOnly} className={`m-0 min-w-0 space-y-6 border-0 p-4 ${readOnly ? 'pb-8' : 'pb-36'}`}>
          {order?.owner && <p className="text-sm text-stone-500">Conta: {order.owner}</p>}
          <Section title="Cliente">
            <Field id="clientName" label="Nome" required error={err('clientName')}>
              <input {...textProps('clientName')} required autoComplete="off" autoCapitalize="words"
                value={form.clientName} onChange={(e) => set('clientName')(e.target.value)} />
            </Field>
            <Field id="clientContact" label="Contato" error={err('clientContact')}>
              <input {...textProps('clientContact')} autoComplete="off" placeholder="Telefone, Instagram…"
                value={form.clientContact} onChange={(e) => set('clientContact')(e.target.value)} />
            </Field>
          </Section>

          <Section title="Peça">
            <Field id="piece" label="Descrição" required error={err('piece')}>
              <input {...textProps('piece')} required autoComplete="off" placeholder="Ex.: amigurumi urso, 25 cm"
                value={form.piece} onChange={(e) => set('piece')(e.target.value)} />
            </Field>
            <Field
              id="recipeUrl"
              label="Receita"
              error={err('recipeUrl')}
              action={isWebURL(form.recipeUrl) && (
                <a href={form.recipeUrl.trim()} target="_blank" rel="noopener noreferrer" className="text-sm font-medium text-brand">
                  Abrir ↗
                </a>
              )}
            >
              <input {...textProps('recipeUrl')} type="url" inputMode="url" autoComplete="off" autoCapitalize="none"
                spellCheck={false} placeholder="https://…"
                value={form.recipeUrl} onChange={(e) => set('recipeUrl')(e.target.value)} />
            </Field>
          </Section>

          <Section title="Valores">
            <div className="grid grid-cols-2 gap-3">
              <Field id="priceCents" label="Valor" error={err('priceCents')}>
                <MoneyInput id="priceCents" value={form.price} onChange={set('price', 'priceCents')} invalid={!!err('priceCents')} />
              </Field>
              <Field id="depositCents" label="Sinal" error={err('depositCents')}>
                <MoneyInput id="depositCents" value={form.deposit} onChange={set('deposit', 'depositCents')} invalid={!!err('depositCents')} />
              </Field>
            </div>
            <Switch id="depositPaid" label="Sinal pago" checked={form.depositPaid} onChange={set('depositPaid')} />
          </Section>

          <Section title="Datas">
            <Field
              id="startDate"
              label="Data de início"
              error={err('startDate')}
              action={
                readOnly ? undefined : form.startDate ? (
                  <button type="button" onClick={() => set('startDate')('')} className="text-sm font-medium text-brand">
                    limpar
                  </button>
                ) : (
                  <span className="text-sm text-stone-500">opcional</span>
                )
              }
            >
              <input {...textProps('startDate')} type="date" max={form.dueDate || undefined}
                value={form.startDate} onChange={(e) => set('startDate')(e.target.value)} />
            </Field>
            <Field id="dueDate" label="Data de entrega" required error={err('dueDate')}>
              <input {...textProps('dueDate')} type="date" required min={form.startDate || undefined}
                value={form.dueDate} onChange={(e) => set('dueDate')(e.target.value)} />
            </Field>
          </Section>

          {editing && (
            <Section title="Andamento">
              <Field id="status" label="Status" error={err('status')}>
                <select {...textProps('status')} value={form.status} onChange={(e) => set('status')(e.target.value as Status)}>
                  {allStatuses.map((s) => (
                    <option key={s} value={s}>
                      {statusLabel[s]}
                    </option>
                  ))}
                </select>
              </Field>
              {order?.syncState === 'error' && (
                <div className="space-y-2 rounded-xl bg-orange-50 p-3 text-sm text-orange-900 ring-1 ring-orange-200">
                  <p>Não sincronizado com o Google Agenda{order.syncError ? `: ${order.syncError}` : '.'}</p>
                  {readOnly ? null : retry === 'sent' ? (
                    <p className="font-medium">Tentando de novo…</p>
                  ) : (
                    <button type="button" onClick={retrySync} disabled={retry === 'sending'}
                      className="min-h-10 rounded-lg px-3 font-semibold ring-1 ring-orange-300 active:bg-orange-100 disabled:opacity-60">
                      Tentar sincronizar agora
                    </button>
                  )}
                </div>
              )}
            </Section>
          )}

          <Section title="Observações">
            <Field id="notes" label="Observações" error={err('notes')}>
              <textarea {...textProps('notes')} rows={3}
                value={form.notes} onChange={(e) => set('notes')(e.target.value)} />
            </Field>
          </Section>

          {editing && !readOnly && (
            <button type="button" onClick={remove} className="min-h-12 w-full rounded-xl font-semibold text-red-700 ring-1 ring-red-300 active:bg-red-50">
              Excluir encomenda
            </button>
          )}
        </fieldset>

        {!readOnly && (
        <div
          className="fixed inset-x-0 bottom-0 z-10 space-y-2 bg-white/95 px-4 pt-3 shadow-[0_-1px_8px_rgba(0,0,0,0.08)] backdrop-blur"
          style={{ paddingBottom: 'calc(0.75rem + env(safe-area-inset-bottom))' }}
        >
          {formError && <ErrorBar message={formError} />}
          {Object.keys(errors).length > 0 && !formError && (
            <p className="text-center text-sm text-red-700">Verifique os campos destacados.</p>
          )}
          <button type="submit" disabled={saving} className="min-h-12 w-full rounded-xl bg-brand text-lg font-semibold text-white active:bg-brand-dark disabled:opacity-60">
            {saving ? 'Salvando…' : 'Salvar'}
          </button>
        </div>
        )}
      </form>
    </div>
  )
}

function Section({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section className="space-y-3">
      <h2 className="text-xs font-semibold tracking-wide text-stone-500 uppercase">{title}</h2>
      {children}
    </section>
  )
}
