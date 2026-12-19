package echo

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/project-weave/weave-api/src/internal/types/event"
)

type googleBusyInterval struct {
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
}

func (s *Server) RegisterGoogleCalendar(config GoogleCalendarConfig) error {
	if config == (GoogleCalendarConfig{}) {
		return nil
	}
	calendar, err := newGoogleCalendar(config, s.EventService)
	if err != nil {
		return err
	}
	calendar.registerRoutes(s.server)
	s.googleCalendarOrigin = calendar.origin()
	return nil
}

func (g *googleCalendar) preview(ctx echo.Context) error {
	id, err := event.ToEventUUID(ctx.QueryParam("event_id"))
	if err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, "Invalid event ID")
	}
	token, err := g.authorize(ctx, id.String())
	if err != nil {
		return err
	}

	requestContext := ctx.Request().Context()
	poll, _, err := g.events.GetEvent(requestContext, id)
	if err != nil {
		return echo.NewHTTPError(http.StatusNotFound, "Event unavailable")
	}
	if !poll.IsSpecificDates {
		return echo.NewHTTPError(http.StatusBadRequest, "Calendar import requires specific dates")
	}
	slots, err := googleCalendarSlots(poll)
	if err != nil {
		return echo.NewHTTPError(http.StatusUnprocessableEntity, "Event has an invalid time zone")
	}

	available := []string{}
	if len(slots) > 0 {
		busy, err := g.freeBusy(requestContext, token, slots[0].Start, slots[len(slots)-1].End)
		if err != nil {
			return echo.NewHTTPError(http.StatusBadGateway, "Could not read Google Calendar availability. Start the import again.")
		}
		available = googleAvailableSlots(slots, busy)
	}
	return ctx.JSON(http.StatusOK, envelope{"available_slots": available})
}

func (g *googleCalendar) freeBusy(ctx context.Context, token string, start, end time.Time) ([]googleBusyInterval, error) {
	query := struct {
		TimeMin time.Time           `json:"timeMin"`
		TimeMax time.Time           `json:"timeMax"`
		Items   []map[string]string `json:"items"`
	}{
		TimeMin: start.UTC(),
		TimeMax: end.UTC(),
		Items:   []map[string]string{{"id": "primary"}},
	}
	body, err := json.Marshal(query)
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://www.googleapis.com/calendar/v3/freeBusy", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+token)
	response, err := g.client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, errors.New("Google rejected the FreeBusy request")
	}

	var result struct {
		Calendars map[string]*struct {
			Busy   []googleBusyInterval `json:"busy"`
			Errors []json.RawMessage    `json:"errors"`
		} `json:"calendars"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 2<<20)).Decode(&result); err != nil {
		return nil, err
	}
	if len(result.Calendars) != 1 {
		return nil, errors.New("Google did not return the requested primary calendar")
	}
	// Google can use the resolved calendar ID as the response key.
	for _, calendar := range result.Calendars {
		if calendar == nil || len(calendar.Errors) > 0 || calendar.Busy == nil {
			return nil, errors.New("Google could not read the primary calendar")
		}
		for _, interval := range calendar.Busy {
			if interval.Start.IsZero() || !interval.Start.Before(interval.End) {
				return nil, errors.New("Google returned an invalid busy interval")
			}
		}
		return calendar.Busy, nil
	}
	return nil, errors.New("Google did not return the requested primary calendar")
}
