# weave-api

Application for planning hangouts!

## Google Calendar availability import

The API supports a one-time preview from the participant’s primary Google Calendar for polls with specific dates. It skips slots that overlap busy times or can’t be represented unambiguously across a daylight-saving transition. The preview contains Weave’s 30-minute slot keys. Participants use the usual availability save endpoint after reviewing and editing the selection.

Enable the Google Calendar API and create a Google OAuth web client. Register the exact callback URL on the Weave frontend’s origin, including the `/api` prefix handled by its proxy. For example, use `http://localhost:3000/api/v1/integrations/google-calendar/callback` with a local frontend proxy that targets this API.

Set these environment variables on the API process:

- `GOOGLE_CALENDAR_CLIENT_ID` and `GOOGLE_CALENDAR_CLIENT_SECRET` are the OAuth web client credentials.
- `GOOGLE_CALENDAR_REDIRECT_URI` is the registered callback URL. Use HTTPS outside loopback development.
- `GOOGLE_CALENDAR_COOKIE_KEY` is a 32-byte key encoded with standard Base64. Generate it with `openssl rand -base64 32` and use the same key on each API instance.

The routes are disabled when all four variables are unset. The flow uses short-lived encrypted cookies and requests only the Google Calendar FreeBusy permission.

### Frontend contract

All paths below are relative to `/api/v1/integrations/google-calendar` on the frontend origin.

1. Retain the current availability draft in the tab before navigating to `GET /start?event_id=<id>`.
2. Google returns to `GET /callback`, which redirects to the poll with `calendarImport=ready`, `cancelled`, or `failed`. Restore the draft after returning to the poll.
3. For `ready`, make a same-origin `POST /preview?event_id=<id>` with the flow cookie. The response is `{"available_slots":["2025-01-15 09:30:00"]}`. A failed preview requires starting the authorization flow again.
