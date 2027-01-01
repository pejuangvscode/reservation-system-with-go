package booking_test

import (
	"context"
	"errors"
	"fmt"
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
	hold, err := store.HoldSeat(t.Context(), fmt.Sprintf("%s-%d", t.Name(), eventID), eventID, seatID)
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

func race[T any](n int, fn func(context.Context, int) (T, error)) ([]T, []error) {
	results, errs := make([]T, n), make([]error, n)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			<-start
			results[i], errs[i] = fn(context.Background(), i)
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

	_, errs := race(200, func(ctx context.Context, i int) (booking.Hold, error) {
		return store.HoldSeat(ctx, fmt.Sprintf("%s-%d", t.Name(), i), eventID, seatID)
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

	_, errs := race(200, func(ctx context.Context, i int) (booking.Hold, error) {
		return store.HoldSeat(ctx, fmt.Sprintf("%s-%d", t.Name(), i), eventID, seatID)
	})
	if got := countWinners(t, errs, booking.ErrSeatTaken); got != 1 {
		t.Fatalf("got %d successful holds, want 1", got)
	}
}

func TestConcurrentConfirmsReturnOneTicket(t *testing.T) {
	store := booking.NewStore(testdb.Open(t), time.Minute)
	eventID, seatID := newSeat(t, store)
	hold := mustHold(t, store, eventID, seatID)

	tickets, errs := race(50, func(ctx context.Context, _ int) (booking.Ticket, error) {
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

	_, errs := race(50, func(ctx context.Context, _ int) (booking.Ticket, error) {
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

	_, err := store.HoldSeat(t.Context(), t.Name(), otherEventID, seatID)
	wantErr(t, err, booking.ErrNotFound)
}

func TestConcurrentHoldsRespectClientLimit(t *testing.T) {
	store := booking.NewStore(testdb.Open(t), time.Minute)
	event, err := store.CreateEvent(t.Context(), booking.NewEvent{
		Name: t.Name(), StartsAt: time.Now().Add(24 * time.Hour), Rows: 1, SeatsPerRow: 30,
	})
	if err != nil {
		t.Fatal(err)
	}
	seats, err := store.Seats(t.Context(), event.ID)
	if err != nil {
		t.Fatal(err)
	}
	client := fmt.Sprintf("%s-%d", t.Name(), event.ID)

	holds, errs := race(len(seats), func(ctx context.Context, i int) (booking.Hold, error) {
		return store.HoldSeat(ctx, client, event.ID, seats[i].ID)
	})
	if got := countWinners(t, errs, booking.ErrHoldLimit); got != booking.MaxHoldsPerClient {
		t.Fatalf("got %d successful holds, want %d", got, booking.MaxHoldsPerClient)
	}

	for i, hold := range holds {
		if errs[i] != nil {
			continue
		}
		if err := store.Cancel(t.Context(), hold.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := store.HoldSeat(t.Context(), client, event.ID, seats[i].ID); err != nil {
			t.Fatalf("hold after cancelling: %v", err)
		}
		break
	}
}

func TestUpcomingEvents(t *testing.T) {
	store := booking.NewStore(testdb.Open(t), time.Minute)
	create := func(startsAt time.Time) booking.Event {
		event, err := store.CreateEvent(t.Context(), booking.NewEvent{
			Name: t.Name(), StartsAt: startsAt, Rows: 1, SeatsPerRow: 3,
		})
		if err != nil {
			t.Fatal(err)
		}
		return event
	}
	past := create(time.Now().Add(-time.Hour))
	next := create(time.Now().Add(time.Minute))
	seats, err := store.Seats(t.Context(), next.ID)
	if err != nil {
		t.Fatal(err)
	}
	mustHold(t, store, next.ID, seats[0].ID)

	events, err := store.UpcomingEvents(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, event := range events {
		if event.ID == past.ID {
			t.Error("past event is listed")
		}
		if event.ID == next.ID {
			found = true
			if event.AvailableSeats != 2 {
				t.Errorf("got %d available seats, want 2", event.AvailableSeats)
			}
		}
	}
	if !found {
		t.Error("upcoming event is missing")
	}
}
