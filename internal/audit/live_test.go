package audit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const liveCompose = `services:
  api:
    build: { context: ., target: api, args: { COMMIT: "${COMMIT}" } }
    environment: { ADMIN_TOKEN: "${ADMIN_TOKEN}" }
    ports: ["8080:8080"]
`

const liveResolved = `{
  "name": "ferry-audit-test",
  "services": {
    "api": {"build": {"context": "/x", "target": "api", "args": {"COMMIT": ""}}, "image": "ferry:latest", "container_name": "ferry",
            "ports": [{"target": 8080, "published": "8080"}]},
    "worker": {"image": "ferry:latest", "command": ["worker"]},
    "db": {"image": "postgres:17", "ports": [{"target": 5432, "published": "5432"}],
           "volumes": [{"type": "volume", "source": "data", "target": "/var/lib/postgresql/data"}]}
  },
  "volumes": {"data": {"name": "ferry_db", "external": true}},
  "networks": {"default": {"name": "ferry_net"}}
}`

type fakeFerry struct {
	commit    string
	unhealthy bool
	posts     int
	gets      int
}

func (f *fakeFerry) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/healthz":
		if f.unhealthy {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	case r.URL.Path == "/version":
		fmt.Fprintf(w, `{"version":"x","commit":%q,"build_time":"y"}`, f.commit)
	case r.URL.Path == "/connections":
		fmt.Fprint(w, `[{"id":"FL-SO"}]`)
	case r.URL.Path == "/connections/FL-SO/departures":
		fmt.Fprint(w, `[{"id":"d1"},{"id":"d2"}]`)
	case r.Method == http.MethodPost && r.URL.Path == "/bookings":
		f.posts++
		if f.posts == 1 {
			w.WriteHeader(http.StatusConflict)
			return
		}
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, `{"id":"bk-000001","status":"pending"}`)
	case r.URL.Path == "/bookings/bk-000001":
		f.gets++
		status := "pending"
		if f.gets > 1 {
			status = "confirmed"
		}
		fmt.Fprintf(w, `{"id":"bk-000001","status":%q}`, status)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

type liveFixture struct {
	dir       string
	env       *Env
	run       *fakeRunner
	ferry     *fakeFerry
	cfg       liveConfig
	resolved  string
	inspect   string
	ps        string
	logs      string
	upErr     error
	configErr error
	leftovers int // how often the project still shows up after down
	// compose file handed to `up`, and whether the clone had a .env by then
	started map[string]any
	clone   string
	dotEnv  string
}

func newLive(t *testing.T, files map[string]string) *liveFixture {
	t.Helper()
	all := map[string]string{
		"compose.yaml": liveCompose,
		"Dockerfile":   goodDockerfile,
		".env.example": "ADMIN_TOKEN=\n",
		"README.md":    "cp .env.example .env, then just up",
	}
	for k, v := range files {
		if v == "" {
			delete(all, k)
		} else {
			all[k] = v
		}
	}
	f := &liveFixture{dir: newRepo(t, all), resolved: liveResolved, inspect: "45000000 65532"}
	f.ferry = &fakeFerry{commit: git(t, f.dir, "rev-parse", "HEAD")}
	srv := httptest.NewServer(f.ferry)
	t.Cleanup(srv.Close)

	f.run = &fakeRunner{missing: map[string]bool{"just": true, "kubectl": true, "helm": true}}
	f.run.handle = func(line string) (fakeResponse, bool) {
		if !strings.HasPrefix(line, "docker ") {
			return fakeResponse{}, false
		}
		switch {
		case strings.Contains(line, " config --format json"):
			f.clone = f.run.dirs[len(f.run.dirs)-1]
			b, _ := os.ReadFile(filepath.Join(f.clone, ".env"))
			f.dotEnv = string(b)
			return fakeResponse{out: strings.ReplaceAll(f.resolved, `"/x"`, `"`+filepath.ToSlash(f.clone)+`"`), err: f.configErr}, true
		case strings.Contains(line, " up -d --build"):
			fields := strings.Fields(line)
			for i, w := range fields {
				if w == "-f" {
					b, err := os.ReadFile(fields[i+1])
					if err != nil {
						t.Errorf("compose copy: %v", err)
					}
					_ = json.Unmarshal(b, &f.started)
				}
			}
			return fakeResponse{err: f.upErr}, true
		case strings.Contains(line, " logs "):
			return fakeResponse{out: f.logs}, true
		case strings.Contains(line, "docker ps -aq"):
			if f.leftovers > 0 {
				f.leftovers--
				return fakeResponse{out: "abc\n"}, true
			}
			return fakeResponse{}, true
		case strings.Contains(line, " ps -a "):
			return fakeResponse{out: f.ps}, true
		case strings.Contains(line, "image inspect"):
			return fakeResponse{out: f.inspect + "\n"}, true
		}
		return fakeResponse{}, true
	}
	f.env = newEnv(t, f.dir, f.run)
	f.env.Live = true
	f.cfg = liveConfig{
		BaseURL: srv.URL, Port: 8080, Project: "ferry-audit-test",
		HealthTimeout: 200 * time.Millisecond, ConfirmTimeout: 200 * time.Millisecond, Poll: time.Millisecond,
		PortFree: func(int) bool { return true },
	}
	return f
}

