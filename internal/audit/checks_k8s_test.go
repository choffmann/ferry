package audit

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const apiDeployment = `kind: Deployment
metadata: { name: ferry-api }
spec:
  template:
    spec:
      containers:
        - name: ferry
          image: ferry
          env:
            - name: ADMIN_TOKEN
              valueFrom: { secretKeyRef: { name: ferry, key: ADMIN_TOKEN } }
          readinessProbe: { httpGet: { path: /readyz } }
          livenessProbe: { httpGet: { path: /healthz } }
`

const postgresDeployment = `---
kind: Deployment
metadata: { name: postgres }
spec:
  template:
    spec:
      containers: [{ name: postgres, image: "postgres:17" }]
      volumes: [{ name: data, persistentVolumeClaim: { claimName: postgres-data } }]
---
kind: PersistentVolumeClaim
metadata: { name: postgres-data }
`

const seedJob = `---
kind: Job
metadata: { name: ferry-seed }
spec:
  template:
    spec:
      containers: [{ name: seed, image: ferry, args: ["seed"] }]
`

func kustomizeRepo(t *testing.T, extra map[string]string) string {
	t.Helper()
	files := map[string]string{
		"k8s/base/kustomization.yaml":          "resources: []\n",
		"k8s/overlays/dev/kustomization.yaml":  "resources: [../../base]\n",
		"k8s/overlays/prod/kustomization.yaml": "resources: [../../base]\n",
	}
	for k, v := range extra {
		files[k] = v
	}
	return newRepo(t, files)
}

func kustomizeRunner(dev, prod string) *fakeRunner {
	return &fakeRunner{
		missing: map[string]bool{"helm": true, "just": true, "docker": true},
		responses: map[string]fakeResponse{
			"kubectl kustomize k8s/overlays/dev":  {out: dev},
			"kubectl kustomize k8s/overlays/prod": {out: prod},
		},
	}
}

func k8sResults(t *testing.T, dev, prod string) []Result {
	t.Helper()
	return checkK8s(newEnv(t, kustomizeRepo(t, nil), kustomizeRunner(dev, prod)))
}

func TestK8sGoodManifestsAreOK(t *testing.T) {
	good := apiDeployment + postgresDeployment
	for _, r := range k8sResults(t, good+seedJob, good) {
		if r.Status != OK && r.Status != Info && !strings.Contains(r.Detail, "not chosen") {
			t.Errorf("not ok: %+v", r)
		}
	}
}

func TestProbesOnApi(t *testing.T) {
	noLive := strings.Replace(apiDeployment, "          livenessProbe: { httpGet: { path: /healthz } }\n", "", 1)
	r := findResult(t, k8sResults(t, noLive, noLive), "readiness and liveness")
	if r.Status != Fail || !strings.Contains(r.Detail, "livenessProbe") {
		t.Errorf("result = %+v", r)
	}
	prefixed := strings.Replace(apiDeployment, "ferry-api", "ferry-ferry-api", 1)
	if r := findResult(t, k8sResults(t, prefixed, prefixed), "readiness and liveness"); r.Status != OK {
		t.Errorf("prefixed name: %+v", r)
	}
}

func TestLiteralSecretInEnvFails(t *testing.T) {
	lit := strings.Replace(apiDeployment, "valueFrom: { secretKeyRef: { name: ferry, key: ADMIN_TOKEN } }", "value: geheim", 1)
	r := findResult(t, k8sResults(t, lit, lit), "no literal secrets")
	if r.Status != Fail || !strings.Contains(r.Detail, "ADMIN_TOKEN") || strings.Contains(r.Detail, "geheim") {
		t.Errorf("result = %+v", r)
	}

	url := strings.Replace(apiDeployment, "- name: ADMIN_TOKEN\n              valueFrom: { secretKeyRef: { name: ferry, key: ADMIN_TOKEN } }",
		"- name: DATABASE_URL\n              value: postgres://ferry:dev@postgres/ferry", 1)
	if r := findResult(t, k8sResults(t, url, url), "no literal secrets"); r.Status != Fail {
		t.Errorf("password in URL: %+v", r)
	}

	ref := strings.Replace(url, "ferry:dev@", "ferry:$(POSTGRES_PASSWORD)@", 1)
	if r := findResult(t, k8sResults(t, ref, ref), "no literal secrets"); r.Status != OK {
		t.Errorf("reference in URL: %+v", r)
	}
}

