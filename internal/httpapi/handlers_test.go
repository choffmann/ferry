package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/choffmann/ferry/internal/chaos"
	"github.com/choffmann/ferry/internal/config"
	"github.com/choffmann/ferry/internal/domain"
	"github.com/choffmann/ferry/internal/httpmw"
	"github.com/choffmann/ferry/internal/obs"
	"github.com/choffmann/ferry/internal/store"
)

// fakePasses is the ticket directory as the handler sees it. A missing entry is
// what a volume mounted into only one container looks like.
type fakePasses struct {
	dir   string
	files map[string][]byte
}

func newFakePasses() *fakePasses {
	return &fakePasses{dir: "/var/lib/ferry/tickets", files: map[string][]byte{}}
}

func (p *fakePasses) Dir() string { return p.dir }

func (p *fakePasses) Open(id string) (io.ReadCloser, error) {
	body, ok := p.files[id]
	if !ok {
		return nil, fmt.Errorf("open %s/%s.pdf: %w", p.dir, id, fs.ErrNotExist)
	}
	return io.NopCloser(bytes.NewReader(body)), nil
}

func newTestServer(t *testing.T) (http.Handler, *chaos.MemoryStore) {
	t.Helper()
	h, cs, _, _ := newTestServerWithStore(t)
	return h, cs
}

func newTestServerWithStore(t *testing.T) (http.Handler, *chaos.MemoryStore, *store.Fake, *fakePasses) {
	t.Helper()
	cs := chaos.NewMemoryStore()
	repo := store.NewFake(time.Now().UTC())
	passes := newFakePasses()
	h := NewRouter(Deps{
		Repo:       repo,
		Chaos:      cs,
		AdminToken: "test-token",
		Logger:     obs.NewLogger(io.Discard),
		Passes:     passes,
		Draw:       func() float64 { return 1 },
		Config:     testConfig(t),
	})
	return h, cs, repo, passes
}

// testConfig is what a process would report: the ticket directory out of the
// environment, the port out of the default, and a password that must not come
// back out through the endpoint.
func testConfig(t *testing.T) map[string]config.Value {
	t.Helper()
	c, err := config.Load(func(k string) string {
		return map[string]string{
			"DATABASE_URL": "postgres://ferry:hunter2@db:5432/ferry?sslmode=disable",
			"ADMIN_TOKEN":  "test-token",
			"TICKETS_DIR":  "/var/lib/ferry/tickets",
		}[k]
	})
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	return c.Effective()
}

// settle takes the booking through the worker's step without running one, so
// the ticket cases can ask for a boarding pass at all.
func settle(t *testing.T, repo *store.Fake, id string) {
	t.Helper()
	if _, err := repo.Claim(context.Background(), 10); err != nil {
		t.Fatalf("Claim: %v", err)
	}
	err := repo.Settle(context.Background(), domain.Settlement{
		BookingID: id, Status: domain.StatusConfirmed, Reference: "pay-test",
	})
	if err != nil {
		t.Fatalf("Settle: %v", err)
	}
}

func openDepartureID(t *testing.T, h http.Handler) string {
	t.Helper()
	rec := do(t, h, http.MethodGet, "/connections/FL-SO/departures", "")
	var ds []domain.Departure
	if err := json.Unmarshal(rec.Body.Bytes(), &ds); err != nil {
		t.Fatalf("departures: %v", err)
	}
	if len(ds) == 0 {
		t.Fatal("no departures on offer")
	}
	return ds[0].ID
}

func do(t *testing.T, h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, path, r))
	return rec
}

func TestConnectionsAreListed(t *testing.T) {
	h, _ := newTestServer(t)
	rec := do(t, h, http.MethodGet, "/connections", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}
	var got []domain.Connection
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("body is not JSON: %v", err)
	}
	if len(got) != len(domain.Connections()) {
		t.Errorf("len = %d, want %d", len(got), len(domain.Connections()))
	}
}

