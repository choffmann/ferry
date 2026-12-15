package audit

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func isolateService(t *testing.T, service, top string) (*stack, error) {
	t.Helper()
	raw := `{"services":{"api":` + service + `}` + top + `}`
	return isolate([]byte(raw), "p", t.TempDir(), 8080, buildMeta{}, nil)
}

func TestIsolateRefusesForeignNamespaces(t *testing.T) {
	for _, s := range []string{
		`{"image":"x","volumes_from":["container:team-db"]}`,
		`{"image":"x","network_mode":"container:team-db"}`,
		`{"image":"x","network_mode":"host"}`,
		`{"image":"x","pid":"container:team-db"}`,
		`{"image":"x","ipc":"container:team-db"}`,
		`{"image":"x","external_links":["team-db:db"]}`,
		`{"provider":{"type":"cloud"}}`,
	} {
		if _, err := isolateService(t, s, ""); !errors.Is(err, errForeign) {
			t.Errorf("%s: err = %v", s, err)
		}
	}
	if _, err := isolateService(t, `{"image":"x","volumes_from":["db"],"network_mode":"service:db"}`, ""); err != nil {
		t.Errorf("references inside the project: %v", err)
	}
}

func TestIsolateResetsVolumesNetworksAndTags(t *testing.T) {
	st, err := isolateService(t,
		`{"build":{"context":".","tags":["ferry:latest"],"cache_to":["x"]},"networks":{"n":{"ipv4_address":"10.0.0.2","aliases":["a"]}}}`,
		`,"volumes":{"v":{"driver":"local","driver_opts":{"type":"none","o":"bind","device":"/srv/data"}}},"networks":{"n":{"ipam":{"config":[{"subnet":"10.0.0.0/24"}]}}}`)
	if err != nil {
		t.Fatal(err)
	}
	api := at(st.config, "services", "api")
	if at(api, "build", "tags") != nil || at(api, "build", "cache_to") != nil || at(api, "networks", "n", "ipv4_address") != nil {
		t.Errorf("api = %v", api)
	}
	if at(api, "networks", "n", "aliases") == nil {
		t.Errorf("aliases were lost: %v", api)
	}
	if at(st.config, "volumes", "v", "driver_opts") != nil || at(st.config, "networks", "n", "ipam") != nil {
		t.Errorf("config = %v", st.config)
	}
}

func TestIsolateFollowsSymlinksInBindMounts(t *testing.T) {
	clone, outside := t.TempDir(), t.TempDir()
	if err := os.Symlink(outside, filepath.Join(clone, "link")); err != nil {
		t.Skip(err)
	}
	mount := func(p string) error {
		raw := `{"services":{"db":{"image":"x","volumes":[{"type":"bind","source":"` + filepath.ToSlash(filepath.Join(clone, p)) + `","target":"/d"}]}}}`
		_, err := isolate([]byte(raw), "p", clone, 8080, buildMeta{}, nil)
		return err
	}
	for _, p := range []string{"link", "link/new"} {
		if err := mount(p); !errors.Is(err, errForeign) {
			t.Errorf("%s: err = %v", p, err)
		}
	}
	if err := mount("data/not-there-yet"); err != nil {
		t.Errorf("directory inside the clone: %v", err)
	}
}

func TestIsolateOnlyJudgesTheRootDockerfile(t *testing.T) {
	clone := t.TempDir()
	raw := `{"services":{"api":{"build":{"context":"` + filepath.ToSlash(clone) + `","dockerfile":"Dockerfile","target":"api"}},
	  "db":{"build":{"context":"` + filepath.ToSlash(filepath.Join(clone, "db")) + `","dockerfile":"Dockerfile"}}}}`
	st, err := isolate([]byte(raw), "p", clone, 8080, buildMeta{}, nil)
	if err != nil || len(st.built) != 1 || st.built[0] != "api" {
		t.Errorf("built = %+v, err = %v", st, err)
	}
}

// Compose prefers shell variables, an exported DATABASE_URL would point the
// stack at the team's real database.
func TestLiveHidesTheShellEnvironment(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://real")
	t.Setenv("COMPOSE_FILE", "other.yaml")
	t.Setenv("DOCKER_HOST", "unix:///x.sock")
	f := newLive(t, nil)
	runLive(f.env, f.cfg)
	if f.run.env == nil {
		t.Fatal("docker ran with the full environment")
	}
	joined := strings.Join(f.run.env, "\n")
	if strings.Contains(joined, "DATABASE_URL") || strings.Contains(joined, "COMPOSE_FILE") {
		t.Errorf("leaked:\n%s", joined)
	}
	if !strings.Contains(joined, "PATH=") || !strings.Contains(joined, "DOCKER_HOST=") {
		t.Errorf("docker needs these:\n%s", joined)
	}
	for i, c := range f.run.calls {
		if strings.HasPrefix(c, "docker compose -p") && !f.run.clean[i] {
			t.Errorf("full environment: %s", c)
		}
	}
}