func TestPostgresWithPVC(t *testing.T) {
	sts := "kind: StatefulSet\nmetadata: { name: db }\nspec:\n  template:\n    spec:\n      containers: [{ name: db, image: \"postgres:17\" }]\n  volumeClaimTemplates: [{ metadata: { name: data } }]\n"
	for name, m := range map[string]string{"deployment": postgresDeployment, "statefulset": sts} {
		if r := findResult(t, k8sResults(t, m, m), "Postgres"); r.Status != OK {
			t.Errorf("%s: %+v", name, r)
		}
	}
	bare := "kind: Deployment\nmetadata: { name: postgres }\nspec:\n  template:\n    spec:\n      containers: [{ name: postgres, image: \"postgres:17\" }]\n"
	if r := findResult(t, k8sResults(t, bare, bare), "Postgres"); r.Status != Fail {
		t.Errorf("without PVC: %+v", r)
	}
}

func TestSeedOnlyInDev(t *testing.T) {
	initSeed := strings.Replace(apiDeployment, "      containers:\n", "      initContainers: [{ name: seed, image: ferry, args: [seed] }]\n      containers:\n", 1)
	cases := []struct {
		name, dev, prod string
		want            Status
	}{
		{"init container", initSeed, apiDeployment, OK},
		{"job", apiDeployment + seedJob, apiDeployment, OK},
		{"both", apiDeployment + seedJob, apiDeployment + seedJob, Warn},
		{"none", apiDeployment, apiDeployment, Warn},
	}
	for _, c := range cases {
		if r := findResult(t, k8sResults(t, c.dev, c.prod), "seed data"); r.Status != c.want {
			t.Errorf("%s: %+v", c.name, r)
		}
	}
}

func TestRenderErrorFails(t *testing.T) {
	run := kustomizeRunner(apiDeployment, "")
	run.responses["kubectl kustomize k8s/overlays/prod"] = fakeResponse{
		err: &runError{err: errors.New("exit status 1"), stderr: "error: accumulating resources: x\nmore"}}
	results := checkK8s(newEnv(t, kustomizeRepo(t, nil), run))
	r := findResult(t, results, "overlays render")
	if r.Status != Fail || !strings.Contains(r.Detail, "accumulating resources") || strings.Contains(r.Detail, "more") {
		t.Errorf("result = %+v", r)
	}
	if r := findResult(t, results, "readiness and liveness"); r.Status != OK {
		t.Errorf("dev still renders, probes should be checked there: %+v", r)
	}
}

func TestOtherPathIsSkipped(t *testing.T) {
	r := findResult(t, k8sResults(t, apiDeployment, apiDeployment), "helm lint")
	if r.Status != Skip || !strings.Contains(r.Detail, "not chosen") {
		t.Errorf("result = %+v", r)
	}
}

func TestToolMissingSkips(t *testing.T) {
	results := checkK8s(newEnv(t, kustomizeRepo(t, nil), nil))
	for _, part := range []string{"overlays render", "readiness and liveness", "Postgres"} {
		if r := findResult(t, results, part); r.Status != Skip || !strings.Contains(r.Detail, "kubectl not found") {
			t.Errorf("%s: %+v", part, r)
		}
	}
}

func TestNoManifestsFails(t *testing.T) {
	results := checkK8s(newEnv(t, newRepo(t, map[string]string{"README.md": "x"}), nil))
	var fails int
	for _, r := range results {
		if r.Status == Fail {
			fails++
		}
	}
	if fails != 1 {
		t.Errorf("want exactly one fail for missing manifests: %+v", results)
	}
}

func TestOverlayWithFullDeploymentWarns(t *testing.T) {
	full := "kind: Deployment\nmetadata: { name: ferry-api }\nspec:\n  selector: { matchLabels: { app: ferry-api } }\n  template: { spec: { containers: [{ name: ferry, image: ferry }] } }\n"
	patch := "kind: Deployment\nmetadata: { name: ferry-api }\nspec:\n  replicas: 2\n"
	dir := kustomizeRepo(t, map[string]string{"k8s/overlays/prod/api.yaml": full, "k8s/overlays/dev/patch.yaml": patch})
	r := findResult(t, checkK8s(newEnv(t, dir, kustomizeRunner(apiDeployment, apiDeployment))), "overlays only hold")
	if r.Status != Warn || !strings.Contains(r.Detail, "k8s/overlays/prod/api.yaml") || strings.Contains(r.Detail, "dev/") {
		t.Errorf("result = %+v", r)
	}
}

