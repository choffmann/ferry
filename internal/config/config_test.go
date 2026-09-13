package config

import (
	"strings"
	"testing"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func required(extra map[string]string) map[string]string {
	m := map[string]string{
		"DATABASE_URL": "postgres://ferry@localhost/ferry",
		"ADMIN_TOKEN":  "s3cret",
	}
	for k, v := range extra {
		m[k] = v
	}
	return m
}

func TestLoadFallsBackForPortAndAssets(t *testing.T) {
	c, err := Load(env(required(nil)))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.Port != DefaultPort {
		t.Errorf("Port = %d, want %d", c.Port, DefaultPort)
	}
	if c.AssetsDir != DefaultAssetsDir {
		t.Errorf("AssetsDir = %q, want %q", c.AssetsDir, DefaultAssetsDir)
	}
	if c.PaymentsURL != "" {
		t.Errorf("PaymentsURL = %q, want empty", c.PaymentsURL)
	}
}

func TestLoadReadsTheEnvironment(t *testing.T) {
	c, err := Load(env(required(map[string]string{
		"PORT":         "3000",
		"ASSETS_DIR":   "/srv/ferry/assets",
		"PAYMENTS_URL": "http://payments:8081",
	})))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.Port != 3000 {
		t.Errorf("Port = %d, want 3000", c.Port)
	}
	if c.AdminToken != "s3cret" {
		t.Errorf("AdminToken = %q, want s3cret", c.AdminToken)
	}
	if c.DatabaseURL != "postgres://ferry@localhost/ferry" {
		t.Errorf("DatabaseURL = %q", c.DatabaseURL)
	}
	if c.AssetsDir != "/srv/ferry/assets" {
		t.Errorf("AssetsDir = %q, want /srv/ferry/assets", c.AssetsDir)
	}
	if c.PaymentsURL != "http://payments:8081" {
		t.Errorf("PaymentsURL = %q, want http://payments:8081", c.PaymentsURL)
	}
}

func TestLoadNamesTheMissingVariable(t *testing.T) {
	for _, missing := range []string{"DATABASE_URL", "ADMIN_TOKEN"} {
		m := required(nil)
		delete(m, missing)

		_, err := Load(env(m))
		if err == nil {
			t.Errorf("Load without %s returned no error", missing)
			continue
		}
		if !strings.Contains(err.Error(), missing) {
			t.Errorf("error %q does not name %s", err, missing)
		}
	}
}

func TestLoadRejectsAnUnusablePort(t *testing.T) {
	for _, v := range []string{"achttausend", "0", "-1", "70000"} {
		if _, err := Load(env(required(map[string]string{"PORT": v}))); err == nil {
			t.Errorf("Load with PORT=%q returned no error", v)
		}
	}
}

func TestLoadTreatsAnEmptyValueAsUnset(t *testing.T) {
	c, err := Load(env(required(map[string]string{"PORT": "", "ASSETS_DIR": ""})))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.Port != DefaultPort || c.AssetsDir != DefaultAssetsDir {
		t.Errorf("empty values did not fall back to the defaults: %+v", c)
	}
}

// migrate and seed get by with the database alone, and the migration service
// should not be handed a token it has no use for.
func TestDatabaseURLDoesNotNeedTheAdminToken(t *testing.T) {
	url, err := DatabaseURL(env(map[string]string{"DATABASE_URL": "postgres://ferry@localhost/ferry"}))
	if err != nil {
		t.Fatalf("DatabaseURL: %v", err)
	}
	if url != "postgres://ferry@localhost/ferry" {
		t.Errorf("DatabaseURL = %q", url)
	}

	if _, err := DatabaseURL(env(nil)); err == nil {
		t.Error("DatabaseURL without DATABASE_URL returned no error")
	}
}

func TestPaymentsDefaultsToPortEightyEighty(t *testing.T) {
	cfg, err := Payments(func(string) string { return "" })
	if err != nil {
		t.Fatalf("Payments: %v", err)
	}
	if cfg.Port != DefaultPort {
		t.Errorf("port = %d, want %d", cfg.Port, DefaultPort)
	}
}

func TestPaymentsRejectsAPortThatIsNotANumber(t *testing.T) {
	_, err := Payments(func(k string) string {
		if k == "PORT" {
			return "eighty"
		}
		return ""
	})
	if err == nil {
		t.Error("a PORT of \"eighty\" was accepted")
	}
}

func TestWorkerNamesTheVariableItIsMissing(t *testing.T) {
	env := map[string]string{"DATABASE_URL": "postgres://localhost/ferry"}
	_, err := Worker(func(k string) string { return env[k] })
	if err == nil {
		t.Fatal("a worker without PAYMENTS_URL was accepted")
	}
	if !strings.Contains(err.Error(), "PAYMENTS_URL") {
		t.Errorf("the error does not name PAYMENTS_URL: %v", err)
	}
}

func TestWorkerReadsBothAddresses(t *testing.T) {
	env := map[string]string{
		"DATABASE_URL": "postgres://localhost/ferry",
		"PAYMENTS_URL": "http://payments:8080",
	}
	cfg, err := Worker(func(k string) string { return env[k] })
	if err != nil {
		t.Fatalf("Worker: %v", err)
	}
	if cfg.DatabaseURL != env["DATABASE_URL"] || cfg.PaymentsURL != env["PAYMENTS_URL"] {
		t.Errorf("config = %+v, want both addresses", cfg)
	}
}

func TestLoadFallsBackForTheTicketDirectory(t *testing.T) {
	c, err := Load(env(required(nil)))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.TicketsDir != DefaultTicketsDir {
		t.Errorf("TicketsDir = %q, want %q", c.TicketsDir, DefaultTicketsDir)
	}
}

func TestEffectiveReportsWhereEveryValueCameFrom(t *testing.T) {
	c, err := Load(env(required(map[string]string{"TICKETS_DIR": "/var/lib/ferry/tickets"})))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	eff := c.Effective()

	if got := eff["tickets_dir"]; got.Value != "/var/lib/ferry/tickets" || got.Source != SourceEnv {
		t.Errorf("tickets_dir = %+v, want the value from the environment", got)
	}
	if got := eff["port"]; got.Value != DefaultPort || got.Source != SourceDefault {
		t.Errorf("port = %+v, want the default", got)
	}
}

// Someone who sets PORT to the value it has anyway has still set it. Block 7
// asks where a value comes from, not what it is.
func TestAValueSetToItsDefaultStillCountsAsSet(t *testing.T) {
	c, err := Load(env(required(map[string]string{"PORT": "8080"})))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := c.Effective()["port"]; got.Source != SourceEnv {
		t.Errorf("port source = %q, want env", got.Source)
	}
}

func TestEffectiveNeverCarriesTheAdminToken(t *testing.T) {
	c, err := Load(env(required(nil)))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	eff := c.Effective()
	if got := eff["admin_token"].Value; got != "set" {
		t.Errorf("admin_token = %v, want \"set\"", got)
	}
	for key, v := range eff {
		if s, ok := v.Value.(string); ok && strings.Contains(s, "s3cret") {
			t.Errorf("%s carries the admin token: %q", key, s)
		}
	}
}

func TestEffectiveMasksThePasswordOfTheDatabase(t *testing.T) {
	c, err := Load(env(required(map[string]string{
		"DATABASE_URL": "postgres://ferry:hunter2@db:5432/ferry?sslmode=disable",
	})))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	got, _ := c.Effective()["database_url"].Value.(string)
	if strings.Contains(got, "hunter2") {
		t.Fatalf("the password survived the report: %q", got)
	}
	for _, want := range []string{"ferry", "db:5432", "sslmode=disable", "***"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q is missing from %q", want, got)
		}
	}
}

