package event

import (
	"errors"

	"github.com/google/uuid"
)

var ErrAliasConflict = errors.New("participant name is already in use")

type EventResponse struct {
	EventID        EventUUID       `json:"-" param:"event_id"`
	UserID         uuid.UUID       `json:"-"`
	IsAccount      bool            `json:"is_account,omitempty"`
	IsMine         bool            `json:"is_mine,omitempty"`
	Alias          string          `json:"alias" validate:"required"`
	Availabilities []EventDateTime `json:"availabilities" validate:"required"`
}
