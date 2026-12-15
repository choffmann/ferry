package audit

import (
	"fmt"
	"io/fs"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	titleCluster    = "kind and Traefik configuration are present under cluster/"
	titlePostgres   = "Postgres runs with a persistent volume claim"
	titleProbes     = "ferry-api has readiness and liveness probes"
	titleNoLiterals = "no literal secrets in the workloads"
	titleKustomize  = "overlays render with kubectl kustomize"
	titleHelmLint   = "helm lint passes for dev and prod"
	titleSeed       = "seed data exists only in dev"
	titleOverlays   = "overlays only hold kustomizations and patches"
	titleApps       = "Argo CD Applications for dev and prod are present"
	titleAppPaths   = "Argo CD source paths are existing directories"
)

func checkCluster(e *Env) []Result {
	var missing []string
	for _, f := range []string{"cluster/kind.yaml", "cluster/traefik-values.yaml"} {
		if !e.exists(f) {
			missing = append(missing, f)
		}
	}
	if len(missing) > 0 {
		return []Result{{Block: Block9, Status: Fail, Title: titleCluster, Detail: "missing: " + strings.Join(missing, ", ")}}
	}
	return []Result{{Block: Block9, Status: OK, Title: titleCluster}}
}

func checkK8s(e *Env) []Result {
	if !e.isDir("k8s") && !e.isDir("helm") {
		return append([]Result{{Block: Block10, Status: Fail, Title: "manifests are present under k8s/ or helm/"}},
			skipAll("no manifests", titlePostgres, titleProbes, titleNoLiterals, titleKustomize, titleHelmLint, titleSeed, titleOverlays)...)
	}

	path, why := e.chosenPath()
	results := []Result{{Block: Block10, Status: Info, Title: fmt.Sprintf("deployment path: %s (%s)", path, why)}}
	if path != pathUnknown {
		return append(results, e.checkPath(path)...)
	}

	// Either path may be the abandoned one, so neither can fail the audit.
	for _, p := range []deployPath{pathKustomize, pathHelm} {
		for _, r := range e.checkPath(p) {
			if r.Status == Skip && strings.HasSuffix(r.Detail, "not chosen") {
				continue
			}
			if r.Status == Fail {
				r.Status = Warn
			}
			r.Title = p.String() + ": " + r.Title
			results = append(results, r)
		}
	}
	return results
}

func skipAll(reason string, titles ...string) []Result {
	var out []Result
	for _, t := range titles {
		out = append(out, Result{Block: k8sBlock(t), Status: Skip, Title: t, Detail: reason})
	}
	return out
}

func k8sBlock(title string) Block {
	switch title {
	case titlePostgres:
		return Block8
	case titleProbes, titleNoLiterals:
		return Block9
	}
	return Block10
}

// plainManifests reads every object under k8s/ as written, for repositories
// that have not moved to overlays yet.
func (e *Env) plainManifests() []object {
	var out []object
	_ = filepath.WalkDir(filepath.Join(e.Dir, "k8s"), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasPrefix(filepath.Ext(p), ".y") {
			return nil
		}
		rel, _ := filepath.Rel(e.Dir, p)
		src, _ := e.readFile(filepath.ToSlash(rel))
		objs, _ := parseObjects(src)
		out = append(out, objs...)
		return nil
	})
	return out
}

