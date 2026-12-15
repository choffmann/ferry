package audit

import (
	"fmt"
	"path"
	"strings"
)

func checkWaitScript(e *Env) []Result {
	files, _ := e.trackedFiles()
	var candidate *trackedFile
	for i, f := range files {
		base := path.Base(f.Path)
		if base == "wait-for.sh" {
			candidate = &files[i]
			break
		}
		if candidate == nil && strings.HasSuffix(base, ".sh") && strings.Contains(base, "wait") {
			candidate = &files[i]
		}
	}
	title := "wait script is in the repository and executable"
	switch {
	case candidate == nil:
		return []Result{{Block: Block2, Status: Warn, Title: title, Detail: "no wait script found (lab 2 calls it wait-for.sh)"}}
	case !candidate.Executable:
		return []Result{{Block: Block2, Status: Warn, Title: title,
			Detail: fmt.Sprintf("%s is not executable: git update-index --chmod=+x %s, or chmod +x and commit", candidate.Path, candidate.Path)}}
	}
	return []Result{{Block: Block2, Status: OK, Title: title + " (" + candidate.Path + ")"}}
}

const (
	titleDockerfile   = "Dockerfile is present"
	titleStages       = "build and runtime are separate stages"
	titleNonRoot      = "runtime stages do not run as root"
	titleDockerignore = ".dockerignore is present"
)

func checkDockerfile(e *Env) []Result {
	src, ok := e.readFile("Dockerfile")
	if !ok {
		return []Result{
			{Block: Block4, Status: Fail, Title: titleDockerfile},
			{Block: Block4, Status: Skip, Title: titleStages, Detail: "no Dockerfile"},
			{Block: Block4, Status: Skip, Title: titleNonRoot, Detail: "no Dockerfile"},
			{Block: Block4, Status: Skip, Title: titleDockerignore, Detail: "no Dockerfile"},
		}
	}
	results := []Result{{Block: Block4, Status: OK, Title: titleDockerfile}}
	stages := parseDockerfile(string(src))
	runtime := runtimeStages(stages, e.composeTargets())

	stagesRes := Result{Block: Block4, Status: OK, Title: titleStages}
	if len(stages) < 2 {
		stagesRes.Status = Warn
		stagesRes.Detail = "the Dockerfile has a single stage"
	} else {
		for _, s := range runtime {
			if strings.HasPrefix(s.Root, "golang") {
				stagesRes.Status = Warn
				stagesRes.Detail = fmt.Sprintf("Dockerfile:%d: runtime stage is based on %s and ships the toolchain", s.Line, s.Root)
				break
			}
		}
	}
	results = append(results, stagesRes)

	rootRes := Result{Block: Block4, Status: OK, Title: titleNonRoot}
	var root []string
	for _, s := range runtime {
		risk := s.rootRisk()
		if risk == Fail || (risk == Warn && rootRes.Status == OK) {
			rootRes.Status = risk
		}
		if risk != OK {
			name := s.Name
			if name == "" {
				name = s.Base
			}
			root = append(root, fmt.Sprintf("Dockerfile:%d: stage %s has no non-root USER", s.Line, name))
		}
	}
	if len(root) > 0 {
		rootRes.Detail = strings.Join(root, "\n")
	}
	results = append(results, rootRes)

	ignoreRes := Result{Block: Block4, Status: OK, Title: titleDockerignore}
	if !e.exists(".dockerignore") {
		ignoreRes.Status = Warn
	}
	return append(results, ignoreRes)
}
