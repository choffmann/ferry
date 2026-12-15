package audit

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	liveEnv     = "live: a clean clone has everything compose needs"
	liveUp      = "live: the stack starts from a clean clone"
	liveSize    = "live: images stay under 100 MB"
	liveUser    = "live: images do not run as root"
	liveHealth  = "live: /healthz answers"
	liveVersion = "live: /version shows the built commit"
	liveBooking = "live: a booking is confirmed"
	livePersist = "live: bookings survive down and up"

	maxImageBytes  = 100_000_000
	cleanupTimeout = 2 * time.Minute
)

var liveSteps = []Result{
	{Block: Block5, Title: liveEnv},
	{Block: Block5, Title: liveUp},
	{Block: Block4, Title: liveSize},
	{Block: Block4, Title: liveUser},
	{Block: Block5, Title: liveHealth},
	{Block: Block4, Title: liveVersion},
	{Block: Block6, Title: liveBooking},
	{Block: Block5, Title: livePersist},
}

type liveConfig struct {
	BaseURL        string
	Port           int
	HealthTimeout  time.Duration
	ConfirmTimeout time.Duration
	Poll           time.Duration
	Project        string
	PortFree       func(port int) bool
}

func defaultLiveConfig() liveConfig {
	suffix := make([]byte, 4)
	_, _ = rand.Read(suffix)
	return liveConfig{
		BaseURL: "http://localhost:8080", Port: 8080,
		HealthTimeout: 120 * time.Second, ConfirmTimeout: 30 * time.Second, Poll: time.Second,
		Project:  "ferry-audit-" + hex.EncodeToString(suffix),
		PortFree: portFree,
	}
}

// portFree also dials: without the userland proxy Docker forwards a port
// that nothing listens on.
func portFree(port int) bool {
	addr := net.JoinHostPort("localhost", strconv.Itoa(port))
	if c, err := net.DialTimeout("tcp", addr, time.Second); err == nil {
		c.Close()
		return false
	}
	l, err := net.Listen("tcp", ":"+strconv.Itoa(port))
	if err != nil {
		return false
	}
	l.Close()
	return true
}

func checkLive(e *Env) []Result {
	if !e.Live {
		return (&liveRun{}).finish("run with --live")
	}
	return runLive(e, defaultLiveConfig())
}

type liveRun struct {
	e       *Env
	cfg     liveConfig
	client  *http.Client
	clone   string
	compose string // the isolated compose file
	done    map[string]Result
	extra   []Result
}

func (l *liveRun) set(title string, status Status, detail string) {
	if l.done == nil {
		l.done = map[string]Result{}
	}
	l.done[title] = Result{Status: status, Detail: detail}
}

// finish reports every step in order and skips the ones that never ran.
func (l *liveRun) finish(reason string) []Result {
	out := l.extra
	for _, step := range liveSteps {
		r, ok := l.done[step.Title]
		if !ok {
			r = Result{Status: Skip, Detail: reason}
		}
		r.Block, r.Title = step.Block, step.Title
		out = append(out, r)
	}
	return out
}

func runLive(e *Env, cfg liveConfig) []Result {
	l := &liveRun{e: e, cfg: cfg, client: &http.Client{Timeout: 5 * time.Second}}
	reason := l.run()
	if e.Ctx.Err() != nil {
		reason = "interrupted"
	}
	return l.finish(reason)
}

func (l *liveRun) docker(ctx context.Context, args ...string) ([]byte, error) {
	base := []string{"compose", "-p", l.cfg.Project, "-f", l.compose}
	return l.e.Run.Run(ctx, l.clone, "docker", append(base, args...)...)
}

