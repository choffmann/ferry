package audit

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// newRepo writes files into a fresh git repository and commits them. A key
// ending in " +x" is written executable, the suffix is not part of the path.
func newRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	git(t, dir, "init", "-q", "-b", "main")
	git(t, dir, "config", "user.name", "Test")
	git(t, dir, "config", "user.email", "test@example.com")
	git(t, dir, "config", "commit.gpgsign", "false")
	if len(files) > 0 {
		commit(t, dir, files, "initial")
	}
	return dir
}

func commit(t *testing.T, dir string, files map[string]string, msg string) {
	t.Helper()
	writeFiles(t, dir, files)
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-q", "--allow-empty", "-m", msg)
}

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		mode := os.FileMode(0o644)
		if strings.HasSuffix(name, " +x") {
			name = strings.TrimSuffix(name, " +x")
			mode = 0o755
		}
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
	}
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

type fakeResponse struct {
	out string
	err error
}

// fakeRunner answers commands by their joined command line and passes git
// through to the real binary, so the fixtures stay real repositories.
type fakeRunner struct {
	responses map[string]fakeResponse
	missing   map[string]bool
	handle    func(line string) (fakeResponse, bool)
	calls     []string
	dirs      []string
}

func (f *fakeRunner) Run(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	line := strings.Join(append([]string{name}, args...), " ")
	f.calls = append(f.calls, line)
	f.dirs = append(f.dirs, dir)
	if r, ok := f.responses[line]; ok {
		return []byte(r.out), r.err
	}
	if f.handle != nil {
		if r, ok := f.handle(line); ok {
			return []byte(r.out), r.err
		}
	}
	if name == "git" {
		return ExecRunner{}.Run(ctx, dir, name, args...)
	}
	return nil, errors.New("fakeRunner: unexpected command: " + line)
}

func (f *fakeRunner) LookPath(name string) error {
	if f.missing[name] {
		return exec.ErrNotFound
	}
	return nil
}

func newEnv(t *testing.T, dir string, r Runner) *Env {
	t.Helper()
	if r == nil {
		r = &fakeRunner{missing: map[string]bool{"just": true, "kubectl": true, "helm": true, "docker": true}}
	}
	return &Env{Ctx: context.Background(), Dir: dir, Run: r}
}

func findResult(t *testing.T, results []Result, titlePart string) Result {
	t.Helper()
	for _, r := range results {
		if strings.Contains(r.Title, titlePart) {
			return r
		}
	}
	t.Fatalf("no result with %q in %v", titlePart, results)
	return Result{}
}
