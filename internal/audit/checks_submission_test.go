package audit

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Split so this file itself never matches the history scan once teams merge it.
const privateKeyBlock = "-----BEGIN OPENSSH " + "PRIVATE KEY-----\nabc\n"

func TestReadme(t *testing.T) {
	cases := []struct {
		files map[string]string
		want  Status
	}{
		{map[string]string{"x": ""}, Fail},
		{map[string]string{"README.md": "Start with docker."}, Warn},
		{map[string]string{"README.md": "Run `just up`."}, OK},
	}
	for _, c := range cases {
		dir := newRepo(t, c.files)
		r := findResult(t, checkSubmission(newEnv(t, dir, nil)), "README")
		if r.Status != c.want {
			t.Errorf("files %v: %+v, want %s", c.files, r, c.want)
		}
	}
}

func TestTeamFile(t *testing.T) {
	dir := newRepo(t, map[string]string{"README.md": "just up"})
	if r := findResult(t, checkSubmission(newEnv(t, dir, nil)), "TEAM.md"); r.Status != Warn {
		t.Errorf("result = %+v", r)
	}
}

func TestUpstreamMerged(t *testing.T) {
	dir := newRepo(t, map[string]string{"README.md": "just up"})
	first := git(t, dir, "rev-parse", "HEAD")
	commit(t, dir, map[string]string{"a": "b"}, "more")

	env := newEnv(t, dir, nil)
	env.releases = []release{{tag: "v0.5.1", commit: first}}
	if r := findResult(t, checkSubmission(env), "upstream v0.5.1"); r.Status != OK {
		t.Errorf("merged: %+v", r)
	}

	env = newEnv(t, dir, nil)
	env.releases = []release{{tag: "v0.5.1", commit: strings.Repeat("a", 40)}}
	r := findResult(t, checkSubmission(env), "upstream v0.5.1")
	if r.Status != Warn || !strings.Contains(r.Detail, "git merge v0.5.1") {
		t.Errorf("unknown commit: %+v", r)
	}
}

func TestHistoryPrivateKeyFails(t *testing.T) {
	dir := newRepo(t, map[string]string{"README.md": "just up"})
	commit(t, dir, map[string]string{"deploy/key": privateKeyBlock}, "add key")
	sha := git(t, dir, "rev-parse", "--short", "HEAD")
	if err := os.Remove(filepath.Join(dir, "deploy", "key")); err != nil {
		t.Fatal(err)
	}
	commit(t, dir, nil, "remove key")

	r := findResult(t, checkSubmission(newEnv(t, dir, nil)), "private keys")
	if r.Status != Fail || !strings.Contains(r.Detail, sha) || !strings.Contains(r.Detail, "deploy/key") {
		t.Errorf("result = %+v", r)
	}
}

func TestHistoryEnvAndStateFail(t *testing.T) {
	dir := newRepo(t, map[string]string{"README.md": "just up", ".env.example": "A="})
	if r := findResult(t, checkSubmission(newEnv(t, dir, nil)), "state and .env"); r.Status != OK {
		t.Errorf("example only: %+v", r)
	}

	commit(t, dir, map[string]string{".env": "A=1"}, "oops")
	if err := os.Remove(filepath.Join(dir, ".env")); err != nil {
		t.Fatal(err)
	}
	commit(t, dir, nil, "remove env")
	r := findResult(t, checkSubmission(newEnv(t, dir, nil)), "state and .env")
	if r.Status != Fail || !strings.Contains(r.Detail, ".env") {
		t.Errorf("deleted .env: %+v", r)
	}
}

func TestAuthorsInfo(t *testing.T) {
	dir := newRepo(t, map[string]string{"README.md": "just up"})
	for i, name := range []string{"alice", "alice", "bob"} {
		writeFiles(t, dir, map[string]string{"f": strings.Repeat("x", i+1)})
		git(t, dir, "add", "-A")
		cmd := exec.Command("git", "commit", "-q", "-m", "c")
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME="+name, "GIT_AUTHOR_EMAIL="+name+"@example.com",
			"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("commit: %v\n%s", err, out)
		}
	}
	r := findResult(t, checkSubmission(newEnv(t, dir, nil)), "commits per author")
	if r.Status != Info || !strings.Contains(r.Title, "alice 2") || !strings.Contains(r.Title, "bob 1") ||
		strings.Index(r.Title, "alice") > strings.Index(r.Title, "bob") {
		t.Errorf("result = %+v", r)
	}
}

func TestEmptyRepoDoesNotAbort(t *testing.T) {
	dir := newRepo(t, nil)
	var out bytes.Buffer
	code := Audit(context.Background(), Options{Dir: dir, Runner: &fakeRunner{missing: map[string]bool{"just": true, "kubectl": true, "helm": true, "docker": true}}}, &out)
	if code == 2 {
		t.Fatalf("empty repo aborted:\n%s", out.String())
	}
	r := findResult(t, checkSubmission(newEnv(t, dir, nil)), "upstream v0.5.1")
	if r.Status != Warn || !strings.Contains(r.Detail, "no commits yet") {
		t.Errorf("result = %+v", r)
	}
}

func TestAuthorsLeaveOutTheNewestMergedRelease(t *testing.T) {
	dir := newRepo(t, map[string]string{"README.md": "just up"})
	old := git(t, dir, "rev-parse", "HEAD")
	git(t, dir, "config", "user.name", "carol")
	commit(t, dir, map[string]string{"a": "b"}, "team work")

	env := newEnv(t, dir, nil)
	env.releases = []release{{tag: "v0.5.1", commit: strings.Repeat("a", 40)}, {tag: "v0.4.0", commit: old}}
	results := checkSubmission(env)
	if r := findResult(t, results, "commits per author"); r.Title != "commits per author: carol 1" {
		t.Errorf("authors = %q", r.Title)
	}
	if r := findResult(t, results, "upstream v0.5.1"); r.Status != Warn || !strings.Contains(r.Detail, "newest merged release: v0.4.0") {
		t.Errorf("upstream = %+v", r)
	}
}

// A rebased upstream has new commit ids but keeps subject and author.
func TestUpstreamRebasedCountsAsMerged(t *testing.T) {
	dir := newRepo(t, map[string]string{"README.md": "just up"})
	git(t, dir, "config", "user.name", upstreamAuthor)
	commit(t, dir, map[string]string{"flake.nix": "x"}, "fix(nix): last release commit")
	git(t, dir, "config", "user.name", "carol")
	commit(t, dir, map[string]string{"a": "b"}, "team work")

	env := newEnv(t, dir, nil)
	env.releases = []release{{tag: "v0.5.1", commit: strings.Repeat("a", 40), subject: "fix(nix): last release commit"}}
	results := checkSubmission(env)
	if r := findResult(t, results, "upstream v0.5.1"); r.Status != OK {
		t.Errorf("upstream = %+v", r)
	}
	if r := findResult(t, results, "commits per author"); strings.Contains(r.Title, upstreamAuthor) || !strings.Contains(r.Title, "carol 1") {
		t.Errorf("authors = %q", r.Title)
	}
}