// run returns why the remaining steps did not happen.
func (l *liveRun) run() string {
	e := l.e
	if e.Run.LookPath("docker") != nil {
		return "docker not found"
	}
	if _, err := e.Run.Run(e.Ctx, e.Dir, "docker", "info", "--format", "{{.ServerVersion}}"); err != nil {
		return "the docker daemon does not answer"
	}
	cf, err := e.compose()
	if err != nil || cf == nil {
		return "no readable compose file"
	}
	head, err := e.Run.Run(e.Ctx, e.Dir, "git", "rev-parse", "--verify", "-q", "HEAD")
	if err != nil {
		return "no commits yet"
	}
	if !l.cfg.PortFree(l.cfg.Port) {
		return fmt.Sprintf("port %d is in use, stop your stack first", l.cfg.Port)
	}
	// Without the flag git status may rewrite the index of the repository.
	if out, err := e.Run.Run(e.Ctx, e.Dir, "git", "--no-optional-locks", "status", "--porcelain"); err == nil && len(out) > 0 {
		l.extra = append(l.extra, Result{Block: Block5, Status: Info, Title: "live checks use the last commit, uncommitted changes are left out"})
	}

	tmp, err := os.MkdirTemp("", "ferry-audit-")
	if err != nil {
		return err.Error()
	}
	defer os.RemoveAll(tmp)
	// Compose resolves symlinks in paths, macOS has one in its temp directory.
	if real, err := filepath.EvalSymlinks(tmp); err == nil {
		tmp = real
	}
	l.clone = filepath.Join(tmp, "repo")
	if _, err := e.Run.Run(e.Ctx, tmp, "git", "clone", "--quiet", "--no-hardlinks", e.Dir, l.clone); err != nil {
		return "git clone failed: " + firstLine(err)
	}

	meta := buildMeta{commit: strings.TrimSpace(string(head)), version: "audit", time: time.Now().UTC().Format(time.RFC3339)}
	certain, reason := l.prepareEnv(cf, tmp, meta)
	if reason != "" {
		return reason
	}
	st, reason := l.prepareStack(tmp, meta)
	if reason != "" {
		return reason
	}
	return l.probe(st, meta, certain)
}

// The upstream README mentions .envrc, which is something else.
var mentionsDotEnv = regexp.MustCompile(`\.env([^a-zA-Z]|$)`)

// prepareEnv provides the .env a stranger would create. It reports false when
// values had to be invented, a failing stack proves nothing then.
func (l *liveRun) prepareEnv(cf *composeFile, tmp string, meta buildMeta) (certain bool, reason string) {
	src, _ := os.ReadFile(filepath.Join(l.clone, cf.Path))
	var buildEnv, needed []string
	all, unset := composeVars(string(src))
	for _, name := range all {
		if v, ok := meta.guess(name); ok {
			buildEnv = append(buildEnv, name+"="+v)
		}
	}
	for _, name := range unset {
		if _, ok := meta.guess(name); !ok {
			needed = append(needed, name)
		}
	}
	dbHost := ""
	for _, n := range cf.sortedNames() {
		s := cf.Services[n]
		if strings.Contains(s.Image, "postgres") {
			dbHost = n
		}
		for _, f := range s.EnvFiles {
			if filepath.Base(f) == ".env" {
				needed = append(needed, "env_file "+f)
			}
		}
	}
	if err := os.WriteFile(filepath.Join(tmp, "build.env"), []byte(strings.Join(buildEnv, "\n")+"\n"), 0o600); err != nil {
		return false, err.Error()
	}

	dotEnv := filepath.Join(l.clone, ".env")
	if _, err := os.Stat(dotEnv); err == nil || len(needed) == 0 {
		l.set(liveEnv, OK, "")
		return true, ""
	}
	example, err := os.ReadFile(filepath.Join(l.clone, ".env.example"))
	if err != nil {
		l.set(liveEnv, Fail, "compose needs "+strings.Join(needed, ", ")+", and there is no .env.example")
		return false, "not started: " + liveEnv
	}
	content, filled := fillEnv(string(example), dbHost)
	if err := os.WriteFile(dotEnv, []byte(content), 0o600); err != nil {
		return false, err.Error()
	}
	readme, _ := l.e.readFile("README.md")
	if mentionsDotEnv.Match(readme) {
		l.set(liveEnv, OK, "")
	} else {
		l.set(liveEnv, Warn, "a stranger has to copy .env.example to .env, README.md does not say so")
	}
	return !filled, ""
}

