package httpapi

import (
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/choffmann/ferry/internal/chaos"
	"github.com/choffmann/ferry/internal/obs"
)

func (d Deps) authorized(w http.ResponseWriter, r *http.Request) bool {
	header := r.Header.Get("Authorization")
	token := strings.TrimPrefix(header, "Bearer ")
	if token == header || subtle.ConstantTimeCompare([]byte(token), []byte(d.AdminToken)) != 1 {
		writeError(w, r, http.StatusUnauthorized, "valid bearer token required")
		return false
	}
	return true
}

func (d Deps) getChaos(w http.ResponseWriter, r *http.Request) {
	if !d.authorized(w, r) {
		return
	}
	s, err := d.Chaos.Get(r.Context())
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, "chaos state not readable")
		return
	}
	writeJSON(w, http.StatusOK, s)
}

func (d Deps) postChaos(w http.ResponseWriter, r *http.Request) {
	if !d.authorized(w, r) {
		return
	}
	var p chaos.Patch
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		writeError(w, r, http.StatusBadRequest, "request body is not valid JSON")
		return
	}
	s, err := d.Chaos.Apply(r.Context(), p)
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, "chaos state could not be set")
		return
	}
	writeJSON(w, http.StatusOK, s)
}

func (d Deps) deleteChaos(w http.ResponseWriter, r *http.Request) {
	if !d.authorized(w, r) {
		return
	}
	s, err := d.Chaos.Reset(r.Context())
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, "chaos state could not be reset")
		return
	}
	writeJSON(w, http.StatusOK, s)
}

func (d Deps) getConfig(w http.ResponseWriter, r *http.Request) {
	if !d.authorized(w, r) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"version": obs.Version(),
		"config":  d.Config,
	})
}
