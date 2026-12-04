# Encomendas de crochê — design

A small web app for managing crochet orders from a phone. Each user signs in
with their own Google account and has their own orders, and every order shows
up in that user's Google Calendar as one event spanning the work, with all
the order's details in it. The app runs as a container on a home server, and
setting it up is in [setup.md](setup.md).

## Decisions

| Topic | Decision |
|---|---|
| **Users** | Anyone with a Google account who can reach the app signs in with it and becomes a user, with their own orders and their own calendar. Who can reach the app is controlled outside it (network, VPN, proxy). Optionally, a read-only admin who signs in with a username and password and sees every user's orders |
| **Language** | Brazilian Portuguese in the app and the calendar events. Code and docs are in English |
| **Device** | Phone-first web app that can be installed on the home screen. Android is the target |
| **Calendar** | One all-day event per order, from the start date (or the due date, if there is none) to the due date |
| **Sync** | One-way: the app is the source of truth. Edits made directly in Google Calendar are overwritten |
| **Start date** | Optional. The due date is required |
| **Data** | An existing MongoDB server, database `encomendas` |
| **Hosting** | One container listening on a port (8086 on the NAS). HTTPS and network access are set up outside the project, but Google sign-in needs HTTPS |
| **Images** | Built by GitHub Actions and published to `ghcr.io` (public). TrueNAS installs them with [infra/truenas.yaml](../infra/truenas.yaml) |
| **Configuration** | Everything specific to an installation comes from environment variables, all set in the TrueNAS app's YAML in production. The repository is public and stays generic: no addresses, domains, accounts or personal details |

## Stack

| Layer | Choice |
|---|---|
| Backend | Go, with the standard library's `net/http` router |
| Database | MongoDB through the official driver (`go.mongodb.org/mongo-driver/v2`) |
| Google | `golang.org/x/oauth2` and `google.golang.org/api/calendar/v3` |
| Frontend | Vite, React, TypeScript and Tailwind CSS 4. No router, form, date or component libraries: a small hash router, `fetch`, and the browser's `Intl` |
| Packaging | One static Go binary with the frontend embedded, in a `distroless/static:nonroot` image |
| CI | GitHub Actions: tests against MongoDB, then image build and push |
| Tests | Go tests against a throwaway MongoDB container. No frontend test runner |

New dependencies need approval before they're added.

## Orders

| Field | Notes |
|---|---|
| Nome (`clientName`) | Required |
| Contato (`clientContact`) | Free text: phone, Instagram… |
| Descrição (`piece`) | Required |
| Receita (`recipe`) | Optional free text: a link to the pattern or a description. When it is an `http(s)://` link the form shows an "Abrir" link next to it. Stored under the Mongo key `recipeUrl` (its old name) |
| Valor, Sinal (`priceCents`, `depositCents`) | Stored in centavos (R$ 120,00 is 12000). The form accepts `120`, `120,50`, `1.200,00` |
| Sinal pago (`depositPaid`) | |
| Data de início (`startDate`) | Optional, `YYYY-MM-DD` |
| Data de entrega (`dueDate`) | Required, never before the start date |
| Status | Aguardando → Em produção → Pronto → Entregue, or Cancelado (stored as `waiting`, `in_progress`, `ready`, `delivered`, `cancelled`) |
| Observações (`notes`) | |

**Validation.** The server validates every field and answers with messages in
Portuguese, field by field. A MongoDB validator on the collection enforces the
same rules as a safety net.

**Deleting.** An order that never reached Google Calendar is deleted at once.
One with a calendar event is only marked as deleted. The sync worker removes
the event and then the order, so a delete made while Google is unreachable
isn't lost.

## Data (MongoDB)

