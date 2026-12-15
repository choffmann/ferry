package audit

import "strings"

type stage struct {
	Name     string
	Base     string
	User     string
	Line     int
	CopyFrom []string
}

func parseDockerfile(src string) []stage {
	var stages []stage
	lines := strings.Split(src, "\n")
	for i := 0; i < len(lines); i++ {
		start := i + 1
		line := strings.TrimSpace(lines[i])
		for strings.HasSuffix(line, "\\") && i+1 < len(lines) {
			i++
			line = strings.TrimSuffix(line, "\\") + " " + strings.TrimSpace(lines[i])
		}
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		switch strings.ToUpper(fields[0]) {
		case "FROM":
			args := fields[1:]
			for len(args) > 0 && strings.HasPrefix(args[0], "--") {
				args = args[1:]
			}
			if len(args) == 0 {
				continue
			}
			s := stage{Base: args[0], Line: start}
			if len(args) >= 3 && strings.EqualFold(args[1], "AS") {
				s.Name = args[2]
			}
			stages = append(stages, s)
		case "COPY", "ADD":
			for _, f := range fields[1:] {
				if from, ok := strings.CutPrefix(f, "--from="); ok && len(stages) > 0 {
					stages[len(stages)-1].CopyFrom = append(stages[len(stages)-1].CopyFrom, from)
				}
			}
		case "USER":
			if len(stages) > 0 && len(fields) > 1 {
				stages[len(stages)-1].User = fields[1]
			}
		}
	}
	return stages
}

// runtimeStages are the last stage plus every stage a compose service
// builds as its target. Other stages may be test or dev stages that are
// never shipped, so they are not judged.
func runtimeStages(st []stage, targets []string) []stage {
	want := map[string]bool{}
	for _, t := range targets {
		want[strings.ToLower(t)] = true
	}
	var out []stage
	for i, s := range st {
		if i == len(st)-1 || (s.Name != "" && want[strings.ToLower(s.Name)]) {
			out = append(out, s)
		}
	}
	return out
}

func runsAsRoot(user string) bool {
	name, _, _ := strings.Cut(user, ":")
	return name == "" || name == "root" || name == "0"
}
