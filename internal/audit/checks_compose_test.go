package audit

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

const goodCompose = `services:
  db:
    image: postgres:17
    environment:
      POSTGRES_PASSWORD: ${POSTGRES_PASSWORD}
  migrate:
    build: { context: ., target: api }
    command: ["migrate"]
  api:
    build:
      context: .
      target: api
    command: ["serve"]
    environment:
      - ADMIN_TOKEN
    depends_on:
      migrate:
        condition: service_completed_successfully
  payments:
    build: { context: ., target: payments }
`

func TestComposeMissingFails(t *testing.T) {
	dir := newRepo(t, map[string]string{"README.md": "x"})
	r := findResult(t, checkCompose(newEnv(t, dir, nil)), "compose.yaml is present")
	if r.Status != Fail {
		t.Errorf("result = %+v", r)
	}
}

func TestComposeBrokenYAMLFailsWithPath(t *testing.T) {
	dir := newRepo(t, map[string]string{"compose.yaml": "services: [\n", "Dockerfile": goodDockerfile})
	r := checkCompose(newEnv(t, dir, nil))
	if r[0].Status != Fail || !strings.HasPrefix(r[0].Detail, "compose.yaml:") {
		t.Errorf("results = %+v", r)
	}

	var out bytes.Buffer
	Audit(context.Background(), Options{Dir: dir, Runner: &fakeRunner{missing: map[string]bool{"just": true, "kubectl": true, "helm": true, "docker": true}}}, &out)
	if !strings.Contains(out.String(), "Block 4 · Container") {
		t.Errorf("other checks did not run after broken YAML:\n%s", out.String())
	}
}

func TestComposeLiteralSecretWarns(t *testing.T) {
	src := "services:\n  api:\n    environment:\n      ADMIN_TOKEN: geheim\n      DB_PASSWORD: ${DB_PASSWORD}\n"
	dir := newRepo(t, map[string]string{"compose.yaml": src})
	r := findResult(t, checkCompose(newEnv(t, dir, nil)), "secrets are not literals")
	if r.Status != Warn || !strings.Contains(r.Detail, "ADMIN_TOKEN") || strings.Contains(r.Detail, "DB_PASSWORD") {
		t.Errorf("result = %+v", r)
	}

	dir = newRepo(t, map[string]string{"compose.yaml": goodCompose})
	r = findResult(t, checkCompose(newEnv(t, dir, nil)), "secrets are not literals")
	if r.Status != OK {
		t.Errorf("variables flagged: %+v", r)
	}
}

func TestComposeListEnvironmentLiteralWarns(t *testing.T) {
	src := "services:\n  api:\n    environment:\n      - API_SECRET=abc\n"
	dir := newRepo(t, map[string]string{"compose.yaml": src})
	r := findResult(t, checkCompose(newEnv(t, dir, nil)), "secrets are not literals")
	if r.Status != Warn {
		t.Errorf("result = %+v", r)
	}
}

func TestComposeMigrationGate(t *testing.T) {
	dir := newRepo(t, map[string]string{"compose.yaml": goodCompose})
	r := findResult(t, checkCompose(newEnv(t, dir, nil)), "migration finishes")
	if r.Status != OK {
		t.Errorf("result = %+v", r)
	}

	short := strings.Replace(goodCompose, "    depends_on:\n      migrate:\n        condition: service_completed_successfully\n", "    depends_on: [migrate]\n", 1)
	dir = newRepo(t, map[string]string{"compose.yaml": short})
	r = findResult(t, checkCompose(newEnv(t, dir, nil)), "migration finishes")
	if r.Status != Warn {
		t.Errorf("list form accepted: %+v", r)
	}
}

const goodJustfile = "default:\n\tjust --list\n\nversion := `git rev-parse HEAD`\n\nup:\n\tdocker compose up -d\n\ntest:\n\tgo test ./...\n\nlint:\n\tgolangci-lint run\n\nlogs *args='':\n\tdocker compose logs {{args}}\n"

func TestJustfileTargetsByText(t *testing.T) {
	dir := newRepo(t, map[string]string{"justfile": goodJustfile})
	r := checkJustfile(newEnv(t, dir, nil))
	if r[0].Status != OK {
		t.Errorf("results = %+v", r)
	}

	dir = newRepo(t, map[string]string{"justfile": strings.Replace(goodJustfile, "logs *args='':", "log-all:", 1)})
	r = checkJustfile(newEnv(t, dir, nil))
	if r[0].Status != Fail || r[0].Detail != "missing: logs" {
		t.Errorf("results = %+v", r)
	}
}

