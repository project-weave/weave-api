package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	domain "github.com/project-weave/weave-api/src/internal/types"
)

type AccountService struct{ db *DB }

func NewAccountService(db *DB) *AccountService {
	return &AccountService{db: db}
}

// Google subject is stable across email changes. Never attach an account by
// matching a guest alias or an email address.
func (a *AccountService) SignIn(ctx context.Context, subject string, profile domain.User, hash, previous []byte, expires time.Time) error {
	return pgx.BeginFunc(ctx, a.db.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "DELETE FROM sessions WHERE expires_at <= now() OR token_hash = $1", previous); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `
   WITH account AS (
    INSERT INTO users (google_subject, first_name, last_name, email) VALUES ($1, $2, $3, $4)
    ON CONFLICT (google_subject) DO UPDATE SET
      first_name = EXCLUDED.first_name, last_name = EXCLUDED.last_name, email = EXCLUDED.email
    RETURNING id
   )
   INSERT INTO sessions (token_hash, user_id, expires_at) SELECT $5, id, $6 FROM account`,
			subject, profile.FirstName, profile.LastName, profile.Email, hash, expires)
		return err
	})
}

func (a *AccountService) SessionUser(ctx context.Context, hash []byte) (*domain.User, error) {
	var user domain.User
	err := a.db.pool.QueryRow(ctx, `SELECT u.id, u.first_name, u.last_name, u.email
    FROM sessions s JOIN users u ON u.id = s.user_id
    WHERE s.token_hash = $1 AND s.expires_at > now()`, hash).Scan(&user.ID, &user.FirstName, &user.LastName, &user.Email)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &user, nil
}

func (a *AccountService) SignOut(ctx context.Context, hash []byte) error {
	_, err := a.db.pool.Exec(ctx, "DELETE FROM sessions WHERE token_hash = $1", hash)
	return err
}

func (a *AccountService) AccountEvents(ctx context.Context, userID uuid.UUID) ([]domain.AccountEvent, error) {
	rows, err := a.db.pool.Query(ctx, `
    SELECT e.id, e.name, e.dates, e.is_specific_dates, e.owner_id IS NOT DISTINCT FROM $1, r.event_id IS NOT NULL
    FROM events e LEFT JOIN (SELECT DISTINCT event_id FROM event_responses WHERE user_id = $1) r
    ON e.id = r.event_id
    WHERE e.owner_id = $1 OR r.event_id IS NOT NULL
    ORDER BY e.created_at DESC, e.id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	events := []domain.AccountEvent{}
	for rows.Next() {
		var item domain.AccountEvent
		if err := rows.Scan(&item.ID, &item.Name, &item.Dates, &item.IsSpecificDates, &item.IsOwner, &item.HasResponded); err != nil {
			return nil, err
		}
		events = append(events, item)
	}
	return events, rows.Err()
}
