package audit

import (
	"fmt"
	"regexp"
	"strings"
)

const (
	titleCompose   = "compose.yaml is present"
	titleLiterals  = "secrets are not literals in the compose file"
	titleMigration = "the API starts after the migration finishes"
)

var secretName = regexp.MustCompile(`(?i)password|token|secret`)

func checkCompose(e *Env) []Result {
	cf, err := e.compose()
	switch {
	case err != nil:
		return []Result{
			{Block: Block5, Status: Fail, Title: titleCompose, Detail: err.Error()},
			{Block: Block5, Status: Skip, Title: titleLiterals, Detail: "compose file does not parse"},
			{Block: Block5, Status: Skip, Title: titleMigration, Detail: "compose file does not parse"},
		}
	case cf == nil:
		return []Result{
			{Block: Block5, Status: Fail, Title: titleCompose},
			{Block: Block5, Status: Skip, Title: titleLiterals, Detail: "no compose file"},
			{Block: Block5, Status: Skip, Title: titleMigration, Detail: "no compose file"},
		}
	}
	results := []Result{{Block: Block5, Status: OK, Title: titleCompose}}

	var literals []string
	for _, n := range cf.sortedNames() {
		for k, v := range cf.Services[n].Environment {
			if isLiteralSecret(k, v) {
				literals = append(literals, fmt.Sprintf("%s: service %s sets %s to a literal", cf.Path, n, k))
			}
		}
	}
	lit := Result{Block: Block5, Status: OK, Title: titleLiterals}
	if len(literals) > 0 {
		lit.Status = Warn
		lit.Detail = strings.Join(literals, "\n")
	}
	results = append(results, lit)

	mig := Result{Block: Block5, Status: OK, Title: titleMigration}
	migrates := false
	for _, svc := range cf.Services {
		migrates = migrates || migrateWord.MatchString(svc.commandLine())
	}
	api, found := cf.apiService()
	switch {
	case !migrates:
		mig.Status, mig.Detail = Warn, "no service in "+cf.Path+" runs migrate"
	case !found:
		mig.Status, mig.Detail = Warn, "could not tell which service in "+cf.Path+" is the API"
	case !migrateWord.MatchString(api.commandLine()) && !cf.waitsForMigration(api.Name, map[string]bool{}):
		mig.Status = Warn
		mig.Detail = fmt.Sprintf("service %s does not wait for the migration with condition: service_completed_successfully", api.Name)
	}
	return append(results, mig)
}

var (
	justAlias  = regexp.MustCompile(`^\s*alias\s+([A-Za-z_][A-Za-z0-9_-]*)\s*:=`)
	justImport = regexp.MustCompile(`^\s*(import|mod)\??\s`)
)

var justTarget = regexp.MustCompile(`^@?([A-Za-z_][A-Za-z0-9_-]*)\b[^:]*:`)

func checkJustfile(e *Env) []Result {
	title := "justfile has the targets up, test, lint and logs"
	name := ""
	for _, n := range []string{"justfile", "Justfile", ".justfile"} {
		if e.exists(n) {
			name = n
			break
		}
	}
	if name == "" {
		return []Result{{Block: Block5, Status: Fail, Title: title, Detail: "no justfile"}}
	}
	src, _ := e.readFile(name)
	have := map[string]bool{}
	imports := false
	for _, line := range strings.Split(string(src), "\n") {
		// just --summary leaves aliases out.
		if m := justAlias.FindStringSubmatch(line); m != nil {
			have[m[1]] = true
		}
		imports = imports || justImport.MatchString(line)
	}
	summary := false
	if e.Run.LookPath("just") == nil {
		if out, err := e.Run.Run(e.Ctx, e.Dir, "just", "--summary"); err == nil {
			summary = true
			for _, t := range strings.Fields(string(out)) {
				have[t] = true
			}
		}
	}
	if !summary {
		for _, line := range strings.Split(string(src), "\n") {
			if strings.Contains(line, ":=") {
				continue
			}
			if m := justTarget.FindStringSubmatch(line); m != nil {
				have[m[1]] = true
			}
		}
	}
	var missing []string
	for _, t := range []string{"up", "test", "lint", "logs"} {
		if !have[t] {
			missing = append(missing, t)
		}
	}
	if len(missing) > 0 && !summary && imports {
		return []Result{{Block: Block5, Status: Skip, Title: title, Detail: "just not found, and the justfile imports other files"}}
	}
	if len(missing) > 0 {
		return []Result{{Block: Block5, Status: Fail, Title: title, Detail: "missing: " + strings.Join(missing, ", ")}}
	}
	return []Result{{Block: Block5, Status: OK, Title: title}}
}

func checkEnvFiles(e *Env) []Result {
	tracked := Result{Block: Block5, Status: OK, Title: ".env is not tracked by git"}
	if e.isTracked(".env") {
		tracked.Status = Fail
		tracked.Detail = "git rm --cached .env and add it to .gitignore"
	}
	example := Result{Block: Block5, Status: OK, Title: ".env.example is present"}
	if !e.exists(".env.example") {
		example.Status = Warn
	}
	return []Result{tracked, example}
}

func checkStagesAndTargets(e *Env) []Result {
	title := "API and payment service are built from named stages chosen by target"
	src, ok := e.readFile("Dockerfile")
	cf, err := e.compose()
	if !ok || cf == nil || err != nil {
		return []Result{{Block: Block6, Status: Skip, Title: title, Detail: "needs a Dockerfile and a compose file"}}
	}
	named := map[string]bool{}
	for _, s := range parseDockerfile(string(src)) {
		if s.Name != "" {
			named[strings.ToLower(s.Name)] = true
		}
	}
	targets := map[string]bool{}
	for _, t := range e.composeTargets() {
		if named[strings.ToLower(t)] {
			targets[t] = true
		}
	}
	if len(targets) < 2 {
		return []Result{{Block: Block6, Status: Warn, Title: title,
			Detail: fmt.Sprintf("%d build target(s) in %s match a Dockerfile stage, expected two", len(targets), cf.Path)}}
	}
	return []Result{{Block: Block6, Status: OK, Title: title}}
}
