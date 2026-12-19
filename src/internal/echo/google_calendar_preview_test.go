package echo

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
)

func TestGoogleCalendarPreview(t *testing.T) {
	for _, test := range []struct {
		name       string
		calendar   string
		wantStatus int
		wantSlots  []string
	}{
		{
			name:       "busy intervals",
			calendar:   `{"calendars":{"resolved-calendar":{"busy":[{"start":"2025-01-15T17:15:00Z","end":"2025-01-15T17:30:00Z"},{"start":"2025-01-15T18:00:00Z","end":"2025-01-15T18:30:00Z"}]}}}`,
			wantStatus: http.StatusOK,
			wantSlots:  []string{"2025-01-15 09:30:00", "2025-01-15 10:30:00"},
		},
		{
			name:       "free calendar",
			calendar:   `{"calendars":{"primary":{"busy":[]}}}`,
			wantStatus: http.StatusOK,
			wantSlots:  []string{"2025-01-15 09:00:00", "2025-01-15 09:30:00", "2025-01-15 10:00:00", "2025-01-15 10:30:00"},
		},
		{
			name:       "all slots busy",
			calendar:   `{"calendars":{"primary":{"busy":[{"start":"2025-01-15T17:00:00Z","end":"2025-01-15T19:00:00Z"}]}}}`,
			wantStatus: http.StatusOK,
			wantSlots:  []string{},
		},
		{
			name:       "calendar-level error",
			calendar:   `{"calendars":{"primary":{"errors":[{"reason":"notFound"}]}}}`,
			wantStatus: http.StatusBadGateway,
		},
		{
			name:       "missing calendar",
			calendar:   `{"calendars":{}}`,
			wantStatus: http.StatusBadGateway,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			poll := googleCalendarTestPoll(t, "America/Vancouver", "09:00:00", "11:00:00", "2025-01-15")
			server, calendar, eventID := googleOAuthTestServer(t, *poll)
			path := "/preview?event_id=" + eventID
			unauthorized := googleOAuthRequest(server, http.MethodPost, path, testGoogleOrigin, nil)
			if unauthorized.Code != http.StatusUnauthorized {
				t.Fatalf("unauthorized preview returned %d, want 401", unauthorized.Code)
			}
			start := googleOAuthRequest(server, http.MethodGet, "/start?event_id="+eventID, "", nil)
			if start.Code != http.StatusSeeOther {
				t.Fatalf("start returned %d: %s", start.Code, start.Body)
			}
			consent, err := url.Parse(start.Header().Get("Location"))
			if err != nil {
				t.Fatal(err)
			}
			callback := googleOAuthRequest(server, http.MethodGet, "/callback?code=mock-code&state="+consent.Query().Get("state"), "", start.Result().Cookies()[0])
			if callback.Code != http.StatusSeeOther {
				t.Fatalf("callback returned %d: %s", callback.Code, callback.Body)
			}

			requests := 0
			calendar.client.Transport = googleOAuthTransport(func(request *http.Request) (*http.Response, error) {
				requests++
				var body string
				switch request.URL.Host {
				case "oauth2.googleapis.com":
					body = fmt.Sprintf(`{"access_token":"mock-token","scope":%q}`, googleFreeBusyScope)
				case "www.googleapis.com":
					data, err := io.ReadAll(request.Body)
					if err != nil {
						t.Fatal(err)
					}
					if request.URL.Path != "/calendar/v3/freeBusy" || request.Header.Get("Authorization") != "Bearer mock-token" ||
						string(data) != `{"timeMin":"2025-01-15T17:00:00Z","timeMax":"2025-01-15T19:00:00Z","items":[{"id":"primary"}]}` {
						t.Fatalf("unexpected FreeBusy request: %s %s", request.URL, data)
					}
					body = test.calendar
				default:
					t.Fatalf("unexpected upstream request: %s", request.URL)
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
			})

			preview := googleOAuthRequest(server, http.MethodPost, path, testGoogleOrigin, callback.Result().Cookies()[0])
			if preview.Code != test.wantStatus || requests != 2 || preview.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("preview status = %d, provider requests = %d: %s", preview.Code, requests, preview.Body)
			}
			if preview.Result().Cookies()[0].MaxAge >= 0 {
				t.Fatal("preview did not clear the flow cookie")
			}
			if test.wantStatus == http.StatusOK {
				var data struct {
					Slots []string `json:"available_slots"`
				}
				if err := json.Unmarshal(preview.Body.Bytes(), &data); err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(data.Slots, test.wantSlots) {
					t.Fatalf("slots = %v, want %v", data.Slots, test.wantSlots)
				}
			}
		})
	}
}