| Collection | Contents |
|---|---|
| `orders` | The fields above, the owner (`userId`), plus sync bookkeeping: `googleEventId`, `syncState` (`pending`/`synced`/`error`), `syncError`, `syncAttempts`, `nextSyncAt`, and a `version` counter that goes up on every change |
| `users` | One document per Google account: Google's id for it (`googleSub`, unique), the email, the **encrypted** refresh token (AES-256-GCM with `TOKEN_KEY`), the user's calendar id, and a "needs reconnect" flag |
| `sessions` | One document per login: only the SHA-256 of the cookie value, the role (`user` or `admin`), the user (none for the admin) and the expiry. A TTL index lets MongoDB delete expired sessions |

**Separation.** Every order query names its owner: a user reads and changes
only their own orders, and another user's order answers 404 as if it didn't
exist. Only the admin's reads cover every user. In the store, a read takes an
`Owner` whose zero value matches nothing, so a forgotten owner can't leak
orders.

**Startup.** On every start the app creates whatever is missing: the database,
the three collections, the validator and the indexes.

**From the single-user version.** If the old `google_account` collection
exists, startup turns its account into the first user, gives that user every
order and user session without an owner, then drops the collection. The user
keeps their calendar and stays signed in; nothing is resent to Google. Their
next sign-in records their Google id. Each step can run again, so a stop
halfway is finished on the next start. Creating a database user
isn't the app's job; that needs admin rights it doesn't have.

**Ids.** Orders use MongoDB ids (24 hex characters). They appear in the app's
addresses (`#/encomendas/<id>`) and in the link inside each calendar event.

## Calendar sync

The app creates its own calendar, **"Encomendas de crochê"** (time zone
`America/Sao_Paulo`), in each user's account. It uses the
`calendar.app.created` scope, so it can't see or change any other calendar.

| Event field | Value |
|---|---|
| Title | `🧶 Cliente — Peça`, with `✅ ` in front once delivered |
| Dates | All-day, from the start date (or the due date) to the due date inclusive |
| Colour | By status: Aguardando yellow, Em produção blue, Pronto green, Entregue grey |
| Description | Every field in pt-BR (client, piece, recipe, money, status, dates, notes), plus "Abrir no app: `BASE_URL/#/encomendas/<id>`" |
| Other | Doesn't mark the user as busy; no reminders. The order's id is stored privately on the event |

**How the worker behaves:**
- **When it runs:** a background worker inside the server runs right after
  every change, and every minute for retries. Each pass goes through the
  users who have calendar access, one after another, with up to 50 orders
  each.
- **One user at a time:** a revoked token or deleted calendar affects only
  that user; the others keep syncing.
- **Changes:**
  - a new order inserts an event; a changed one updates it
  - a cancelled order removes its event; un-cancelling brings it back
  - a deleted order removes its event, then the order itself
- **No lost edits:** an order is only marked synced if its `version` is still
  the one that was sent. An edit made during a sync is therefore never lost.
- **Failures:** the order is marked "não sincronizado" and retried after 1, 2,
  4 … minutes, up to one hour. The order screen has **Tentar sincronizar
  agora**.
- **Something deleted in Google:** an event deleted by hand is recreated. If
  the whole calendar was deleted, a new one is created and every order is
  sent again.
- **Access revoked or expired:** syncing pauses for that user, and the app
  shows them a **Reconectar** banner. Signing in again with consent fixes it.
- **One way only:** edits made in Google Calendar are overwritten by the app's
  next change to that order.

## Sign-in and security

**User (Google):**
- **Any account:** every sign-in starts with Google's account chooser, asking
  only who the user is (`openid email`). Users are told apart by Google's id
  for the account (`sub`), so a changed email keeps the same user.
- **Calendar consent:** if that user has never granted calendar access, or
  Google stopped accepting it, the callback sends them back to Google once
  more for the calendar scope with offline access and the consent screen,
  with their account already picked. So the first sign-in has two steps and
  later ones only the account chooser.
- **Checks:** PKCE and a one-time state cookie protect each trip. The email
  must be verified with Google. If calendar access was unticked on Google's
  consent screen, sign-in is refused with a message.
- **Sessions:** 90 days, tied to the user.

**Admin (optional):**
- **Turning it on:** `ADMIN_USER` and `ADMIN_PASSWORD`, at least 12
  characters. If neither is set, admin sign-in is off.
