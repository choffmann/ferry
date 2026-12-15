package main

import (
	"bytes"
	"context"
	"io"
	"testing"

	"github.com/choffmann/ferry/internal/audit"
)

func TestRunAuditParsesFlags(t *testing.T) {
	saved := auditFunc
	t.Cleanup(func() { auditFunc = saved })
	var got audit.Options
	auditFunc = func(_ context.Context, opts audit.Options, _ io.Writer) int {
		got = opts
		return 0
	}

	code := runAudit(context.Background(), []string{"--dir", "/some/repo", "--live"}, &bytes.Buffer{})
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	if got.Dir != "/some/repo" || !got.Live {
		t.Errorf("options = %+v", got)
	}
}

func TestRunAuditDefaultsToCurrentDirectory(t *testing.T) {
	saved := auditFunc
	t.Cleanup(func() { auditFunc = saved })
	var got audit.Options
	auditFunc = func(_ context.Context, opts audit.Options, _ io.Writer) int {
		got = opts
		return 0
	}
	runAudit(context.Background(), nil, &bytes.Buffer{})
	if got.Dir != "." || got.Live {
		t.Errorf("options = %+v", got)
	}
}
