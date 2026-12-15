package audit

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"
)

type deployPath int

const (
	pathUnknown deployPath = iota
	pathKustomize
	pathHelm
)

func (p deployPath) String() string {
	return [...]string{"unknown", "kustomize", "helm"}[p]
}

type object map[string]any

// parseObjects skips documents that are not mappings, such as JSON 6902 patches.
func parseObjects(src []byte) ([]object, error) {
	dec := yaml.NewDecoder(bytes.NewReader(src))
	var out []object
	for {
		var doc any
		err := dec.Decode(&doc)
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return out, err
		}
		if m, ok := doc.(map[string]any); ok {
			out = append(out, object(m))
		}
	}
}

// at walks nested mappings and returns nil when a step is missing.
func at(v any, keys ...string) any {
	for _, k := range keys {
		switch m := v.(type) {
		case object:
			v = m[k]
		case map[string]any:
			v = m[k]
		default:
			return nil
		}
	}
	return v
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func kindOf(o object) string { return str(o["kind"]) }
func nameOf(o object) string { return str(at(o, "metadata", "name")) }

func podSpec(o object) map[string]any {
	keys := []string{"spec", "template", "spec"}
	switch kindOf(o) {
	case "Deployment", "StatefulSet", "DaemonSet", "Job":
	case "CronJob":
		keys = append([]string{"spec", "jobTemplate"}, keys...)
	default:
		return nil
	}
	m, _ := at(o, keys...).(map[string]any)
	return m
}

func containers(o object, key string) []map[string]any {
	list, _ := podSpec(o)[key].([]any)
	var out []map[string]any
	for _, c := range list {
		if m, ok := c.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

func allContainers(o object) []map[string]any {
	return append(containers(o, "initContainers"), containers(o, "containers")...)
}

type argoSource struct {
	File string
	Name string
	Path string
}

// argoSources lists the sources of every Application under argocd/.
func (e *Env) argoSources() ([]argoSource, error) {
	var files []string
	for _, pattern := range []string{"argocd/*.y*ml", "argocd/*/*.y*ml"} {
		hits, _ := filepath.Glob(filepath.Join(e.Dir, filepath.FromSlash(pattern)))
		files = append(files, hits...)
	}
	sort.Strings(files)
	var out []argoSource
	for _, f := range files {
		rel, _ := filepath.Rel(e.Dir, f)
		rel = filepath.ToSlash(rel)
		src, _ := e.readFile(rel)
		objs, err := parseObjects(src)
		if err != nil {
			return out, fmt.Errorf("%s: %v", rel, err)
		}
		for _, o := range objs {
			if kindOf(o) != "Application" || !strings.HasPrefix(str(o["apiVersion"]), "argoproj.io/") {
				continue
			}
			sources := []any{at(o, "spec", "source")}
			if list, ok := at(o, "spec", "sources").([]any); ok {
				sources = list
			}
			for _, s := range sources {
				out = append(out, argoSource{File: rel, Name: nameOf(o), Path: strings.Trim(str(at(s, "path")), "/")})
			}
		}
	}
	return out, nil
}

// chosenPath finds out whether the team kept Kustomize or Helm after lab 10.
// Without evidence for either it returns pathUnknown.
func (e *Env) chosenPath() (deployPath, string) {
	if sources, err := e.argoSources(); err == nil {
		votes := map[deployPath]string{}
		for _, s := range sources {
			switch {
			case s.Path == "":
			case e.exists(s.Path + "/Chart.yaml"):
				votes[pathHelm] = s.File
			case e.exists(s.Path+"/kustomization.yaml") || e.exists(s.Path+"/kustomization.yml"):
				votes[pathKustomize] = s.File
			}
		}
		if len(votes) == 1 {
			for p, file := range votes {
				return p, "from " + file
			}
		}
	}

	if src, ok := e.readFile("justfile"); ok {
		var kustomize, helm bool
		for _, line := range strings.Split(string(src), "\n") {
			if strings.Contains(line, "kustomize") || (strings.Contains(line, "kubectl") && strings.Contains(line, " -k")) {
				kustomize = true
			}
			if strings.Contains(line, "helm ") && strings.Contains(line, "helm/") {
				helm = true
			}
		}
		if kustomize != helm {
			if helm {
				return pathHelm, "from justfile"
			}
			return pathKustomize, "from justfile"
		}
	}

	hasKustomize, hasHelm := e.isDir("k8s"), e.isDir("helm")
	switch {
	case hasKustomize && !hasHelm:
		return pathKustomize, "only k8s/ exists"
	case hasHelm && !hasKustomize:
		return pathHelm, "only helm/ exists"
	}
	return pathUnknown, "argocd/ and justfile name neither or both"
}

const chartDownload = "chart dependencies are not downloaded, run helm dependency build helm/ferry"

func (e *Env) chartNeedsDownload() bool {
	src, _ := e.readFile("helm/ferry/Chart.yaml")
	objs, _ := parseObjects(src)
	if len(objs) == 0 || e.isDir("helm/ferry/charts") {
		return false
	}
	deps, _ := objs[0]["dependencies"].([]any)
	return len(deps) > 0
}

// render returns the manifests of one environment. The string is a reason to
// skip, the error a reason to fail.
func (e *Env) render(p deployPath, env string) ([]object, string, error) {
	tool, args := "kubectl", []string{"kustomize", "k8s/overlays/" + env}
	if p == pathHelm {
		tool, args = "helm", []string{"template", "ferry", "helm/ferry", "-f", "helm/values-" + env + ".yaml"}
	}
	if e.Run.LookPath(tool) != nil {
		return nil, tool + " not found", nil
	}
	if p == pathHelm && e.chartNeedsDownload() {
		return nil, chartDownload, nil
	}
	out, err := e.Run.Run(e.Ctx, e.Dir, tool, args...)
	if err != nil {
		if strings.Contains(err.Error(), "literal source") {
			// The message quotes the literal, which is a secret.
			return nil, "", fmt.Errorf("%s: a secretGenerator or configMapGenerator literal is not key=value", env)
		}
		return nil, "", fmt.Errorf("%s: %s", env, firstLine(err))
	}
	objs, err := parseObjects(out)
	if err != nil {
		return nil, "", fmt.Errorf("%s: %v", env, err)
	}
	return objs, "", nil
}
