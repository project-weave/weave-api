package echo

import (
	"errors"
	"net/http"
	"strings"

	"github.com/go-playground/validator/v10"
	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/project-weave/weave-api/src/internal/types/event"
)

func (s *Server) RegisterEventRoutes() {
	s.server.POST("/v1/event", s.AddEvent)
	s.server.GET("/v1/event/:event_id", s.GetEvent, privateResponse)
	s.server.POST("/v1/event/:event_id/availability", s.UpsertUserEventAvailability)
}

func (s *Server) AddEvent(ctx echo.Context) error {
	var event event.Event
	if err := ctx.Bind(&event); err != nil {
		return s.badRequestResponse(ctx, err)
	}

	if err := s.validate.Struct(event); err != nil {
		validationErrors := err.(validator.ValidationErrors)
		return s.validationErrorResponse(ctx, validationErrors)
	}
	user, err := s.currentUser(ctx)
	if err != nil {
		return err
	}
	if user != nil {
		event.OwnerID = &user.ID
	}
	id, err := s.EventService.AddEvent(ctx.Request().Context(), &event)
	if err != nil {
		return s.serverErrorResponse(ctx, err)
	}

	return ctx.JSON(http.StatusOK, envelope{"event_id": id})
}

func (s *Server) GetEvent(ctx echo.Context) error {
	idParam := ctx.Param("event_id")

	eventID, err := event.ToEventUUID(idParam)
	if err != nil {
		return s.notFoundResponse(ctx, err)
	}

	event, responses, err := s.EventService.GetEvent(ctx.Request().Context(), eventID)
	if err != nil {
		return s.notFoundResponse(ctx, err)
	}

	user, err := s.currentUser(ctx)
	if err != nil {
		return err
	}
	for i := range responses {
		responses[i].IsAccount = responses[i].UserID != uuid.Nil
		responses[i].IsMine = user != nil && user.ID == responses[i].UserID
	}
	result := envelope{"event": event, "responses": responses}
	if user != nil {
		result["account_id"] = user.ID
	}
	// Only the frontend hosting the registered redirect can receive the flow cookie.
	if event.IsSpecificDates && s.calendar != nil {
		result["google_calendar_origin"] = s.calendar.origin()
	}
	return ctx.JSON(http.StatusOK, result)
}

func (s *Server) UpsertUserEventAvailability(ctx echo.Context) error {
	id, err := event.ToEventUUID(ctx.Param("event_id"))
	if err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, "Invalid event ID")
	}
	var input struct {
		Alias             string                `json:"alias"`
		Availabilities    []event.EventDateTime `json:"availabilities"`
		ExpectedAccountID *string               `json:"expected_account_id"`
	}
	if err := ctx.Bind(&input); err != nil {
		return s.badRequestResponse(ctx, err)
	}
	response := event.EventResponse{EventID: id, Alias: strings.TrimSpace(input.Alias), Availabilities: input.Availabilities}
	if err := s.validate.Struct(response); err != nil {
		return s.validationErrorResponse(ctx, err.(validator.ValidationErrors))
	}
	user, err := s.currentUser(ctx)
	if err != nil {
		return err
	}
	accountID := ""
	if user != nil {
		response.UserID = user.ID
		accountID = user.ID.String()
	}
	// Never take ownership from the request body. Reject a stale tab if the
	// session changed between opening the editor and pressing Save.
	if input.ExpectedAccountID != nil && *input.ExpectedAccountID != accountID {
		return echo.NewHTTPError(http.StatusUnauthorized, "Your account changed. Reopen the event.")
	}
	err = s.EventService.UpsertUserEventAvailability(ctx.Request().Context(), response)
	if errors.Is(err, event.ErrAliasConflict) {
		return echo.NewHTTPError(http.StatusConflict, "This name is already in use.")
	}
	if err != nil {
		return s.serverErrorResponse(ctx, err)
	}
	return ctx.JSON(http.StatusOK, envelope{"success": true})
}
