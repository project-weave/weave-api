package echo

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/project-weave/weave-api/src/internal/types/event"
)

func TestEventAdvertisesGoogleCalendarOnlyWhenAvailable(t *testing.T) {
	config := GoogleCalendarConfig{
		ClientID: "example", ClientSecret: "secret",
		RedirectURI: testGoogleOrigin + googleCookiePath + "/callback",
		CookieKey:   base64.StdEncoding.EncodeToString(make([]byte, 32)),
	}
	for _, test := range []struct {
		name          string
		specificDates bool
		config        GoogleCalendarConfig
		want          string
	}{
		{"disabled", true, GoogleCalendarConfig{}, ""},
		{"specific dates", true, config, testGoogleOrigin},
		{"weekdays", false, config, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			poll := event.Event{IsSpecificDates: test.specificDates}
			server := NewServer(log.New(io.Discard, "", 0), googleOAuthTestEvents{poll: poll})
			if err := server.RegisterGoogleCalendar(test.config); err != nil {
				t.Fatal(err)
			}
			response := httptest.NewRecorder()
			server.server.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/v1/event/"+poll.ID.String(), nil))
			var result struct {
				Origin string `json:"google_calendar_origin"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if response.Code != http.StatusOK || result.Origin != test.want {
				t.Fatalf("status = %d, origin = %q, want 200, %q", response.Code, result.Origin, test.want)
			}
		})
	}
}

func TestCalendarBrowserErrorsReturnToWeave(t *testing.T) {
	server, _, _ := googleOAuthTestServer(t, event.Event{IsSpecificDates: true})
	for _, path := range []string{"/callback?code=private-code&state=unknown", "/start?event_id=invalid"} {
		response := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, googleCalendarPath+path, nil)
		req.Header.Set("Accept", "text/html,application/xhtml+xml")
		server.server.ServeHTTP(response, req)
		if response.Code != http.StatusSeeOther || response.Header().Get("Location") != "/calendar/expired" ||
			response.Header().Get("Cache-Control") != "no-store" || response.Header().Get("Referrer-Policy") != "no-referrer" ||
			len(response.Result().Cookies()) != 0 {
			t.Fatalf("unexpected fallback: %d %v", response.Code, response.Header())
		}
	}
}
