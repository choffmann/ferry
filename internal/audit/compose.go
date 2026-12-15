package audit

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"
)

type composeFile struct {
	Path     string
	Services map[string]composeService
}

type composeService struct {
	Name        string
	Build       *composeBuild
	Command     []string
	Entrypoint  []string
	Environment map[string]string
	EnvFiles    []string
	DependsOn   map[string]string
	Image       string
}

type composeBuild struct {
	Context string
	Target  string
}

var composeNames = []string{"compose.yaml", "compose.yml", "docker-compose.yaml", "docker-compose.yml"}

// compose returns nil, nil when the repository has no compose file.
func (e *Env) compose() (*composeFile, error) {
	if e.composeLoaded {
		return e.composeFile, e.composeErr
	}
	e.composeLoaded = true
	for _, name := range composeNames {
		src, ok := e.readFile(name)
		if !ok {
			continue
		}
		e.composeFile, e.composeErr = parseCompose(name, src)
		return e.composeFile, e.composeErr
	}
	return nil, nil
}

func parseCompose(name string, src []byte) (*composeFile, error) {
	var raw struct {
		Services map[string]map[string]any `yaml:"services"`
	}
	if err := yaml.Unmarshal(src, &raw); err != nil {
		return nil, fmt.Errorf("%s: %v", name, err)
	}
	cf := &composeFile{Path: name, Services: map[string]composeService{}}
	for svcName, m := range raw.Services {
		s := composeService{
			Name:        svcName,
			Command:     stringList(m["command"]),
			Entrypoint:  stringList(m["entrypoint"]),
			Environment: envMap(m["environment"]),
			DependsOn:   dependsOn(m["depends_on"]),
		}
		s.Image, _ = m["image"].(string)
		switch b := m["build"].(type) {
		case string:
			s.Build = &composeBuild{Context: b}
		case map[string]any:
			s.Build = &composeBuild{}
			s.Build.Context, _ = b["context"].(string)
			s.Build.Target, _ = b["target"].(string)
		}
		switch ef := m["env_file"].(type) {
		case string:
			s.EnvFiles = []string{ef}
		case []any:
			for _, item := range ef {
				switch v := item.(type) {
				case string:
					s.EnvFiles = append(s.EnvFiles, v)
				case map[string]any:
					if p, ok := v["path"].(string); ok && v["required"] != false {
						s.EnvFiles = append(s.EnvFiles, p)
					}
				}
			}
		}
		cf.Services[svcName] = s
	}
	return cf, nil
}

func stringList(v any) []string {
	switch x := v.(type) {
	case string:
		return strings.Fields(x)
	case []any:
		var out []string
		for _, item := range x {
			out = append(out, fmt.Sprint(item))
		}
		return out
	}
	return nil
}

// envMap marks variables without a value (list form "- NAME") with an empty
// string, which is never a literal.
func envMap(v any) map[string]string {
	out := map[string]string{}
	switch x := v.(type) {
	case map[string]any:
		for k, val := range x {
			if val == nil {
				out[k] = ""
			} else {
				out[k] = fmt.Sprint(val)
			}
		}
	case []any:
		for _, item := range x {
			k, val, _ := strings.Cut(fmt.Sprint(item), "=")
			out[k] = val
		}
	}
	return out
}

func dependsOn(v any) map[string]string {
	out := map[string]string{}
	switch x := v.(type) {
	case []any:
		for _, item := range x {
			out[fmt.Sprint(item)] = "service_started"
		}
	case map[string]any:
		for k, val := range x {
			cond := "service_started"
			if m, ok := val.(map[string]any); ok {
				if c, ok := m["condition"].(string); ok {
					cond = c
				}
			}
			out[k] = cond
		}
	}
	return out
}

func (c *composeFile) sortedNames() []string {
	names := make([]string, 0, len(c.Services))
	for n := range c.Services {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

var (
	serveWord   = regexp.MustCompile(`\bserve\b`)
	migrateWord = regexp.MustCompile(`\bmigrate\b`)
)

func (s composeService) commandLine() string {
	return strings.Join(append(append([]string{}, s.Entrypoint...), s.Command...), " ")
}

// apiService finds the service that runs `serve`. Most images have it as
// their default command, so the name is the fallback.
func (c *composeFile) apiService() (composeService, bool) {
	var byCommand, byName []composeService
	for _, n := range c.sortedNames() {
		s := c.Services[n]
		if serveWord.MatchString(s.commandLine()) {
			byCommand = append(byCommand, s)
		}
		if s.commandLine() == "" && (strings.Contains(n, "api") || n == "app" || n == "ferry") {
			byName = append(byName, s)
		}
	}
	for _, hits := range [][]composeService{byCommand, byName} {
		if len(hits) == 1 {
			return hits[0], true
		}
	}
	return composeService{}, false
}

// waitsForMigration follows depends_on edges that wait for completion, so a
// chain such as migrate, seed, api counts.
func (c *composeFile) waitsForMigration(name string, seen map[string]bool) bool {
	if seen[name] {
		return false
	}
	seen[name] = true
	for dep, cond := range c.Services[name].DependsOn {
		if cond != "service_completed_successfully" {
			continue
		}
		if migrateWord.MatchString(c.Services[dep].commandLine()) || c.waitsForMigration(dep, seen) {
			return true
		}
	}
	return false
}

func (e *Env) composeTargets() []string {
	cf, _ := e.compose()
	if cf == nil {
		return nil
	}
	var out []string
	for _, n := range cf.sortedNames() {
		if b := cf.Services[n].Build; b != nil && b.Target != "" {
			out = append(out, b.Target)
		}
	}
	return out
}