func TestDeparturesOfAConnection(t *testing.T) {
	h, _ := newTestServer(t)
	rec := do(t, h, http.MethodGet, "/connections/FL-SO/departures", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}
	var got []domain.Departure
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("body is not JSON: %v", err)
	}
	if len(got) == 0 {
		t.Fatal("no departures")
	}
	for _, d := range got {
		if d.ConnectionID != "FL-SO" {
			t.Fatalf("got a departure of %s", d.ConnectionID)
		}
	}
}

func TestDeparturesThatHaveLeftAreNotListed(t *testing.T) {
	h, _ := newTestServer(t)
	rec := do(t, h, http.MethodGet, "/connections/FL-SO/departures?from=2000-01-01T00:00:00Z", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}
	var got []domain.Departure
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("body is not JSON: %v", err)
	}
	if len(got) == 0 {
		t.Fatal("no departures")
	}
	now := time.Now().UTC()
	for _, d := range got {
		if !domain.BookingOpen(d, now) {
			t.Errorf("departure %s has left and is still on offer", d.ID)
		}
	}
}

func TestDeparturesRejectAnUnparsableFrom(t *testing.T) {
	h, _ := newTestServer(t)
	rec := do(t, h, http.MethodGet, "/connections/FL-SO/departures?from=morgen", "")
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", rec.Code)
	}
}

func TestBookingRoundTrip(t *testing.T) {
	h, _ := newTestServer(t)

	list := do(t, h, http.MethodGet, "/connections/FL-SO/departures", "")
	var departures []domain.Departure
	if err := json.Unmarshal(list.Body.Bytes(), &departures); err != nil {
		t.Fatalf("departures: %v", err)
	}

	body := `{"departure_id":"` + departures[0].ID + `","passengers":2}`
	created := do(t, h, http.MethodPost, "/bookings", body)
	if created.Code != http.StatusCreated {
		t.Fatalf("status = %d, body %s", created.Code, created.Body)
	}
	var b domain.Booking
	if err := json.Unmarshal(created.Body.Bytes(), &b); err != nil {
		t.Fatalf("booking: %v", err)
	}
	if b.Status != domain.StatusPending {
		t.Errorf("status = %q", b.Status)
	}

	read := do(t, h, http.MethodGet, "/bookings/"+b.ID, "")
	if read.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", read.Code, read.Body)
	}
}

func TestBookingErrors(t *testing.T) {
	h, _ := newTestServer(t)

	cases := []struct {
		name string
		body string
		want int
	}{
		{"kein JSON", "{", http.StatusBadRequest},
		{"keine Abfahrt", `{"departure_id":"","passengers":1}`, http.StatusBadRequest},
		{"null Personen", `{"departure_id":"` + openDepartureID(t, h) + `","passengers":0}`, http.StatusBadRequest},
		{"unbekannte Abfahrt", `{"departure_id":"gibtsnicht","passengers":1}`, http.StatusNotFound},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := do(t, h, http.MethodPost, "/bookings", c.body)
			if rec.Code != c.want {
				t.Errorf("status = %d, want %d, body %s", rec.Code, c.want, rec.Body)
			}
			var body map[string]string
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("error body is not JSON: %v", err)
			}
			if body["error"] == "" {
				t.Error("the error body has no message")
			}
		})
	}
}

func TestAFullDepartureAnswersWithConflict(t *testing.T) {
	h, _ := newTestServer(t)
	id := openDepartureID(t, h)

	for i := 0; i < domain.SeatsPerDeparture; i++ {
		rec := do(t, h, http.MethodPost, "/bookings", `{"departure_id":"`+id+`","passengers":1}`)
		if rec.Code != http.StatusCreated {
			t.Fatalf("booking %d: status %d, body %s", i, rec.Code, rec.Body)
		}
	}
	rec := do(t, h, http.MethodPost, "/bookings", `{"departure_id":"`+id+`","passengers":1}`)
	if rec.Code != http.StatusConflict {
		t.Errorf("status = %d, want 409", rec.Code)
	}
}