- **Where:** the page is at `#/admin`. The Google sign-in screen links to it
  while admin sign-in is on (`GET /auth/admin-login`), and the admin page
  links back.
- **Sees everyone:** the admin reads every user's orders, each with its
  owner's email.
- **Read-only:** the server refuses every non-GET request from an admin with
  403 "Acesso somente leitura.". The screens hide every editing control. The
  admin can't connect or reconnect Google.
- **Password checks:** compared in constant time. After 5 failed attempts from
  one address, or 20 overall, within 15 minutes, sign-in pauses.
- **Sessions and logs:** admin sessions last 12 hours. Logins are logged with
  the client address; the password never is.

**Everywhere:**
- **Cookies:** `HttpOnly` and `SameSite=Lax`, plus `Secure` when `BASE_URL` is
  https. Only the cookie's hash is stored.
- **Cross-site requests:** every write must be sent as JSON, which a form on
  another site can't do. Together with `SameSite`, that blocks them.
- **Secrets** (Google client secret, `TOKEN_KEY`, MongoDB and admin passwords)
  live in the TrueNAS app's YAML in production, and in `backend/.env` for local
  runs. Neither file is committed: filled-in YAML copies are named
  `*.private.yaml`, which git ignores. Neither is ever part of the image.

## HTTP API

| Method | Path | Purpose |
|---|---|---|
| GET | `/auth/login` | Start Google sign-in (`?reconnect=1` asks for the calendar consent at once) |
| GET | `/auth/callback` | Finish Google sign-in, or go back to Google for the calendar consent |
| GET | `/auth/admin-login` | `{"enabled": true\|false}`: whether admin sign-in is on |
| POST | `/auth/admin-login` | Admin sign-in (`{"username", "password"}`) |
| POST | `/auth/logout` | End the session |
| GET | `/api/me` | `role`, `email`, and `calendar` (`ok` / `reconnect`) for the signed-in user |
| GET | `/api/orders?view=active\|done` | The user's in-progress orders by due date, or delivered/cancelled ones, newest first. For the admin, every user's, each with `owner` (an email) |
| POST | `/api/orders` | Create |
| GET / PUT / DELETE | `/api/orders/{id}` | Read, replace, delete |
| PATCH | `/api/orders/{id}/status` | Change only the status |
| POST | `/api/orders/{id}/sync` | Retry the sync now |
| GET | `/healthz` | Liveness, used by the container's health check |
| GET | `/*` | The embedded frontend |

Everything under `/api` needs a session and acts on the signed-in user's
orders. Admin sessions read everyone's and are read-only.

## Screens (pt-BR, phone-first)

- **Entrar:** "Entrar com Google", with a message for each kind of failure,
  and an "Acesso de administrador" link while admin sign-in is on.
- **Administrador** (`#/admin`): username and password.
- **Encomendas:**
  - two tabs, **Em andamento** and **Concluídas**
  - each card shows the client, the piece, the due date with "hoje", "em 5
    dias" or a red "atrasada", the start date, the money, and a "não
    sincronizado" badge when sync failed
  - the status chip is a dropdown that sets any status (a done order can go
    back to an open one), with a 5-second **Desfazer**
  - a "+" button adds an order
- **Encomenda:** one form for new and existing orders, with server errors under
  each field, delete with confirmation, and the sync status.
- **Admin view:** the same screens, read-only, with a badge in the header,
  covering every user, with "Conta: <email>" on each order.
- **Install:** a web app manifest and icon let the app be installed on the home
  screen (HTTPS needed).

## Configuration

