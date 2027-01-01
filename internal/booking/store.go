package booking

import (
	"context"
	"crypto/rand"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrNotFound      = errors.New("not found")
	ErrSeatTaken     = errors.New("seat is already held or booked")
	ErrHoldLimit     = errors.New("too many active holds")
	ErrHoldExpired   = errors.New("hold has expired")
	ErrHoldCancelled = errors.New("hold was cancelled")
	ErrHoldConfirmed = errors.New("hold is already confirmed")
	ErrTicketUsed    = errors.New("ticket was already used")
)

const (
	MaxHoldsPerClient = 4

	uniqueViolation = "23505"
)

type Event struct {
	ID             int64     `json:"id"`
	Name           string    `json:"name"`
	StartsAt       time.Time `json:"starts_at"`
	AvailableSeats int       `json:"available_seats"`
}

type NewEvent struct {
	Name        string
	StartsAt    time.Time
	Rows        int
	SeatsPerRow int
}

type Seat struct {
	ID     int64  `json:"id"`
	Row    string `json:"row"`
	Number int    `json:"number"`
	Status string `json:"status"`
}

type Hold struct {
	ID        string    `json:"id"`
	SeatID    int64     `json:"seat_id"`
	ExpiresAt time.Time `json:"expires_at"`
}

type Ticket struct {
	Code        string     `json:"code"`
	IssuedAt    time.Time  `json:"issued_at"`
	CheckedInAt *time.Time `json:"checked_in_at"`
}

type Store struct {
	pool    *pgxpool.Pool
	holdTTL time.Duration
}

func NewStore(pool *pgxpool.Pool, holdTTL time.Duration) *Store {
	return &Store{pool: pool, holdTTL: holdTTL}
}

func (s *Store) CreateEvent(ctx context.Context, in NewEvent) (Event, error) {
	event := Event{Name: in.Name, StartsAt: in.StartsAt, AvailableSeats: in.Rows * in.SeatsPerRow}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx,
			`INSERT INTO events (name, starts_at) VALUES ($1, $2) RETURNING id`,
			in.Name, in.StartsAt,
		).Scan(&event.ID)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `
			INSERT INTO seats (event_id, row_label, number)
			SELECT $1, chr(64 + r), n
			FROM generate_series(1, $2::int) r, generate_series(1, $3::int) n
			ORDER BY r, n`,
			event.ID, in.Rows, in.SeatsPerRow)
		return err
	})
	return event, err
}

func (s *Store) UpcomingEvents(ctx context.Context) ([]Event, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT e.id, e.name, e.starts_at, count(*) FILTER (WHERE h.id IS NULL)
		FROM events e
		JOIN seats s ON s.event_id = e.id
		LEFT JOIN holds h ON h.seat_id = s.id
		     AND (h.status = 'confirmed' OR (h.status = 'active' AND h.expires_at > now()))
		WHERE e.starts_at > now()
		GROUP BY e.id
		ORDER BY e.starts_at, e.id
		LIMIT 100`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Event])
}

func (s *Store) Seats(ctx context.Context, eventID int64) ([]Seat, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT s.id, s.row_label, s.number,
		       CASE h.status WHEN 'confirmed' THEN 'booked' WHEN 'active' THEN 'held' ELSE 'available' END
		FROM seats s
		LEFT JOIN holds h ON h.seat_id = s.id
		     AND (h.status = 'confirmed' OR (h.status = 'active' AND h.expires_at > now()))
		WHERE s.event_id = $1
		ORDER BY s.row_label, s.number`, eventID)
	if err != nil {
		return nil, err
	}
	seats, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Seat])
	if err == nil && len(seats) == 0 {
		return nil, ErrNotFound
	}
	return seats, err
}

