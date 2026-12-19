package echo

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/project-weave/weave-api/src/internal/postgres"
	domain "github.com/project-weave/weave-api/src/internal/types"
)

// WEAVE_TEST_DATABASE_URL is set only for a disposable, migrated PostgreSQL database.
func testDatabase(t *testing.T) *postgres.DB {
	t.Helper()
	dsn := os.Getenv("WEAVE_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("no test database configured")
	}
	db := postgres.NewDB(dsn)
	if err := db.Open(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return db
}

func TestPostgresAccounts(t *testing.T) {
	db := testDatabase(t)
	accounts := postgres.NewAccountService(db)
	server := NewServer(log.New(io.Discard, "", 0), postgres.NewEventService(db))
	if err := server.RegisterGoogleLogin(googleTestConfig(testGoogleOrigin, loginPath), accounts); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	subject := uuid.NewString()
	signIn := func(sub, email string, expires time.Time) *http.Cookie {
		session := googleRandomString()
		if err := accounts.SignIn(ctx, sub, domain.User{FirstName: "Sam", Email: email}, sessionHash(session), nil, expires); err != nil {
			t.Fatal(err)
		}
		return server.login.sessionCookie(session, 3600)
	}
	expires := time.Now().Add(time.Hour)
	first := signIn(subject, "sam@example.test", expires)
	second := signIn(uuid.NewString(), "sam2@example.test", expires)
	user, err := accounts.SessionUser(ctx, sessionHash(first.Value))
	if err != nil || user == nil {
		t.Fatal("account missing")
	}
	updated := signIn(subject, "new-sam@example.test", expires)
	renewed, err := accounts.SessionUser(ctx, sessionHash(updated.Value))
	if err != nil || renewed == nil || renewed.ID != user.ID || renewed.Email == user.Email {
		t.Fatal("a returning Google subject must update the same account")
	}
	expired := signIn(subject, "new-sam@example.test", time.Now().Add(-time.Minute))
	for _, cookies := range [][]*http.Cookie{nil, {expired}} {
		if r := apiRequest(server, "GET", "/v1/account/events", "", "", cookies...); r.Code != 401 {
			t.Fatal("private event history visible without session")
		}
	}
	create := apiRequest(server, "POST", "/v1/event", testGoogleOrigin, `{"name":"Weekend tea","is_specific_dates":true,"dates":["2027-01-15"],"start_time":"09:00:00","end_time":"11:00:00","time_zone":"America/New_York"}`, first)
	var poll struct {
		ID string `json:"event_id"`
	}
	if err := json.Unmarshal(create.Body.Bytes(), &poll); err != nil || poll.ID == "" {
		t.Fatalf("create: %s", create.Body)
	}
	path := "/v1/event/" + poll.ID
	availability := path + "/availability"
	save := func(status int, body string, cookies ...*http.Cookie) {
		t.Helper()
		r := apiRequest(server, "POST", availability, testGoogleOrigin, body, cookies...)
		if r.Code != status {
			t.Fatalf("save got %d want %d: %s", r.Code, status, r.Body)
		}
	}
	save(200, `{"alias":"Sam","availabilities":["2027-01-15 09:30:00"]}`, first)
	save(409, `{"alias":"SAM","availabilities":[]}`, second)
	save(409, `{"alias":"Someone new","availabilities":[]}`, first)
	save(409, fmt.Sprintf(`{"alias":"Sam","user_id":"%s","availabilities":[]}`, user.ID))
	save(401, fmt.Sprintf(`{"alias":"Sam","expected_account_id":"%s","availabilities":[]}`, user.ID), second)
	save(401, fmt.Sprintf(`{"alias":"Sam","expected_account_id":"%s","availabilities":[]}`, user.ID))
	save(200, `{"alias":"Guest","availabilities":[]}`)
	save(409, `{"alias":"Guest","availabilities":[]}`, second)
	if got := apiRequest(server, "POST", availability, "https://other.example", `{"alias":"Sam","availabilities":[]}`, first); got.Code != 403 {
		t.Fatal("wrong-origin write accepted")
	}
	public := apiRequest(server, "GET", path, "", "").Body.String()
	if strings.Contains(public, user.ID.String()) || strings.Contains(public, "@") || strings.Contains(public, "is_mine") || !strings.Contains(public, `"availabilities":[]`) || !strings.Contains(public, "09:30:00") {
		t.Fatalf("public response leaked account or lost times: %s", public)
	}
	if got := apiRequest(server, "GET", path, "", "", updated); !strings.Contains(got.Body.String(), `"is_mine":true`) {
		t.Fatal("returning participant unrecognized")
	}
	history := func(cookie *http.Cookie) []domain.AccountEvent {
		r := apiRequest(server, "GET", "/v1/account/events", "", "", cookie)
		var result struct {
			Events []domain.AccountEvent `json:"events"`
		}
		if err := json.Unmarshal(r.Body.Bytes(), &result); err != nil || r.Code != 200 {
			t.Fatalf("account history failed: %s", r.Body)
		}
		return result.Events
	}
	if items := history(updated); len(items) != 1 || !items[0].HasResponded || !items[0].IsOwner {
		t.Fatal("created and answered event should appear once")
	}
	if len(history(second)) != 0 {
		t.Fatal("unrelated account saw event")
	}
	save(200, `{"alias":"Other Sam","availabilities":[]}`, second)
	if items := history(second); len(items) != 1 || !items[0].HasResponded || items[0].IsOwner {
		t.Fatal("participant history incorrect")
	}
	if r := apiRequest(server, "POST", "/v1/auth/logout", testGoogleOrigin, "", first); r.Code != 204 {
		t.Fatal("sign-out failed")
	}
	if u, err := accounts.SessionUser(ctx, sessionHash(first.Value)); err != nil || u != nil {
		t.Fatal("old session not revoked")
	}
}