| Variable | Required | Notes |
|---|---|---|
| `MONGODB_HOST` | yes* | MongoDB server address |
| `MONGODB_PORT` | | Default 27017 |
| `MONGODB_USER`, `MONGODB_PASSWORD` | | The app's database user; the password needs no URL-escaping |
| `MONGODB_DATABASE`, `MONGODB_AUTH_SOURCE` | | Both default to `encomendas` |
| `MONGODB_URI` | yes* | Alternative to the settings above, as one connection string |
| `BASE_URL` | yes | The address the app is opened at (HTTPS in production) |
| `GOOGLE_CLIENT_ID`, `GOOGLE_CLIENT_SECRET` | yes | OAuth client; its redirect URI is `BASE_URL/auth/callback` |
| `TOKEN_KEY` | yes | 32 random bytes, base64 (`make key`) |
| `ADMIN_USER`, `ADMIN_PASSWORD` | | Both or neither; password 12+ characters |
| `LISTEN_ADDR` | | Default `127.0.0.1:8080`; the image sets `:8080` |

\* One of `MONGODB_HOST` or `MONGODB_URI`. The server refuses to start if
anything required is missing or invalid.

## Deployment

- **Image:** [infra/Dockerfile](../infra/Dockerfile) builds the frontend, then
  a static Go binary with it embedded, then a minimal non-root image (linux/amd64).
  `server healthcheck` serves as the health check. On stop (SIGTERM), the server
  finishes requests and the current sync before exiting.
- **Publishing:** on every push to `main`,
  [.github/workflows/image.yml](../.github/workflows/image.yml) runs the tests,
  then pushes `ghcr.io/rafael-aba/encomendas-crochet` with the tags `:latest`,
  `:<UTC date-time>` and `:sha-<commit>`.
- **NAS:** a TrueNAS Custom App from [infra/truenas.yaml](../infra/truenas.yaml)
  pulls `:latest`, publishes port 8086, and sets every setting in its
  `environment:` block. The repository's copy has placeholders only.
  If MongoDB isn't reachable at start, the app exits and the restart policy
  retries.
- **Backups:** all data lives in MongoDB, so its backups cover the app.

## Project layout

```
encomendas-crochet/
  Makefile             entry point: run, test, web, build, image, local-up, …
  .github/workflows/   tests, then image build and push
  backend/             Go module github.com/rafael-aba/encomendas-crochet/backend
    cmd/server/          wiring, HTTP server, healthcheck subcommand
    internal/api/        HTTP handlers and static files
    internal/auth/       Google sign-in, admin sign-in, sessions, read-only guard
    internal/config/     settings from the environment
    internal/gcal/       Calendar client and event rendering
    internal/secret/     token encryption
    internal/store/      MongoDB storage and schema setup
    internal/syncer/     the calendar sync worker
    internal/testmongo/  a throwaway database per test
    web/                 the embedded frontend build (dist/)
    .env.example         settings for `make run`
  frontend/            Vite + React app; its build goes to backend/web/dist
  infra/
    Dockerfile           (+ Dockerfile.dockerignore) built from the repo root
    compose.local.yaml   the image plus a MongoDB, for local checks
    truenas.yaml         the TrueNAS Custom App, all settings included (placeholders)
  docs/                design.md, setup.md
```

## Development

- **`make test`** runs the Go tests against a throwaway MongoDB 9.0.8 container.
  Each test gets its own database.
- **`make local-up`** runs the real image with a MongoDB on `localhost:8086`,
  with placeholder Google settings and a test admin.
- **`make run`** runs the server with real Google sign-in from `backend/.env`,
  after `make mongo-up` and `make web`. Open it at `http://localhost:8080`.
- **Platforms:** the Makefile needs a Unix shell (macOS, Linux, or WSL on
  Windows). The Docker commands it wraps work anywhere.

## Known limits

- **Sync is one-way:** Google Calendar edits don't come back to the app.
- **Orders aren't shared.** Each order belongs to one user. Two people
  working on the same orders would need a redesign (one event per user for
  each order).
- **Open sign-in.** Any Google account that can reach the address gets in;
  limiting access is left to the network in front of the app. There is no
  way to remove a user from inside the app.
- **Admin view:** one list of everyone's orders, with no filter by user.
- **Google's limits:** the Google app is unverified, so each new user sees a
  warning once, and Google caps unverified apps at 100 users.
- **Admin password:** changing it means editing the setting and restarting.
