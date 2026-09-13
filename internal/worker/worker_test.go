package worker_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/choffmann/ferry/internal/domain"
	"github.com/choffmann/ferry/internal/obs"
	"github.com/choffmann/ferry/internal/payments"
	"github.com/choffmann/ferry/internal/store"
	"github.com/choffmann/ferry/internal/worker"
)

// The fake checks the boarding deadline against the real clock, so the
// timetable has to be seeded from today rather than from a fixed date.
func newFake() *store.Fake { return store.NewFake(time.Now().UTC()) }

// Overbooking lets a group over the card limit fit even when a team has
// lowered SeatsPerDeparture below that group size in block 2.
func bookedFake(t *testing.T, passengers int) (*store.Fake, domain.Booking) {
	t.Helper()
	f := newFake()
	dep, err := f.Departures(context.Background(), "FL-SO", time.Time{})
	if err != nil || len(dep) == 0 {
		t.Fatalf("Departures: %v (%d)", err, len(dep))
	}
	b, err := f.Book(context.Background(),
		domain.BookingRequest{DepartureID: dep[0].ID, Passengers: passengers},
		domain.BookOptions{AllowOverbooking: true})
	if err != nil {
		t.Fatalf("Book: %v", err)
	}
	return f, b
}

// passes records what the worker asked for, and can be made to fail the way a
// missing volume does.
type passRecorder struct {
	mu     sync.Mutex
	issued map[string]domain.Booking
	err    error
}

func newPasses() *passRecorder {
	return &passRecorder{issued: map[string]domain.Booking{}}
}

func (p *passRecorder) Issue(ctx context.Context, b domain.Booking) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.err != nil {
		return p.err
	}
	p.issued[b.ID] = b
	return nil
}

func (p *passRecorder) get(id string) (domain.Booking, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	b, ok := p.issued[id]
	return b, ok
}

func newWorker(q store.Queue, url string) *worker.Worker {
	return newWorkerWithPasses(q, url, newPasses())
}

func newWorkerWithPasses(q store.Queue, url string, p worker.PassWriter) *worker.Worker {
	return worker.New(q, payments.NewClient(url, 2*time.Second), p,
		obs.NewLogger(&bytes.Buffer{}))
}

func TestTickConfirmsASmallBooking(t *testing.T) {
	srv := httptest.NewServer(payments.NewRouter(obs.NewLogger(&bytes.Buffer{})))
	defer srv.Close()

	f, b := bookedFake(t, 2)
	n, err := newWorker(f, srv.URL).Tick(context.Background())
	if err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if n != 1 {
		t.Fatalf("settled %d bookings, want 1", n)
	}

	got, err := f.Booking(context.Background(), b.ID)
	if err != nil {
		t.Fatalf("Booking: %v", err)
	}
	if got.Status != domain.StatusConfirmed {
		t.Errorf("status = %q, want confirmed", got.Status)
	}
	if got.PaymentRef == "" {
		t.Error("a confirmed booking without a payment reference")
	}
}

func TestTickFailsABookingOverTheCardLimitAndFreesTheSeats(t *testing.T) {
	srv := httptest.NewServer(payments.NewRouter(obs.NewLogger(&bytes.Buffer{})))
	defer srv.Close()

	f, b := bookedFake(t, 8)
	before, err := f.Departure(context.Background(), b.DepartureID)
	if err != nil {
		t.Fatalf("Departure: %v", err)
	}

	if _, err := newWorker(f, srv.URL).Tick(context.Background()); err != nil {
		t.Fatalf("Tick: %v", err)
	}

	got, err := f.Booking(context.Background(), b.ID)
	if err != nil {
		t.Fatalf("Booking: %v", err)
	}
	if got.Status != domain.StatusFailed {
		t.Fatalf("status = %q, want failed", got.Status)
	}
	if got.FailureReason == "" {
		t.Error("a failed booking without a reason")
	}

	after, err := f.Departure(context.Background(), b.DepartureID)
	if err != nil {
		t.Fatalf("Departure: %v", err)
	}
	if after.Booked != before.Booked-8 {
		t.Errorf("booked = %d, want %d", after.Booked, before.Booked-8)
	}
}

// An outage of the payment service is not a statement about the payment. The
// booking has to stay open and has to be claimable again.
func TestTickLeavesTheBookingOpenWhenThePaymentServiceIsDown(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()

	f, b := bookedFake(t, 2)
	w := newWorker(f, srv.URL)
	if _, err := w.Tick(context.Background()); err != nil {
		t.Fatalf("Tick: %v", err)
	}

	got, err := f.Booking(context.Background(), b.ID)
	if err != nil {
		t.Fatalf("Booking: %v", err)
	}
	if got.Status != domain.StatusPending {
		t.Fatalf("status = %q, want pending", got.Status)
	}

	claimed, err := f.Claim(context.Background(), 10)
	if err != nil {
		t.Fatalf("Claim: %v", err)
	}
	if len(claimed) != 1 {
		t.Errorf("the booking could not be claimed again: %+v", claimed)
	}
}

