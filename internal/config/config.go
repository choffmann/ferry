package config

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

const (
	DefaultPort       = 8080
	DefaultAssetsDir  = "./assets"
	DefaultTicketsDir = "./tickets"
)

type Config struct {
	Port int
	// AdminToken has no default any more. A process that comes up with a known
	// password is worse than one that refuses to come up at all.
	AdminToken string
	// AssetsDir is on its way out, task 6 removes it together with its last
	// reader in cmd/ferry/serve.go.
	AssetsDir string
	// TicketsDir holds the boarding passes the worker writes. The API only
	// reads from it, both have to see the same directory.
	TicketsDir  string
	DatabaseURL string
	// PaymentsURL is optional here: the API only shows on its start page
	// whether the payment service answers. Empty means nobody told it where.
	PaymentsURL string
	// sources records which values the environment supplied, which is what
	// GET /admin/config reports next to the value itself.
	sources map[string]Source
}

type PaymentsConfig struct {
	Port int
}

type WorkerConfig struct {
	DatabaseURL string
	PaymentsURL string
	// The worker is the only process that renders a boarding pass, so it is
	// the one that needs the templates.
	AssetsDir  string
	TicketsDir string
}

type Source string

const (
	SourceEnv     Source = "env"
	SourceDefault Source = "default"
)

// Value is one entry of the report GET /admin/config answers with.
type Value struct {
	Value  any    `json:"value"`
	Source Source `json:"source"`
}

// Load takes the lookup function instead of calling os.Getenv, so every case is
// testable without touching the process environment.
func Load(getenv func(string) string) (Config, error) {
	url, err := DatabaseURL(getenv)
	if err != nil {
		return Config{}, err
	}

	token := getenv("ADMIN_TOKEN")
	if token == "" {
		return Config{}, missing("ADMIN_TOKEN", "the bearer token of the chaos interface")
	}

	p, err := port(getenv)
	if err != nil {
		return Config{}, err
	}

	c := Config{
		Port:        p,
		AdminToken:  token,
		AssetsDir:   DefaultAssetsDir,
		TicketsDir:  DefaultTicketsDir,
		DatabaseURL: url,
		PaymentsURL: getenv("PAYMENTS_URL"),
		sources:     map[string]Source{},
	}

	if raw := getenv("ASSETS_DIR"); raw != "" {
		c.AssetsDir = raw
	}
	if raw := getenv("TICKETS_DIR"); raw != "" {
		c.TicketsDir = raw
	}
	for _, name := range []string{"PORT", "ADMIN_TOKEN", "DATABASE_URL", "TICKETS_DIR"} {
		if getenv(name) != "" {
			c.sources[name] = SourceEnv
		}
	}

	return c, nil
}

// Payments is the whole configuration of the second service. It needs neither
// a database nor a token.
func Payments(getenv func(string) string) (PaymentsConfig, error) {
	p, err := port(getenv)
	if err != nil {
		return PaymentsConfig{}, err
	}
	return PaymentsConfig{Port: p}, nil
}

// Worker reads what the second workload needs. It gets no admin token: it does
// not serve the chaos interface.
func Worker(getenv func(string) string) (WorkerConfig, error) {
	url, err := DatabaseURL(getenv)
	if err != nil {
		return WorkerConfig{}, err
	}
	payments := getenv("PAYMENTS_URL")
	if payments == "" {
		return WorkerConfig{}, missing("PAYMENTS_URL", "the address of the payment service")
	}

	c := WorkerConfig{
		DatabaseURL: url,
		PaymentsURL: payments,
		AssetsDir:   DefaultAssetsDir,
		TicketsDir:  DefaultTicketsDir,
	}
	if raw := getenv("ASSETS_DIR"); raw != "" {
		c.AssetsDir = raw
	}
	if raw := getenv("TICKETS_DIR"); raw != "" {
		c.TicketsDir = raw
	}
	return c, nil
}

func port(getenv func(string) string) (int, error) {
	raw := getenv("PORT")
	if raw == "" {
		return DefaultPort, nil
	}
	p, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("PORT is not a number: %q", raw)
	}
	if p < 1 || p > 65535 {
		return 0, fmt.Errorf("PORT is outside 1..65535: %d", p)
	}
	return p, nil
}

// DatabaseURL stands on its own because migrate and seed need the database and
// nothing else. The migration service is not handed a token it has no use for.
func DatabaseURL(getenv func(string) string) (string, error) {
	url := getenv("DATABASE_URL")
	if url == "" {
		return "", missing("DATABASE_URL", "the connection string of the database")
	}
	return url, nil
}

func missing(name, what string) error {
	return fmt.Errorf("%s is not set, it carries %s", name, what)
}

// Effective is what GET /admin/config answers with. Everything that carries a
// secret is reduced to what can be told without giving the secret away.
func (c Config) Effective() map[string]Value {
	return map[string]Value{
		"port":         {Value: c.Port, Source: c.source("PORT")},
		"tickets_dir":  {Value: c.TicketsDir, Source: c.source("TICKETS_DIR")},
		"database_url": {Value: RedactDSN(c.DatabaseURL), Source: c.source("DATABASE_URL")},
		"admin_token":  {Value: tokenState(c.AdminToken), Source: c.source("ADMIN_TOKEN")},
	}
}

func (c Config) source(name string) Source {
	if s, ok := c.sources[name]; ok {
		return s
	}
	return SourceDefault
}

// RedactDSN keeps the parts that say which database is in use and drops the one
// that authenticates against it. pgx also accepts a keyword/value DSN, where a
// password sits somewhere this cannot find, so anything that is not a URL is
// withheld as a whole.
func RedactDSN(dsn string) string {
	u, err := url.Parse(dsn)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "***"
	}
	if _, hasPassword := u.User.Password(); !hasPassword {
		return u.String()
	}

	user := u.User.Username()
	u.User = nil
	// The mask is spliced in rather than set on the URL: url.String would
	// percent-escape the asterisks. The first "//" is the authority separator,
	// a scheme cannot hold a slash.
	return strings.Replace(u.String(), "//", "//"+url.User(user).String()+":***@", 1)
}

func tokenState(token string) string {
	if token == "" {
		return "not set"
	}
	return "set"
}