func (e *Env) checkPath(p deployPath) []Result {
	if p == pathKustomize {
		var missing []string
		for _, dir := range []string{"k8s/overlays/dev", "k8s/overlays/prod"} {
			if !e.isDir(dir) {
				missing = append(missing, dir)
			}
		}
		if len(missing) > 0 {
			objs := e.plainManifests()
			results := []Result{{Block: Block10, Status: Fail, Title: titleKustomize, Detail: "missing: " + strings.Join(missing, ", ")},
				postgresResult(objs), probesResult(objs), literalsResult(objs)}
			results = append(results, skipAll("helm/ not chosen", titleHelmLint)...)
			return append(results, skipAll("needs both overlays", titleSeed, titleOverlays)...)
		}
	}

	devObjs, devSkip, devErr := e.render(p, "dev")
	prodObjs, prodSkip, prodErr := e.render(p, "prod")

	var results []Result
	if p == pathKustomize {
		results = append(results, renderResult(titleKustomize, devSkip, devErr, prodErr), e.overlayResult())
		results = append(results, skipAll("helm/ not chosen", titleHelmLint)...)
	} else {
		results = append(results, skipAll("k8s/ not chosen", titleKustomize, titleOverlays)...)
		results = append(results, e.lintResult())
	}

	// prod is what gets graded, dev is the fallback while prod is broken.
	objs, reason := prodObjs, prodSkip
	if prodErr != nil {
		objs, reason = devObjs, devSkip
		if devErr != nil {
			reason = "manifests do not render"
			if p == pathHelm {
				reason += ": " + devErr.Error()
			}
		}
	}
	if reason != "" {
		results = append(results, skipAll(reason, titlePostgres, titleProbes, titleNoLiterals)...)
	} else {
		results = append(results, postgresResult(objs), probesResult(objs), literalsResult(objs))
	}

	seed := Result{Block: Block10, Status: OK, Title: titleSeed}
	switch {
	case devSkip != "" || prodSkip != "":
		seed.Status, seed.Detail = Skip, devSkip
	case devErr != nil || prodErr != nil:
		seed.Status, seed.Detail = Skip, "needs both environments to render"
	case !seeds(devObjs):
		seed.Status, seed.Detail = Warn, "no job or init container in dev runs seed"
	case seeds(prodObjs):
		seed.Status, seed.Detail = Warn, "prod runs seed as well"
	}
	return append(results, seed)
}

func renderResult(title, skip string, errs ...error) Result {
	r := Result{Block: Block10, Status: OK, Title: title}
	if skip != "" {
		r.Status, r.Detail = Skip, skip
		return r
	}
	var lines []string
	for _, err := range errs {
		if err != nil {
			lines = append(lines, err.Error())
		}
	}
	if len(lines) > 0 {
		r.Status, r.Detail = Fail, strings.Join(lines, "\n")
	}
	return r
}

func (e *Env) lintResult() Result {
	r := Result{Block: Block10, Status: OK, Title: titleHelmLint}
	if e.Run.LookPath("helm") != nil {
		r.Status, r.Detail = Skip, "helm not found"
		return r
	}
	if e.chartNeedsDownload() {
		r.Status, r.Detail = Skip, chartDownload
		return r
	}
	var lines []string
	for _, env := range []string{"dev", "prod"} {
		values := "helm/values-" + env + ".yaml"
		out, err := e.Run.Run(e.Ctx, e.Dir, "helm", "lint", "helm/ferry", "-f", values)
		if err == nil {
			continue
		}
		before := len(lines)
		for _, line := range strings.Split(string(out), "\n") {
			if strings.Contains(line, "[ERROR]") {
				lines = append(lines, env+": "+strings.TrimSpace(line))
			}
		}
		if len(lines) == before {
			lines = append(lines, env+": "+firstLine(err))
		}
	}
	if len(lines) > 0 {
		r.Status, r.Detail = Fail, strings.Join(lines, "\n")
	}
	return r
}

func (e *Env) overlayResult() Result {
	r := Result{Block: Block10, Status: OK, Title: titleOverlays}
	var full []string
	root := filepath.Join(e.Dir, "k8s", "overlays")
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasPrefix(filepath.Ext(p), ".y") {
			return nil
		}
		rel, _ := filepath.Rel(e.Dir, p)
		rel = filepath.ToSlash(rel)
		src, _ := e.readFile(rel)
		objs, _ := parseObjects(src)
		for _, o := range objs {
			// A patch has no reason to repeat the selector.
			if kindOf(o) == "Deployment" && at(o, "spec", "selector") != nil && len(containers(o, "containers")) > 0 {
				full = append(full, rel)
			}
		}
		return nil
	})
	if len(full) > 0 {
		r.Status, r.Detail = Warn, "full Deployment in "+strings.Join(full, ", ")
	}
	return r
}

func postgresResult(objs []object) Result {
	r := Result{Block: Block8, Status: OK, Title: titlePostgres}
	found := false
	for _, o := range objs {
		isPostgres := false
		for _, c := range containers(o, "containers") {
			isPostgres = isPostgres || strings.Contains(str(c["image"]), "postgres")
		}
		if !isPostgres {
			continue
		}
		found = true
		if list, ok := at(o, "spec", "volumeClaimTemplates").([]any); ok && len(list) > 0 {
			return r
		}
		volumes, _ := podSpec(o)["volumes"].([]any)
		for _, v := range volumes {
			if at(v, "persistentVolumeClaim") != nil {
				return r
			}
		}
	}
	r.Status = Fail
	r.Detail = "no workload with a postgres image"
	if found {
		r.Detail = "the postgres workload mounts no persistentVolumeClaim"
	}
	return r
}

