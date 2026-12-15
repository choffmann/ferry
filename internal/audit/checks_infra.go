package audit

import (
	"path"
	"path/filepath"
	"strings"
)

const (
	titleInfraFiles   = "OpenTofu and Ansible files are present under infra/"
	titleInfraIgnore  = "state, keys and the generated inventory are ignored"
	titleInfraTracked = "state, keys and the generated inventory are not tracked"
)

var infraSecrets = []string{
	"infra/tofu/terraform.tfstate",
	"infra/tofu/.terraform/providers",
	"infra/ansible/id_ops",
	"infra/ansible/inventory.ini",
}

func checkInfra(e *Env) []Result {
	if !e.isDir("infra") {
		return []Result{
			{Block: Block7, Status: Fail, Title: titleInfraFiles, Detail: "infra/ is missing"},
			{Block: Block7, Status: Skip, Title: titleInfraIgnore, Detail: "no infra/"},
			{Block: Block7, Status: Skip, Title: titleInfraTracked, Detail: "no infra/"},
		}
	}

	var missing []string
	if tf, _ := filepath.Glob(filepath.Join(e.Dir, "infra", "tofu", "*.tf")); len(tf) == 0 {
		missing = append(missing, "infra/tofu/*.tf")
	}
	if !e.exists("infra/ansible/site.yml") && !e.exists("infra/ansible/site.yaml") {
		missing = append(missing, "infra/ansible/site.yml")
	}
	files := Result{Block: Block7, Status: OK, Title: titleInfraFiles}
	if len(missing) > 0 {
		files.Status = Fail
		files.Detail = "missing: " + strings.Join(missing, ", ")
	}

	ignored := Result{Block: Block7, Status: OK, Title: titleInfraIgnore}
	var open []string
	for _, p := range infraSecrets {
		// --no-index so a file that is already tracked still reports its rule.
		_, err := e.Run.Run(e.Ctx, e.Dir, "git", "check-ignore", "--no-index", "-q", p)
		if err != nil && exitCode(err) == 1 {
			open = append(open, p)
		}
	}
	if len(open) > 0 {
		ignored.Status = Warn
		ignored.Detail = "not ignored: " + strings.Join(open, ", ")
	}

	tracked := Result{Block: Block7, Status: OK, Title: titleInfraTracked}
	var hits []string
	all, _ := e.trackedFiles()
	for _, f := range all {
		base := path.Base(f.Path)
		if strings.HasPrefix(base, "terraform.tfstate") || base == "id_ops" || base == "inventory.ini" ||
			strings.Contains(f.Path, "/.terraform/") {
			hits = append(hits, f.Path)
		}
	}
	if len(hits) > 0 {
		tracked.Status = Fail
		tracked.Detail = "tracked: " + strings.Join(hits, ", ")
	}
	return []Result{files, ignored, tracked}
}
