package ticket_test

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/choffmann/ferry/internal/domain"
	"github.com/choffmann/ferry/internal/store"
	"github.com/choffmann/ferry/internal/ticket"
)

func TestIssueWritesAPassForTheBooking(t *testing.T) {
	iss, passes, b := issuer(t)

	if err := iss.Issue(context.Background(), b); err != nil {
		t.Fatalf("Issue: %v", err)
	}

	f, err := passes.Open(b.ID)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer f.Close()
	body, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(body), "%PDF-1.4") {
		t.Errorf("the stored pass is not a PDF: %q", body[:min(16, len(body))])
	}
	if !strings.Contains(string(body), b.ID) {
		t.Errorf("the pass does not name the booking:\n%s", body)
	}
}

// The worker issues the pass before it writes the status, so it hands in the
// booking as it will look afterwards. A pass that says pending would be wrong
// on every confirmed booking.
func TestIssueUsesTheStatusItWasHanded(t *testing.T) {
	iss, passes, b := issuer(t)
	b.Status = domain.StatusConfirmed
	b.PaymentRef = "pay-abc"

	if err := iss.Issue(context.Background(), b); err != nil {
		t.Fatalf("Issue: %v", err)
	}

	f, _ := passes.Open(b.ID)
	defer f.Close()
	body, _ := io.ReadAll(f)
	if !strings.Contains(string(body), "confirmed") {
		t.Errorf("the pass does not say confirmed:\n%s", body)
	}
	if strings.Contains(string(body), "pending") {
		t.Errorf("the pass still says pending:\n%s", body)
	}
}

func TestIssueReportsADirectoryItCannotWriteTo(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes into a read-only directory regardless")
	}
	iss, passes, b := issuer(t)
	if err := os.Chmod(passes.Dir(), 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(passes.Dir(), 0o700) })

	err := iss.Issue(context.Background(), b)
	if err == nil {
		t.Fatal("Issue into a read-only directory returned no error")
	}
	if !strings.Contains(err.Error(), b.ID) {
		t.Errorf("error %q does not name the booking", err)
	}
}

func TestIssueReportsAnUnknownDeparture(t *testing.T) {
	iss, _, b := issuer(t)
	b.DepartureID = "does-not-exist"

	err := iss.Issue(context.Background(), b)
	if err == nil {
		t.Fatal("Issue for an unknown departure returned no error")
	}
	if !strings.Contains(err.Error(), b.ID) {
		t.Errorf("error %q does not name the booking", err)
	}
}

func issuer(t *testing.T) (*ticket.Issuer, *ticket.Store, domain.Booking) {
	t.Helper()

	renderer, err := ticket.Load(filepath.Join("..", "..", "assets"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	passes, err := ticket.NewWritableStore(filepath.Join(t.TempDir(), "tickets"))
	if err != nil {
		t.Fatal(err)
	}

	repo := store.NewFake(time.Now().UTC())
	deps, err := repo.Departures(context.Background(), "FL-SO", time.Time{})
	if err != nil || len(deps) == 0 {
		t.Fatalf("Departures: %v (%d)", err, len(deps))
	}
	b, err := repo.Book(context.Background(),
		domain.BookingRequest{DepartureID: deps[0].ID, Passengers: 2},
		domain.BookOptions{})
	if err != nil {
		t.Fatalf("Book: %v", err)
	}

	issued := time.Date(2026, 11, 6, 9, 0, 0, 0, time.UTC)
	return ticket.NewIssuer(renderer, passes, repo, func() time.Time { return issued }), passes, b
}
