package echo

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/labstack/echo/v4"
	"golang.org/x/oauth2"
)

type GoogleOAuthConfig struct {
	ClientID     string
	ClientSecret string
	RedirectURI  string
	CookieKey    string
}

// Login and Calendar share the client plumbing, with separate scopes, redirect
// URIs, cookie names and paths. A grant for one cannot complete the other.
type googleOAuth struct {
	config      oauth2.Config
	redirectURI *url.URL
	cipher      cipher.AEAD
	cookieName  string
	cookiePath  string
	client      *http.Client
}

type googleFlow struct {
	EventID      string `json:"event_id,omitempty"`
	ReturnTo     string `json:"return_to,omitempty"`
	Nonce        string `json:"nonce,omitempty"`
	State        string `json:"state,omitempty"`
	CodeVerifier string `json:"code_verifier"`
	Code         string `json:"code,omitempty"`
	ExpiresAt    int64  `json:"expires_at"`
}

func newGoogleOAuth(config GoogleOAuthConfig, cookieName, path string, scopes ...string) (*googleOAuth, error) {
	if config.ClientID == "" || config.ClientSecret == "" {
		return nil, errors.New("missing Google client ID or secret")
	}
	redirect, err := url.Parse(config.RedirectURI)
	if err != nil || redirect.Hostname() == "" || redirect.User != nil ||
		redirect.EscapedPath() != path+"/callback" || redirect.ForceQuery || redirect.RawQuery != "" || redirect.Fragment != "" {
		return nil, errors.New("redirect URI must point to the public Weave " + path + "/callback route")
	}
	local := redirect.Hostname() == "localhost" || redirect.Hostname() == "127.0.0.1" || redirect.Hostname() == "::1"
	if redirect.Scheme != "https" && (redirect.Scheme != "http" || !local) {
		return nil, errors.New("redirects require HTTPS outside localhost")
	}
	key, err := base64.StdEncoding.DecodeString(config.CookieKey)
	if err != nil || len(key) != 32 {
		return nil, errors.New("cookie key must be a base64-encoded 32-byte key")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	seal, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &googleOAuth{
		config: oauth2.Config{ClientID: config.ClientID, ClientSecret: config.ClientSecret, RedirectURL: redirect.String(), Scopes: scopes,
			Endpoint: oauth2.Endpoint{AuthURL: "https://accounts.google.com/o/oauth2/v2/auth", TokenURL: "https://oauth2.googleapis.com/token", AuthStyle: oauth2.AuthStyleInParams}},
		redirectURI: redirect, cipher: seal, cookieName: cookieName, cookiePath: path,
		client: &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }},
	}, nil
}

func (g *googleOAuth) origin() string { return g.redirectURI.Scheme + "://" + g.redirectURI.Host }

func privateResponse(next echo.HandlerFunc) echo.HandlerFunc {
	return func(ctx echo.Context) error {
		ctx.Response().Header().Set("Cache-Control", "private, no-store")
		ctx.Response().Header().Add("Vary", "Cookie")
		return next(ctx)
	}
}

func googleHeaders(fallback string) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(ctx echo.Context) error {
			ctx.Response().Header().Set("Cache-Control", "no-store")
			ctx.Response().Header().Set("Referrer-Policy", "no-referrer")
			err := next(ctx)
			// Keep authorization codes out of browser history, even without a valid cookie.
			req := ctx.Request()
			if err != nil && req.Method == http.MethodGet && strings.Contains(req.Header.Get("Accept"), "text/html") {
				return ctx.Redirect(http.StatusSeeOther, fallback)
			}
			return err
		}
	}
}

func (g *googleOAuth) redirect(ctx echo.Context, flow googleFlow) error {
	flow.State = googleRandomString()
	flow.CodeVerifier = oauth2.GenerateVerifier()
	flow.ExpiresAt = time.Now().Add(10 * time.Minute).Unix()
	if err := g.setFlow(ctx, flow); err != nil {
		return err
	}
	opts := []oauth2.AuthCodeOption{oauth2.AccessTypeOnline, oauth2.S256ChallengeOption(flow.CodeVerifier)}
	if flow.Nonce != "" {
		opts = append(opts, oauth2.SetAuthURLParam("nonce", flow.Nonce))
	}
	return ctx.Redirect(http.StatusSeeOther, g.config.AuthCodeURL(flow.State, opts...))
}

func (g *googleOAuth) callbackFlow(ctx echo.Context) (googleFlow, bool) {
	flow, ok := g.openFlow(ctx)
	return flow, ok && flow.State != "" && subtle.ConstantTimeCompare([]byte(flow.State), []byte(ctx.QueryParam("state"))) == 1
}

func (g *googleOAuth) exchangeCode(ctx context.Context, flow googleFlow) (*oauth2.Token, error) {
	ctx = context.WithValue(ctx, oauth2.HTTPClient, g.client)
	return g.config.Exchange(ctx, flow.Code, oauth2.VerifierOption(flow.CodeVerifier))
}

func googleRandomString() string {
	bytes := make([]byte, 32)
	rand.Read(bytes)
	return base64.RawURLEncoding.EncodeToString(bytes)
}

func (g *googleOAuth) flowCookie(value string, maxAge int) *http.Cookie {
	return &http.Cookie{
		Name: g.cookieName, Value: value, Path: g.cookiePath, MaxAge: maxAge,
		Secure: g.redirectURI.Scheme == "https", HttpOnly: true, SameSite: http.SameSiteLaxMode,
	}
}

func (g *googleOAuth) setFlow(ctx echo.Context, flow googleFlow) error {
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
		return errors.New("authorization is too large for the flow cookie")
	}
	ctx.SetCookie(cookie)
	return nil
}

func (g *googleOAuth) openFlow(ctx echo.Context) (googleFlow, bool) {
	var flow googleFlow
	cookie, err := ctx.Cookie(g.cookieName)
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

func (g *googleOAuth) clearFlow(ctx echo.Context) {
	ctx.SetCookie(g.flowCookie("", -1))
}