func probesResult(objs []object) Result {
	r := Result{Block: Block9, Status: OK, Title: titleProbes}
	var api object
	for _, o := range objs {
		if kindOf(o) != "Deployment" {
			continue
		}
		n := nameOf(o)
		if n == "ferry-api" || (api == nil && (strings.HasSuffix(n, "-api") || n == "api")) {
			api = o
		}
	}
	if api == nil {
		r.Status, r.Detail = Warn, "no Deployment named ferry-api found"
		return r
	}
	var missing []string
	for _, probe := range []string{"readinessProbe", "livenessProbe"} {
		has := false
		for _, c := range containers(api, "containers") {
			has = has || c[probe] != nil
		}
		if !has {
			missing = append(missing, probe)
		}
	}
	if len(missing) > 0 {
		r.Status, r.Detail = Fail, nameOf(api)+" has no "+strings.Join(missing, " and no ")
	}
	return r
}

// urlPassword finds user:password@ unless the password is a $(VAR) reference.
var urlPassword = regexp.MustCompile(`://[^:/@\s]+:[^@$\s]+@`)

// Settings about a secret, not the secret.
var secretSetting = regexp.MustCompile(`(?i)_(file|path|ttl|name|length|expiry)$`)

func isLiteralSecret(name, value string) bool {
	if value == "" {
		return false
	}
	if urlPassword.MatchString(value) {
		return true
	}
	return secretName.MatchString(name) && !secretSetting.MatchString(name) && !strings.Contains(value, "$")
}

func literalsResult(objs []object) Result {
	r := Result{Block: Block9, Status: OK, Title: titleNoLiterals}
	var hits []string
	for _, o := range objs {
		for _, c := range allContainers(o) {
			env, _ := c["env"].([]any)
			for _, item := range env {
				name := str(at(item, "name"))
				value := at(item, "value")
				if value != nil && isLiteralSecret(name, fmt.Sprint(value)) {
					hits = append(hits, fmt.Sprintf("%s/%s: %s is set as a literal value", kindOf(o), nameOf(o), name))
				}
			}
		}
	}
	if len(hits) > 0 {
		r.Status, r.Detail = Fail, strings.Join(hits, "\n")
	}
	return r
}

var seedWord = regexp.MustCompile(`\bseed\b`)

func seeds(objs []object) bool {
	for _, o := range objs {
		for _, c := range allContainers(o) {
			line := strings.Join(append(stringList(c["command"]), stringList(c["args"])...), " ")
			if seedWord.MatchString(line) {
				return true
			}
		}
	}
	return false
}

func checkArgo(e *Env) []Result {
	apps := Result{Block: Block11, Status: OK, Title: titleApps}
	paths := Result{Block: Block11, Status: OK, Title: titleAppPaths}

	sources, err := e.argoSources()
	if err != nil {
		apps.Status, apps.Detail = Fail, err.Error()
		paths.Status, paths.Detail = Skip, "argocd/ does not parse"
		return []Result{apps, paths}
	}
	if len(sources) == 0 {
		apps.Status, apps.Detail = Fail, "no Application under argocd/"
		paths.Status, paths.Detail = Skip, "no Application"
		return []Result{apps, paths}
	}

	var missing, broken []string
	for _, env := range []string{"dev", "prod"} {
		found := false
		for _, s := range sources {
			found = found || strings.Contains(s.File, env) || strings.Contains(s.Name, env)
		}
		if !found {
			missing = append(missing, env)
		}
	}
	for _, s := range sources {
		if s.Path != "" && !e.isDir(s.Path) {
			broken = append(broken, fmt.Sprintf("%s: %s", s.File, s.Path))
		}
	}
	if len(missing) > 0 {
		apps.Status, apps.Detail = Fail, "no Application for "+strings.Join(missing, ", ")
	}
	if len(broken) > 0 {
		paths.Status, paths.Detail = Warn, strings.Join(broken, "\n")
	}
	return []Result{apps, paths}
}