func TestLiveCleanupRepeatsUntilNothingIsLeft(t *testing.T) {
	f := newLive(t, nil)
	f.leftovers = 2
	for _, r := range runLive(f.env, f.cfg) {
		if strings.Contains(r.Title, "temporary stack") {
			t.Errorf("warned although the retry worked: %+v", r)
		}
	}
	if n := strings.Count(strings.Join(f.run.calls, "\n"), "down -v --rmi local"); n < 3 {
		t.Errorf("down ran %d times", n)
	}
	f = newLive(t, nil)
	f.leftovers = 1000
	if r := findResult(t, runLive(f.env, f.cfg), "temporary stack"); r.Status != Warn || !strings.Contains(r.Detail, "docker compose -p ferry-audit-test down -v") {
		t.Errorf("result = %+v", r)
	}
}

func TestLiveComposePluginMissingSkips(t *testing.T) {
	f := newLive(t, nil)
	f.run.responses = map[string]fakeResponse{"docker compose version": {err: errors.New("unknown command")}}
	for _, r := range runLive(f.env, f.cfg) {
		if r.Status != Skip || !strings.Contains(r.Detail, "docker compose not found") {
			t.Errorf("result = %+v", r)
		}
	}
}

func TestLiveUpFailureIsOnlyCertainForTheBuild(t *testing.T) {
	cases := []struct {
		stderr string
		want   Status
	}{
		{"container db-1 exited (1)", Warn},
		{"failed to create network: Pool overlaps with other one on this address space", Skip},
		{"lookup registry-1.docker.io: Temporary failure in name resolution\nfailed to solve: x", Skip},
		{"main.go:3: undefined: x\nfailed to solve: process did not complete successfully: exit code: 1", Fail},
	}
	for _, c := range cases {
		f := newLive(t, nil)
		f.upErr = &runError{err: errors.New("exit status 1"), stderr: c.stderr}
		if r := findResult(t, runLive(f.env, f.cfg), "stack starts"); r.Status != c.want {
			t.Errorf("%q: %+v, want %s", c.stderr, r, c.want)
		}
	}
}

func TestLiveComposeErrorDoesNotPrintValues(t *testing.T) {
	f := newLive(t, nil)
	f.configErr = &runError{err: errors.New("exit status 1"), stderr: "time=x level=warning msg=y\ninvalid interpolation format for services.api.environment.X.\nYou may need to escape any $ with another $.\nhunter2$"}
	r := findResult(t, runLive(f.env, f.cfg), "stack starts")
	if strings.Contains(r.Detail, "hunter2") || !strings.Contains(r.Detail, "invalid interpolation") {
		t.Errorf("result = %+v", r)
	}
}

func TestLiveOptionalVariablesNeedNoExample(t *testing.T) {
	base := "# ${LOG_LEVEL} is only mentioned here\nservices:\n  api:\n    build: .\n    ports: ['8080:8080']\n    environment:\n      DIR: '%s'\n"
	for ref, want := range map[string]Status{"${DIR:-}": OK, "${DIR-x}": OK, "${DIR}": Warn, "${DIR:?set it}": Fail, "${API_TOKEN}": Fail} {
		f := newLive(t, map[string]string{".env.example": "", "README.md": "just up", "compose.yaml": strings.Replace(base, "%s", ref, 1)})
		if r := findResult(t, runLive(f.env, f.cfg), "clean clone has"); r.Status != want {
			t.Errorf("%s: %+v, want %s", ref, r, want)
		}
	}
	f := newLive(t, map[string]string{".env.example": "", "README.md": "create a .env with ADMIN_TOKEN"})
	if r := findResult(t, runLive(f.env, f.cfg), "clean clone has"); r.Status != Warn {
		t.Errorf("documented by hand: %+v", r)
	}
}

func TestDockerfileNonrootBaseNeedsNoUser(t *testing.T) {
	for base, want := range map[string]Status{
		"gcr.io/distroless/static-debian13:nonroot": OK,
		"gcr.io/distroless/static-debian13":         Fail,
		"scratch":                                   Fail,
		"alpine:3.22":                               Fail,
		"cgr.dev/chainguard/static:latest":          Warn,
		"${RUNTIME}":                                Warn,
	} {
		dir := newRepo(t, map[string]string{"Dockerfile": "FROM golang:1.26 AS build\nFROM " + base + "\n"})
		if r := findResult(t, checkDockerfile(newEnv(t, dir, nil)), "do not run as root"); r.Status != want {
			t.Errorf("%s: %+v, want %s", base, r, want)
		}
	}
}

