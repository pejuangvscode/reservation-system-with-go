package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/pejuangvscode/reservation-system-with-go/internal/booking"
	"github.com/pejuangvscode/reservation-system-with-go/internal/httpapi"
	"github.com/pejuangvscode/reservation-system-with-go/migrations"
)

const (
	holdTTL        = 10 * time.Minute
	expiryInterval = 30 * time.Second
)

func main() {
	if err := run(); err != nil {
		slog.Error("server stopped", "error", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	databaseURL, token := os.Getenv("DATABASE_URL"), os.Getenv("ORGANIZER_TOKEN")
	if databaseURL == "" || token == "" {
		return errors.New("DATABASE_URL and ORGANIZER_TOKEN are required")
	}
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := migrations.Apply(ctx, pool); err != nil {
		return err
	}

	store := booking.NewStore(pool, holdTTL)
	if os.Getenv("SEED_DEMO") == "true" {
		if err := seedDemo(ctx, store); err != nil {
			return err
		}
	}
	go expireHolds(ctx, store)

	server := &http.Server{
		Addr:              ":" + port,
		Handler:           httpapi.New(store, httpapi.Config{OrganizerToken: token, ClientIPHeader: os.Getenv("CLIENT_IP_HEADER")}),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       time.Minute,
	}
	serveErr := make(chan error, 1)
	go func() { serveErr <- server.ListenAndServe() }()
	slog.Info("listening", "port", port)

	select {
	case err := <-serveErr:
		return err
	case <-ctx.Done():
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return server.Shutdown(shutdownCtx)
}

func expireHolds(ctx context.Context, store *booking.Store) {
	ticker := time.NewTicker(expiryInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			n, err := store.ExpireHolds(ctx)
			if err != nil {
				slog.Error("expire holds", "error", err)
			} else if n > 0 {
				slog.Info("expired holds", "count", n)
			}
		}
	}
}

func seedDemo(ctx context.Context, store *booking.Store) error {
	events, err := store.UpcomingEvents(ctx)
	if err != nil {
		return err
	}
	hasSeats := func(e booking.Event) bool { return e.AvailableSeats > 0 }
	if slices.ContainsFunc(events, hasSeats) {
		return nil
	}
	_, err = store.CreateEvent(ctx, booking.NewEvent{
		Name:        "Go Meetup Jakarta",
		StartsAt:    time.Now().AddDate(0, 1, 0).Truncate(time.Hour),
		Rows:        6,
		SeatsPerRow: 10,
	})
	return err
}