func (s *Store) HoldSeat(ctx context.Context, client string, eventID, seatID int64) (Hold, error) {
	hold := Hold{SeatID: seatID}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// Serialize holds per client so concurrent requests cannot all pass the count below.
		_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, client)
		if err != nil {
			return err
		}
		var active int
		err = tx.QueryRow(ctx, `
			SELECT count(*) FROM holds
			WHERE client = $1 AND status = 'active' AND expires_at > now()`, client,
		).Scan(&active)
		if err != nil {
			return err
		}
		if active >= MaxHoldsPerClient {
			return ErrHoldLimit
		}

		// An expired hold still occupies the unique index until its status changes.
		_, err = tx.Exec(ctx, `
			UPDATE holds SET status = 'expired'
			WHERE seat_id = $1 AND status = 'active' AND expires_at <= now()`, seatID)
		if err != nil {
			return err
		}
		return tx.QueryRow(ctx, `
			INSERT INTO holds (seat_id, expires_at, client)
			SELECT id, now() + make_interval(secs => $3), $4
			FROM seats WHERE id = $1 AND event_id = $2
			RETURNING id::text, expires_at`,
			seatID, eventID, s.holdTTL.Seconds(), client,
		).Scan(&hold.ID, &hold.ExpiresAt)
	})

	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == uniqueViolation {
		return Hold{}, ErrSeatTaken
	}
	return hold, notFound(err)
}

func (s *Store) Confirm(ctx context.Context, holdID string) (Ticket, error) {
	var ticket Ticket
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		status, err := lockHold(ctx, tx, holdID)
		if err != nil {
			return err
		}
		switch status {
		case "confirmed":
			return tx.QueryRow(ctx,
				`SELECT code, issued_at, checked_in_at FROM tickets WHERE hold_id = $1`, holdID,
			).Scan(&ticket.Code, &ticket.IssuedAt, &ticket.CheckedInAt)
		case "cancelled":
			return ErrHoldCancelled
		case "expired":
			return ErrHoldExpired
		}

		if _, err := tx.Exec(ctx, `UPDATE holds SET status = 'confirmed' WHERE id = $1`, holdID); err != nil {
			return err
		}
		return tx.QueryRow(ctx,
			`INSERT INTO tickets (code, hold_id) VALUES ($1, $2) RETURNING code, issued_at`,
			rand.Text()[:12], holdID,
		).Scan(&ticket.Code, &ticket.IssuedAt)
	})
	return ticket, err
}

func (s *Store) Cancel(ctx context.Context, holdID string) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		status, err := lockHold(ctx, tx, holdID)
		if err != nil {
			return err
		}
		switch status {
		case "confirmed":
			return ErrHoldConfirmed
		case "active":
			_, err = tx.Exec(ctx, `UPDATE holds SET status = 'cancelled' WHERE id = $1`, holdID)
		}
		return err
	})
}

func (s *Store) CheckIn(ctx context.Context, code string) (Ticket, error) {
	var ticket Ticket
	err := s.pool.QueryRow(ctx, `
		UPDATE tickets SET checked_in_at = now()
		WHERE code = $1 AND checked_in_at IS NULL
		RETURNING code, issued_at, checked_in_at`, code,
	).Scan(&ticket.Code, &ticket.IssuedAt, &ticket.CheckedInAt)
	if !errors.Is(err, pgx.ErrNoRows) {
		return ticket, err
	}

	var exists bool
	err = s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tickets WHERE code = $1)`, code).Scan(&exists)
	if err != nil {
		return Ticket{}, err
	}
	if exists {
		return Ticket{}, ErrTicketUsed
	}
	return Ticket{}, ErrNotFound
}

func (s *Store) ExpireHolds(ctx context.Context) (int64, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE holds SET status = 'expired'
		WHERE status = 'active' AND expires_at <= now()`)
	return tag.RowsAffected(), err
}

func (s *Store) Ping(ctx context.Context) error {
	return s.pool.Ping(ctx)
}

func lockHold(ctx context.Context, tx pgx.Tx, holdID string) (string, error) {
	var status string
	var expiresAt time.Time
	err := tx.QueryRow(ctx,
		`SELECT status, expires_at FROM holds WHERE id = $1 FOR UPDATE`, holdID,
	).Scan(&status, &expiresAt)
	if err != nil {
		return "", notFound(err)
	}

	// now() is fixed at transaction start and would ignore time spent waiting for the lock.
	var expired bool
	if err := tx.QueryRow(ctx, `SELECT clock_timestamp() >= $1`, expiresAt).Scan(&expired); err != nil {
		return "", err
	}
	if status == "active" && expired {
		return "expired", nil
	}
	return status, nil
}

func notFound(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}
