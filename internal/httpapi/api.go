package httpapi

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/pejuangvscode/reservation-system-with-go/internal/booking"
	"github.com/pejuangvscode/reservation-system-with-go/web"
)

type api struct {
	store          *booking.Store
	organizerToken string
	clientIPHeader string
	limiter        *rateLimiter
}

type Config struct {
	OrganizerToken string
	// ClientIPHeader must be set only behind a proxy that controls this header.
	ClientIPHeader string
}

func New(store *booking.Store, config Config) http.Handler {
	a := &api{
		store:          store,
		organizerToken: config.OrganizerToken,
		clientIPHeader: config.ClientIPHeader,
		limiter:        newRateLimiter(),
	}
	mux := http.NewServeMux()
	mux.Handle("GET /", web.Handler())
	mux.HandleFunc("GET /healthz", a.health)
	mux.HandleFunc("GET /events", a.limited(a.listEvents))
	mux.HandleFunc("POST /events", a.limited(a.organizerOnly(a.createEvent)))
	mux.HandleFunc("GET /events/{id}/seats", a.limited(a.listSeats))
	mux.HandleFunc("POST /events/{id}/holds", a.limited(a.createHold))
	mux.HandleFunc("POST /holds/{id}/confirm", a.limited(a.confirmHold))
	mux.HandleFunc("DELETE /holds/{id}", a.limited(a.cancelHold))
	mux.HandleFunc("POST /tickets/{code}/check-in", a.limited(a.organizerOnly(a.checkIn)))
	return mux
}

func (a *api) organizerOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || subtle.ConstantTimeCompare([]byte(token), []byte(a.organizerToken)) != 1 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeError(w, http.StatusUnauthorized, "unauthorized", "a valid organizer token is required")
			return
		}
		next(w, r)
	}
}

func (a *api) health(w http.ResponseWriter, r *http.Request) {
	if err := a.store.Ping(r.Context()); err != nil {
		writeError(w, http.StatusServiceUnavailable, "database_unavailable", "database is unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (a *api) listEvents(w http.ResponseWriter, r *http.Request) {
	events, err := a.store.UpcomingEvents(r.Context())
	respond(w, r, http.StatusOK, events, err)
}

func (a *api) createEvent(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name        string    `json:"name"`
		StartsAt    time.Time `json:"starts_at"`
		Rows        int       `json:"rows"`
		SeatsPerRow int       `json:"seats_per_row"`
	}
	if !readJSON(w, r, &in) {
		return
	}

	in.Name = strings.TrimSpace(in.Name)
	switch {
	case in.Name == "" || len(in.Name) > 200:
		writeError(w, http.StatusUnprocessableEntity, "invalid_name", "name must be 1 to 200 bytes long")
	case !in.StartsAt.After(time.Now()):
		writeError(w, http.StatusUnprocessableEntity, "invalid_starts_at", "starts_at must be in the future")
	case in.Rows < 1 || in.Rows > 26:
		writeError(w, http.StatusUnprocessableEntity, "invalid_rows", "rows must be between 1 and 26")
	case in.SeatsPerRow < 1 || in.SeatsPerRow > 50:
		writeError(w, http.StatusUnprocessableEntity, "invalid_seats_per_row", "seats_per_row must be between 1 and 50")
	default:
		event, err := a.store.CreateEvent(r.Context(), booking.NewEvent(in))
		respond(w, r, http.StatusCreated, event, err)
	}
}

func (a *api) listSeats(w http.ResponseWriter, r *http.Request) {
	eventID, ok := eventID(w, r)
	if !ok {
		return
	}
	seats, err := a.store.Seats(r.Context(), eventID)
	respond(w, r, http.StatusOK, seats, err)
}

func (a *api) createHold(w http.ResponseWriter, r *http.Request) {
	eventID, ok := eventID(w, r)
	if !ok {
		return
	}
	var in struct {
		SeatID int64 `json:"seat_id"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	hold, err := a.store.HoldSeat(r.Context(), a.client(r), eventID, in.SeatID)
	respond(w, r, http.StatusCreated, hold, err)
}

func (a *api) confirmHold(w http.ResponseWriter, r *http.Request) {
	holdID, ok := holdID(w, r)
	if !ok {
		return
	}
	ticket, err := a.store.Confirm(r.Context(), holdID)
	respond(w, r, http.StatusOK, ticket, err)
}

func (a *api) cancelHold(w http.ResponseWriter, r *http.Request) {
	holdID, ok := holdID(w, r)
	if !ok {
		return
	}
	if err := a.store.Cancel(r.Context(), holdID); err != nil {
		respond(w, r, 0, nil, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *api) checkIn(w http.ResponseWriter, r *http.Request) {
	ticket, err := a.store.CheckIn(r.Context(), strings.ToUpper(r.PathValue("code")))
	respond(w, r, http.StatusOK, ticket, err)
}

func eventID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		respond(w, r, 0, nil, booking.ErrNotFound)
	}
	return id, err == nil
}

func holdID(w http.ResponseWriter, r *http.Request) (string, bool) {
	var id pgtype.UUID
	if err := id.Scan(r.PathValue("id")); err != nil {
		respond(w, r, 0, nil, booking.ErrNotFound)
		return "", false
	}
	return id.String(), true
}

func readJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "request body is not valid JSON for this endpoint")
		return false
	}
	return true
}

func respond(w http.ResponseWriter, r *http.Request, status int, body any, err error) {
	switch {
	case err == nil:
		writeJSON(w, status, body)
	case errors.Is(err, booking.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", err.Error())
	case errors.Is(err, booking.ErrSeatTaken):
		writeError(w, http.StatusConflict, "seat_taken", err.Error())
	case errors.Is(err, booking.ErrHoldLimit):
		writeError(w, http.StatusTooManyRequests, "hold_limit", err.Error())
	case errors.Is(err, booking.ErrHoldExpired):
		writeError(w, http.StatusGone, "hold_expired", err.Error())
	case errors.Is(err, booking.ErrHoldCancelled):
		writeError(w, http.StatusConflict, "hold_cancelled", err.Error())
	case errors.Is(err, booking.ErrHoldConfirmed):
		writeError(w, http.StatusConflict, "hold_confirmed", err.Error())
	case errors.Is(err, booking.ErrTicketUsed):
		writeError(w, http.StatusConflict, "ticket_used", err.Error())
	default:
		slog.ErrorContext(r.Context(), "request failed", "method", r.Method, "path", r.URL.Path, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "internal server error")
	}
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{"error": map[string]string{"code": code, "message": message}})
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		slog.Warn("write response", "error", err)
	}
}
