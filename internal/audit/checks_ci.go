package audit

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"
)

type workflow struct {
	On   any                       `yaml:"on"`
	Jobs map[string]map[string]any `yaml:"jobs"`
}

// checkWorkflows looks at all workflows together: teams may split test and
// build into separate files.
func checkWorkflows(e *Env) []Result {
	title := "pipeline runs on pull requests and main with test and build jobs"
	paths, _ := filepath.Glob(filepath.Join(e.Dir, ".github", "workflows", "*.y*ml"))
	sort.Strings(paths)
	if len(paths) == 0 {
		return []Result{{Block: Block6, Status: Warn, Title: title, Detail: "no workflow under .github/workflows/"}}
	}

	var pr, pushMain, testJob, buildJob, matrix, just bool
	var broken []string
	for _, p := range paths {
		rel, _ := filepath.Rel(e.Dir, p)
		src, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var wf workflow
		if err := yaml.Unmarshal(src, &wf); err != nil {
			broken = append(broken, fmt.Sprintf("%s: %v", filepath.ToSlash(rel), err))
			continue
		}
		p, m := triggers(wf.On)
		pr = pr || p
		pushMain = pushMain || m
		for name, job := range wf.Jobs {
			lname := strings.ToLower(name)
			if strings.Contains(lname, "test") {
				testJob = true
			}
			if strings.Contains(lname, "build") {
				buildJob = true
				if s, ok := job["strategy"].(map[string]any); ok && s["matrix"] != nil {
					matrix = true
				}
			}
			steps, _ := job["steps"].([]any)
			for _, st := range steps {
				if m, ok := st.(map[string]any); ok {
					if run, ok := m["run"].(string); ok && strings.Contains(run, "just ") {
						just = true
					}
				}
			}
		}
	}
	if len(broken) > 0 {
		return []Result{{Block: Block6, Status: Fail, Title: "workflows parse", Detail: strings.Join(broken, "\n")}}
	}

	var results []Result
	add := func(ok bool, what string) {
		if !ok {
			results = append(results, Result{Block: Block6, Status: Warn, Title: "pipeline: " + what})
		}
	}
	add(pr, "runs on pull requests")
	add(pushMain, "runs on push to main")
	add(testJob, "has a test job")
	add(buildJob, "has a build job")
	add(matrix, "build job uses a matrix")
	add(just, "steps call just targets")
	if len(results) == 0 {
		return []Result{{Block: Block6, Status: OK, Title: title}}
	}
	return results
}

func triggers(on any) (pr, pushMain bool) {
	switch x := on.(type) {
	case string:
		return x == "pull_request", x == "push"
	case []any:
		for _, item := range x {
			s := fmt.Sprint(item)
			pr = pr || s == "pull_request"
			pushMain = pushMain || s == "push"
		}
	case map[string]any:
		_, pr = x["pull_request"]
		if push, ok := x["push"]; ok {
			pushMain = pushesMain(push)
		}
	}
	return pr, pushMain
}

func pushesMain(push any) bool {
	m, ok := push.(map[string]any)
	if !ok || m["branches"] == nil {
		return true
	}
	for _, b := range stringList(m["branches"]) {
		if b == "main" || b == "*" || b == "**" {
			return true
		}
	}
	return false
}
