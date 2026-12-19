package domain

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/project-weave/weave-api/src/internal/types/event"
)

type AccountEvent struct {
	ID              event.EventUUID   `json:"id"`
	Name            string            `json:"name"`
	Dates           []event.EventDate `json:"dates"`
	IsSpecificDates bool              `json:"is_specific_dates"`
	IsOwner         bool              `json:"is_owner"`
	HasResponded    bool              `json:"has_responded"`
}

type AccountService interface {
	SignIn(context.Context, string, User, []byte, []byte, time.Time) error
	SessionUser(context.Context, []byte) (*User, error)
	SignOut(context.Context, []byte) error
	AccountEvents(context.Context, uuid.UUID) ([]AccountEvent, error)
}
