// Messages for the ?erro= codes the server's sign-in sends back.
const errors: Record<string, string> = {
  conta: 'Esta conta do Google não tem acesso a este app.',
  agenda: 'É preciso permitir o acesso à agenda para continuar.',
  falha: 'Não foi possível entrar. Tente de novo.',
}

export function Login() {
  const code = new URLSearchParams(window.location.search).get('erro')
  const error = code ? (errors[code] ?? errors.falha) : null

  return (
    <div className="flex min-h-dvh flex-col items-center justify-center gap-8 px-6 text-center">
      <img src="/icon.svg" alt="" className="size-28" />
      <div>
        <h1 className="text-2xl font-semibold">Encomendas de crochê</h1>
        <p className="mt-1 text-stone-500">Entre com sua conta do Google.</p>
      </div>

      {error && (
        <p role="alert" className="w-full max-w-sm rounded-xl bg-red-50 p-3 text-red-800 ring-1 ring-red-200">
          {error}
        </p>
      )}

      {/* A plain link: the server sends the user on to Google and back. */}
      <a
        href="/auth/login"
        className="flex min-h-12 w-full max-w-sm items-center justify-center rounded-xl bg-brand text-lg font-semibold text-white shadow active:bg-brand-dark"
      >
        Entrar com Google
      </a>
    </div>
  )
}
