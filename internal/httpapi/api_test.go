package httpapi_test

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pejuangvscode/reservation-system-with-go/internal/booking"
	"github.com/pejuangvscode/reservation-system-with-go/internal/httpapi"
	"github.com/pejuangvscode/reservation-system-with-go/internal/testdb"
)

const token = "test-token"

type client struct {
	t       *testing.T
	handler http.Handler
	addr    string
}

func newClient(t *testing.T) client {
	addr := fmt.Sprintf("10.%d.%d.%d:1234", rand.IntN(256), rand.IntN(256), rand.IntN(256))
	return client{t, httpapi.New(booking.NewStore(testdb.Open(t), time.Minute), httpapi.Config{OrganizerToken: token}), addr}
}

func (c client) do(method, path, auth, body string, wantStatus int, out any) {
	c.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.RemoteAddr = c.addr
	if auth != "" {
		req.Header.Set("Authorization", "Bearer "+auth)
	}
	res := httptest.NewRecorder()
	c.handler.ServeHTTP(res, req)
	if res.Code != wantStatus {
		c.t.Fatalf("%s %s: got status %d, want %d: %s", method, path, res.Code, wantStatus, res.Body)
	}
	if out != nil {
		if err := json.Unmarshal(res.Body.Bytes(), out); err != nil {
			c.t.Fatal(err)
		}
	}
}

func eventBody(rows int) string {
	return fmt.Sprintf(`{"name":"Go Meetup","starts_at":%q,"rows":%d,"seats_per_row":3}`,
		time.Now().Add(24*time.Hour).Format(time.RFC3339), rows)
}

func TestReservationFlow(t *testing.T) {
	c := newClient(t)

	var event booking.Event
	c.do("POST", "/events", token, eventBody(2), 201, &event)
	seatsPath := fmt.Sprintf("/events/%d/seats", event.ID)
	holdsPath := fmt.Sprintf("/events/%d/holds", event.ID)

	var seats []booking.Seat
	c.do("GET", seatsPath, "", "", 200, &seats)
	if len(seats) != 6 || seats[0].Row != "A" || seats[5].Row != "B" || seats[5].Number != 3 {
		t.Fatalf("unexpected seats: %+v", seats)
	}

	holdBody := fmt.Sprintf(`{"seat_id":%d}`, seats[0].ID)
	var hold booking.Hold
	c.do("POST", holdsPath, "", holdBody, 201, &hold)
	c.do("POST", holdsPath, "", holdBody, 409, nil)

	var ticket, repeated booking.Ticket
	c.do("POST", "/holds/"+hold.ID+"/confirm", "", "", 200, &ticket)
	c.do("POST", "/holds/"+hold.ID+"/confirm", "", "", 200, &repeated)
	if ticket.Code == "" || ticket.Code != repeated.Code {
		t.Fatalf("got ticket codes %q and %q", ticket.Code, repeated.Code)
	}
	c.do("DELETE", "/holds/"+hold.ID, "", "", 409, nil)

	c.do("GET", seatsPath, "", "", 200, &seats)
	if seats[0].Status != "booked" || seats[1].Status != "available" {
		t.Fatalf("unexpected seat statuses: %+v", seats[:2])
	}

	checkIn := "/tickets/" + strings.ToLower(ticket.Code) + "/check-in"
	c.do("POST", checkIn, "", "", 401, nil)
	c.do("POST", checkIn, token, "", 200, nil)
	c.do("POST", checkIn, token, "", 409, nil)
}

func TestCancelReleasesSeat(t *testing.T) {
	c := newClient(t)
	var event booking.Event
	c.do("POST", "/events", token, eventBody(1), 201, &event)
	var seats []booking.Seat
	c.do("GET", fmt.Sprintf("/events/%d/seats", event.ID), "", "", 200, &seats)

	holdsPath := fmt.Sprintf("/events/%d/holds", event.ID)
	holdBody := fmt.Sprintf(`{"seat_id":%d}`, seats[0].ID)
	var hold booking.Hold
	c.do("POST", holdsPath, "", holdBody, 201, &hold)
	c.do("DELETE", "/holds/"+hold.ID, "", "", 204, nil)
	c.do("POST", holdsPath, "", holdBody, 201, nil)
}

func TestRejectsBadRequests(t *testing.T) {
	c := newClient(t)
	tests := []struct {
		name, method, path, auth, body string
		want                           int
	}{
		{"missing token", "POST", "/events", "", eventBody(1), 401},
		{"wrong token", "POST", "/events", "wrong", eventBody(1), 401},
		{"malformed JSON", "POST", "/events", token, `{`, 400},
		{"unknown field", "POST", "/events", token, `{"nama":"x"}`, 400},
		{"empty name", "POST", "/events", token, `{}`, 422},
		{"too many rows", "POST", "/events", token, eventBody(27), 422},
		{"unknown event", "GET", "/events/999999999/seats", "", "", 404},
		{"non-numeric event", "GET", "/events/abc/seats", "", "", 404},
		{"malformed hold ID", "POST", "/holds/abc/confirm", "", "", 404},
		{"unknown hold", "POST", "/holds/00000000-0000-0000-0000-000000000000/confirm", "", "", 404},
		{"unknown ticket", "POST", "/tickets/NOPE/check-in", token, "", 404},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client{t, c.handler, c.addr}.do(tt.method, tt.path, tt.auth, tt.body, tt.want, nil)
		})
	}
}

func TestLimitsRequestsPerClient(t *testing.T) {
	c := newClient(t)
	limited := false
	for range 500 {
		req := httptest.NewRequest("GET", "/events/abc/seats", nil)
		req.RemoteAddr = c.addr
		res := httptest.NewRecorder()
		c.handler.ServeHTTP(res, req)
		if res.Code == http.StatusTooManyRequests {
			if res.Header().Get("Retry-After") == "" {
				t.Fatal("missing Retry-After header")
			}
			limited = true
			break
		}
	}
	if !limited {
		t.Fatal("500 immediate requests were all allowed")
	}
	c.do("GET", "/healthz", "", "", 200, nil)
}