// stubCharger is a hand-written Charger: the real payments.Client can never
// return a status other than approved or declined, but any other
// implementation of the exported Charger interface can.
type stubCharger struct {
	res payments.ChargeResponse
}

func (s stubCharger) Charge(context.Context, payments.ChargeRequest) (payments.ChargeResponse, error) {
	return s.res, nil
}

func TestTickLeavesTheBookingOpenOnAnUnrecognisedStatus(t *testing.T) {
	f, b := bookedFake(t, 2)
	w := worker.New(f, stubCharger{res: payments.ChargeResponse{Status: "pending"}}, newPasses(),
		obs.NewLogger(&bytes.Buffer{}))

	if _, err := w.Tick(context.Background()); err != nil {
		t.Fatalf("Tick: %v", err)
	}

	got, err := f.Booking(context.Background(), b.ID)
	if err != nil {
		t.Fatalf("Booking: %v", err)
	}
	if got.Status != domain.StatusPending {
		t.Fatalf("status = %q, want pending", got.Status)
	}

	claimed, err := f.Claim(context.Background(), 10)
	if err != nil {
		t.Fatalf("Claim: %v", err)
	}
	if len(claimed) != 1 {
		t.Errorf("the booking could not be claimed again: %+v", claimed)
	}
}

func TestTickReportsNothingToDoOnAnEmptyQueue(t *testing.T) {
	srv := httptest.NewServer(payments.NewRouter(obs.NewLogger(&bytes.Buffer{})))
	defer srv.Close()

	n, err := newWorker(newFake(), srv.URL).Tick(context.Background())
	if err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if n != 0 {
		t.Errorf("settled %d bookings, want 0", n)
	}
}

func TestRunStopsWithItsContext(t *testing.T) {
	srv := httptest.NewServer(payments.NewRouter(obs.NewLogger(&bytes.Buffer{})))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := newWorker(newFake(), srv.URL).Run(ctx); err != nil {
		t.Errorf("Run: %v", err)
	}
}

// The pass carries the status, so the worker has to hand in the booking as it
// will look after settling. Issuing the booking as it stands would print a
// confirmed booking with a pending pass.
func TestTickIssuesThePassAsConfirmed(t *testing.T) {
	srv := httptest.NewServer(payments.NewRouter(obs.NewLogger(&bytes.Buffer{})))
	defer srv.Close()

	f, b := bookedFake(t, 2)
	passes := newPasses()
	if _, err := newWorkerWithPasses(f, srv.URL, passes).Tick(context.Background()); err != nil {
		t.Fatalf("Tick: %v", err)
	}

	issued, ok := passes.get(b.ID)
	if !ok {
		t.Fatal("no pass was issued for the confirmed booking")
	}
	if issued.Status != domain.StatusConfirmed {
		t.Errorf("the pass was issued with status %q, want confirmed", issued.Status)
	}
	if issued.PaymentRef == "" {
		t.Error("the pass was issued without a payment reference")
	}
}

// A ticket directory that cannot be written is an infrastructure fault. The
// booking goes back into the queue instead of being confirmed without a pass.
func TestTickKeepsTheBookingOpenWhenThePassCannotBeWritten(t *testing.T) {
	srv := httptest.NewServer(payments.NewRouter(obs.NewLogger(&bytes.Buffer{})))
	defer srv.Close()

	f, b := bookedFake(t, 2)
	passes := newPasses()
	passes.err = errors.New("ticket directory /tickets: permission denied")

	n, err := newWorkerWithPasses(f, srv.URL, passes).Tick(context.Background())
	if err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if n != 0 {
		t.Errorf("settled %d bookings, want 0", n)
	}

	got, err := f.Booking(context.Background(), b.ID)
	if err != nil {
		t.Fatalf("Booking: %v", err)
	}
	if got.Status != domain.StatusPending {
		t.Errorf("status = %q, want pending", got.Status)
	}
}

// The claim goes back with it, otherwise the booking waits a full minute for
// the claim to go stale before anyone looks at it again.
func TestAFailedPassReleasesTheClaim(t *testing.T) {
	srv := httptest.NewServer(payments.NewRouter(obs.NewLogger(&bytes.Buffer{})))
	defer srv.Close()

	f, b := bookedFake(t, 2)
	passes := newPasses()
	passes.err = errors.New("ticket directory /tickets: permission denied")
	w := newWorkerWithPasses(f, srv.URL, passes)

	if _, err := w.Tick(context.Background()); err != nil {
		t.Fatalf("first Tick: %v", err)
	}

	passes.mu.Lock()
	passes.err = nil
	passes.mu.Unlock()

	if _, err := w.Tick(context.Background()); err != nil {
		t.Fatalf("second Tick: %v", err)
	}
	got, err := f.Booking(context.Background(), b.ID)
	if err != nil {
		t.Fatalf("Booking: %v", err)
	}
	if got.Status != domain.StatusConfirmed {
		t.Errorf("status = %q after the directory became writable, want confirmed", got.Status)
	}
}

