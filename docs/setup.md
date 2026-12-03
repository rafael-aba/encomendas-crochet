# Setup

Everything that needs your accounts, MongoDB or the NAS. How the app works is
in [design.md](design.md).

- **Data** lives in your MongoDB, database `encomendas`.
- **Every setting** goes in the TrueNAS app's YAML. There's no settings file on
  the NAS.
- **The image** comes from `ghcr.io/rafael-aba/encomendas-crochet`, built by
  GitHub Actions.
- **The app** listens on **port 8086** of the NAS. HTTPS and who can reach it
  are yours to set up in front of that port. The app only needs to know the
  final address (`BASE_URL`).

**Already running the earlier version** (SQLite, with its own HTTPS
container)? See [Upgrading from the earlier version](#upgrading-from-the-earlier-version).

## 1. Publish the image (once)

1. Push the repository to `main` on GitHub. The **test and publish image**
   workflow runs the tests, then pushes the image. Watch it under the repo's
   **Actions** tab.
2. **Make the package public (first time only).** New ghcr.io packages start
   private.
   1. Go to your GitHub profile → **Packages** → `encomendas-crochet` →
      **Package settings**.
   2. Under **Danger Zone**, choose **Change visibility → Public**.

   After that, TrueNAS can pull the image without a token.

## 2. MongoDB: a user for the app

In `mongosh`, connected as an admin of your MongoDB:

```js
use encomendas
db.createUser({ user: "encomendas", pwd: passwordPrompt(), roles: ["readWrite", "dbAdmin"] })
```

- **`readWrite`** lets the app store and read its data.
- **`dbAdmin`** lets it create its collections, validator and indexes on
  startup.
- **Scope:** both roles apply to the `encomendas` database only.

Nothing else is needed in MongoDB: the app creates the database and its
collections the first time it starts.

## 3. Google registration

1. Go to [console.cloud.google.com](https://console.cloud.google.com) and
   create a project.
2. **APIs & Services → Library → Google Calendar API → Enable.**
3. **Google Auth Platform:**
   1. **Branding:** app name "Encomendas", with your email as the contact.
   2. **Audience:** choose **External**, then **Publish app** so it shows *In
      production*. **Don't leave it in Testing:** there, access expires after 7
      days and sync quietly stops.
   3. **Data access:** add `openid`, `.../auth/userinfo.email` and
      `https://www.googleapis.com/auth/calendar.app.created`.
4. **Clients → Create client → Web application.** Authorized redirect URIs:
   - `https://YOUR-ADDRESS/auth/callback`, which must match `BASE_URL`
     exactly
   - `http://localhost:8080/auth/callback`, for testing on your computer

Already have the project and client? Just make sure the redirect URIs are
there.

## 4. Fill in the TrueNAS YAML

Copy [infra/truenas.yaml](../infra/truenas.yaml) to
`infra/truenas.private.yaml`. Git ignores that name, so your real values are
never committed. Then replace each `<…>` placeholder in the copy:

- **`MONGODB_HOST`** (your NAS's LAN IP) and **`MONGODB_PORT`** (27017 unless
  you changed it).
- **`MONGODB_USER: "encomendas"`** and **`MONGODB_PASSWORD`**, the user from
  step 2.
- **`BASE_URL`:** the HTTPS address the app is opened at.
- **`GOOGLE_CLIENT_ID`, `GOOGLE_CLIENT_SECRET`:** from step 3.
- **`TOKEN_KEY`:** from `make key`.
- **Optional, `ADMIN_USER` and `ADMIN_PASSWORD`:** see
  [Admin sign-in](#admin-sign-in-optional). Remove both lines to turn it off.

**Who can sign in:** anyone who can open the address and has a Google
account. Each person gets their own orders and their own calendar. Control
access through who can reach the address (your network, VPN or proxy).

When writing values:
- Keep the quotes around them.
- Write any `$` as `$$`, because Compose reads a single `$` as the start of a
  variable.
- TrueNAS shows the app's YAML, passwords included, to anyone with admin
  access to TrueNAS.

## 5. Install on TrueNAS

1. **Apps → Discover Apps → ⋮ → Install via YAML.** Name it `encomendas`,
   paste your filled-in `infra/truenas.private.yaml`, and save.
2. Check the app's log (**Apps → encomendas → Logs**). On the first start you
   should see `database set up … created=[orders users sessions]`,
   then `database ready` and `listening`.
3. Point your HTTPS setup at `http://<NAS>:8086`.

## 6. Each user's phone

1. The user opens the HTTPS address in Chrome and taps **Entrar com Google**.
2. They pick their Google account. The first time, Google asks a second time,
   now for calendar access: they allow it. On the "app not verified" screen:
   **Avançado → Acessar Encomendas**. A calendar called **Encomendas de
   crochê** appears in their Google Calendar.
3. **Chrome ⋮ → Instalar app.**

Each user sees only their own orders. Changes go in the app: edits made
directly in Google Calendar get overwritten.

## Admin sign-in (optional)

A read-only way in for you, with no Google account: you see every user's
orders and their details, each marked with its user's email, but can't change
anything.

1. In the app's YAML, fill in `ADMIN_USER` and `ADMIN_PASSWORD` (12+
   characters) and save the app. Remove both lines, or leave both empty, to
   keep it off.
2. On the sign-in screen, tap **Acesso de administrador** (shown only while
   admin sign-in is on), or open `https://YOUR-ADDRESS/#/admin`. Use the HTTPS
   address: over the plain `:8086` port, the password would cross your
   network unencrypted.
3. **Sessions** last 12 hours. **Sair** returns to the admin page.

**If it locks:** after 5 wrong passwords from one address, or 20 overall,
within 15 minutes, sign-in pauses with "Muitas tentativas". Wait 15 minutes, or
restart the app to clear it. To change the password, edit it in the app's
YAML (**Apps → encomendas → Edit**) and save.

## Updating later

1. Push to `main`. Actions tests, builds and publishes `:latest`.
2. In TrueNAS: **Apps → encomendas → Edit → Save**, which pulls the new image.

To go back to an earlier build, set `image:` to one of its date tags in the
app's YAML. The tags are listed on the package page on GitHub.

## Upgrading from the single-user version

Installations from before multiple users had one user, set by
`ALLOWED_EMAIL`. The new version moves that user's data over by itself:

1. Update as above. On the first start the log shows `moved the single-user
   data to the first user`. That account keeps its orders, its calendar and
   its sign-in: nothing is sent to Google again.
2. Remove the `ALLOWED_EMAIL` line from the app's YAML. While it's there, the
   log warns that it's no longer used.
3. Other people can now sign in, each with their own Google account.

Google caps apps that aren't verified at 100 users.

## Upgrading from the SQLite version

The earlier version (SQLite, with its own HTTPS container) keeps running until
step 4 below. Orders aren't copied over: the user re-enters them.

1. Do steps 1 and 2 above (image and MongoDB user).
2. **Prepare the new YAML,** as in step 4:
   - copy the Google settings and `TOKEN_KEY` over from your current
     `app.env`
   - set `BASE_URL` to the HTTPS address in front of port 8086
3. **Google client:** add the new redirect URI.
4. **TrueNAS: Apps → encomendas → Edit.** Replace the whole YAML with your
   filled-in copy and save, then point your HTTPS setup at port 8086.
5. **The user:**
   1. In Google Calendar → **Settings → Encomendas de crochê → Remove
      calendar**, delete the old calendar. Otherwise a second one with the
      same name appears.
   2. Open the new address and sign in again; the consent screen shows once
      more.
   3. Reinstall the app shortcut from the new address, and remove the old one.
   4. Re-enter the orders.
6. **Clean up once everything works:**
   - delete the app's old dataset (`dataset-crochet`), including its
     `app.env`: nothing on the NAS is needed now
   - remove that dataset's snapshot task
   - remove whatever you set up for the old HTTPS container

   Make sure **your MongoDB is backed up**: it now holds all the data.

## If something goes wrong

| What you see | Where to look |
|---|---|
| The container keeps restarting with `reach MongoDB` in the log | MongoDB isn't reachable at `MONGODB_HOST:MONGODB_PORT` from the app container, or those values are wrong. The app keeps retrying |
| `Authentication failed` in the log | `MONGODB_USER` / `MONGODB_PASSWORD` is wrong, or the user was created in a database other than `encomendas` (set `MONGODB_AUTH_SOURCE`) |
| `not authorized … to execute command` (`create`, `collMod`, `createIndexes`) | The MongoDB user lacks `dbAdmin` on `encomendas` |
| `missing environment variables` | A setting in the YAML's `environment:` is missing or still empty |
| `Authentication failed` right after setting a password that contains `$` | Write each `$` as `$$` in the YAML |
| TrueNAS can't pull the image (`denied` / `unauthorized`) | The package is still private: step 1.2 |
| "o e-mail dela não está verificado" on sign-in | That Google account's email isn't verified with Google. Use another account, or verify it in the Google account settings |
| Google says `redirect_uri_mismatch` | The Google client's redirect URI must equal `BASE_URL` + `/auth/callback` |
| Sign-in loops back to the login screen | The plain `http://…:8086` address was opened. Login only works through the HTTPS `BASE_URL` |
| Admin page says "O acesso de administrador está desativado." | `ADMIN_USER` / `ADMIN_PASSWORD` are missing or empty in the YAML |
| Container exits with `ADMIN_PASSWORD must be at least 12 characters` | Use a longer password, or remove both admin lines |
| Orange "Reconectar" banner | That user's Google access was revoked or expired. They tap **Reconectar**; other users aren't affected |
| "não sincronizado" on an order | Open the order to see Google's error; **Tentar sincronizar agora** retries. The app also retries by itself |
