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
	"sort"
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

	maxImageBytes   = 100_000_000
	cleanupTimeout  = 2 * time.Minute
	cleanupAttempts = 5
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
	Settle         time.Duration // pause before looking for leftovers
}

func defaultLiveConfig() liveConfig {
	suffix := make([]byte, 4)
	_, _ = rand.Read(suffix)
	return liveConfig{
		BaseURL: "http://localhost:8080", Port: 8080,
		HealthTimeout: 120 * time.Second, ConfirmTimeout: 30 * time.Second, Poll: time.Second,
		Project:  "ferry-audit-" + hex.EncodeToString(suffix),
		PortFree: portFree, Settle: time.Second,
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
	run     Runner // docker, without the variables of the calling shell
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
	l := &liveRun{e: e, cfg: cfg, run: e.Run.WithEnv(dockerEnv(os.Environ())), client: &http.Client{Timeout: 5 * time.Second}}
	reason := l.execute()
	if e.Ctx.Err() != nil {
		reason = "interrupted"
	}
	return l.finish(reason)
}

func (l *liveRun) docker(ctx context.Context, args ...string) ([]byte, error) {
	base := []string{"compose", "-p", l.cfg.Project, "-f", l.compose}
	return l.run.Run(ctx, l.clone, "docker", append(base, args...)...)
}

// run returns why the remaining steps did not happen.
func (l *liveRun) execute() string {
	e := l.e
	if e.Run.LookPath("docker") != nil {
		return "docker not found"
	}
	if _, err := e.Run.Run(e.Ctx, e.Dir, "docker", "info", "--format", "{{.ServerVersion}}"); err != nil {
		return "the docker daemon does not answer"
	}
	if _, err := e.Run.Run(e.Ctx, e.Dir, "docker", "compose", "version"); err != nil {
		return "docker compose not found"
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
	defer func() {
		if err := os.RemoveAll(tmp); err != nil {
			l.extra = append(l.extra, Result{Block: Block5, Status: Info,
				Title: "live: a container left files behind that need root to delete: " + tmp})
		}
	}()
	// Compose resolves symlinks in paths, macOS has one in its temp directory.
	if real, err := filepath.EvalSymlinks(tmp); err == nil {
		tmp = real
	}
	l.clone = filepath.Join(tmp, "repo")
	if _, err := e.Run.Run(e.Ctx, tmp, "git", "clone", "--quiet", "--no-hardlinks", e.Dir, l.clone); err != nil {
		return "git clone failed: " + firstLine(err)
	}

	meta := buildMeta{commit: strings.TrimSpace(string(head)), version: "audit", time: time.Now().UTC().Format(time.RFC3339)}
	reason := l.prepareEnv(cf, tmp, meta)
	if reason != "" {
		return reason
	}
	st, reason := l.prepareStack(tmp, meta)
	if reason != "" {
		return reason
	}
	return l.probe(st, meta)
}

// The upstream README mentions .envrc, which is something else.
var mentionsDotEnv = regexp.MustCompile(`\.env([^a-zA-Z]|$)`)

// prepareEnv provides the .env a stranger would create from the example.
func (l *liveRun) prepareEnv(cf *composeFile, tmp string, meta buildMeta) string {
	src, _ := os.ReadFile(filepath.Join(l.clone, cf.Path))
	var buildEnv, needed, blank []string
	for name, use := range composeVars(src) {
		if v, ok := meta.guess(name); ok {
			buildEnv = append(buildEnv, name+"="+v)
		} else if use == varRequired || (use == varBlank && fillable.MatchString(name)) {
			needed = append(needed, name)
		} else if use == varBlank {
			blank = append(blank, name)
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
	sort.Strings(needed)
	sort.Strings(blank)
	if err := os.WriteFile(filepath.Join(tmp, "build.env"), []byte(strings.Join(buildEnv, "\n")+"\n"), 0o600); err != nil {
		return err.Error()
	}

	dotEnv := filepath.Join(l.clone, ".env")
	if _, err := os.Stat(dotEnv); err == nil {
		l.set(liveEnv, OK, "")
		return ""
	}
	readme, _ := os.ReadFile(filepath.Join(l.clone, "README.md"))
	documented := mentionsDotEnv.Match(readme)
	example, err := os.ReadFile(filepath.Join(l.clone, ".env.example"))
	switch {
	case err == nil:
		content, _ := fillEnv(string(example), dbHost)
		if err := os.WriteFile(dotEnv, []byte(content), 0o600); err != nil {
			return err.Error()
		}
		if len(needed) > 0 && !documented {
			l.set(liveEnv, Warn, "a stranger has to copy .env.example to .env, README.md does not say so")
			return ""
		}
	case len(needed) > 0 && documented:
		l.set(liveEnv, Warn, "compose needs "+strings.Join(needed, ", ")+", an .env.example would save a stranger from writing .env by hand")
		return "not started: " + liveEnv
	case len(needed) > 0:
		l.set(liveEnv, Fail, "compose needs "+strings.Join(needed, ", ")+", and there is no .env.example")
		return "not started: " + liveEnv
	case len(blank) > 0:
		l.set(liveEnv, Warn, "no value for "+strings.Join(blank, ", ")+", and there is no .env.example")
		return ""
	}
	l.set(liveEnv, OK, "")
	return ""
}

func (l *liveRun) prepareStack(tmp string, meta buildMeta) (*stack, string) {
	args := []string{"compose", "-p", l.cfg.Project}
	if _, err := os.Stat(filepath.Join(l.clone, ".env")); err == nil {
		args = append(args, "--env-file", ".env")
	}
	args = append(args, "--env-file", filepath.Join(tmp, "build.env"), "config", "--format", "json")
	raw, err := l.run.Run(l.e.Ctx, l.clone, "docker", args...)
	if err != nil {
		l.set(liveUp, Warn, "docker compose config: "+firstError(err))
		return nil, "not started: " + liveUp
	}
	dockerfile, _ := os.ReadFile(filepath.Join(l.clone, "Dockerfile"))
	st, err := isolate(raw, l.cfg.Project, l.clone, l.cfg.Port, meta, stageBuilds(string(dockerfile), l.clone, meta))
	if errors.Is(err, errForeign) {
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
var environmentTrouble = regexp.MustCompile(`(?i)toomanyrequests|no such host|i/o timeout|TLS handshake|network is unreachable|no space left|server misbehaving|temporary failure in name resolution|connection (refused|reset)|Client\.Timeout|Pool overlaps|address pools`)

// Images that a just recipe builds beforehand are unknown to compose.
var missingImage = regexp.MustCompile(`(?i)pull access denied|repository does not exist|manifest unknown|No such image`)

func (l *liveRun) probe(st *stack, meta buildMeta) string {
	ctx := l.e.Ctx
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
		// Only a broken build is certain. A stack that does not come up may
		// need a file or a value that just or the README provide.
		status := Warn
		if strings.Contains(err.Error(), "failed to solve") {
			status = Fail
		}
		l.set(liveUp, status, strings.TrimSpace(lastLine(err)+"\n"+l.crashes(l.states())))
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
		l.set(liveHealth, Warn, fmt.Sprintf("no 200 within %s\n%s", l.cfg.HealthTimeout, l.diagnosis()))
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
		l.set(liveBooking, Warn, fmt.Sprintf("booking is still %q after %s, do worker and payment service run?\n%s", booking.Status, l.cfg.ConfirmTimeout, l.diagnosis()))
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

// Exit code 0 is normal for migrate and seed.
var crashed = regexp.MustCompile(`(?m)^(\S+): (Exited \([1-9]\d*\)|Restarting)`)

const maxLogLine = 200

// crashes quotes the last log line of every container that stopped with an error.
func (l *liveRun) crashes(states string) string {
	var lines []string
	for _, m := range crashed.FindAllStringSubmatch(states, -1) {
		out, err := l.docker(l.e.Ctx, "logs", "--no-color", "--no-log-prefix", "--tail", "5", m[1])
		last := strings.TrimSpace(string(out))
		if err != nil || last == "" {
			continue
		}
		last = strings.TrimSpace(last[strings.LastIndex(last, "\n")+1:])
		last = urlPassword.ReplaceAllString(last, "://***@")
		if r := []rune(last); len(r) > maxLogLine {
			last = string(r[:maxLogLine]) + "…"
		}
		lines = append(lines, m[1]+" says: "+last)
	}
	return strings.Join(lines, "\n")
}

// diagnosis is the state of all containers plus the reason why any stopped.
func (l *liveRun) diagnosis() string {
	states := l.states()
	return strings.TrimSpace(states + "\n" + l.crashes(states))
}

// cleanup must also run after Ctrl-C, so it does not inherit the cancellation.
// After a failed up the daemon may still be creating containers while down
// runs, hence the second look.
func (l *liveRun) cleanup() {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(l.e.Ctx), cleanupTimeout)
	defer cancel()
	var err error
	for range cleanupAttempts {
		_, err = l.docker(ctx, "down", "-v", "--rmi", "local", "--remove-orphans")
		time.Sleep(l.cfg.Settle)
		if err == nil && !l.leftovers(ctx) {
			return
		}
	}
	detail := fmt.Sprintf("docker compose -p %s down -v", l.cfg.Project)
	if err != nil {
		detail = lastLine(err) + "\n" + detail
	}
	l.extra = append(l.extra, Result{Block: Block5, Status: Warn, Title: "live: the temporary stack is removed", Detail: detail})
}

func (l *liveRun) leftovers(ctx context.Context) bool {
	filter := "label=com.docker.compose.project=" + l.cfg.Project
	for _, args := range [][]string{{"ps", "-aq"}, {"volume", "ls", "-q"}, {"network", "ls", "-q"}} {
		out, err := l.run.Run(ctx, l.clone, "docker", append(args, "--filter", filter)...)
		if err != nil || strings.TrimSpace(string(out)) != "" {
			return true
		}
	}
	return false
}

// Compose prefers shell variables over .env. An exported DATABASE_URL would
// send the migration to a real database.
var dockerEnvName = regexp.MustCompile(`(?i)^(PATH|HOME|USER|LOGNAME|SHELL|TERM|LANG|LC_.*|TMPDIR|TMP|TEMP|XDG_.*|DOCKER_.*|BUILDKIT_.*|BUILDX_.*|SSH_AUTH_SOCK|DBUS_SESSION_BUS_ADDRESS|(HTTP|HTTPS|NO|ALL)_PROXY|WSL.*|SYSTEMROOT|SYSTEMDRIVE|COMSPEC|PATHEXT|USERPROFILE|APPDATA|LOCALAPPDATA|PROGRAM.*)$`)

func dockerEnv(environ []string) []string {
	out := []string{}
	for _, kv := range environ {
		if name, _, _ := strings.Cut(kv, "="); dockerEnvName.MatchString(name) {
			out = append(out, kv)
		}
	}
	return out
}

// firstError skips compose warnings. The lines after the first may quote values.
func firstError(err error) string {
	var re *runError
	if errors.As(err, &re) {
		for _, line := range strings.Split(re.stderr, "\n") {
			if line = strings.TrimSpace(line); line != "" && !strings.Contains(line, "level=warning") {
				return line
			}
		}
	}
	return firstLine(err)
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