func (f *liveFixture) callIndex(part string) int {
	for i, c := range f.run.calls {
		if strings.Contains(c, part) {
			return i
		}
	}
	return -1
}

func (f *liveFixture) assertCleanedUp(t *testing.T) {
	t.Helper()
	if f.callIndex("down -v --rmi local") < 0 {
		t.Errorf("project was not removed: %v", f.run.calls)
	}
	if f.clone == "" {
		return
	}
	if _, err := os.Stat(f.clone); !os.IsNotExist(err) {
		t.Errorf("clone %s still exists", f.clone)
	}
}

func TestLiveHappyPath(t *testing.T) {
	f := newLive(t, nil)
	for _, r := range runLive(f.env, f.cfg) {
		if r.Status != OK {
			t.Errorf("not ok: %+v", r)
		}
	}
	f.assertCleanedUp(t)

	last := -1
	for _, part := range []string{"git clone", "config --format json", "up -d --build", "image inspect", "down --remove-orphans", "down -v --rmi local"} {
		i := f.callIndex(part)
		if i <= last {
			t.Errorf("%q at %d, want after %d: %v", part, i, last, f.run.calls)
		}
		last = i
	}
	for i, c := range f.run.calls {
		if c == "docker compose version" {
			continue
		}
		if strings.HasPrefix(c, "docker compose") && !strings.Contains(c, "-p ferry-audit-test") {
			t.Errorf("compose call without the project name: %s", c)
		}
		if f.run.dirs[i] == f.dir && strings.HasPrefix(c, "docker compose") {
			t.Errorf("compose ran inside the team repository: %s", c)
		}
	}
	if _, err := os.Stat(filepath.Join(f.dir, ".env")); !os.IsNotExist(err) {
		t.Error("a .env was written into the team repository")
	}
	if !strings.Contains(f.dotEnv, "ADMIN_TOKEN=ferry") {
		t.Errorf("empty secret in .env.example was not filled: %q", f.dotEnv)
	}
}

// Explicit names would reach the team's own volumes, containers and images.
func TestLiveStartsASanitizedCopy(t *testing.T) {
	f := newLive(t, nil)
	runLive(f.env, f.cfg)
	if f.started == nil {
		t.Fatal("no compose file was started")
	}
	raw, _ := json.Marshal(f.started)
	for _, bad := range []string{"container_name", "ferry_db", "ferry_net", "external", "ferry:latest", "5432"} {
		if strings.Contains(strings.ReplaceAll(string(raw), `"target":5432`, ""), bad) {
			t.Errorf("%q survived: %s", bad, raw)
		}
	}
	if at(f.started, "services", "worker", "build") == nil {
		t.Errorf("worker lost the image it shares with api: %s", raw)
	}
	if got := at(f.started, "services", "api", "build", "args", "COMMIT"); got != f.ferry.commit {
		t.Errorf("COMMIT = %v, want HEAD", got)
	}
}