func (l *liveRun) prepareStack(tmp string, meta buildMeta) (*stack, string) {
	args := []string{"compose", "-p", l.cfg.Project}
	if _, err := os.Stat(filepath.Join(l.clone, ".env")); err == nil {
		args = append(args, "--env-file", ".env")
	}
	args = append(args, "--env-file", filepath.Join(tmp, "build.env"), "config", "--format", "json")
	raw, err := l.e.Run.Run(l.e.Ctx, l.clone, "docker", args...)
	if err != nil {
		l.set(liveUp, Warn, "docker compose config: "+lastLine(err))
		return nil, "not started: " + liveUp
	}
	dockerfile, _ := os.ReadFile(filepath.Join(l.clone, "Dockerfile"))
	st, err := isolate(raw, l.cfg.Project, l.clone, l.cfg.Port, meta, stageBuilds(string(dockerfile), l.clone, meta))
	if errors.Is(err, errForeignMount) {
		return nil, err.Error()
	}
	if err != nil {
		l.set(liveUp, Warn, err.Error())
		return nil, "not started: " + liveUp
	}
	out, err := json.Marshal(st.config)
	if err != nil {
		return nil, err.Error()
	}
	l.compose = filepath.Join(tmp, "compose.json")
	if err := os.WriteFile(l.compose, out, 0o600); err != nil {
		return nil, err.Error()
	}
	return st, ""
}

// Trouble of the machine, not of the repository.
var environmentTrouble = regexp.MustCompile(`(?i)toomanyrequests|no such host|i/o timeout|TLS handshake|network is unreachable|no space left`)

// Images that a just recipe builds beforehand are unknown to compose.
var missingImage = regexp.MustCompile(`(?i)pull access denied|repository does not exist|manifest unknown|No such image`)

func (l *liveRun) probe(st *stack, meta buildMeta, certain bool) string {
	ctx := l.e.Ctx
	failed := Fail
	if !certain {
		failed = Warn
	}
	defer l.cleanup()

	if _, err := l.docker(ctx, "up", "-d", "--build"); err != nil {
		if ctx.Err() != nil {
			return "interrupted"
		}
		if environmentTrouble.MatchString(err.Error()) {
			return "docker could not build here: " + lastLine(err)
		}
		if missingImage.MatchString(err.Error()) {
			l.set(liveUp, Warn, lastLine(err)+"\nthe audit only builds services with a build section in the compose file")
			return "failed before: " + liveUp
		}
		l.set(liveUp, failed, lastLine(err))
		return "failed before: " + liveUp
	}
	l.set(liveUp, OK, "")
	l.images(st)

	if !st.publishes {
		l.set(liveHealth, Warn, fmt.Sprintf("no service publishes port %d", l.cfg.Port))
		return "failed before: " + liveHealth
	}
	if !l.healthy() {
		if ctx.Err() != nil {
			return "interrupted"
		}
		l.set(liveHealth, failed, fmt.Sprintf("no 200 within %s\n%s", l.cfg.HealthTimeout, l.states()))
		return "failed before: " + liveHealth
	}
	l.set(liveHealth, OK, "")
	l.version(meta.commit)

	id := l.book()
	if id == "" {
		return "needs a booking"
	}
	if _, err := l.docker(ctx, "down", "--remove-orphans"); err != nil {
		return "docker compose down: " + lastLine(err)
	}
	if _, err := l.docker(ctx, "up", "-d"); err != nil || !l.healthy() {
		if ctx.Err() == nil {
			l.set(livePersist, Warn, "the stack does not come back after down")
		}
		return ""
	}
	if code, _ := l.get("/bookings/"+id, nil); code == http.StatusOK {
		l.set(livePersist, OK, "")
	} else if ctx.Err() == nil {
		l.set(livePersist, Warn, fmt.Sprintf("booking %s is gone (HTTP %d), does the database use a named volume?", id, code))
	}
	return ""
}

func (l *liveRun) images(st *stack) {
	var large, root []string
	seen := false
	for _, svc := range st.built {
		out, err := l.e.Run.Run(l.e.Ctx, l.clone, "docker", "image", "inspect", "--format", "{{.Size}} {{.Config.User}}", l.cfg.Project+"-"+svc)
		if err != nil {
			continue
		}
		sizeText, user, _ := strings.Cut(strings.TrimRight(string(out), "\n"), " ")
		size, err := strconv.ParseInt(sizeText, 10, 64)
		if err != nil {
			continue
		}
		seen = true
		if size > maxImageBytes {
			large = append(large, fmt.Sprintf("%s: %d MB", svc, size/1_000_000))
		}
		if override := st.users[svc]; override != "" {
			user = override
		}
		if runsAsRoot(strings.TrimSpace(user)) {
			root = append(root, svc+": no non-root user")
		}
	}
	if !seen {
		return
	}
	l.set(liveSize, OK, "")
	if len(large) > 0 {
		l.set(liveSize, Warn, strings.Join(large, "\n"))
	}
	l.set(liveUser, OK, "")
	if len(root) > 0 {
		l.set(liveUser, Fail, strings.Join(root, "\n"))
	}
}