// pgx also takes a keyword/value DSN. The password sits somewhere this cannot
// find, so a string that is not a URL is withheld as a whole.
func TestRedactDSNWithholdsWhatItCannotParse(t *testing.T) {
	got := RedactDSN("host=db user=ferry password=hunter2")
	if got != "***" {
		t.Errorf("RedactDSN = %q, want \"***\"", got)
	}
}

func TestRedactDSNLeavesAnAddressWithoutAPasswordAlone(t *testing.T) {
	const dsn = "postgres://ferry@db:5432/ferry"
	if got := RedactDSN(dsn); got != dsn {
		t.Errorf("RedactDSN = %q, want %q", got, dsn)
	}
}

func TestWorkerReadsTheDirectories(t *testing.T) {
	e := map[string]string{
		"DATABASE_URL": "postgres://localhost/ferry",
		"PAYMENTS_URL": "http://payments:8080",
		"ASSETS_DIR":   "/srv/ferry/assets",
		"TICKETS_DIR":  "/var/lib/ferry/tickets",
	}
	cfg, err := Worker(func(k string) string { return e[k] })
	if err != nil {
		t.Fatalf("Worker: %v", err)
	}
	if cfg.AssetsDir != "/srv/ferry/assets" {
		t.Errorf("AssetsDir = %q", cfg.AssetsDir)
	}
	if cfg.TicketsDir != "/var/lib/ferry/tickets" {
		t.Errorf("TicketsDir = %q", cfg.TicketsDir)
	}
}

func TestWorkerFallsBackForBothDirectories(t *testing.T) {
	e := map[string]string{
		"DATABASE_URL": "postgres://localhost/ferry",
		"PAYMENTS_URL": "http://payments:8080",
	}
	cfg, err := Worker(func(k string) string { return e[k] })
	if err != nil {
		t.Fatalf("Worker: %v", err)
	}
	if cfg.AssetsDir != DefaultAssetsDir || cfg.TicketsDir != DefaultTicketsDir {
		t.Errorf("config = %+v, want both defaults", cfg)
	}
}
