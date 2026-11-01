package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/choffmann/ferry/internal/chaos"
	"github.com/choffmann/ferry/internal/obs"
)

func withToken(t *testing.T, h http.Handler, method, path, body, token string) *httptest.ResponseRecorder {
	t.Helper()
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(method, path, nil)
	} else {
		r = httptest.NewRequest(method, path, strings.NewReader(body))
	}
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec
}

func TestChaosEndpointsNeedTheToken(t *testing.T) {
	h, _ := newTestServer(t)

	cases := []struct {
		method, token string
		want          int
	}{
		{http.MethodGet, "", http.StatusUnauthorized},
		{http.MethodGet, "falsch", http.StatusUnauthorized},
		{http.MethodGet, "test-token", http.StatusOK},
		{http.MethodPost, "", http.StatusUnauthorized},
		{http.MethodDelete, "", http.StatusUnauthorized},
	}
	for _, c := range cases {
		body := ""
		if c.method == http.MethodPost {
			body = "{}"
		}
		rec := withToken(t, h, c.method, "/admin/chaos", body, c.token)
		if rec.Code != c.want {
			t.Errorf("%s with token %q = %d, want %d", c.method, c.token, rec.Code, c.want)
		}
	}
}

func TestPostChaosAppliesPartially(t *testing.T) {
	h, _ := newTestServer(t)

	first := withToken(t, h, http.MethodPost, "/admin/chaos", `{"http":{"latency_ms":120}}`, "test-token")
	if first.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", first.Code, first.Body)
	}

	second := withToken(t, h, http.MethodPost, "/admin/chaos", `{"readiness":"fail"}`, "test-token")
	if second.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", second.Code, second.Body)
	}

	var got chaos.State
	if err := json.Unmarshal(second.Body.Bytes(), &got); err != nil {
		t.Fatalf("body is not JSON: %v", err)
	}
	if got.HTTP.LatencyMS != 120 {
		t.Errorf("LatencyMS = %d, the second POST did not mention it", got.HTTP.LatencyMS)
	}
	if got.Readiness != "fail" {
		t.Errorf("Readiness = %q, want fail", got.Readiness)
	}
}

func TestPostChaosRejectsBrokenJSON(t *testing.T) {
	h, _ := newTestServer(t)
	rec := withToken(t, h, http.MethodPost, "/admin/chaos", "{", "test-token")
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", rec.Code)
	}
}

func TestPostChaosRejectsAMisspelledField(t *testing.T) {
	h, _ := newTestServer(t)

	before := withToken(t, h, http.MethodGet, "/admin/chaos", "", "test-token")

	rec := withToken(t, h, http.MethodPost, "/admin/chaos", `{"http":{"latency":500}}`, "test-token")
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", rec.Code)
	}

	after := withToken(t, h, http.MethodGet, "/admin/chaos", "", "test-token")
	if after.Body.String() != before.Body.String() {
		t.Errorf("state changed after a rejected patch: before %s, after %s", before.Body, after.Body)
	}
}

func TestDeleteChaosResets(t *testing.T) {
	h, _ := newTestServer(t)

	withToken(t, h, http.MethodPost, "/admin/chaos", `{"readiness":"fail"}`, "test-token")
	if rec := withToken(t, h, http.MethodGet, "/readyz", "", ""); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("readyz = %d, the switch did not take", rec.Code)
	}

	if rec := withToken(t, h, http.MethodDelete, "/admin/chaos", "", "test-token"); rec.Code != http.StatusOK {
		t.Fatalf("delete = %d", rec.Code)
	}
	if rec := withToken(t, h, http.MethodGet, "/readyz", "", ""); rec.Code != http.StatusOK {
		t.Errorf("readyz = %d after the reset, want 200", rec.Code)
	}
}

func TestConfigNeedsTheToken(t *testing.T) {
	h, _ := newTestServer(t)
	for _, token := range []string{"", "wrong"} {
		rec := withToken(t, h, http.MethodGet, "/admin/config", "", token)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("status with token %q = %d, want 401", token, rec.Code)
		}
	}
}

func TestConfigReportsValueAndSource(t *testing.T) {
	h, _ := newTestServer(t)
	rec := withToken(t, h, http.MethodGet, "/admin/config", "", "test-token")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}

	var body struct {
		Version obs.BuildInfo `json:"version"`
		Config  map[string]struct {
			Value  any    `json:"value"`
			Source string `json:"source"`
		} `json:"config"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("body is not the expected JSON: %s", rec.Body)
	}

	for _, key := range []string{"port", "tickets_dir", "database_url", "admin_token", "payments_url"} {
		if _, ok := body.Config[key]; !ok {
			t.Errorf("%s is missing from the report", key)
		}
	}
	if got := body.Config["tickets_dir"]; got.Source != "env" {
		t.Errorf("tickets_dir source = %q, want env", got.Source)
	}
	// Nobody set PORT, so the value the process runs on came out of the default.
	if got := body.Config["port"]; got.Source != "default" {
		t.Errorf("port source = %q, want default", got.Source)
	}
	if got := body.Config["admin_token"].Value; got != "set" {
		t.Errorf("admin_token = %v, want \"set\"", got)
	}
}

// The endpoint sits behind the token, which is no reason to hand the token
// back out through it.
func TestConfigCarriesNoSecret(t *testing.T) {
	h, _ := newTestServer(t)
	rec := withToken(t, h, http.MethodGet, "/admin/config", "", "test-token")

	for _, secret := range []string{"test-token", "hunter2"} {
		if strings.Contains(rec.Body.String(), secret) {
			t.Errorf("the report carries %q:\n%s", secret, rec.Body)
		}
	}
}

// ASSETS_DIR belongs to the worker, and the worker has no HTTP server. The
// endpoint describes this process, not the system it runs in.
func TestConfigDoesNotClaimToKnowTheWholeSystem(t *testing.T) {
	h, _ := newTestServer(t)
	rec := withToken(t, h, http.MethodGet, "/admin/config", "", "test-token")
	if strings.Contains(rec.Body.String(), "assets_dir") {
		t.Errorf("the report claims a variable ferry serve does not read:\n%s", rec.Body)
	}
}