func (l *liveRun) version(head string) {
	var v struct{ Commit string }
	_, err := l.get("/version", &v)
	switch {
	case err != nil:
		l.set(liveVersion, Warn, err.Error())
	case len(v.Commit) >= 7 && (strings.HasPrefix(head, v.Commit) || strings.HasPrefix(v.Commit, head)):
		l.set(liveVersion, OK, "")
	default:
		l.set(liveVersion, Warn, fmt.Sprintf("commit is %q, HEAD is %.7s\nthe audit starts compose without just, check /version after just up as well", v.Commit, head))
	}
}

func (l *liveRun) book() string {
	var connections, departures []struct{ ID string }
	if _, err := l.get("/connections", &connections); err != nil {
		l.set(liveBooking, Warn, err.Error())
		return ""
	}
	var booking struct{ ID, Status string }
	for _, c := range connections {
		if _, err := l.get("/connections/"+c.ID+"/departures", &departures); err != nil {
			continue
		}
		for _, d := range departures {
			if l.post("/bookings", map[string]any{"departure_id": d.ID, "passengers": 1}, &booking) == http.StatusCreated {
				break
			}
		}
		if booking.ID != "" {
			break
		}
	}
	if booking.ID == "" {
		l.set(liveBooking, Warn, "no departure could be booked, is the timetable seeded?")
		return ""
	}
	confirmed := l.poll(l.cfg.ConfirmTimeout, func() bool {
		_, err := l.get("/bookings/"+booking.ID, &booking)
		return err == nil && booking.Status == "confirmed"
	})
	if confirmed {
		l.set(liveBooking, OK, "")
	} else if l.e.Ctx.Err() == nil {
		l.set(liveBooking, Warn, fmt.Sprintf("booking is still %q after %s, do worker and payment service run?\n%s", booking.Status, l.cfg.ConfirmTimeout, l.states()))
	}
	return booking.ID
}

func (l *liveRun) healthy() bool {
	return l.poll(l.cfg.HealthTimeout, func() bool {
		code, _ := l.get("/healthz", nil)
		return code == http.StatusOK
	})
}

func (l *liveRun) poll(timeout time.Duration, done func() bool) bool {
	deadline := time.Now().Add(timeout)
	for {
		if done() {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		select {
		case <-l.e.Ctx.Done():
			return false
		case <-time.After(l.cfg.Poll):
		}
	}
}

func (l *liveRun) get(path string, into any) (int, error) {
	return l.do(http.MethodGet, path, "", into)
}

func (l *liveRun) post(path string, body, into any) int {
	b, _ := json.Marshal(body)
	code, _ := l.do(http.MethodPost, path, string(b), into)
	return code
}

func (l *liveRun) do(method, path, body string, into any) (int, error) {
	req, err := http.NewRequestWithContext(l.e.Ctx, method, l.cfg.BaseURL+path, strings.NewReader(body))
	if err != nil {
		return 0, err
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := l.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return resp.StatusCode, fmt.Errorf("%s %s: HTTP %d", method, path, resp.StatusCode)
	}
	if into != nil {
		if err := json.NewDecoder(resp.Body).Decode(into); err != nil {
			return resp.StatusCode, fmt.Errorf("%s %s: %v", method, path, err)
		}
	}
	return resp.StatusCode, nil
}

func (l *liveRun) states() string {
	out, err := l.docker(l.e.Ctx, "ps", "-a", "--format", "{{.Service}}: {{.Status}}")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// cleanup must also run after Ctrl-C, so it does not inherit the cancellation.
func (l *liveRun) cleanup() {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(l.e.Ctx), cleanupTimeout)
	defer cancel()
	if _, err := l.docker(ctx, "down", "-v", "--rmi", "local", "--remove-orphans"); err != nil {
		l.extra = append(l.extra, Result{Block: Block5, Status: Warn, Title: "live: the temporary stack is removed",
			Detail: fmt.Sprintf("%s\ndocker compose -p %s down -v", lastLine(err), l.cfg.Project)})
	}
}

// lastLine suits docker, which prints progress before the actual error.
func lastLine(err error) string {
	s := err.Error()
	var re *runError
	if errors.As(err, &re) && re.stderr != "" {
		s = re.stderr
	}
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}
