# psd2-issuer — repo notes

Go backend (`backend/`) plus a React frontend (`frontend/`). The user connects
a bank through the enablenow AppScreen, enablenow categorizes the transactions
(E1 engine), and the backend issues Yivi credentials that mirror the E1 data
model: one per E1 top-level group, one attribute per E1 code (signed net
monthly averages), plus bankaccount. Modeled on go-sms-issuer.

## Build & test

- Backend: `cd backend && go build ./... && go test ./...`. CI also runs
  `gofmt -l .`, `go fix -diff ./...` and `golangci-lint run`.
- Frontend: `cd frontend && npm run build && npx vitest run`.
- Tests use `httptest` and the in-memory `enablenow.FakeClient`; no Redis or
  enablenow credentials are needed.
- Local end-to-end without credentials: `"enablenow_backend": "fake"`.

## Layout

- `backend/credentials/definitions.json`: single source of truth for all
  credentials and attributes (with en/nl texts). The backend embeds it and
  the frontend fetches it from `/api/definitions`. The credentials live in
  the shared `pbdf` issuer of the pbdf-staging scheme
  (`pbdf-staging.pbdf.<key>`). After changing it, update the matching
  `description.xml` files in pbdf-staging, which then needs re-signing.
- `backend/enablenow/`: API client (`HttpClient`) and `FakeClient`.
- `backend/flow.go`: poll-driven state machine. The only background work is
  `Flow.Sweep` (every minute, started in `main`), which deletes the enablenow
  users of sessions that expired unfinished; `handleStart` tracks every user
  in the session storage and `flow.cleanup` untracks it.
- `backend/providers.go`: hour-long cache of enablenow's bank list, for the
  names and logos in the status response. `frontend/src/flow.tsx`: the steps
  on the home page with their "i" helpers; what they say about where data
  goes must stay true to the flow (and to `keep_consent`).
- `backend/rules/` + `backend/verifier.go`: demo verifier. Each law in
  `rules.Laws` lists the attributes it needs; the verifier asks for exactly
  those (all required) plus the date of birth, and the postcode for laws with
  `NeedsPostcode`, so add an attribute to a law only when its rules use it.
  Amounts are copied from the regelrecht-corpus texts into `rules.Versions`
  (Participatiewet, every January and July) and
  `rules.KwijtscheldingVersions` (huurtoeslag amounts and the zorgtoeslag
  normpremie, every January); add the new version when they change,
  otherwise the last one keeps being used.

## Security

- `backend/security.go`: response headers (CSP and friends), the encryption
  of sessions at rest, and `safeLogoURL`. The CSP's `connect-src` is built
  from the configured IRMA server URLs; a new host the frontend talks to, or
  loads scripts, styles or fonts from, has to be added there or the browser
  blocks it.
- Sessions are stored under `storageKey(id)` and sealed with a key derived
  from the id (`sealSession`/`openSession`). So a session can only be found
  through its cookie: never add a lookup by another field, and never log or
  store a session id.
- The session cookie is `SameSite=Strict` and `__Host-` prefixed over HTTPS
  (`state.sessionCookieName()`). The redirect back from enablenow still
  works, because only the API calls of the callback page need the cookie.
- Unsafe methods from other origins are refused by
  `http.NewCrossOriginProtection` in `NewServer`.

## Gotchas

- enablenow responses are inconsistently wrapped in `{"data": ...}`;
  `decodeData` unwraps when present. `/Transactions` is read raw because its
  page has both `data` and `nextPageToken`.
- The AppScreen only forwards query params that are part of `redirect_uri`
  itself; separate AppScreen params are dropped. So `state` goes inside
  `redirect_uri` (`/callback?state=...`). The AppScreen cannot be iframed.
  The redirect goes to `/callback` (no language prefix); the frontend
  remembers the language in sessionStorage.
- Every session creates an enablenow user (`POST /Users`) and passes
  `user_id` to the AppScreen, so all banks the user connects hang off it.
  One bank is categorized per consent (so an auto-started job is reused),
  several banks with one request per user plus `internal_ibans`. Transactions
  and accounts are still fetched per consent.
- A job created per user is run by enablenow as one job per consent, and the
  response holds the id of only one of them. `categorizationStatus` therefore
  lists the user's jobs and waits until every bank has a completed one;
  waiting for the returned id alone leaves the other banks half categorized.
  `FakeClient` behaves the same. Checked against the sandbox bank
  (`ENSANDBOX`; a second consent with `countryCode: be` through
  `POST /v2/consents` gives other accounts, the same accounts twice revokes
  the first consent).
- The enablenow user (with all consents and bank data) is deleted as soon as
  credentials are computed (`flow.cleanup`), unless
  `categorization.keep_consent` is set.
- Transactions are stored by the issuer only when the user chose to inspect
  the categorization (`Session.Inspect`, set at `/api/session/finish`): then
  `credentials.Analyse`'s per-transaction list is kept in the session and
  served at `/api/session/transactions`. Never store them otherwise, and keep
  that list and the credential totals coming from the same pass.
- A failed bank does not fail the session; only when no bank is left.
  Re-connecting the same bank makes enablenow revoke the older consent
  (`INVALIDATED`); that consent becomes `replaced`, not `failed`.
