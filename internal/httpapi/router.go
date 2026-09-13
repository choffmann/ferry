package httpapi

import (
	"context"
	"io"
	"log/slog"
	"net/http"

	"github.com/choffmann/ferry/internal/chaos"
	"github.com/choffmann/ferry/internal/config"
	"github.com/choffmann/ferry/internal/httpmw"
	"github.com/choffmann/ferry/internal/store"
)

type Deps struct {
	Repo       store.Repository
	Chaos      chaos.Store
	AdminToken string
	Logger     *slog.Logger
	// Passes hands out the boarding passes the worker has written. The API only
	// reads them; nothing here renders one.
	Passes PassReader
	// Draw supplies the random number for the error-rate switch. Tests pin it.
	Draw func() float64
	// Ping reports whether the database answers. A nil Ping means readiness
	// says nothing about it.
	Ping func(context.Context) error
	// PaymentsPing is shown on the start page only. Readiness deliberately
	// ignores it, so a dead payment service never takes the API out of rotation.
	PaymentsPing func(context.Context) error
	// Config is what GET /admin/config answers with. config.Load builds it, so
	// the endpoint reports what the process actually runs on.
	Config map[string]config.Value
	// ShuttingDown reports whether the process has been asked to stop. A nil
	// value means it has not been.
	ShuttingDown func() bool
}

type PassReader interface {
	Open(bookingID string) (io.ReadCloser, error)
	// Dir is what the log line names when a pass is missing.
	Dir() string
}

// NewRouter is the single place where routes are registered, so it must not be
// spread across files.
func NewRouter(d Deps) http.Handler {
	if d.Draw == nil {
		d.Draw = defaultDraw
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", d.index)
	mux.HandleFunc("GET /connections", d.listConnections)
	mux.HandleFunc("GET /connections/{id}/departures", d.listDepartures)
	mux.HandleFunc("POST /bookings", d.createBooking)
	mux.HandleFunc("GET /bookings/{id}", d.getBooking)
	mux.HandleFunc("GET /bookings/{id}/ticket", d.bookingTicket)

	mux.HandleFunc("GET /healthz", d.healthz)
	mux.HandleFunc("GET /readyz", d.readyz)
	mux.HandleFunc("GET /version", d.version)

	mux.HandleFunc("GET /admin/chaos", d.getChaos)
	mux.HandleFunc("POST /admin/chaos", d.postChaos)
	mux.HandleFunc("DELETE /admin/chaos", d.deleteChaos)
	mux.HandleFunc("GET /admin/config", d.getConfig)

	var h http.Handler = mux
	h = chaosMiddleware(d.Chaos, d.Draw)(h)
	h = httpmw.Logging(d.Logger)(h)
	h = httpmw.RequestID(h)
	h = httpmw.Recoverer(d.Logger)(h)
	return h
}