func TestDockerfileTrailingDevStageIsNotJudged(t *testing.T) {
	df := "FROM golang:1.26 AS build\nFROM scratch AS api\nUSER 1\nFROM scratch AS payments\nUSER 1\nFROM golang:1.26 AS dev\n"
	dir := newRepo(t, map[string]string{"Dockerfile": df, "compose.yaml": goodCompose, ".dockerignore": "x"})
	for _, r := range checkDockerfile(newEnv(t, dir, nil)) {
		if r.Status != OK {
			t.Errorf("not ok: %+v", r)
		}
	}
}

func TestJustfileAliasesAndImports(t *testing.T) {
	src := strings.Replace(goodJustfile, "logs *args='':", "log:", 1) + "\nalias logs := log\n"
	dir := newRepo(t, map[string]string{"justfile": src})
	summary := &fakeRunner{responses: map[string]fakeResponse{"just --summary": {out: "default lint log test up\n"}}}
	for name, run := range map[string]Runner{"just": summary, "text": nil} {
		if r := checkJustfile(newEnv(t, dir, run)); r[0].Status != OK {
			t.Errorf("alias with %s: %+v", name, r)
		}
	}
	dir = newRepo(t, map[string]string{"justfile": "import 'tools.just'\nup:\n\ttrue\n"})
	if r := checkJustfile(newEnv(t, dir, nil)); r[0].Status != Skip || !strings.Contains(r[0].Detail, "just not found") {
		t.Errorf("import without just: %+v", r)
	}
}

func TestAuthorsSurviveASquashedUpstream(t *testing.T) {
	dir := newRepo(t, nil)
	git(t, dir, "config", "user.name", "bob")
	commit(t, dir, map[string]string{"a": "1"}, "before")
	commit(t, dir, map[string]string{"a": "2"}, "squashed upstream\n\nfix(nix): tip")
	git(t, dir, "config", "user.name", "carol")
	commit(t, dir, map[string]string{"a": "3"}, "after")
	git(t, dir, "config", "user.name", upstreamAuthor)
	commit(t, dir, map[string]string{"a": "4"}, "cherry-picked")

	env := newEnv(t, dir, nil)
	env.releases = []release{{tag: "v0.5.1", commit: strings.Repeat("a", 40), subject: "fix(nix): tip"}}
	if r := findResult(t, checkSubmission(env), "commits per author"); r.Title != "commits per author: bob 2, carol 1" {
		t.Errorf("authors = %q", r.Title)
	}
}

func TestKeyHeaderInDocsIsNoKey(t *testing.T) {
	dir := newRepo(t, map[string]string{"README.md": "just up\n" + privateKeyBlock})
	if r := findResult(t, checkSubmission(newEnv(t, dir, nil)), "private keys"); r.Status != OK {
		t.Errorf("result = %+v", r)
	}
}

func TestHelmWithUndownloadedDependenciesSkips(t *testing.T) {
	dir := newRepo(t, map[string]string{"helm/ferry/Chart.yaml": "name: ferry\ndependencies: [{ name: postgresql }]\n", "helm/values-dev.yaml": "", "helm/values-prod.yaml": ""})
	run := &fakeRunner{handle: func(line string) (fakeResponse, bool) {
		return fakeResponse{err: errors.New("no template")}, strings.HasPrefix(line, "helm ")
	}}
	for _, r := range checkK8s(newEnv(t, dir, run)) {
		if r.Status == Fail || r.Status == Warn {
			t.Errorf("judged: %+v", r)
		}
	}
}

func TestKustomizeErrorHidesLiterals(t *testing.T) {
	run := kustomizeRunner("", "")
	for k := range run.responses {
		run.responses[k] = fakeResponse{err: &runError{err: errors.New("x"), stderr: "error: literal source: literal sources [hunter2secret]: invalid"}}
	}
	r := findResult(t, checkK8s(newEnv(t, kustomizeRepo(t, nil), run)), "overlays render")
	if r.Status != Fail || strings.Contains(r.Detail, "hunter2") {
		t.Errorf("result = %+v", r)
	}
}

func TestTokenSettingsAreNoSecrets(t *testing.T) {
	for name, want := range map[string]bool{"TOKEN_TTL": false, "TOKEN_FILE": false, "ADMIN_TOKEN": true} {
		if got := isLiteralSecret(name, "15m"); got != want {
			t.Errorf("%s = %v", name, got)
		}
	}
}

func TestAuditFindsTheRootFromASubdirectory(t *testing.T) {
	dir := newRepo(t, map[string]string{"README.md": "just up", "cmd/x": ""})
	var out bytes.Buffer
	Audit(context.Background(), Options{Dir: filepath.Join(dir, "cmd"), Runner: newEnv(t, dir, nil).Run}, &out)
	if !strings.Contains(out.String(), "[ok]     "+titleReadme) {
		t.Errorf("README not found from a subdirectory:\n%s", out.String())
	}
}