func TestLiveForeignBindMountSkips(t *testing.T) {
	f := newLive(t, nil)
	f.resolved = `{"services":{"api":{"build":{"context":"."},"ports":[{"target":8080,"published":"8080"}],
	  "volumes":[{"type":"bind","source":"/srv/data","target":"/data"}]}}}`
	for _, r := range runLive(f.env, f.cfg) {
		if r.Status == Fail || r.Status == Warn {
			t.Errorf("judged: %+v", r)
		}
	}
	if f.callIndex(" up ") >= 0 {
		t.Errorf("stack was started: %v", f.run.calls)
	}
}

func TestLivePortBusySkipsAll(t *testing.T) {
	f := newLive(t, nil)
	f.cfg.PortFree = func(int) bool { return false }
	for _, r := range runLive(f.env, f.cfg) {
		if r.Status != Skip || !strings.Contains(r.Detail, "port 8080 is in use") {
			t.Errorf("result = %+v", r)
		}
	}
	if f.callIndex("docker compose -p") >= 0 || f.callIndex("git clone") >= 0 {
		t.Errorf("work was done anyway: %v", f.run.calls)
	}
}

func TestLiveVersionMismatchWarns(t *testing.T) {
	f := newLive(t, nil)
	f.ferry.commit = ""
	if r := findResult(t, runLive(f.env, f.cfg), "/version"); r.Status != Warn {
		t.Errorf("empty commit: %+v", r)
	}
	f = newLive(t, nil)
	f.ferry.commit = f.ferry.commit[:7]
	if r := findResult(t, runLive(f.env, f.cfg), "/version"); r.Status != OK {
		t.Errorf("short commit: %+v", r)
	}
}

func TestLiveUpFailsThenRestSkippedAndCleanedUp(t *testing.T) {
	f := newLive(t, map[string]string{".env.example": "ADMIN_TOKEN=dev\n"})
	f.upErr = &runError{err: errors.New("exit status 1"), stderr: " Image building\nfailed to solve: boom"}
	results := runLive(f.env, f.cfg)
	if r := findResult(t, results, "stack starts"); r.Status != Fail || !strings.Contains(r.Detail, "failed to solve: boom") {
		t.Errorf("up: %+v", r)
	}
	if r := findResult(t, results, "/healthz"); r.Status != Skip || !strings.Contains(r.Detail, "stack starts") {
		t.Errorf("healthz: %+v", r)
	}
	f.assertCleanedUp(t)
}

func TestLiveUnhealthyWarns(t *testing.T) {
	f := newLive(t, map[string]string{".env.example": "ADMIN_TOKEN=dev\n"})
	f.ferry.unhealthy = true
	results := runLive(f.env, f.cfg)
	if r := findResult(t, results, "/healthz"); r.Status != Warn {
		t.Errorf("healthz: %+v", r)
	}
	if r := findResult(t, results, "booking is confirmed"); r.Status != Skip {
		t.Errorf("booking: %+v", r)
	}
	f.assertCleanedUp(t)
}

func TestLiveCancelledContextStillCleansUp(t *testing.T) {
	f := newLive(t, nil)
	f.ferry.unhealthy = true
	f.cfg.HealthTimeout = time.Minute
	ctx, cancel := context.WithCancel(context.Background())
	f.env.Ctx = ctx
	time.AfterFunc(300*time.Millisecond, cancel)
	results := runLive(f.env, f.cfg)
	if r := findResult(t, results, "/healthz"); r.Status != Skip || !strings.Contains(r.Detail, "interrupted") {
		t.Errorf("healthz: %+v", r)
	}
	f.assertCleanedUp(t)
}

