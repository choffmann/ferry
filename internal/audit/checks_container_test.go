package audit

import (
	"strings"
	"testing"
)

const goodDockerfile = `FROM golang:1.26 AS build
RUN true
FROM gcr.io/distroless/static AS api
COPY --from=build /ferry /ferry
USER 65532
`

func TestWaitScriptExecutableIsOK(t *testing.T) {
	dir := newRepo(t, map[string]string{"wait-for.sh +x": "#!/bin/sh\n"})
	r := checkWaitScript(newEnv(t, dir, nil))
	if len(r) != 1 || r[0].Status != OK || r[0].Block != Block2 {
		t.Errorf("results = %+v", r)
	}
}

func TestWaitScriptNotExecutableWarns(t *testing.T) {
	dir := newRepo(t, map[string]string{"wait-for.sh": "#!/bin/sh\n"})
	r := checkWaitScript(newEnv(t, dir, nil))
	if r[0].Status != Warn || !strings.Contains(r[0].Detail, "chmod +x") {
		t.Errorf("results = %+v", r)
	}
}

func TestWaitScriptOtherNameIsFound(t *testing.T) {
	dir := newRepo(t, map[string]string{"scripts/wait-until-ready.sh +x": "#!/bin/sh\n"})
	r := checkWaitScript(newEnv(t, dir, nil))
	if r[0].Status != OK {
		t.Errorf("results = %+v", r)
	}
}

func TestWaitScriptMissingWarns(t *testing.T) {
	dir := newRepo(t, map[string]string{"README.md": "x"})
	r := checkWaitScript(newEnv(t, dir, nil))
	if r[0].Status != Warn {
		t.Errorf("results = %+v", r)
	}
}

func TestDockerfileMissingFails(t *testing.T) {
	dir := newRepo(t, map[string]string{"README.md": "x"})
	r := checkDockerfile(newEnv(t, dir, nil))
	if findResult(t, r, "Dockerfile is present").Status != Fail {
		t.Errorf("results = %+v", r)
	}
	for _, res := range r[1:] {
		if res.Status != Skip {
			t.Errorf("after a missing Dockerfile: %+v", res)
		}
	}
}

func TestDockerfileGoodIsOK(t *testing.T) {
	dir := newRepo(t, map[string]string{"Dockerfile": goodDockerfile, ".dockerignore": ".git\n"})
	for _, res := range checkDockerfile(newEnv(t, dir, nil)) {
		if res.Status != OK {
			t.Errorf("not ok: %+v", res)
		}
	}
}

func TestDockerfileRootRuntimeFails(t *testing.T) {
	for _, user := range []string{"", "USER 0\n", "USER root:root\n"} {
		src := "FROM golang:1.26 AS build\nRUN true\nFROM alpine:3.22\n" + user
		dir := newRepo(t, map[string]string{"Dockerfile": src})
		r := findResult(t, checkDockerfile(newEnv(t, dir, nil)), "do not run as root")
		if r.Status != Fail || !strings.Contains(r.Detail, "Dockerfile:3") {
			t.Errorf("user %q: %+v", user, r)
		}
	}
}

func TestDockerfileSingleStageWarns(t *testing.T) {
	dir := newRepo(t, map[string]string{"Dockerfile": "FROM golang:1.26\nUSER 1000\n"})
	r := findResult(t, checkDockerfile(newEnv(t, dir, nil)), "separate stages")
	if r.Status != Warn {
		t.Errorf("result = %+v", r)
	}
}

func TestDockerignoreMissingWarns(t *testing.T) {
	dir := newRepo(t, map[string]string{"Dockerfile": goodDockerfile})
	r := findResult(t, checkDockerfile(newEnv(t, dir, nil)), ".dockerignore")
	if r.Status != Warn {
		t.Errorf("result = %+v", r)
	}
}

func TestDockerfileUnshippedStageIsNotJudged(t *testing.T) {
	src := "FROM golang:1.26 AS build\nFROM build AS test\nRUN go test ./...\nFROM gcr.io/distroless/static\nUSER 65532\n"
	dir := newRepo(t, map[string]string{"Dockerfile": src})
	r := findResult(t, checkDockerfile(newEnv(t, dir, nil)), "do not run as root")
	if r.Status != OK {
		t.Errorf("a test stage was judged: %+v", r)
	}
}

func TestDockerfileUserIsInheritedFromBaseStage(t *testing.T) {
	src := "FROM golang:1.26 AS build\nFROM scratch AS runtime\nUSER app:app\nFROM runtime AS ferry\nCOPY --from=build /f /f\n"
	dir := newRepo(t, map[string]string{"Dockerfile": src})
	if r := findResult(t, checkDockerfile(newEnv(t, dir, nil)), "do not run as root"); r.Status != OK {
		t.Errorf("inherited USER ignored: %+v", r)
	}
}

func TestDockerfileToolchainIsInheritedFromBaseStage(t *testing.T) {
	src := "FROM golang:1.26 AS base\nFROM base AS ferry\nUSER app\n"
	dir := newRepo(t, map[string]string{"Dockerfile": src})
	if r := findResult(t, checkDockerfile(newEnv(t, dir, nil)), "separate stages"); r.Status != Warn {
		t.Errorf("inherited toolchain ignored: %+v", r)
	}
}
