package echo

import (
	"context"
	"crypto/sha256"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/labstack/echo/v4"
	domain "github.com/project-weave/weave-api/src/internal/types"
	"github.com/project-weave/weave-api/src/internal/types/event"
)

const (
	loginPath         = "/v1/auth/google"
	sessionCookieName = "weave_session"
	sessionLifetime   = 30 * 24 * time.Hour
)

type googleLogin struct {
	*googleOAuth
	accounts domain.AccountService
	verifier *oidc.IDTokenVerifier
}

func (s *Server) RegisterGoogleLogin(config GoogleOAuthConfig, accounts domain.AccountService) error {
	if config == (GoogleOAuthConfig{}) {
		return nil
	}
	if accounts == nil {
		return errors.New("missing account service for Google login")
	}
	oauth, err := newGoogleOAuth(config, "weave_google_login", "/api"+loginPath, oidc.ScopeOpenID, "email", "profile")
	if err != nil {
		return err
	}
	if s.calendar != nil && oauth.origin() != s.calendar.origin() {
		return errors.New("login and Calendar callbacks must use the same Weave origin")
	}
	keys := oidc.NewRemoteKeySet(oidc.ClientContext(context.Background(), oauth.client), "https://www.googleapis.com/oauth2/v3/certs")
	s.login = &googleLogin{googleOAuth: oauth, accounts: accounts, verifier: oidc.NewVerifier("https://accounts.google.com", keys, &oidc.Config{ClientID: config.ClientID})}
	routes := s.server.Group(loginPath, googleHeaders("/?login=failed"))
	routes.GET("/start", s.login.start)
	routes.GET("/callback", s.login.callback)
	s.server.POST("/v1/auth/logout", s.login.logout, privateResponse)
	s.server.GET("/v1/account/events", s.accountEvents, privateResponse)
	return nil
}

// Construct a local return path rather than accepting a redirect URL.
func loginReturnPath(path string) string {
	if path == "/account" {
		return path
	}
	if strings.HasPrefix(path, "/") {
		if id, err := event.ToEventUUID(strings.TrimPrefix(path, "/")); err == nil {
			return "/" + id.String()
		}
	}
	return "/"
}

func (g *googleLogin) start(ctx echo.Context) error {
	return g.redirect(ctx, googleFlow{ReturnTo: loginReturnPath(ctx.QueryParam("return_to")), Nonce: googleRandomString()})
}

func (g *googleLogin) callback(ctx echo.Context) error {
	flow, ok := g.callbackFlow(ctx)
	if !ok || flow.Nonce == "" {
		return ctx.Redirect(http.StatusSeeOther, "/?login=failed")
	}
	g.clearFlow(ctx)
	target := flow.ReturnTo + "?login="
	if ctx.QueryParam("error") == "access_denied" {
		return ctx.Redirect(http.StatusSeeOther, target+"cancelled")
	}
	flow.Code = ctx.QueryParam("code")
	if ctx.QueryParam("error") != "" || flow.Code == "" || !g.signIn(ctx, flow) {
		return ctx.Redirect(http.StatusSeeOther, target+"failed")
	}
	return ctx.Redirect(http.StatusSeeOther, target+"success")
}

func (g *googleLogin) signIn(ctx echo.Context, flow googleFlow) bool {
	reqCtx := ctx.Request().Context()
	token, err := g.exchangeCode(reqCtx, flow)
	if err != nil {
		return false
	}
	raw, _ := token.Extra("id_token").(string)
	id, err := g.verifier.Verify(reqCtx, raw)
	if err != nil || id.Nonce != flow.Nonce || id.Subject == "" || len(id.Subject) > 255 {
		return false
	}
	var profile struct {
		FirstName       string `json:"given_name"`
		LastName        string `json:"family_name"`
		Email           string `json:"email"`
		Verified        bool   `json:"email_verified"`
		AuthorizedParty string `json:"azp"`
	}
	if err := id.Claims(&profile); err != nil || !profile.Verified || profile.Email == "" ||
		(profile.AuthorizedParty != "" && profile.AuthorizedParty != g.config.ClientID) {
		return false
	}
	user := domain.User{FirstName: profile.FirstName, LastName: profile.LastName, Email: profile.Email}
	session := googleRandomString()
	if err := g.accounts.SignIn(reqCtx, id.Subject, user, sessionHash(session), sessionCookieHash(ctx), time.Now().Add(sessionLifetime)); err != nil {
		ctx.Logger().Error("Could not save account session")
		return false
	}
	ctx.SetCookie(g.sessionCookie(session, int(sessionLifetime.Seconds())))
	return true
}

func sessionHash(value string) []byte {
	sum := sha256.Sum256([]byte(value))
	return sum[:]
}

func sessionCookieHash(ctx echo.Context) []byte {
	cookie, err := ctx.Cookie(sessionCookieName)
	if err != nil || cookie.Value == "" {
		return nil
	}
	return sessionHash(cookie.Value)
}

func (g *googleLogin) sessionCookie(value string, maxAge int) *http.Cookie {
	return &http.Cookie{Name: sessionCookieName, Value: value, MaxAge: maxAge, Path: "/api/v1", HttpOnly: true, Secure: g.redirectURI.Scheme == "https", SameSite: http.SameSiteLaxMode}
}

func (g *googleLogin) logout(ctx echo.Context) error {
	if ctx.Request().Header.Get("Origin") != g.origin() {
		return echo.NewHTTPError(http.StatusForbidden, "Sign out from Weave")
	}
	if hash := sessionCookieHash(ctx); hash != nil {
		if err := g.accounts.SignOut(ctx.Request().Context(), hash); err != nil {
			return echo.NewHTTPError(http.StatusServiceUnavailable, "Could not sign out")
		}
	}
	ctx.SetCookie(g.sessionCookie("", -1))
	return ctx.NoContent(http.StatusNoContent)
}

func (s *Server) currentUser(ctx echo.Context) (*domain.User, error) {
	hash := sessionCookieHash(ctx)
	if s.login == nil || hash == nil {
		return nil, nil
	}
	if ctx.Request().Method != http.MethodGet && ctx.Request().Header.Get("Origin") != s.login.origin() {
		return nil, echo.NewHTTPError(http.StatusForbidden, "Submit changes from Weave")
	}
	user, err := s.login.accounts.SessionUser(ctx.Request().Context(), hash)
	if err != nil {
		return nil, echo.NewHTTPError(http.StatusServiceUnavailable, "Could not check your session")
	}
	if user == nil {
		ctx.SetCookie(s.login.sessionCookie("", -1))
	}
	return user, nil
}

func (s *Server) session(ctx echo.Context) error {
	user, err := s.currentUser(ctx)
	if err != nil {
		return err
	}
	response := envelope{"user": user}
	if s.login != nil {
		response["google_login_origin"] = s.login.origin()
	}
	return ctx.JSON(http.StatusOK, response)
}

func (s *Server) accountEvents(ctx echo.Context) error {
	user, err := s.currentUser(ctx)
	if err != nil {
		return err
	}
	if user == nil {
		return echo.NewHTTPError(http.StatusUnauthorized, "Sign in to see your Weaves")
	}
	events, err := s.login.accounts.AccountEvents(ctx.Request().Context(), user.ID)
	if err != nil {
		return s.serverErrorResponse(ctx, err)
	}
	return ctx.JSON(http.StatusOK, envelope{"events": events})
}
