package audit

import (
	"strings"
	"testing"
)

const goodWorkflow = `name: ci
on:
  pull_request: {}
  push:
    branches: [main]
jobs:
  test:
    runs-on: ubuntu-latest
    steps:
      - run: just test
  build:
    runs-on: ubuntu-latest
    strategy:
      matrix:
        target: [api, payments]
    steps:
      - run: just build ${{ matrix.target }}
`

func TestWorkflowComplete(t *testing.T) {
	dir := newRepo(t, map[string]string{".github/workflows/ci.yaml": goodWorkflow})
	r := checkWorkflows(newEnv(t, dir, nil))
	if len(r) != 1 || r[0].Status != OK {
		t.Errorf("results = %+v", r)
	}
}

func TestWorkflowMissingPartsWarnEach(t *testing.T) {
	src := strings.Replace(goodWorkflow, "    strategy:\n      matrix:\n        target: [api, payments]\n", "", 1)
	src = strings.ReplaceAll(src, "just ", "make ")
	dir := newRepo(t, map[string]string{".github/workflows/ci.yml": src})
	r := checkWorkflows(newEnv(t, dir, nil))
	if len(r) != 2 {
		t.Fatalf("results = %+v", r)
	}
	for _, res := range r {
		if res.Status != Warn {
			t.Errorf("not warn: %+v", res)
		}
	}
	findResult(t, r, "matrix")
	findResult(t, r, "just")
}

func TestWorkflowOnAsStringList(t *testing.T) {
	src := strings.Replace(goodWorkflow, "on:\n  pull_request: {}\n  push:\n    branches: [main]\n", "on: [push, pull_request]\n", 1)
	dir := newRepo(t, map[string]string{".github/workflows/ci.yaml": src})
	if r := checkWorkflows(newEnv(t, dir, nil)); len(r) != 1 || r[0].Status != OK {
		t.Errorf("results = %+v", r)
	}
}

func TestWorkflowSplitAcrossFiles(t *testing.T) {
	test := "on: [pull_request]\njobs:\n  test:\n    steps:\n      - run: just test\n"
	build := "on:\n  push:\n    branches: [main]\njobs:\n  build:\n    strategy:\n      matrix:\n        t: [a]\n    steps:\n      - run: just build\n"
	dir := newRepo(t, map[string]string{".github/workflows/test.yaml": test, ".github/workflows/build.yaml": build})
	if r := checkWorkflows(newEnv(t, dir, nil)); len(r) != 1 || r[0].Status != OK {
		t.Errorf("results = %+v", r)
	}
}

func TestNoWorkflowWarns(t *testing.T) {
	dir := newRepo(t, map[string]string{"README.md": "x"})
	if r := checkWorkflows(newEnv(t, dir, nil)); len(r) != 1 || r[0].Status != Warn {
		t.Errorf("results = %+v", r)
	}
}

func TestBrokenWorkflowFails(t *testing.T) {
	dir := newRepo(t, map[string]string{".github/workflows/ci.yaml": "on: [\n"})
	r := checkWorkflows(newEnv(t, dir, nil))
	if r[0].Status != Fail || !strings.Contains(r[0].Detail, "ci.yaml") {
		t.Errorf("results = %+v", r)
	}
}