func TestJustfileTargetsBySummary(t *testing.T) {
	dir := newRepo(t, map[string]string{"justfile": "whatever"})
	run := &fakeRunner{responses: map[string]fakeResponse{"just --summary": {out: "default lint logs test up\n"}}}
	r := checkJustfile(newEnv(t, dir, run))
	if r[0].Status != OK {
		t.Errorf("results = %+v", r)
	}
}

func TestJustfileMissingFails(t *testing.T) {
	dir := newRepo(t, map[string]string{"README.md": "x"})
	if r := checkJustfile(newEnv(t, dir, nil)); r[0].Status != Fail {
		t.Errorf("results = %+v", r)
	}
}

func TestEnvFiles(t *testing.T) {
	dir := newRepo(t, map[string]string{".env": "A=1", ".env.example": "A="})
	r := checkEnvFiles(newEnv(t, dir, nil))
	if findResult(t, r, ".env is not tracked").Status != Fail {
		t.Errorf("tracked .env: %+v", r)
	}

	dir = newRepo(t, map[string]string{"README.md": "x"})
	r = checkEnvFiles(newEnv(t, dir, nil))
	if findResult(t, r, ".env is not tracked").Status != OK || findResult(t, r, ".env.example").Status != Warn {
		t.Errorf("no example: %+v", r)
	}
}

func TestStagesAndTargets(t *testing.T) {
	df := goodDockerfile + "FROM alpine:3.22 AS payments\nUSER 1000\n"
	dir := newRepo(t, map[string]string{"Dockerfile": df, "compose.yaml": goodCompose})
	if r := checkStagesAndTargets(newEnv(t, dir, nil)); r[0].Status != OK {
		t.Errorf("results = %+v", r)
	}

	noTarget := "services:\n  api:\n    build: .\n  payments:\n    build: .\n"
	dir = newRepo(t, map[string]string{"Dockerfile": df, "compose.yaml": noTarget})
	if r := checkStagesAndTargets(newEnv(t, dir, nil)); r[0].Status != Warn {
		t.Errorf("results = %+v", r)
	}
}

func TestComposeTargetsFeedRootCheck(t *testing.T) {
	df := "FROM golang:1.26 AS build\nFROM alpine:3.22 AS api\nFROM alpine:3.22 AS payments\nUSER 1000\n"
	dir := newRepo(t, map[string]string{"Dockerfile": df, "compose.yaml": goodCompose})
	r := findResult(t, checkDockerfile(newEnv(t, dir, nil)), "do not run as root")
	if r.Status != Fail || !strings.Contains(r.Detail, "stage api") {
		t.Errorf("api target without USER not caught: %+v", r)
	}
}

func TestComposeMigrationGateVariants(t *testing.T) {
	const gate = "\n    depends_on: { migrate: { condition: service_completed_successfully } }\n"
	const viaSeed = "  seed:\n    command: seed" + gate +
		"  app:\n    build: .\n    depends_on: { seed: { condition: service_completed_successfully } }\n"
	cases := []struct {
		name, src string
		want      Status
	}{
		{"through seed, api without command", "services:\n  migrate: { command: migrate }\n" + viaSeed, OK},
		{"api skips the gate", "services:\n  migrate: { command: migrate }\n  api:\n    command: serve\n  seed:\n    command: seed" + gate, Warn},
		{"shell chain in one service", "services:\n  api:\n    command: [sh, -c, 'ferry migrate && ferry serve']\n", OK},
		{"no migration at all", "services:\n  api: { command: serve }\n", Warn},
	}
	for _, c := range cases {
		dir := newRepo(t, map[string]string{"compose.yaml": c.src})
		if r := findResult(t, checkCompose(newEnv(t, dir, nil)), "migration finishes"); r.Status != c.want {
			t.Errorf("%s: %+v", c.name, r)
		}
	}
}

func TestComposeAPIWithPrebuiltImage(t *testing.T) {
	src := "services:\n  migrate: { image: 'ferry:latest', command: migrate }\n  app:\n    image: ferry:latest\n    depends_on: { migrate: { condition: service_completed_successfully } }\n"
	dir := newRepo(t, map[string]string{"compose.yaml": src})
	if r := findResult(t, checkCompose(newEnv(t, dir, nil)), "migration finishes"); r.Status != OK {
		t.Errorf("result = %+v", r)
	}
}