func TestHelmPath(t *testing.T) {
	dir := newRepo(t, map[string]string{"helm/ferry/Chart.yaml": "name: ferry\n", "helm/values-dev.yaml": "", "helm/values-prod.yaml": ""})
	run := &fakeRunner{missing: map[string]bool{"kubectl": true}, responses: map[string]fakeResponse{
		"helm lint helm/ferry -f helm/values-dev.yaml":            {out: "ok"},
		"helm lint helm/ferry -f helm/values-prod.yaml":           {out: "[ERROR] templates/: bad\n", err: errors.New("exit status 1")},
		"helm template ferry helm/ferry -f helm/values-dev.yaml":  {out: apiDeployment + seedJob},
		"helm template ferry helm/ferry -f helm/values-prod.yaml": {out: apiDeployment},
	}}
	results := checkK8s(newEnv(t, dir, run))
	if r := findResult(t, results, "helm lint"); r.Status != Fail || !strings.Contains(r.Detail, "[ERROR] templates/: bad") {
		t.Errorf("lint: %+v", r)
	}
	if r := findResult(t, results, "seed data"); r.Status != OK {
		t.Errorf("seed: %+v", r)
	}
	if r := findResult(t, results, "overlays render"); r.Status != Skip {
		t.Errorf("kustomize: %+v", r)
	}
}

func TestArgoApplications(t *testing.T) {
	dir := kustomizeRepo(t, map[string]string{
		"argocd/ferry-dev.yaml":  argoApp("dev", "k8s/overlays/dev"),
		"argocd/ferry-prod.yaml": argoApp("prod", "k8s/overlays/prod"),
	})
	for _, r := range checkArgo(newEnv(t, dir, nil)) {
		if r.Status != OK {
			t.Errorf("not ok: %+v", r)
		}
	}

	dir = kustomizeRepo(t, map[string]string{"argocd/ferry-dev.yaml": argoApp("dev", "k8s/overlays/staging")})
	results := checkArgo(newEnv(t, dir, nil))
	if r := findResult(t, results, "Applications for dev and prod"); r.Status != Fail || !strings.Contains(r.Detail, "prod") {
		t.Errorf("missing prod: %+v", r)
	}
	if r := findResult(t, results, "existing directories"); r.Status != Warn || !strings.Contains(r.Detail, "k8s/overlays/staging") {
		t.Errorf("missing path: %+v", r)
	}
}

func TestClusterFiles(t *testing.T) {
	dir := newRepo(t, map[string]string{"cluster/traefik-values.yaml": ""})
	r := checkCluster(newEnv(t, dir, nil))
	if r[0].Status != Fail || r[0].Detail != "missing: cluster/kind.yaml" {
		t.Errorf("results = %+v", r)
	}
}

// Set FERRY_AUDIT_SOLUTIONS to the solutions directory of the course
// repository. The reference must pass without a single fail.
func TestK8sAgainstReferenceSolution(t *testing.T) {
	root := os.Getenv("FERRY_AUDIT_SOLUTIONS")
	if root == "" {
		t.Skip("FERRY_AUDIT_SOLUTIONS not set")
	}
	for _, tool := range []string{"kubectl", "helm"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not found", tool)
		}
	}
	dir := newRepo(t, map[string]string{"README.md": "x"})
	for _, block := range []string{"block-09/cluster", "block-10/k8s", "block-10/helm", "block-11/argocd", "block-11/cluster", "block-11/helm"} {
		src := filepath.Join(root, filepath.FromSlash(block))
		dst := filepath.Join(dir, filepath.Base(block))
		if err := os.MkdirAll(dst, 0o755); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command("cp", "-r", src+"/.", dst).CombinedOutput(); err != nil {
			t.Fatalf("cp %s: %v\n%s", block, err, out)
		}
	}
	check := func(variant string) {
		env := newEnv(t, dir, ExecRunner{})
		results := append(checkCluster(env), checkK8s(env)...)
		results = append(results, checkArgo(env)...)
		for _, r := range results {
			if r.Status == Fail || r.Status == Warn {
				t.Errorf("%s: %+v", variant, r)
			}
		}
	}
	check("kustomize")
	for _, e := range []string{"dev", "prod"} {
		writeFiles(t, dir, map[string]string{"argocd/ferry-" + e + ".yaml": argoApp(e, "helm/ferry")})
	}
	check("helm")
}

// The state after lab 9: plain manifests, no overlays yet.
func TestPlainManifestsAreStillJudged(t *testing.T) {
	dir := newRepo(t, map[string]string{"k8s/ferry-api.yaml": apiDeployment, "k8s/postgres.yaml": postgresDeployment})
	results := checkK8s(newEnv(t, dir, nil))
	if r := findResult(t, results, "overlays render"); r.Status != Fail || r.Detail != "missing: k8s/overlays/dev, k8s/overlays/prod" {
		t.Errorf("overlays: %+v", r)
	}
	for _, part := range []string{"readiness and liveness", "Postgres", "no literal secrets"} {
		if r := findResult(t, results, part); r.Status != OK {
			t.Errorf("%s: %+v", part, r)
		}
	}
}
