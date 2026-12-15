package audit

import (
	"strings"
	"testing"
)

const infraIgnore = "*.tfstate*\n.terraform/\nansible/id_ops*\nansible/inventory.ini\n"

func TestInfraFilesPresent(t *testing.T) {
	dir := newRepo(t, map[string]string{
		"infra/tofu/main.tf":     "",
		"infra/ansible/site.yml": "",
		"infra/.gitignore":       infraIgnore,
	})
	for _, r := range checkInfra(newEnv(t, dir, nil)) {
		if r.Status != OK {
			t.Errorf("not ok: %+v", r)
		}
	}

	dir = newRepo(t, map[string]string{"infra/tofu/main.tf": ""})
	r := findResult(t, checkInfra(newEnv(t, dir, nil)), "OpenTofu and Ansible")
	if r.Status != Fail || !strings.Contains(r.Detail, "infra/ansible/site.yml") {
		t.Errorf("result = %+v", r)
	}
}

func TestInfraGitignoreCoverage(t *testing.T) {
	ignore := strings.Replace(infraIgnore, "ansible/id_ops*\n", "", 1)
	dir := newRepo(t, map[string]string{"infra/tofu/main.tf": "", "infra/ansible/site.yml": "", "infra/.gitignore": ignore})
	r := findResult(t, checkInfra(newEnv(t, dir, nil)), "ignored")
	if r.Status != Warn || !strings.Contains(r.Detail, "infra/ansible/id_ops") || strings.Contains(r.Detail, "tfstate") {
		t.Errorf("result = %+v", r)
	}
}

func TestInfraRootGitignoreCounts(t *testing.T) {
	root := "infra/**/*.tfstate*\n**/.terraform/\nid_ops\ninventory.ini\n"
	dir := newRepo(t, map[string]string{"infra/tofu/main.tf": "", "infra/ansible/site.yml": "", ".gitignore": root})
	if r := findResult(t, checkInfra(newEnv(t, dir, nil)), "ignored"); r.Status != OK {
		t.Errorf("result = %+v", r)
	}
}

func TestInfraTrackedSecretsFail(t *testing.T) {
	dir := newRepo(t, map[string]string{"infra/tofu/main.tf": "", "infra/ansible/site.yml": "", "infra/tofu/terraform.tfstate": "{}"})
	r := findResult(t, checkInfra(newEnv(t, dir, nil)), "not tracked")
	if r.Status != Fail || !strings.Contains(r.Detail, "infra/tofu/terraform.tfstate") {
		t.Errorf("result = %+v", r)
	}
}

func TestNoInfraDirectory(t *testing.T) {
	dir := newRepo(t, map[string]string{"README.md": "x"})
	results := checkInfra(newEnv(t, dir, nil))
	if results[0].Status != Fail {
		t.Errorf("first result = %+v", results[0])
	}
	for _, r := range results[1:] {
		if r.Status != Skip {
			t.Errorf("not skipped: %+v", r)
		}
	}
}
