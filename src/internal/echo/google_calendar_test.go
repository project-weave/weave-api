package echo

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/project-weave/weave-api/src/internal/types/event"
)

const testGoogleOrigin = "https://weave.example.com"

type googleOAuthTestEvents struct {
	event.EventService
	poll event.Event
}

func (events googleOAuthTestEvents) GetEvent(_ context.Context, id event.EventUUID) (*event.Event, []event.EventResponse, error) {
	if events.poll.ID != id {
		return nil, nil, fmt.Errorf("unknown event")
	}
	return &events.poll, nil, nil
}

type googleOAuthTransport func(*http.Request) (*http.Response, error)

func (transport googleOAuthTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return transport(request)
}

func TestGoogleOAuthRequiresConfiguration(t *testing.T) {
	server := NewServer(log.New(io.Discard, "", 0), nil)
	server.server.Logger.SetOutput(io.Discard)
	if err := server.RegisterGoogleCalendar(GoogleCalendarConfig{}); err != nil {
		t.Fatal(err)
	}
	if err := server.RegisterGoogleCalendar(GoogleCalendarConfig{ClientID: "test-client"}); err == nil {
		t.Fatal("expected partial configuration to fail")
	}
	if response := googleOAuthRequest(server, http.MethodGet, "/start", "", nil); response.Code != http.StatusNotFound {
		t.Fatalf("OAuth start status = %d, want 404", response.Code)
	}
}

func TestGoogleOAuthConsent(t *testing.T) {
	for _, test := range []struct {
		name       string
		scope      string
		wantStatus int
	}{
		{"granted", googleFreeBusyScope, http.StatusNoContent},
		{"missing FreeBusy scope", "openid", http.StatusBadGateway},
	} {
		t.Run(test.name, func(t *testing.T) {
			server, calendar, eventID := googleOAuthTestServer(t, event.Event{IsSpecificDates: true})
			start := googleOAuthRequest(server, http.MethodGet, "/start?event_id="+eventID, "", nil)
			if start.Code != http.StatusSeeOther {
				t.Fatalf("start status = %d: %s", start.Code, start.Body)
			}
			consent, err := url.Parse(start.Header().Get("Location"))
			if err != nil {
				t.Fatal(err)
			}
			args := consent.Query()
			if consent.Host != "accounts.google.com" || args.Get("scope") != googleFreeBusyScope ||
				args.Get("access_type") != "online" || args.Get("code_challenge_method") != "S256" ||
				args.Get("redirect_uri") != testGoogleOrigin+googleCookiePath+"/callback" || args.Get("state") == "" {
				t.Fatalf("unexpected consent URL: %s", consent)
			}
			cookies := start.Result().Cookies()
			if len(cookies) != 1 || !cookies[0].HttpOnly || !cookies[0].Secure ||
				cookies[0].SameSite != http.SameSiteLaxMode || cookies[0].Path != googleCookiePath {
				t.Fatalf("unexpected flow cookie: %+v", cookies)
			}

			const code = "mock-authorization-code"
			badCallback := googleOAuthRequest(server, http.MethodGet, "/callback?state=wrong&code="+code, "", cookies[0])
			if badCallback.Code != http.StatusBadRequest {
				t.Fatalf("invalid state status = %d, want 400", badCallback.Code)
			}
			callback := googleOAuthRequest(server, http.MethodGet, "/callback?code="+code+"&state="+args.Get("state"), "", cookies[0])
			if callback.Code != http.StatusSeeOther || callback.Header().Get("Location") != "/"+eventID+"?calendarImport=ready" ||
				callback.Header().Get("Referrer-Policy") != "no-referrer" || callback.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("callback status = %d, headers = %v", callback.Code, callback.Header())
			}
			pendingAuth := callback.Result().Cookies()[0]
			if strings.Contains(pendingAuth.Value, code) {
				t.Fatal("callback stored a plaintext code")
			}

			providerCalls := 0
			calendar.client.Transport = googleOAuthTransport(func(request *http.Request) (*http.Response, error) {
				providerCalls++
				if err := request.ParseForm(); err != nil {
					t.Fatal(err)
				}
				hash := sha256.Sum256([]byte(request.Form.Get("code_verifier")))
				if request.URL.String() != "https://oauth2.googleapis.com/token" ||
					request.Form.Get("code") != code || request.Form.Get("grant_type") != "authorization_code" ||
					base64.RawURLEncoding.EncodeToString(hash[:]) != args.Get("code_challenge") {
					t.Fatal("token exchange did not match the consent flow")
				}
				token := fmt.Sprintf(`{"access_token":"mock-token","scope":%q}`, test.scope)
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(token))}, nil
			})

			path := "/test-consumer?event_id=" + eventID
			foreign := googleOAuthRequest(server, http.MethodPost, path, "https://other.example.com", pendingAuth)
			if foreign.Code != http.StatusForbidden {
				t.Fatalf("cross-origin authorization status = %d, want 403", foreign.Code)
			}
			wrongEvent := googleOAuthRequest(server, http.MethodPost, "/test-consumer?event_id=other", testGoogleOrigin, pendingAuth)
			if wrongEvent.Code != http.StatusUnauthorized {
				t.Fatalf("wrong event status = %d, want 401", wrongEvent.Code)
			}

			result := googleOAuthRequest(server, http.MethodPost, path, testGoogleOrigin, pendingAuth)
			if result.Code != test.wantStatus || providerCalls != 1 || strings.Contains(result.Body.String(), "mock-token") {
				t.Fatalf("authorization status = %d, provider calls = %d: %s", result.Code, providerCalls, result.Body)
			}
			if result.Result().Cookies()[0].MaxAge >= 0 {
				t.Fatal("authorization did not clear the flow cookie")
			}
		})
	}
}

