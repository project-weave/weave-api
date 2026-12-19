package echo

// This loopback-only provider is compiled by "go test" exclusively. It lets a
// developer exercise the real redirects, signature verification and database
// without a Google project, real accounts or network calls to Google.

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/project-weave/weave-api/src/internal/postgres"
)

const demoOrigin = "http://127.0.0.1:3018"

const demoConsent = `<!doctype html><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Weave local test provider</title>
<style>body{font:16px system-ui;max-width:26rem;margin:12vh auto;padding:1rem}button{font:inherit;display:block;width:100%;margin:.5rem 0;padding:.7rem;cursor:pointer}</style>
<h1>Weave local test</h1><p>Simulated consent. No Google account or real calendar is used.</p>
<form method="post" action="/api/v1/demo/authorize">
<input type="hidden" name="request" value="{{.Request}}">
{{if .Login}}
<button name="choice" value="Ana">Sign in as Ana</button><button name="choice" value="Bo">Sign in as Bo</button>
{{else}}
<button name="choice" value="partial">Busy for the first half hour</button>
<button name="choice" value="busy">Fully booked</button>
<button name="choice" value="free">All times free</button>
<button name="choice" value="error">Calendar unavailable</button>
{{end}}
<button name="choice" value="cancel">Cancel</button></form>`

type demoProvider struct {
	issuer *testIssuer
	codes  sync.Map
}
type demoGrant struct{ choice, nonce, challenge, callback string }

func (d *demoProvider) RoundTrip(r *http.Request) (*http.Response, error) {
	switch r.URL.String() {
	case "https://www.googleapis.com/oauth2/v3/certs":
		return jsonReply(d.issuer.keys)
	case "https://oauth2.googleapis.com/token":
		stored, ok := d.codes.LoadAndDelete(r.FormValue("code"))
		if !ok {
			return nil, errors.New("test authorization code missing")
		}
		grant := stored.(demoGrant)
		digest := sha256.Sum256([]byte(r.FormValue("code_verifier")))
		if r.FormValue("redirect_uri") != grant.callback || base64.RawURLEncoding.EncodeToString(digest[:]) != grant.challenge {
			return nil, errors.New("test authorization mismatch")
		}
		if grant.nonce != "" {
			return d.issuer.token(identityClaims(grant.nonce, grant.choice))
		}
		return jsonReply(map[string]string{"access_token": grant.choice, "scope": googleFreeBusyScope, "token_type": "Bearer"})
	case "https://www.googleapis.com/calendar/v3/freeBusy":
		var query struct{ TimeMin, TimeMax time.Time }
		if err := json.NewDecoder(r.Body).Decode(&query); err != nil {
			return nil, err
		}
		busy := []googleBusyInterval{}
		switch r.Header.Get("Authorization") {
		case "Bearer busy":
			busy = append(busy, googleBusyInterval{Start: query.TimeMin, End: query.TimeMax})
		case "Bearer partial":
			busy = append(busy, googleBusyInterval{Start: query.TimeMin, End: query.TimeMin.Add(30 * time.Minute)})
		case "Bearer free":
		default:
			return nil, errors.New("simulated calendar service error")
		}
		return jsonReply(map[string]any{"calendars": map[string]any{"primary": map[string]any{"busy": busy}}})
	}
	return nil, fmt.Errorf("unexpected provider host %s", r.URL.Host)
}

func TestGoogleDemo(t *testing.T) {
	if os.Getenv("WEAVE_LOCAL_DEMO") != "1" {
		t.Skip("local browser demo only")
	}
	db := testDatabase(t)
	s := NewServer(log.New(io.Discard, "", 0), postgres.NewEventService(db))
	if err := s.RegisterGoogleCalendar(googleTestConfig(demoOrigin, googleCalendarPath)); err != nil {
		t.Fatal(err)
	}
	if err := s.RegisterGoogleLogin(googleTestConfig(demoOrigin, loginPath), postgres.NewAccountService(db)); err != nil {
		t.Fatal(err)
	}
	provider := &demoProvider{issuer: newTestIssuer(t)}
	for _, client := range []*googleOAuth{s.login.googleOAuth, s.calendar.googleOAuth} {
		client.client.Transport = provider
		client.config.Endpoint.AuthURL = demoOrigin + "/api/v1/demo/authorize"
	}
	page := template.Must(template.New("demo").Parse(demoConsent))
	s.server.GET("/v1/demo/authorize", func(c echo.Context) error {
		c.Response().Header().Set("Content-Type", "text/html; charset=utf-8")
		return page.Execute(c.Response(), map[string]any{"Request": c.QueryString(), "Login": c.QueryParam("nonce") != ""})
	})
	s.server.POST("/v1/demo/authorize", func(c echo.Context) error {
		args, err := url.ParseQuery(c.FormValue("request"))
		if err != nil || c.Request().Header.Get("Origin") != demoOrigin {
			return c.NoContent(400)
		}
		callback := s.calendar.config.RedirectURL
		if args.Get("nonce") != "" {
			callback = s.login.config.RedirectURL
		}
		params := url.Values{"state": {args.Get("state")}}
		choice := c.FormValue("choice")
		if choice == "cancel" {
			params.Set("error", "access_denied")
		} else {
			code := googleRandomString()
			provider.codes.Store(code, demoGrant{choice, args.Get("nonce"), args.Get("code_challenge"), callback})
			params.Set("code", code)
		}
		return c.Redirect(http.StatusSeeOther, callback+"?"+params.Encode())
	})
	t.Log("Serving the simulated Google provider and Weave API on 127.0.0.1:18085")
	t.Fatal(s.Start("127.0.0.1:18085"))
}
