package audit

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

var (
	commitVar  = regexp.MustCompile(`(?i)commit|(^|_)(sha|revision)(_|$)`)
	timeVar    = regexp.MustCompile(`(?i)(^|_)(time|date|created)(_|$)|build_?time`)
	versionVar = regexp.MustCompile(`(?i)^((app|ferry|build)_)?version$|^(image_)?tag$`)
	fillable   = regexp.MustCompile(`(?i)password|token|secret|user|_db$|_name$|database$`)

	composeVar = regexp.MustCompile(`\$\$|\$\{([A-Za-z_]\w*)(?::?-([^}]+))?[^}]*\}|\$([A-Za-z_]\w*)`)
)

type buildMeta struct{ commit, version, time string }

// guess fills the variables a just recipe usually passes to the build.
func (m buildMeta) guess(name string) (string, bool) {
	switch {
	case commitVar.MatchString(name):
		return m.commit, true
	case timeVar.MatchString(name):
		return m.time, true
	case versionVar.MatchString(name):
		return m.version, true
	}
	return "", false
}

// composeVars lists all variables and those that end up empty when unset.
func composeVars(src string) (all, needed []string) {
	hasDefault := map[string]bool{}
	for _, m := range composeVar.FindAllStringSubmatch(src, -1) {
		name := m[1] + m[3]
		if name == "" {
			continue
		}
		known, seen := hasDefault[name]
		hasDefault[name] = m[2] != "" && (known || !seen)
	}
	for name, ok := range hasDefault {
		all = append(all, name)
		if !ok {
			needed = append(needed, name)
		}
	}
	sort.Strings(all)
	sort.Strings(needed)
	return all, needed
}

const inventedValue = "ferryaudit"

// fillEnv gives empty credentials in a copied .env.example a value, as the
// README would ask a stranger to do.
func fillEnv(src, dbHost string) (string, bool) {
	lines := strings.Split(src, "\n")
	values := map[string]string{}
	filled := false
	for i, line := range lines {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok || strings.HasPrefix(key, "#") {
			continue
		}
		value = strings.Trim(value, `"' `)
		if value == "" && fillable.MatchString(key) {
			value = inventedValue
			lines[i] = key + "=" + value
			filled = true
		}
		values[key] = value
	}
	if v, ok := values["DATABASE_URL"]; ok && v == "" && dbHost != "" {
		part := func(key string) string {
			if v := values[key]; v != "" {
				return v
			}
			return inventedValue
		}
		url := fmt.Sprintf("postgres://%s:%s@%s:5432/%s?sslmode=disable",
			part("POSTGRES_USER"), part("POSTGRES_PASSWORD"), dbHost, part("POSTGRES_DB"))
		for i, line := range lines {
			if key, _, _ := strings.Cut(strings.TrimSpace(line), "="); key == "DATABASE_URL" {
				lines[i] = "DATABASE_URL=" + url
				filled = true
			}
		}
	}
	return strings.Join(lines, "\n"), filled
}

var argLine = regexp.MustCompile(`(?mi)^\s*ARG\s+(.+)$`)

// stageBuilds offers a build section for every named Dockerfile stage.
func stageBuilds(dockerfile, context string, meta buildMeta) map[string]map[string]any {
	args := map[string]any{}
	for _, m := range argLine.FindAllStringSubmatch(dockerfile, -1) {
		for _, word := range strings.Fields(m[1]) {
			name, _, _ := strings.Cut(word, "=")
			if v, ok := meta.guess(name); ok {
				args[name] = v
			}
		}
	}
	out := map[string]map[string]any{}
	for _, s := range parseDockerfile(dockerfile) {
		if s.Name != "" {
			out[s.Name] = map[string]any{"context": context, "target": s.Name, "args": args}
		}
	}
	return out
}

func imageBase(image string) string {
	base := image[strings.LastIndex(image, "/")+1:]
	base, _, _ = strings.Cut(base, "@")
	base, _, _ = strings.Cut(base, ":")
	return base
}

type stack struct {
	config    map[string]any
	built     []string // one service per distinct image
	users     map[string]string
	publishes bool
}

var errForeignMount = errors.New("the stack mounts a host path outside the repository")

// isolate rewrites a resolved compose config so nothing in it can reach the
// team's own containers, volumes, networks or image tags. A fixed volume name
// would otherwise survive the separate project name, and the cleanup would
// delete the team's data.
func isolate(raw []byte, project, clone string, port int, meta buildMeta, stages map[string]map[string]any) (*stack, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var cfg map[string]any
	if err := dec.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("docker compose config: %v", err)
	}
	cfg["name"] = project
	for _, kind := range []string{"volumes", "networks"} {
		entries, _ := cfg[kind].(map[string]any)
		for _, v := range entries {
			if m, ok := v.(map[string]any); ok {
				delete(m, "name")
				delete(m, "external")
			}
		}
	}

	services, _ := cfg["services"].(map[string]any)
	names := make([]string, 0, len(services))
	for n := range services {
		names = append(names, n)
	}
	sort.Strings(names)

	buildOf := map[string]any{}
	for _, n := range names {
		s, _ := services[n].(map[string]any)
		if b, ok := s["build"].(map[string]any); ok {
			fillArgs(b, meta)
			if img := str(s["image"]); img != "" {
				buildOf[img] = b
			}
		}
	}

	st := &stack{config: cfg, users: map[string]string{}}
	seen := map[string]bool{}
	for _, n := range names {
		s, _ := services[n].(map[string]any)
		delete(s, "container_name")
		if s["build"] == nil {
			if b, ok := buildOf[str(s["image"])]; ok {
				s["build"] = b
			} else if b, ok := stages[imageBase(str(s["image"]))]; ok {
				s["build"] = b
			}
		}
		if s["build"] != nil {
			delete(s, "image")
			delete(s, "pull_policy")
			key, _ := json.Marshal(s["build"])
			if !seen[string(key)] {
				seen[string(key)] = true
				st.built = append(st.built, n)
				st.users[n] = str(s["user"])
			}
		}

		ports, _ := s["ports"].([]any)
		var kept []any
		for _, p := range ports {
			if fmt.Sprint(at(p, "published")) == fmt.Sprint(port) {
				kept = append(kept, p)
				st.publishes = true
			}
		}
		delete(s, "ports")
		if len(kept) > 0 {
			s["ports"] = kept
		}

		mounts, _ := s["volumes"].([]any)
		for _, m := range mounts {
			source := str(at(m, "source"))
			if str(at(m, "type")) != "bind" {
				continue
			}
			if rel, err := filepath.Rel(clone, source); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return nil, fmt.Errorf("%w: service %s, %s", errForeignMount, n, source)
			}
		}
	}
	return st, nil
}

func fillArgs(build map[string]any, meta buildMeta) {
	args, _ := build["args"].(map[string]any)
	for name, v := range args {
		if v != nil && fmt.Sprint(v) != "" {
			continue
		}
		if guess, ok := meta.guess(name); ok {
			args[name] = guess
		}
	}
}
