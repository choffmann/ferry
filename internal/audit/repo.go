package audit

import (
	"os"
	"path"
	"path/filepath"
	"strings"
)

type trackedFile struct {
	Path       string
	Executable bool
}

func (e *Env) trackedFiles() ([]trackedFile, error) {
	if e.trackedOK {
		return e.tracked, e.trackedErr
	}
	e.trackedOK = true
	out, err := e.Run.Run(e.Ctx, e.Dir, "git", "ls-files", "-s", "-z")
	if err != nil {
		e.trackedErr = err
		return nil, err
	}
	for _, entry := range strings.Split(string(out), "\x00") {
		// "<mode> <object> <stage>\t<path>"
		meta, p, ok := strings.Cut(entry, "\t")
		if !ok {
			continue
		}
		e.tracked = append(e.tracked, trackedFile{Path: p, Executable: strings.HasPrefix(meta, "100755")})
	}
	return e.tracked, nil
}

func (e *Env) isTracked(rel string) bool {
	files, _ := e.trackedFiles()
	for _, f := range files {
		if f.Path == rel {
			return true
		}
	}
	return false
}

// trackedByBase lists tracked paths whose base name matches the glob.
func (e *Env) trackedByBase(glob string) []string {
	files, _ := e.trackedFiles()
	var hits []string
	for _, f := range files {
		if ok, _ := path.Match(glob, path.Base(f.Path)); ok {
			hits = append(hits, f.Path)
		}
	}
	return hits
}

func (e *Env) readFile(rel string) ([]byte, bool) {
	b, err := os.ReadFile(filepath.Join(e.Dir, filepath.FromSlash(rel)))
	return b, err == nil
}

func (e *Env) exists(rel string) bool {
	_, err := os.Stat(filepath.Join(e.Dir, filepath.FromSlash(rel)))
	return err == nil
}

func (e *Env) isDir(rel string) bool {
	fi, err := os.Stat(filepath.Join(e.Dir, filepath.FromSlash(rel)))
	return err == nil && fi.IsDir()
}

// composeTargets lists the build targets of the compose services. Task 3
// replaces this with the parsed compose file.
func (e *Env) composeTargets() []string { return nil }
