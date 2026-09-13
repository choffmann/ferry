package ticket

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/choffmann/ferry/internal/domain"
)

// Itinerary is what the issuer needs from the persistence layer. Both
// store.PostgresStore and store.Fake satisfy it.
type Itinerary interface {
	Departure(ctx context.Context, id string) (domain.Departure, error)
	Connections(ctx context.Context) ([]domain.Connection, error)
}

type Issuer struct {
	renderer  *Renderer
	store     *Store
	itinerary Itinerary
	now       func() time.Time
}

func NewIssuer(r *Renderer, s *Store, it Itinerary, now func() time.Time) *Issuer {
	if now == nil {
		now = time.Now
	}
	return &Issuer{renderer: r, store: s, itinerary: it, now: now}
}

// Issue takes the booking in the state it will hold once it is settled: the
// pass is written before the status, so the caller has to hand in the outcome.
func (i *Issuer) Issue(ctx context.Context, b domain.Booking) error {
	dep, err := i.itinerary.Departure(ctx, b.DepartureID)
	if err != nil {
		return fmt.Errorf("departure of booking %s: %w", b.ID, err)
	}
	conn, err := i.connection(ctx, dep.ConnectionID)
	if err != nil {
		return fmt.Errorf("connection of booking %s: %w", b.ID, err)
	}

	// One timestamp for the text and the document, otherwise the same booking
	// renders differently on two runs.
	issuedAt := i.now().In(dep.DepartsAt.Location())

	var text strings.Builder
	err = i.renderer.Render(&text, Ticket{
		Booking:    b,
		Departure:  dep,
		Connection: conn,
		IssuedAt:   issuedAt,
	})
	if err != nil {
		return fmt.Errorf("boarding pass of booking %s: %w", b.ID, err)
	}
	if err := i.store.Write(b.ID, PDF(text.String(), issuedAt)); err != nil {
		return fmt.Errorf("storing the boarding pass of booking %s: %w", b.ID, err)
	}
	return nil
}

func (i *Issuer) connection(ctx context.Context, id string) (domain.Connection, error) {
	cs, err := i.itinerary.Connections(ctx)
	if err != nil {
		return domain.Connection{}, err
	}
	for _, c := range cs {
		if c.ID == id {
			return c, nil
		}
	}
	return domain.Connection{}, fmt.Errorf("connection %s is unknown", id)
}
