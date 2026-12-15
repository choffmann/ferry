// Package audit checks a team repository against the lab criteria of the
// semester and reports what it finds, grouped by block.
package audit

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"strings"
)

type Status int

const (
	OK Status = iota
	Warn
	Fail
	Skip
	Manual
	Info
)

func (s Status) String() string {
	return [...]string{"ok", "warn", "fail", "skip", "manual", "info"}[s]
}

type Block int

const (
	Block2     Block = 2
	Block3     Block = 3
	Block4     Block = 4
	Block5     Block = 5
	Block6     Block = 6
	Block7     Block = 7
	Block8     Block = 8
	Block9     Block = 9
	Block10    Block = 10
	Block11    Block = 11
	Submission Block = 99
)

var blockTitles = map[Block]string{
	Block2:     "Block 2 · Shell",
	Block3:     "Block 3 · Git",
	Block4:     "Block 4 · Container",
	Block5:     "Block 5 · Compose",
	Block6:     "Block 6 · CI/CD",
	Block7:     "Block 7 · Infrastructure as Code",
	Block8:     "Block 8 · Kubernetes",
	Block9:     "Block 9 · Kubernetes apps",
	Block10:    "Block 10 · Kustomize and Helm",
	Block11:    "Block 11 · GitOps",
	Submission: "Submission",
}

func (b Block) Title() string { return blockTitles[b] }

type Result struct {
	Block  Block
	Status Status
	Title  string
	Detail string
}

type Check func(*Env) []Result

// Env is what every check sees. Cached fields are filled lazily by the
// helpers that own them.
type Env struct {
	Ctx  context.Context
	Dir  string
	Run  Runner
	Live bool

	tracked    []trackedFile
	trackedErr error
	trackedOK  bool

	composeFile   *composeFile
	composeErr    error
	composeLoaded bool

	releases []release // nil means upstreamReleases
}

type Options struct {
	Dir     string
	Live    bool
	Runner  Runner
	Color   bool
	Version string
}

var catalog = []Check{
	checkWaitScript,
	checkDockerfile,
	checkCompose,
	checkJustfile,
	checkEnvFiles,
	checkStagesAndTargets,
	checkWorkflows,
	checkInfra,
	checkK8s,
	checkCluster,
	checkArgo,
	checkSubmission,
	checkLive,
	checkManual,
}

func Audit(ctx context.Context, opts Options, out io.Writer) int {
	dir, err := filepath.Abs(opts.Dir)
	if err != nil {
		fmt.Fprintln(out, "error:", err)
		return 2
	}
	if opts.Runner == nil {
		opts.Runner = ExecRunner{}
	}
	root, err := opts.Runner.Run(ctx, dir, "git", "rev-parse", "--show-toplevel")
	if err != nil {
		fmt.Fprintf(out, "error: %s is not a git repository\n", dir)
		return 2
	}
	dir = filepath.FromSlash(strings.TrimSpace(string(root)))
	env := &Env{Ctx: ctx, Dir: dir, Run: opts.Runner, Live: opts.Live}

	var results []Result
	for _, check := range catalog {
		results = append(results, check(env)...)
	}

	version := opts.Version
	if version == "" {
		version = "dev"
	}
	render(out, fmt.Sprintf("ferry audit %s · %s", version, dir), results, opts.Color)

	for _, r := range results {
		if r.Status == Fail {
			return 1
		}
	}
	return 0
}
