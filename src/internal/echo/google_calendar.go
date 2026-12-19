package echo

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/project-weave/weave-api/src/internal/types/event"
)

const (
	googleCalendarPath  = "/v1/integrations/google-calendar"
	googleCookiePath    = "/api" + googleCalendarPath
	googleCookieName    = "weave_google_calendar"
	googleFreeBusyScope = "https://www.googleapis.com/auth/calendar.freebusy"
)

type GoogleCalendarConfig struct {
	ClientID     string
	ClientSecret string
	RedirectURI  string
	CookieKey    string
}

type googleCalendar struct {
	clientID     string
	clientSecret string
	redirectURI  *url.URL
	cipher       cipher.AEAD
	client       *http.Client
	events       event.EventService
}

type googleCalendarFlow struct {
	EventID      string `json:"event_id"`
	State        string `json:"state,omitempty"`
	CodeVerifier string `json:"code_verifier"`
	Code         string `json:"code,omitempty"`
	ExpiresAt    int64  `json:"expires_at"`
}

func newGoogleCalendar(config GoogleCalendarConfig, events event.EventService) (*googleCalendar, error) {
	if config.ClientID == "" || config.ClientSecret == "" {
		return nil, errors.New("GOOGLE_CALENDAR_CLIENT_ID and GOOGLE_CALENDAR_CLIENT_SECRET are required")
	}

	redirect, err := url.Parse(config.RedirectURI)
	if err != nil || redirect.Hostname() == "" || redirect.User != nil ||
		redirect.EscapedPath() != googleCookiePath+"/callback" || redirect.ForceQuery ||
		redirect.RawQuery != "" || redirect.Fragment != "" {
		return nil, errors.New("GOOGLE_CALENDAR_REDIRECT_URI must be the public Weave Calendar callback URL")
	}
	local := redirect.Hostname() == "localhost" || redirect.Hostname() == "127.0.0.1" || redirect.Hostname() == "::1"
	if redirect.Scheme != "https" && (redirect.Scheme != "http" || !local) {
		return nil, errors.New("GOOGLE_CALENDAR_REDIRECT_URI requires HTTPS outside localhost")
	}

	key, err := base64.StdEncoding.DecodeString(config.CookieKey)
	if err != nil || len(key) != 32 {
		return nil, errors.New("GOOGLE_CALENDAR_COOKIE_KEY must be a base64-encoded 32-byte key")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	seal, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}

	return &googleCalendar{
		clientID:     config.ClientID,
		clientSecret: config.ClientSecret,
		redirectURI:  redirect,
		cipher:       seal,
		client: &http.Client{
			Timeout: 10 * time.Second,
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		events: events,
	}, nil
}

func (calendar *googleCalendar) registerRoutes(server *echo.Echo) {
	routes := server.Group(googleCalendarPath, googleCalendarHeaders)
	routes.GET("/start", calendar.start)
	routes.GET("/callback", calendar.callback)
	routes.POST("/preview", calendar.preview)
}

func googleCalendarHeaders(next echo.HandlerFunc) echo.HandlerFunc {
	return func(ctx echo.Context) error {
		ctx.Response().Header().Set("Cache-Control", "no-store")
		ctx.Response().Header().Set("Referrer-Policy", "no-referrer")
		err := next(ctx)
		// A failed navigation (including a missing or expired cookie) must
		// not strand a participant on the callback URL with a code in it.
		// Only the initiating tab knows which draft to restore.
		request := ctx.Request()
		if err != nil && request.Method == http.MethodGet && strings.Contains(request.Header.Get("Accept"), "text/html") {
			return ctx.Redirect(http.StatusSeeOther, "/calendar/expired")
		}
		return err
	}
}

func (g *googleCalendar) start(ctx echo.Context) error {
	id, err := event.ToEventUUID(ctx.QueryParam("event_id"))
	if err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, "Invalid event ID")
	}
	poll, _, err := g.events.GetEvent(ctx.Request().Context(), id)
	if err != nil {
		return echo.NewHTTPError(http.StatusNotFound, "Event unavailable")
	}
	if !poll.IsSpecificDates {
		return echo.NewHTTPError(http.StatusBadRequest, "Calendar import requires specific dates")
	}

	state, err := googleRandomString()
	if err != nil {
		return err
	}
	verifier, err := googleRandomString()
	if err != nil {
		return err
	}
	if err := g.setFlow(ctx, googleCalendarFlow{
		EventID: id.String(), State: state, CodeVerifier: verifier,
		ExpiresAt: time.Now().Add(10 * time.Minute).Unix(),
	}); err != nil {
		return err
	}

	challenge := sha256.Sum256([]byte(verifier))
	params := url.Values{
		"access_type":           {"online"},
		"client_id":             {g.clientID},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(challenge[:])},
		"code_challenge_method": {"S256"},
		"redirect_uri":          {g.redirectURI.String()},
		"response_type":         {"code"},
		"scope":                 {googleFreeBusyScope},
		"state":                 {state},
	}
	return ctx.Redirect(http.StatusSeeOther, "https://accounts.google.com/o/oauth2/v2/auth?"+params.Encode())
}

