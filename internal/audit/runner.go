package audit

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

type Runner interface {
	Run(ctx context.Context, dir string, name string, args ...string) ([]byte, error)
	LookPath(name string) error
	// WithEnv returns a runner whose commands see only these variables.
	WithEnv(env []string) Runner
}

// ExecRunner inherits the environment unless Env is set.
type ExecRunner struct{ Env []string }

func (ExecRunner) WithEnv(env []string) Runner { return ExecRunner{Env: env} }

// Run returns stdout. On a non-zero exit the error wraps *exec.ExitError and
// carries the first lines of stderr.
func (r ExecRunner) Run(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = r.Env
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		return out, &runError{err: err, stderr: msg}
	}
	return out, nil
}

func (ExecRunner) LookPath(name string) error {
	_, err := exec.LookPath(name)
	return err
}

type runError struct {
	err    error
	stderr string
}

func (e *runError) Error() string {
	if e.stderr == "" {
		return e.err.Error()
	}
	return fmt.Sprintf("%v: %s", e.err, e.stderr)
}

func (e *runError) Unwrap() error { return e.err }

// exitCode returns the exit status of a failed command, or -1 if it did not run.
func exitCode(err error) int {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	return -1
}

// firstLine of a command error, for a one-line detail.
func firstLine(err error) string {
	s := err.Error()
	var re *runError
	if errors.As(err, &re) && re.stderr != "" {
		s = re.stderr
	}
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return s
}
