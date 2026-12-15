package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime/debug"

	"github.com/choffmann/ferry/internal/audit"
	"github.com/choffmann/ferry/internal/obs"
)

var auditFunc = audit.Audit

func runAudit(ctx context.Context, args []string, stdout io.Writer) int {
	fs := flag.NewFlagSet("audit", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	live := fs.Bool("live", false, "also start the compose stack in a temporary clone and probe it")
	dir := fs.String("dir", ".", "repository to check")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "audit: unexpected argument %q\n", fs.Arg(0))
		return 2
	}
	if *live {
		fmt.Fprintln(os.Stderr, "building and starting the stack in a temporary clone, this can take a few minutes")
	}
	return auditFunc(ctx, audit.Options{
		Dir:     *dir,
		Live:    *live,
		Runner:  audit.ExecRunner{},
		Color:   isTerminal(stdout),
		Version: auditVersion(),
	}, stdout)
}

// auditVersion prefers the ldflags stamp. `go run …@v0.5.2` sets no ldflags
// but records the module version in the build info.
func auditVersion() string {
	if v := obs.Version().Version; v != "" {
		return v
	}
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
		return bi.Main.Version
	}
	return "dev"
}

func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}