func (g *googleCalendar) callback(ctx echo.Context) error {
	flow, ok := g.openFlow(ctx)
	if !ok || flow.State == "" ||
		subtle.ConstantTimeCompare([]byte(flow.State), []byte(ctx.QueryParam("state"))) != 1 {
		return echo.NewHTTPError(http.StatusBadRequest, "Google Calendar authorization expired or was invalid. Start the import again.")
	}

	pollURL := "/" + flow.EventID + "?calendarImport="
	switch ctx.QueryParam("error") {
	case "access_denied":
		g.clearFlow(ctx)
		return ctx.Redirect(http.StatusSeeOther, pollURL+"cancelled")
	case "":
		flow.Code = ctx.QueryParam("code")
		if flow.Code != "" {
			flow.State = ""
			flow.ExpiresAt = time.Now().Add(2 * time.Minute).Unix()
			if err := g.setFlow(ctx, flow); err == nil {
				return ctx.Redirect(http.StatusSeeOther, pollURL+"ready")
			}
		}
	}
	g.clearFlow(ctx)
	return ctx.Redirect(http.StatusSeeOther, pollURL+"failed")
}

func (g *googleCalendar) origin() string {
	return g.redirectURI.Scheme + "://" + g.redirectURI.Host
}

// authorize consumes the browser's flow and keeps the Google token on the server.
func (g *googleCalendar) authorize(ctx echo.Context, eventID string) (string, error) {
	if ctx.Request().Header.Get("Origin") != g.origin() {
		return "", echo.NewHTTPError(http.StatusForbidden, "Google Calendar authorization must be completed from Weave")
	}

	flow, ok := g.openFlow(ctx)
	if !ok || flow.Code == "" || flow.EventID != eventID {
		return "", echo.NewHTTPError(http.StatusUnauthorized, "Google Calendar authorization expired. Start the import again.")
	}
	g.clearFlow(ctx)

	token, err := g.exchangeCode(ctx.Request().Context(), flow)
	if err != nil {
		return "", echo.NewHTTPError(http.StatusBadGateway, "Google Calendar authorization failed. Start the import again.")
	}
	return token, nil
}

func googleRandomString() (string, error) {
	bytes := make([]byte, 32)
	_, err := rand.Read(bytes)
	return base64.RawURLEncoding.EncodeToString(bytes), err
}

func (g *googleCalendar) flowCookie(value string, maxAge int) *http.Cookie {
	return &http.Cookie{
		Name: googleCookieName, Value: value, Path: googleCookiePath, MaxAge: maxAge,
		Secure: g.redirectURI.Scheme == "https", HttpOnly: true, SameSite: http.SameSiteLaxMode,
	}
}

func (g *googleCalendar) setFlow(ctx echo.Context, flow googleCalendarFlow) error {
	data, err := json.Marshal(flow)
	if err != nil {
		return err
	}
	nonce := make([]byte, g.cipher.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return err
	}
	value := base64.RawURLEncoding.EncodeToString(g.cipher.Seal(nonce, nonce, data, []byte(g.redirectURI.String())))
	cookie := g.flowCookie(value, int(flow.ExpiresAt-time.Now().Unix()))
	if len(cookie.String()) > 4096 {
		return errors.New("Google Calendar authorization is too large for the flow cookie")
	}
	ctx.SetCookie(cookie)
	return nil
}

func (g *googleCalendar) openFlow(ctx echo.Context) (googleCalendarFlow, bool) {
	var flow googleCalendarFlow
	cookie, err := ctx.Cookie(googleCookieName)
	if err != nil {
		return flow, false
	}
	data, err := base64.RawURLEncoding.DecodeString(cookie.Value)
	nonceSize := g.cipher.NonceSize()
	if err != nil || len(data) < nonceSize {
		return flow, false
	}
	plain, err := g.cipher.Open(nil, data[:nonceSize], data[nonceSize:], []byte(g.redirectURI.String()))
	if err != nil || json.Unmarshal(plain, &flow) != nil {
		return flow, false
	}
	return flow, time.Now().Unix() < flow.ExpiresAt
}

func (g *googleCalendar) clearFlow(ctx echo.Context) {
	ctx.SetCookie(g.flowCookie("", -1))
}

func (g *googleCalendar) exchangeCode(ctx context.Context, flow googleCalendarFlow) (string, error) {
	form := url.Values{
		"client_id":     {g.clientID},
		"client_secret": {g.clientSecret},
		"code":          {flow.Code},
		"code_verifier": {flow.CodeVerifier},
		"grant_type":    {"authorization_code"},
		"redirect_uri":  {g.redirectURI.String()},
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://oauth2.googleapis.com/token", strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := g.client.Do(request)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", errors.New("Google rejected the authorization code")
	}

	var token struct {
		AccessToken string `json:"access_token"`
		Scope       string `json:"scope"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 64<<10)).Decode(&token); err != nil {
		return "", err
	}
	for _, scope := range strings.Fields(token.Scope) {
		if scope == googleFreeBusyScope && token.AccessToken != "" {
			return token.AccessToken, nil
		}
	}
	return "", errors.New("Google did not grant Calendar availability access")
}