func TestOverbookingSwitchAllowsBookingPastCapacity(t *testing.T) {
	h, _ := newTestServer(t)
	id := openDepartureID(t, h)

	for i := 0; i < domain.SeatsPerDeparture; i++ {
		rec := do(t, h, http.MethodPost, "/bookings", `{"departure_id":"`+id+`","passengers":1}`)
		if rec.Code != http.StatusCreated {
			t.Fatalf("booking %d: status %d, body %s", i, rec.Code, rec.Body)
		}
	}

	body := `{"departure_id":"` + id + `","passengers":1}`
	if rec := do(t, h, http.MethodPost, "/bookings", body); rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409 before the switch is flipped", rec.Code)
	}

	patch := withToken(t, h, http.MethodPost, "/admin/chaos", `{"booking":{"allow_overbooking":true}}`, "test-token")
	if patch.Code != http.StatusOK {
		t.Fatalf("POST /admin/chaos: status %d, body %s", patch.Code, patch.Body)
	}

	if rec := do(t, h, http.MethodPost, "/bookings", body); rec.Code != http.StatusCreated {
		t.Errorf("status = %d, want 201 after allow_overbooking was switched on", rec.Code)
	}
}

func TestUnknownBookingIsNotFound(t *testing.T) {
	h, _ := newTestServer(t)
	if rec := do(t, h, http.MethodGet, "/bookings/gibtsnicht", ""); rec.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404", rec.Code)
	}
}

func TestHealthzIsAlwaysUp(t *testing.T) {
	h, cs := newTestServer(t)
	fail := "fail"
	if _, err := cs.Apply(context.Background(), chaos.Patch{Readiness: &fail}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if rec := do(t, h, http.MethodGet, "/healthz", ""); rec.Code != http.StatusOK {
		t.Errorf("healthz = %d although only readiness was switched off", rec.Code)
	}
}

func TestReadyzFollowsTheSwitch(t *testing.T) {
	h, cs := newTestServer(t)
	if rec := do(t, h, http.MethodGet, "/readyz", ""); rec.Code != http.StatusOK {
		t.Fatalf("readyz = %d before any chaos", rec.Code)
	}

	fail := "fail"
	if _, err := cs.Apply(context.Background(), chaos.Patch{Readiness: &fail}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if rec := do(t, h, http.MethodGet, "/readyz", ""); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("readyz = %d, want 503", rec.Code)
	}
}

func TestTicketIsServedAsAPDF(t *testing.T) {
	h, _, repo, passes := newTestServerWithStore(t)
	b := bookedAndSettled(t, h, repo)
	passes.files[b.ID] = []byte("%PDF-1.4\nboarding pass\n")

	rec := do(t, h, http.MethodGet, "/bookings/"+b.ID+"/ticket", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/pdf" {
		t.Errorf("Content-Type = %q, want application/pdf", ct)
	}
	if got := rec.Body.String(); got != "%PDF-1.4\nboarding pass\n" {
		t.Errorf("body = %q", got)
	}
}

// A confirmed booking always has a pass on the filesystem the worker wrote to.
// A missing one means the API is looking at a different directory, which is
// what a volume mounted into only one container does.
func TestTicketReportsAMissingPassAsAServerFault(t *testing.T) {
	h, _, repo, _ := newTestServerWithStore(t)
	b := bookedAndSettled(t, h, repo)

	rec := do(t, h, http.MethodGet, "/bookings/"+b.ID+"/ticket", "")
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500, body %s", rec.Code, rec.Body)
	}
	var body httpmw.ErrorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("body is not the JSON error format: %s", rec.Body)
	}
	if !strings.Contains(body.Error, "TICKETS_DIR") {
		t.Errorf("the message does not point at the ticket directory: %q", body.Error)
	}
}