// A decline needs no pass. Writing one for a booking that is about to fail
// would leave a boarding pass for a journey nobody paid for.
func TestADeclinedBookingGetsNoPass(t *testing.T) {
	srv := httptest.NewServer(payments.NewRouter(obs.NewLogger(&bytes.Buffer{})))
	defer srv.Close()

	f, b := bookedFake(t, 8)
	passes := newPasses()
	if _, err := newWorkerWithPasses(f, srv.URL, passes).Tick(context.Background()); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if _, ok := passes.get(b.ID); ok {
		t.Error("a declined booking got a boarding pass")
	}
}

// A tick that has started runs to its end even after the signal arrived, so no
// booking is left claimed by a process that is already gone.
func TestRunFinishesTheTickItStarted(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-started:
		default:
			close(started)
		}
		<-release
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"approved","reference":"pay-test"}`))
	}))
	defer srv.Close()

	f, b := bookedFake(t, 2)
	passes := newPasses()
	w := newWorkerWithPasses(f, srv.URL, passes)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the worker never asked the payment service")
	}

	// The signal arrives while the payment service is still answering.
	cancel()
	close(release)

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("Run did not return after the context was cancelled")
	}

	got, err := f.Booking(context.Background(), b.ID)
	if err != nil {
		t.Fatalf("Booking: %v", err)
	}
	if got.Status != domain.StatusConfirmed {
		t.Errorf("status = %q, want the tick to have finished with confirmed", got.Status)
	}
	if _, ok := passes.get(b.ID); !ok {
		t.Error("the tick did not write the boarding pass before it stopped")
	}
}

// countingQueue counts Claim calls so a test can tell whether the worker
// started a fresh tick, regardless of what that tick then found to do.
type countingQueue struct {
	store.Queue
	mu     sync.Mutex
	claims int
}

func (c *countingQueue) Claim(ctx context.Context, limit int) ([]domain.Booking, error) {
	c.mu.Lock()
	c.claims++
	c.mu.Unlock()
	return c.Queue.Claim(ctx, limit)
}

func (c *countingQueue) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.claims
}

// select chooses among ready cases at random, so this race only shows up when
// the ticker has already fired again while the cancelled tick was still
// running. The loop repeats the scenario since a single attempt would only
// catch the bug about half the time.
func TestRunDoesNotClaimAgainAfterCancellation(t *testing.T) {
	for i := 0; i < 5; i++ {
		t.Run(fmt.Sprintf("attempt-%d", i), func(t *testing.T) {
			started := make(chan struct{})
			release := make(chan struct{})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				select {
				case <-started:
				default:
					close(started)
				}
				<-release
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"status":"approved","reference":"pay-test"}`))
			}))
			defer srv.Close()

			f, _ := bookedFake(t, 2)
			queue := &countingQueue{Queue: f}
			w := worker.New(queue, payments.NewClient(srv.URL, 2*time.Second), newPasses(),
				obs.NewLogger(&bytes.Buffer{}))

			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan error, 1)
			go func() { done <- w.Run(ctx) }()

			select {
			case <-started:
			case <-time.After(5 * time.Second):
				t.Fatal("the worker never asked the payment service")
			}

			cancel()
			// Longer than the one second tick interval, so the ticker has already
			// fired again by the time the blocked tick below finishes and the loop
			// re-evaluates its select.
			time.Sleep(1300 * time.Millisecond)
			close(release)

			select {
			case err := <-done:
				if err != nil {
					t.Fatalf("Run: %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("Run did not return after the context was cancelled")
			}

			if n := queue.count(); n != 1 {
				t.Fatalf("Claim was called %d times, want 1: the worker started a fresh tick after the signal", n)
			}
		})
	}
}

// The deadline is what keeps "runs to its end" bounded. The payment client here
// gets a timeout far longer than the tick's, so the tick deadline is the only
// thing that can end a call that never answers.
func TestRunGivesUpOnATickThatNeverAnswers(t *testing.T) {
	defer worker.SetTickDeadline(300 * time.Millisecond)()

	blocked := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-blocked
	}))
	defer srv.Close()
	defer close(blocked)

	f, b := bookedFake(t, 2)
	w := worker.New(f, payments.NewClient(srv.URL, 5*time.Second), newPasses(),
		obs.NewLogger(&bytes.Buffer{}))

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()

	// Long enough for a tick to start and run out of time.
	time.Sleep(1500 * time.Millisecond)
	cancel()
	signalled := time.Now()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Run did not return, the tick deadline did not bound it")
	}
	if took := time.Since(signalled); took > time.Second {
		t.Errorf("Run took %s after the signal; the client timeout is bounding the tick, not its deadline", took)
	}

	got, err := f.Booking(context.Background(), b.ID)
	if err != nil {
		t.Fatalf("Booking: %v", err)
	}
	if got.Status != domain.StatusPending {
		t.Errorf("status = %q, want pending", got.Status)
	}
}
