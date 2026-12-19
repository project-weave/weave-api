package echo

import (
	"net/http"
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

type googleCalendar struct {
	*googleOAuth
	events event.EventService
}

func newGoogleCalendar(config GoogleOAuthConfig, events event.EventService) (*googleCalendar, error) {
	oauth, err := newGoogleOAuth(config, googleCookieName, googleCookiePath, googleFreeBusyScope)
	if err != nil {
		return nil, err
	}
	return &googleCalendar{googleOAuth: oauth, events: events}, nil
}

func (calendar *googleCalendar) registerRoutes(server *echo.Echo) {
	routes := server.Group(googleCalendarPath, googleHeaders("/calendar/expired"))
	routes.GET("/start", calendar.start)
	routes.GET("/callback", calendar.callback)
	routes.POST("/preview", calendar.preview)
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

	return g.redirect(ctx, googleFlow{EventID: id.String()})
}

func (g *googleCalendar) callback(ctx echo.Context) error {
	flow, ok := g.callbackFlow(ctx)
	if !ok {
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
	scope, _ := token.Extra("scope").(string)
	for _, granted := range strings.Fields(scope) {
		if granted == googleFreeBusyScope && token.AccessToken != "" {
			return token.AccessToken, nil
		}
	}
	return "", echo.NewHTTPError(http.StatusBadGateway, "Google did not grant Calendar availability access")
}
