package main

import (
	"encoding/base64"
	"io"
	"log"
	"testing"

	"github.com/project-weave/weave-api/src/internal/echo"
	"github.com/project-weave/weave-api/src/internal/postgres"
	"github.com/spf13/viper"
)

// A deployment may introduce sign-in and Calendar in either order. Exercise
// the environment configuration here without contacting Google or Postgres.
func TestGoogleConfiguration(t *testing.T) {
	const login = "https://weave.example/api/v1/auth/google/callback"
	const calendar = "https://weave.example/api/v1/integrations/google-calendar/callback"
	for _, test := range []struct {
		name, loginURI, calendarURI, clientPrefix string
		wantErr                                   bool
	}{
		{"guests only", "", "", "", false},
		{"login without Calendar", login, "", "GOOGLE_", false},
		{"Calendar without login", "", calendar, "GOOGLE_", false},
		{"legacy Calendar client", "", calendar, "GOOGLE_CALENDAR_", false},
		{"shared client", login, calendar, "GOOGLE_", false},
		{"missing client", login, "", "", true},
		{"missing callbacks", "", "", "GOOGLE_", true},
		{"different origins", login, "https://other.example/api/v1/integrations/google-calendar/callback", "GOOGLE_", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			viper.Reset()
			t.Cleanup(viper.Reset)
			viper.AutomaticEnv()
			for _, key := range []string{"CLIENT_ID", "CLIENT_SECRET", "COOKIE_KEY"} {
				t.Setenv("GOOGLE_"+key, "")
				t.Setenv("GOOGLE_CALENDAR_"+key, "")
			}
			if prefix := test.clientPrefix; prefix != "" {
				t.Setenv(prefix+"CLIENT_ID", "test-client")
				t.Setenv(prefix+"CLIENT_SECRET", "test-secret")
				t.Setenv(prefix+"COOKIE_KEY", base64.StdEncoding.EncodeToString(make([]byte, 32)))
			}
			t.Setenv("GOOGLE_LOGIN_REDIRECT_URI", test.loginURI)
			t.Setenv("GOOGLE_CALENDAR_REDIRECT_URI", test.calendarURI)

			server := echo.NewServer(log.New(io.Discard, "", 0), nil)
			err := registerGoogle(server, postgres.NewAccountService(nil))
			if (err != nil) != test.wantErr {
				t.Fatalf("registerGoogle() error = %v, want error = %v", err, test.wantErr)
			}
		})
	}
}
