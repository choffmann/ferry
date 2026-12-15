package audit

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"
)

var (
	commitVar  = regexp.MustCompile(`(?i)commit|(^|_)(sha|revision)(_|$)`)
	timeVar    = regexp.MustCompile(`(?i)(^|_)(time|date|created)(_|$)|build_?time`)
	versionVar = regexp.MustCompile(`(?i)^((app|ferry|build)_)?version$|^(image_)?tag$`)
	fillable   = regexp.MustCompile(`(?i)password|token|secret|user|_db$|_name$|database$`)

	composeVar = regexp.MustCompile(`\$\$|\$\{([A-Za-z_]\w*)(:?[-?+])?[^}]*\}|\$([A-Za-z_]\w*)`)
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

type varUse int

const (
	varOptional varUse = iota // has a default, even an empty one
	varBlank                  // compose warns and continues with nothing
	varRequired               // compose refuses to start
)

// composeVars reads the values only, a comment may mention any variable.
func composeVars(src []byte) map[string]varUse {
	vars := map[string]varUse{}
	var doc yaml.Node
	if yaml.Unmarshal(src, &doc) != nil {
		return vars
	}
	var walk func(n *yaml.Node)
	walk = func(n *yaml.Node) {
		if n.Kind == yaml.ScalarNode {
			for _, m := range composeVar.FindAllStringSubmatch(n.Value, -1) {
				name, use := m[1]+m[3], varBlank
				switch strings.TrimPrefix(m[2], ":") {
				case "-", "+":
					use = varOptional
				case "?":
					use = varRequired
				}
				if name != "" {
					vars[name] = max(vars[name], use)
				}
			}
		}
		for _, c := range n.Content {
			walk(c)
		}
	}
	walk(&doc)
	return vars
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

var errForeign = errors.New("the live checks stay away from this stack, it reaches outside its own project")

// foreignRef returns the setting that ties a service to something the audit
// did not create.
func foreignRef(s map[string]any) string {
	if s["provider"] != nil {
		return "provider"
	}
	if list, ok := s["external_links"].([]any); ok && len(list) > 0 {
		return "external_links"
	}
	for _, key := range []string{"network_mode", "pid", "ipc"} {
		if v := str(s[key]); v == "host" || strings.HasPrefix(v, "container:") {
			return key + ": " + v
		}
	}
	for _, v := range stringList(s["volumes_from"]) {
		if strings.HasPrefix(v, "container:") {
			return "volumes_from: " + v
		}
	}
	return ""
}

// insideClone resolves symlinks, also for a path that docker has yet to create.
func insideClone(clone, source string) bool {
	if real, err := filepath.EvalSymlinks(clone); err == nil {
		clone = real
	}
	rest := ""
	for p := filepath.Clean(source); ; p = filepath.Dir(p) {
		if real, err := filepath.EvalSymlinks(p); err == nil {
			source = filepath.Join(real, rest)
			break
		}
		// A dangling link leads somewhere docker would create.
		if _, err := os.Lstat(p); err == nil || p == filepath.Dir(p) {
			return false
		}
		rest = filepath.Join(filepath.Base(p), rest)
	}
	rel, err := filepath.Rel(clone, source)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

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
	// Plain volumes and networks: names, drivers and their options can all
	// point at existing data or address ranges.
	for _, kind := range []string{"volumes", "networks"} {
		entries, _ := cfg[kind].(map[string]any)
		for name := range entries {
			entries[name] = map[string]any{}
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
			delete(b, "tags")
			delete(b, "cache_to")
			if img := str(s["image"]); img != "" {
				buildOf[img] = b
			}
		}
	}

	st := &stack{config: cfg, users: map[string]string{}}
	seen := map[string]bool{}
	for _, n := range names {
		s, _ := services[n].(map[string]any)
		if ref := foreignRef(s); ref != "" {
			return nil, fmt.Errorf("%w: service %s, %s", errForeign, n, ref)
		}
		delete(s, "container_name")
		attached, _ := s["networks"].(map[string]any)
		for _, v := range attached {
			if m, ok := v.(map[string]any); ok {
				delete(m, "ipv4_address")
				delete(m, "ipv6_address")
			}
		}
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
			if !seen[string(key)] && isRootDockerfile(s["build"], clone) {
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
			if str(at(m, "type")) == "bind" && !insideClone(clone, source) {
				return nil, fmt.Errorf("%w: service %s mounts %s", errForeign, n, source)
			}
		}
	}
	return st, nil
}

// A database image with its own Dockerfile may be large and start as root.
func isRootDockerfile(build any, clone string) bool {
	file := str(at(build, "dockerfile"))
	context := str(at(build, "context"))
	return (file == "" || file == "Dockerfile") && filepath.Clean(context) == filepath.Clean(clone)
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