func TestGoogleOAuthCancellationAndWeekdayPoll(t *testing.T) {
	server, _, eventID := googleOAuthTestServer(t, event.Event{IsSpecificDates: true})
	start := googleOAuthRequest(server, http.MethodGet, "/start?event_id="+eventID, "", nil)
	consent, err := url.Parse(start.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	callback := googleOAuthRequest(server, http.MethodGet, "/callback?error=access_denied&state="+consent.Query().Get("state"), "", start.Result().Cookies()[0])
	if callback.Code != http.StatusSeeOther || callback.Header().Get("Location") != "/"+eventID+"?calendarImport=cancelled" ||
		callback.Result().Cookies()[0].MaxAge >= 0 {
		t.Fatalf("unexpected cancellation response: %d %v", callback.Code, callback.Header())
	}

	server, _, eventID = googleOAuthTestServer(t, event.Event{})
	start = googleOAuthRequest(server, http.MethodGet, "/start?event_id="+eventID, "", nil)
	if start.Code != http.StatusBadRequest || len(start.Result().Cookies()) != 0 {
		t.Fatalf("weekday start status = %d, cookies = %v", start.Code, start.Result().Cookies())
	}
}

func googleOAuthTestServer(t *testing.T, poll event.Event) (*Server, *googleCalendar, string) {
	t.Helper()
	id, err := event.ToEventUUID("074f19c5-f609-4140-8cd9-82fef78b98f6")
	if err != nil {
		t.Fatal(err)
	}
	poll.ID = id
	events := googleOAuthTestEvents{poll: poll}
	server := NewServer(log.New(io.Discard, "", 0), events)
	server.server.Logger.SetOutput(io.Discard)
	calendar, err := newGoogleCalendar(GoogleCalendarConfig{
		ClientID: "test-client", ClientSecret: "test-secret",
		RedirectURI: testGoogleOrigin + googleCookiePath + "/callback",
		CookieKey:   base64.StdEncoding.EncodeToString(make([]byte, 32)),
	}, events)
	if err != nil {
		t.Fatal(err)
	}
	calendar.registerRoutes(server.server)
	server.server.POST(googleCalendarPath+"/test-consumer", func(ctx echo.Context) error {
		token, err := calendar.authorize(ctx, ctx.QueryParam("event_id"))
		if err != nil {
			return err
		}
		if token != "mock-token" {
			t.Fatal("server-side consumer did not receive the access token")
		}
		return ctx.NoContent(http.StatusNoContent)
	})
	return server, calendar, id.String()
}

func googleOAuthRequest(server *Server, method, path, origin string, cookie *http.Cookie) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, googleCalendarPath+path, nil)
	if origin != "" {
		request.Header.Set("Origin", origin)
	}
	if cookie != nil {
		request.AddCookie(cookie)
	}
	response := httptest.NewRecorder()
	server.server.ServeHTTP(response, request)
	return response
}
