package audit

import (
	"fmt"
	"strings"
)

// releaseV051 is the last feature release of the semester. Comparing against
// the commit instead of the tag works without fetching upstream.
const releaseV051 = "95033957d320b69ca3f352d561f61472e9bb2be6"

const (
	titleReadme     = "README describes the start with just up"
	titleTeam       = "TEAM.md is present"
	titleUpstream   = "upstream v0.5.1 is merged"
	titleKeys       = "no private keys in the git history"
	titleStateEnv   = "no OpenTofu state and .env in the git history"
	maxHistoryHits  = 3
	privateKeyRegex = "-----BEGIN [A-Z ]*PRIVATE KEY-----"
)

func checkSubmission(e *Env) []Result {
	readme := Result{Block: Submission, Status: OK, Title: titleReadme}
	if src, ok := e.readFile("README.md"); !ok {
		readme.Status = Fail
		readme.Detail = "README.md is missing"
	} else if !strings.Contains(string(src), "just up") {
		readme.Status = Warn
		readme.Detail = "README.md does not mention just up"
	}
	team := Result{Block: Submission, Status: OK, Title: titleTeam}
	if !e.exists("TEAM.md") {
		team.Status = Warn
	}
	return append([]Result{readme, team}, e.gitHistory()...)
}

func (e *Env) gitHistory() []Result {
	if _, err := e.Run.Run(e.Ctx, e.Dir, "git", "rev-parse", "--verify", "-q", "HEAD^{commit}"); err != nil {
		var out []Result
		for _, title := range []string{titleUpstream, titleKeys, titleStateEnv} {
			out = append(out, Result{Block: Submission, Status: Warn, Title: title, Detail: "no commits yet"})
		}
		return out
	}

	upstream := e.upstreamCommit
	if upstream == "" {
		upstream = releaseV051
	}
	merged := Result{Block: Submission, Status: OK, Title: titleUpstream}
	if _, err := e.Run.Run(e.Ctx, e.Dir, "git", "merge-base", "--is-ancestor", upstream, "HEAD"); err != nil {
		merged.Status = Warn
		merged.Detail = "git fetch upstream --tags && git merge v0.5.1"
	}

	keys := e.historyResult(titleKeys, "-G"+privateKeyRegex)
	state := e.historyResult(titleStateEnv, "--diff-filter=A", "--",
		":(glob)**/.env", ":(glob)**/terraform.tfstate*", ":(glob)**/id_ops")

	results := []Result{merged, keys, state}
	if authors := e.authors(upstream); authors != "" {
		results = append(results, Result{Block: Submission, Status: Info, Title: "commits per author: " + authors})
	}
	return results
}

func (e *Env) historyResult(title string, filter ...string) Result {
	r := Result{Block: Submission, Status: OK, Title: title}
	hits, err := e.historyHits(filter...)
	if err != nil {
		r.Status = Warn
		r.Detail = "git log failed: " + firstLine(err)
		return r
	}
	if len(hits) == 0 {
		return r
	}
	r.Status = Fail
	shown := hits
	if len(shown) > maxHistoryHits {
		shown = shown[:maxHistoryHits]
	}
	r.Detail = strings.Join(shown, "\n")
	if len(hits) > len(shown) {
		r.Detail += fmt.Sprintf("\nand %d more", len(hits)-len(shown))
	}
	r.Detail += "\na deleted file stays readable in the history: rotate the secret"
	return r
}

// historyHits returns "<commit> <path>" for every file the log filter selects,
// over all branches.
func (e *Env) historyHits(filter ...string) ([]string, error) {
	args := append([]string{"log", "--all", "--format=commit %h", "--name-only"}, filter...)
	out, err := e.Run.Run(e.Ctx, e.Dir, "git", args...)
	if err != nil {
		return nil, err
	}
	var hits []string
	commit := ""
	for _, line := range strings.Split(string(out), "\n") {
		if sha, ok := strings.CutPrefix(line, "commit "); ok {
			commit = sha
		} else if line != "" {
			hits = append(hits, commit+" "+line)
		}
	}
	return hits, nil
}

// authors leaves out the upstream history, otherwise the lecturer leads the list.
func (e *Env) authors(upstream string) string {
	out, err := e.Run.Run(e.Ctx, e.Dir, "git", "shortlog", "-sn", "--no-merges", "HEAD", "^"+upstream)
	if err != nil {
		if out, err = e.Run.Run(e.Ctx, e.Dir, "git", "shortlog", "-sn", "--no-merges", "HEAD"); err != nil {
			return ""
		}
	}
	var parts []string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		n, name, ok := strings.Cut(strings.TrimSpace(line), "\t")
		if ok {
			parts = append(parts, name+" "+n)
		}
	}
	return strings.Join(parts, ", ")
}
