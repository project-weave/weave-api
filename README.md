# Weave API

Weave supports guest scheduling, optional Google accounts and one-time Google Calendar imports. A Google login does not request Calendar access. Guests can import availability without creating an account.

## Try both flows locally

Install Go 1.26 and PostgreSQL 17. With `initdb`, `pg_ctl` and `psql` on your path, run `./scripts/google-demo.sh` as a non-root user. Run the following in the [weave-ui](https://github.com/project-weave/weave-ui) checkout.

```sh
WEAVE_API_ORIGIN=http://127.0.0.1:18085 npm run dev -- --hostname 127.0.0.1 --port 3018
```

Open <http://127.0.0.1:3018>. Use **Log in** for a test account. Create a specific-date poll, add your availability, and choose **Google Calendar**. Try a fully booked calendar, a partial conflict, cancellation and an unavailable calendar. Apply the suggested times and save. Reopen the poll through **My Weaves**. Sign out to try the guest editor.

The script runs a loopback-only test server with simulated consent, signed test identities, test busy intervals and a temporary PostgreSQL database. Ctrl+C stops the server and removes that database. The demo endpoints are compiled only into the Go test binary.

## Configure Google for real accounts

Create a [Google OAuth web client](https://developers.google.com/identity/openid-connect/openid-connect) and configure the consent screen and test users. Enable the [Google Calendar API](https://developers.google.com/workspace/calendar/api/v3/reference/freebusy/query) if using Calendar. Register each enabled callback exactly on the **frontend** origin, including the `/api` prefix handled by the Next.js proxy.

Set the following on the API process or in its ignored development `.env` file. Keep secrets out of the frontend.

| Setting | Value |
| --- | --- |
| `GOOGLE_CLIENT_ID` | Web client ID |
| `GOOGLE_CLIENT_SECRET` | Web client secret |
| `GOOGLE_COOKIE_KEY` | Base64-encoded 32-byte key shared by every API instance. Generate with `openssl rand -base64 32`. |
| `GOOGLE_LOGIN_REDIRECT_URI` | e.g. `http://localhost:3000/api/v1/auth/google/callback` |
| `GOOGLE_CALENDAR_REDIRECT_URI` | e.g. `http://localhost:3000/api/v1/integrations/google-calendar/callback` |

Omit either redirect to disable that feature. Omit all five settings for guest-only scheduling. Use the same frontend origin for both callbacks and HTTPS outside loopback. Legacy `GOOGLE_CALENDAR_CLIENT_ID`, `GOOGLE_CALENDAR_CLIENT_SECRET` and `GOOGLE_CALENDAR_COOKIE_KEY` are accepted during rollout.

In development set `POSTGRES_DSN` in `.env`, apply the SQL files under `src/migrations/*.up.sql` in order to a fresh database, then run `ENV=DEV go run ./src/cmd`. Set `WEAVE_API_ORIGIN=http://localhost:8080` when starting the UI. The production container uses `DATABASE_URL` and applies migrations on startup. Migration 3 adds Google subjects, event ownership and revocable sessions. Existing events and guest responses remain unclaimed.

## Frontend contract

All paths below use the frontend’s `/api` proxy.

- `GET /api/v1/auth/session` returns the current user or `null`, plus the registered login origin when enabled. Start login at `GET /api/v1/auth/google/start?return_to=/`. The callback returns to the home page, account page or initiating poll. Signed-in sessions expire after 30 days. `POST /api/v1/auth/logout` revokes the current session.
- `GET /api/v1/account/events` lists the signed-in user’s created and answered polls. Public poll responses expose aliases and times. The server identifies the viewer’s response with `is_mine` and protects all `is_account` responses. Use `expected_account_id` from the poll's `account_id` (empty for guests) to detect session changes when saving. The session alone determines ownership.
- For a specific-date poll, offer Calendar import only when `google_calendar_origin` matches the current origin. Retain the draft in the initiating tab and navigate to `GET /api/v1/integrations/google-calendar/start?event_id=<id>`. The callback redirects back with `calendarImport=ready`, `cancelled` or `failed`. A missing or expired cookie sends the browser to `/calendar/expired` to recover the tab’s draft.
- On `ready`, make one same-origin `POST /api/v1/integrations/google-calendar/preview?event_id=<id>`. The response contains only `available_slots` such as `2027-01-15 09:30:00` in the poll time zone. The API omits busy, nonexistent and ambiguous half hours. No event titles or long-lived Google tokens are requested. Preview never saves availability. Save only after participant confirmation via the existing availability endpoint.

## Tests

Run `go test ./...`, `go vet ./...` and `golangci-lint run`. Set `WEAVE_TEST_DATABASE_URL` to a disposable, migrated database to include the PostgreSQL account tests. CI runs those tests with the race detector.