func TestLiveEnvFile(t *testing.T) {
	f := newLive(t, map[string]string{"README.md": "just up"})
	if r := findResult(t, runLive(f.env, f.cfg), "clean clone has"); r.Status != Warn || !strings.Contains(r.Detail, "README") {
		t.Errorf("undocumented copy: %+v", r)
	}

	f = newLive(t, map[string]string{".env.example": "", "README.md": "just up"})
	results := runLive(f.env, f.cfg)
	if r := findResult(t, results, "clean clone has"); r.Status != Fail || !strings.Contains(r.Detail, "ADMIN_TOKEN") {
		t.Errorf("no example: %+v", r)
	}
	if r := findResult(t, results, "stack starts"); r.Status != Skip {
		t.Errorf("started without .env: %+v", r)
	}

	// Build metadata comes from just, a missing .env.example is fine then.
	onlyCommit := strings.Replace(liveCompose, `    environment: { ADMIN_TOKEN: "${ADMIN_TOKEN}" }`+"\n", "", 1)
	f = newLive(t, map[string]string{".env.example": "", "compose.yaml": onlyCommit})
	if r := findResult(t, runLive(f.env, f.cfg), "clean clone has"); r.Status != OK {
		t.Errorf("only build metadata: %+v", r)
	}
}

func TestLiveImages(t *testing.T) {
	f := newLive(t, nil)
	f.inspect = "812000000 65532"
	if r := findResult(t, runLive(f.env, f.cfg), "100 MB"); r.Status != Warn || !strings.Contains(r.Detail, "812 MB") {
		t.Errorf("large image: %+v", r)
	}
	f = newLive(t, nil)
	f.inspect = "45000000 "
	if r := findResult(t, runLive(f.env, f.cfg), "images do not run as root"); r.Status != Fail {
		t.Errorf("root image: %+v", r)
	}
}

func TestLiveDockerMissingSkips(t *testing.T) {
	f := newLive(t, nil)
	f.run.missing["docker"] = true
	for _, r := range runLive(f.env, f.cfg) {
		if r.Status != Skip || !strings.Contains(r.Detail, "docker not found") {
			t.Errorf("result = %+v", r)
		}
	}
}

func TestLiveDirtyTreeInfo(t *testing.T) {
	f := newLive(t, nil)
	writeFiles(t, f.dir, map[string]string{"README.md": "changed, .env"})
	if r := findResult(t, runLive(f.env, f.cfg), "last commit"); r.Status != Info {
		t.Errorf("result = %+v", r)
	}
}

func TestLiveOffListsWhatItWouldCheck(t *testing.T) {
	env := newEnv(t, t.TempDir(), nil)
	results := checkLive(env)
	if len(results) == 0 {
		t.Fatal("no results")
	}
	for _, r := range results {
		if r.Status != Skip || r.Detail != "run with --live" {
			t.Errorf("result = %+v", r)
		}
	}
}

func TestLiveMissingPrebuiltImageWarns(t *testing.T) {
	f := newLive(t, map[string]string{".env.example": "ADMIN_TOKEN=dev\n"})
	f.upErr = &runError{err: errors.New("exit status 1"), stderr: "Error response from daemon: pull access denied for payments, repository does not exist"}
	if r := findResult(t, runLive(f.env, f.cfg), "stack starts"); r.Status != Warn || !strings.Contains(r.Detail, "build section") {
		t.Errorf("result = %+v", r)
	}
}

func TestComposeVars(t *testing.T) {
	src := "a: ${COMMIT:-unknown}\nb: ${DATABASE_URL:-}\nc: ['${LEVEL}', '${TOKEN:?set it}']\nd: $${ESCAPED}\ne: $PLAIN # ${COMMENT}\nf: ${PLAIN:-x}\n"
	vars := composeVars([]byte(src))
	want := map[string]varUse{"COMMIT": varOptional, "DATABASE_URL": varOptional, "LEVEL": varBlank, "TOKEN": varRequired, "PLAIN": varBlank}
	if len(vars) != len(want) {
		t.Errorf("vars = %v", vars)
	}
	for name, use := range want {
		if vars[name] != use {
			t.Errorf("%s = %v, want %v", name, vars[name], use)
		}
	}
}

