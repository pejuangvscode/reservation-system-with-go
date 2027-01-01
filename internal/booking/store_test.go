package booking_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/pejuangvscode/reservation-system-with-go/internal/booking"
	"github.com/pejuangvscode/reservation-system-with-go/internal/testdb"
)

func newSeat(t *testing.T, store *booking.Store) (eventID, seatID int64) {
	t.Helper()
	event, err := store.CreateEvent(t.Context(), booking.NewEvent{
		Name: t.Name(), StartsAt: time.Now().Add(24 * time.Hour), Rows: 1, SeatsPerRow: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	seats, err := store.Seats(t.Context(), event.ID)
	if err != nil {
		t.Fatal(err)
	}
	return event.ID, seats[0].ID
}

func mustHold(t *testing.T, store *booking.Store, eventID, seatID int64) booking.Hold {
	t.Helper()
	hold, err := store.HoldSeat(t.Context(), eventID, seatID)
	if err != nil {
		t.Fatal(err)
	}
	return hold
}

func wantErr(t *testing.T, got, want error) {
	t.Helper()
	if !errors.Is(got, want) {
		t.Fatalf("got error %v, want %v", got, want)
	}
}

func race[T any](n int, fn func(context.Context) (T, error)) ([]T, []error) {
	results, errs := make([]T, n), make([]error, n)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			<-start
			results[i], errs[i] = fn(context.Background())
		})
	}
	close(start)
	wg.Wait()
	return results, errs
}

func countWinners(t *testing.T, errs []error, loser error) int {
	t.Helper()
	winners := 0
	for _, err := range errs {
		if err == nil {
			winners++
		} else {
			wantErr(t, err, loser)
		}
	}
	return winners
}

func TestConcurrentHoldsHaveOneWinner(t *testing.T) {
	store := booking.NewStore(testdb.Open(t), time.Minute)
	eventID, seatID := newSeat(t, store)

	_, errs := race(200, func(ctx context.Context) (booking.Hold, error) {
		return store.HoldSeat(ctx, eventID, seatID)
	})
	if got := countWinners(t, errs, booking.ErrSeatTaken); got != 1 {
		t.Fatalf("got %d successful holds, want 1", got)
	}
}

func TestConcurrentHoldsOnExpiredSeatHaveOneWinner(t *testing.T) {
	pool := testdb.Open(t)
	store := booking.NewStore(pool, time.Minute)
	eventID, seatID := newSeat(t, store)
	mustHold(t, booking.NewStore(pool, -time.Second), eventID, seatID)

	_, errs := race(200, func(ctx context.Context) (booking.Hold, error) {
		return store.HoldSeat(ctx, eventID, seatID)
	})
	if got := countWinners(t, errs, booking.ErrSeatTaken); got != 1 {
		t.Fatalf("got %d successful holds, want 1", got)
	}
}

func TestConcurrentConfirmsReturnOneTicket(t *testing.T) {
	store := booking.NewStore(testdb.Open(t), time.Minute)
	eventID, seatID := newSeat(t, store)
	hold := mustHold(t, store, eventID, seatID)

	tickets, errs := race(50, func(ctx context.Context) (booking.Ticket, error) {
		return store.Confirm(ctx, hold.ID)
	})
	for i, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
		if tickets[i].Code != tickets[0].Code {
			t.Fatalf("got ticket codes %q and %q for one hold", tickets[0].Code, tickets[i].Code)
		}
	}
}

func TestConcurrentCheckInsHaveOneWinner(t *testing.T) {
	store := booking.NewStore(testdb.Open(t), time.Minute)
	eventID, seatID := newSeat(t, store)
	ticket, err := store.Confirm(t.Context(), mustHold(t, store, eventID, seatID).ID)
	if err != nil {
		t.Fatal(err)
	}

	_, errs := race(50, func(ctx context.Context) (booking.Ticket, error) {
		return store.CheckIn(ctx, ticket.Code)
	})
	if got := countWinners(t, errs, booking.ErrTicketUsed); got != 1 {
		t.Fatalf("got %d successful check-ins, want 1", got)
	}
}

func TestExpiredHoldCannotBeConfirmed(t *testing.T) {
	store := booking.NewStore(testdb.Open(t), -time.Second)
	eventID, seatID := newSeat(t, store)
	hold := mustHold(t, store, eventID, seatID)

	_, err := store.Confirm(t.Context(), hold.ID)
	wantErr(t, err, booking.ErrHoldExpired)

	seats, err := store.Seats(t.Context(), eventID)
	if err != nil {
		t.Fatal(err)
	}
	if seats[0].Status != "available" {
		t.Fatalf("got status %q, want available", seats[0].Status)
	}
}

func TestExpireHoldsKeepsLiveHolds(t *testing.T) {
	pool := testdb.Open(t)
	store := booking.NewStore(pool, time.Minute)
	eventID, seatID := newSeat(t, store)
	live := mustHold(t, store, eventID, seatID)
	eventID, seatID = newSeat(t, store)
	stale := mustHold(t, booking.NewStore(pool, -time.Second), eventID, seatID)

	if _, err := store.ExpireHolds(t.Context()); err != nil {
		t.Fatal(err)
	}

	for id, want := range map[string]string{live.ID: "active", stale.ID: "expired"} {
		var got string
		if err := pool.QueryRow(t.Context(), `SELECT status FROM holds WHERE id = $1`, id).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("got status %q, want %q", got, want)
		}
	}
}

func TestCancel(t *testing.T) {
	store := booking.NewStore(testdb.Open(t), time.Minute)
	eventID, seatID := newSeat(t, store)
	first := mustHold(t, store, eventID, seatID)

	for range 2 {
		if err := store.Cancel(t.Context(), first.ID); err != nil {
			t.Fatal(err)
		}
	}
	_, err := store.Confirm(t.Context(), first.ID)
	wantErr(t, err, booking.ErrHoldCancelled)

	second := mustHold(t, store, eventID, seatID)
	if _, err := store.Confirm(t.Context(), second.ID); err != nil {
		t.Fatal(err)
	}
	wantErr(t, store.Cancel(t.Context(), second.ID), booking.ErrHoldConfirmed)
}

func TestSeatMustBelongToEvent(t *testing.T) {
	store := booking.NewStore(testdb.Open(t), time.Minute)
	_, seatID := newSeat(t, store)
	otherEventID, _ := newSeat(t, store)

	_, err := store.HoldSeat(t.Context(), otherEventID, seatID)
	wantErr(t, err, booking.ErrNotFound)
}