// settle leaves the booking the way the worker would, which is what both
// ticket cases start from.
func bookedAndSettled(t *testing.T, h http.Handler, repo *store.Fake) domain.Booking {
	t.Helper()
	rec := do(t, h, http.MethodPost, "/bookings",
		`{"departure_id":"`+openDepartureID(t, h)+`","passengers":2}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("booking status = %d, body %s", rec.Code, rec.Body)
	}
	var b domain.Booking
	if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil {
		t.Fatalf("booking: %v", err)
	}
	settle(t, repo, b.ID)
	return b
}

func TestTicketOfAPendingBookingIsRefused(t *testing.T) {
	h, _ := newTestServer(t)

	body := `{"departure_id":"` + openDepartureID(t, h) + `","passengers":2}`
	created := do(t, h, http.MethodPost, "/bookings", body)
	var b domain.Booking
	if err := json.Unmarshal(created.Body.Bytes(), &b); err != nil {
		t.Fatalf("booking: %v", err)
	}

	rec := do(t, h, http.MethodGet, "/bookings/"+b.ID+"/ticket", "")
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409, body %s", rec.Code, rec.Body)
	}
}

func TestTicketForAnUnknownBookingIsNotFound(t *testing.T) {
	h, _ := newTestServer(t)
	rec := do(t, h, http.MethodGet, "/bookings/bk-999999/ticket", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
	var body httpmw.ErrorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("body is not the JSON error format: %s", rec.Body)
	}
	if body.Error != "booking not found" {
		t.Errorf("error = %q, want booking not found", body.Error)
	}
}

func TestVersionMirrorsTheBuildStamp(t *testing.T) {
	h, _ := newTestServer(t)
	rec := do(t, h, http.MethodGet, "/version", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var got obs.BuildInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("body is not JSON: %v", err)
	}
	if got != obs.Version() {
		t.Errorf("build info = %+v, want %+v", got, obs.Version())
	}
}

func TestReadyzFailsWhenTheDatabaseDoesNot(t *testing.T) {
	cs := chaos.NewMemoryStore()
	h := NewRouter(Deps{
		Repo:       store.NewFake(time.Now().UTC()),
		Chaos:      cs,
		AdminToken: "test-token",
		Logger:     obs.NewLogger(io.Discard),
		Passes:     newFakePasses(),
		Draw:       func() float64 { return 1 },
		Ping:       func(context.Context) error { return errors.New("connection refused") },
	})

	if rec := do(t, h, http.MethodGet, "/readyz", ""); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("readyz = %d although the database does not answer, want 503", rec.Code)
	}
	if rec := do(t, h, http.MethodGet, "/healthz", ""); rec.Code != http.StatusOK {
		t.Errorf("healthz = %d, the process is alive either way", rec.Code)
	}
}

func TestReadyzIsRedWhileTheProcessIsStopping(t *testing.T) {
	stopping := false
	h := NewRouter(Deps{
		Repo:         store.NewFake(time.Now().UTC()),
		Chaos:        chaos.NewMemoryStore(),
		AdminToken:   "test-token",
		Logger:       obs.NewLogger(io.Discard),
		Passes:       newFakePasses(),
		Config:       testConfig(t),
		ShuttingDown: func() bool { return stopping },
	})

	if rec := do(t, h, http.MethodGet, "/readyz", ""); rec.Code != http.StatusOK {
		t.Fatalf("readyz = %d before the signal, want 200", rec.Code)
	}

	stopping = true

	rec := do(t, h, http.MethodGet, "/readyz", "")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("readyz = %d while stopping, want 503", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "shutting down") {
		t.Errorf("readyz body = %s", rec.Body)
	}
}

// A failing liveness probe would have the kubelet restart the container in the
// middle of its shutdown, which is the opposite of what the drain is for.
func TestHealthzStaysGreenWhileTheProcessIsStopping(t *testing.T) {
	h := NewRouter(Deps{
		Repo:         store.NewFake(time.Now().UTC()),
		Chaos:        chaos.NewMemoryStore(),
		AdminToken:   "test-token",
		Logger:       obs.NewLogger(io.Discard),
		Passes:       newFakePasses(),
		Config:       testConfig(t),
		ShuttingDown: func() bool { return true },
	})

	if rec := do(t, h, http.MethodGet, "/healthz", ""); rec.Code != http.StatusOK {
		t.Errorf("healthz = %d while stopping, want 200", rec.Code)
	}
}