func TestFillEnvBuildsADatabaseURL(t *testing.T) {
	got, filled := fillEnv("DATABASE_URL=\nPOSTGRES_USER=ferry\nPOSTGRES_PASSWORD=\nPOSTGRES_DB=\nTEST_DATABASE_URL=\nPORT=\n", "db")
	if !filled || !strings.Contains(got, "\nPOSTGRES_PASSWORD=ferryaudit\n") ||
		!strings.HasPrefix(got, "DATABASE_URL=postgres://ferry:ferryaudit@db:5432/ferryaudit?sslmode=disable\n") ||
		!strings.Contains(got, "\nTEST_DATABASE_URL=\nPORT=\n") {
		t.Errorf("filled = %v\n%s", filled, got)
	}
	if _, filled := fillEnv("ADMIN_TOKEN=dev\n", "db"); filled {
		t.Error("nothing to fill, but reported as filled")
	}
}

func TestLiveEnvrcIsNotEnv(t *testing.T) {
	f := newLive(t, map[string]string{"README.md": "direnv reads .envrc"})
	if r := findResult(t, runLive(f.env, f.cfg), "clean clone has"); r.Status != Warn {
		t.Errorf("result = %+v", r)
	}
}

// `just build` tags ferry:latest, compose only names the tag.
func TestLiveBuildsPrebuiltImagesFromTheStageOfTheSameName(t *testing.T) {
	f := newLive(t, map[string]string{"Dockerfile": "FROM golang:1.26 AS build\nARG VERSION=dev COMMIT=unknown\nARG BUILDTIME\nFROM scratch AS ferry\nUSER 1\n"})
	f.resolved = `{"services":{"app":{"image":"ferry:latest","ports":[{"target":8080,"published":"8080"}]},"db":{"image":"postgres:17"}}}`
	runLive(f.env, f.cfg)
	app := at(f.started, "services", "app")
	if at(app, "build", "target") != "ferry" || at(app, "build", "context") != f.clone || at(app, "image") != nil {
		t.Errorf("app = %v", app)
	}
	if at(app, "build", "args", "COMMIT") != f.ferry.commit || at(app, "build", "args", "BUILDTIME") == nil {
		t.Errorf("args = %v", at(app, "build", "args"))
	}
	if at(f.started, "services", "db", "image") != "postgres:17" {
		t.Errorf("db changed: %v", f.started)
	}
}

func TestLivePendingBookingShowsTheContainers(t *testing.T) {
	f := newLive(t, nil)
	f.ferry.gets = -1_000_000
	f.ps = "migrate: Exited (0) 9 seconds ago\nworker: Exited (1) 3 seconds ago\napi: Up 9 seconds"
	f.logs = "starting\nerror: ticket directory ./tickets: mkdir ./tickets: permission denied, postgres://u:hunter2@db/x\n\n"
	r := findResult(t, runLive(f.env, f.cfg), "booking is confirmed")
	if r.Status != Warn || !strings.Contains(r.Detail, "worker: Exited (1)") {
		t.Errorf("result = %+v", r)
	}
	if !strings.Contains(r.Detail, "worker says: error: ticket directory ./tickets: mkdir ./tickets: permission denied") {
		t.Errorf("the reason is missing: %q", r.Detail)
	}
	if strings.Contains(r.Detail, "hunter2") || strings.Contains(r.Detail, "migrate says") || strings.Contains(r.Detail, "api says") {
		t.Errorf("too much: %q", r.Detail)
	}
}

func TestLiveFailedUpShowsWhyAContainerStopped(t *testing.T) {
	f := newLive(t, nil)
	f.upErr = &runError{err: errors.New("exit status 1"), stderr: `service "migrate" didn't complete successfully: exit 1`}
	f.ps = "migrate: Exited (1) 1 second ago"
	f.logs = "error: no such table\n"
	if r := findResult(t, runLive(f.env, f.cfg), "stack starts"); !strings.Contains(r.Detail, "migrate says: error: no such table") {
		t.Errorf("result = %+v", r)
	}
}
