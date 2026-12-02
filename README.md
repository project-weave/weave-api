# weave-api

Application for planning hangouts!

## Google Calendar OAuth

The backend OAuth flow requests one-time access to Google Calendar FreeBusy. It validates OAuth state and uses PKCE during code exchange, then passes the access token to a server-side handler. The production router will enable the flow when the availability preview is ready.

To prepare a live test, enable the Google Calendar API and create a Google OAuth web client. Register the exact callback URL on Weave's frontend origin, such as `http://localhost:3000/api/v1/integrations/google-calendar/callback` for a local proxy. Use HTTPS outside loopback development.

When the preview is wired up, the API process will need the OAuth client ID, client secret, callback URL, and a shared 32-byte cookie encryption key. Generate the Base64 key with `openssl rand -base64 32`.
