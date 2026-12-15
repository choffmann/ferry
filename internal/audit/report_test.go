package audit

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestRenderGroupsByBlockInSemesterOrder(t *testing.T) {
	var out bytes.Buffer
	render(&out, "hdr", []Result{
		{Block: Submission, Status: OK, Title: "readme"},
		{Block: Block5, Status: OK, Title: "compose first"},
		{Block: Block2, Status: OK, Title: "wait"},
		{Block: Block5, Status: OK, Title: "compose second"},
	}, false)
	s := out.String()
	b2 := strings.Index(s, "Block 2 · Shell")
	b5 := strings.Index(s, "Block 5 · Compose")
	sub := strings.Index(s, "Submission")
	if b2 < 0 || b5 < b2 || sub < b5 {
		t.Fatalf("blocks out of order:\n%s", s)
	}
	if strings.Index(s, "compose first") > strings.Index(s, "compose second") {
		t.Errorf("order inside a block changed:\n%s", s)
	}
}

func TestRenderShowsDetailIndentedUnderWarnAndFail(t *testing.T) {
	var out bytes.Buffer
	render(&out, "hdr", []Result{
		{Block: Block4, Status: Fail, Title: "x", Detail: "Dockerfile:3"},
		{Block: Block4, Status: OK, Title: "y", Detail: "hidden"},
	}, false)
	s := out.String()
	if !strings.Contains(s, "  [fail]   x\n           Dockerfile:3\n") {
		t.Errorf("detail not indented under fail:\n%q", s)
	}
	if strings.Contains(s, "hidden") {
		t.Errorf("detail of ok was printed:\n%s", s)
	}
}

func TestRenderSummaryCountsAllButInfo(t *testing.T) {
	var out bytes.Buffer
	render(&out, "hdr", []Result{
		{Block: Block2, Status: OK, Title: "a"},
		{Block: Block2, Status: OK, Title: "b"},
		{Block: Block2, Status: Warn, Title: "c"},
		{Block: Block2, Status: Fail, Title: "d"},
		{Block: Block2, Status: Skip, Title: "e"},
		{Block: Block2, Status: Manual, Title: "f"},
		{Block: Block2, Status: Info, Title: "g"},
	}, false)
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if got := lines[len(lines)-1]; got != "2 ok · 1 warn · 1 fail · 1 skip · 1 manual" {
		t.Errorf("summary = %q", got)
	}
}

func TestRenderNoColorWithoutTerminal(t *testing.T) {
	var out bytes.Buffer
	render(&out, "hdr", []Result{{Block: Block2, Status: Fail, Title: "a"}}, false)
	if strings.Contains(out.String(), "\x1b[") {
		t.Errorf("escape sequence without color:\n%q", out.String())
	}
}

func TestAuditExitCodes(t *testing.T) {
	saved := catalog
	t.Cleanup(func() { catalog = saved })
	dir := newRepo(t, map[string]string{"README.md": "x"})

	catalog = []Check{func(*Env) []Result { return []Result{{Block: Block2, Status: OK, Title: "fine"}} }}
	if code := Audit(context.Background(), Options{Dir: dir, Runner: ExecRunner{}}, &bytes.Buffer{}); code != 0 {
		t.Errorf("only ok: exit %d, want 0", code)
	}

	catalog = append(catalog, func(*Env) []Result { return []Result{{Block: Block4, Status: Fail, Title: "bad"}} })
	if code := Audit(context.Background(), Options{Dir: dir, Runner: ExecRunner{}}, &bytes.Buffer{}); code != 1 {
		t.Errorf("one fail: exit %d, want 1", code)
	}

	var out bytes.Buffer
	if code := Audit(context.Background(), Options{Dir: t.TempDir(), Runner: ExecRunner{}}, &out); code != 2 {
		t.Errorf("no repo: exit %d, want 2", code)
	}
	if !strings.Contains(out.String(), "not a git repository") {
		t.Errorf("no repo message missing:\n%s", out.String())
	}
}
