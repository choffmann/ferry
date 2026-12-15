package audit

import (
	"fmt"
	"strings"
)

type release struct{ tag, commit, subject string }

// upstreamReleases, newest first. Comparing against commits instead of tags
// works without fetching upstream. The first entry is the one teams need.
var upstreamReleases = []release{
	{tag: "v0.5.1", commit: "95033957d320b69ca3f352d561f61472e9bb2be6",
		subject: "fix(nix): add go to the dev shell without overriding nixpkgs"},
	{tag: "v0.5.0", commit: "8fb5e378f8a5cd967da90eec9f28aca579082827"},
	{tag: "v0.4.2", commit: "3c073da37a9de3c0021cf721e6d4702d5da44519"},
	{tag: "v0.4.1", commit: "6600657ad79909293c660d36c400ead03d220301"},
	{tag: "v0.4.0", commit: "9d0cd555a81f1c2e0383bcb7f3885e56958247f2"},
	{tag: "v0.3.0", commit: "2299b5ca879c1dc1b4f29880af1d6aa980f7bbb3"},
	{tag: "v0.2.0", commit: "fd21f30ebf1e20a1d361e66675a156a11421529a"},
	{tag: "v0.1.1", commit: "75ca951f164159f85d0ea03aa5b86dc4d6b32d52"},
	{tag: "v0.1.0", commit: "6add0212b9b0f24f9edd5e8111b709e3b6f9d3db"},
	{tag: "v0.0.0", commit: "a229874a474c00410ebb8763d9d87bfe56995a8e"},
}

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

	releases := e.releases
	if releases == nil {
		releases = upstreamReleases
	}
	var newest release
	for _, r := range releases {
		if _, err := e.Run.Run(e.Ctx, e.Dir, "git", "merge-base", "--is-ancestor", r.commit, "HEAD"); err == nil {
			newest = r
			break
		}
		if sha := e.rebased(r); sha != "" {
			newest = r
			newest.commit = sha
			break
		}
	}
	merged := Result{Block: Submission, Status: OK, Title: titleUpstream}
	if newest.tag != releases[0].tag {
		merged.Status = Warn
		merged.Detail = "git fetch upstream --tags && git merge v0.5.1"
		if newest.tag != "" {
			merged.Detail = "newest merged release: " + newest.tag + "\n" + merged.Detail
		}
	}

	keys := e.historyResult(titleKeys, "-G"+privateKeyRegex)
	state := e.historyResult(titleStateEnv, "--diff-filter=A", "--",
		":(glob)**/.env", ":(glob)**/terraform.tfstate*", ":(glob)**/id_ops")

	results := []Result{merged, keys, state}
	if authors := e.authors(newest.commit); authors != "" {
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

// rebased finds a release whose commits were rewritten on the way into the
// team repository: the ids differ, the content is there.
func (e *Env) rebased(r release) string {
	if r.subject == "" {
		return ""
	}
	out, err := e.Run.Run(e.Ctx, e.Dir, "git", "log", "-1", "--format=%H", "--fixed-strings", "--grep="+r.subject, "HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// authors leaves out the upstream history and its author, who would lead the
// list otherwise.
func (e *Env) authors(upstream string) string {
	args := []string{"shortlog", "-sn", "--no-merges", "HEAD"}
	lecturer := ""
	if upstream != "" {
		args = append(args, "^"+upstream)
		if out, err := e.Run.Run(e.Ctx, e.Dir, "git", "log", "-1", "--format=%an", upstream); err == nil {
			lecturer = strings.TrimSpace(string(out))
		}
	}
	out, err := e.Run.Run(e.Ctx, e.Dir, "git", args...)
	if err != nil {
		return ""
	}
	var parts []string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if n, name, ok := strings.Cut(strings.TrimSpace(line), "\t"); ok && name != lecturer {
			parts = append(parts, name+" "+n)
		}
	}
	return strings.Join(parts, ", ")
}
