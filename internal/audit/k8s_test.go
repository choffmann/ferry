package audit

import (
	"strings"
	"testing"
)

func TestParseObjectsMultiDoc(t *testing.T) {
	src := "---\nkind: Service\n---\n---\n- op: add\n  path: /x\n---\nkind: Deployment\n"
	objs, err := parseObjects([]byte(src))
	if err != nil || len(objs) != 2 {
		t.Fatalf("objs = %v, err = %v", objs, err)
	}
}

func argoApp(env, path string) string {
	return "apiVersion: argoproj.io/v1alpha1\nkind: Application\nmetadata:\n  name: ferry-" + env +
		"\nspec:\n  source:\n    path: " + path + "\n"
}

func bothPaths() map[string]string {
	return map[string]string{
		"k8s/overlays/dev/kustomization.yaml":  "resources: []\n",
		"k8s/overlays/prod/kustomization.yaml": "resources: []\n",
		"helm/ferry/Chart.yaml":                "name: ferry\n",
	}
}

func TestChosenPathFromArgo(t *testing.T) {
	files := bothPaths()
	files["argocd/ferry-dev.yaml"] = argoApp("dev", "helm/ferry")
	files["argocd/ferry-prod.yaml"] = argoApp("prod", "helm/ferry")
	if p, why := newEnv(t, newRepo(t, files), nil).chosenPath(); p != pathHelm || !strings.Contains(why, "argocd/") {
		t.Errorf("path = %v (%s), want helm", p, why)
	}

	files["argocd/ferry-dev.yaml"] = argoApp("dev", "k8s/overlays/dev")
	files["argocd/ferry-prod.yaml"] = argoApp("prod", "k8s/overlays/prod")
	if p, why := newEnv(t, newRepo(t, files), nil).chosenPath(); p != pathKustomize {
		t.Errorf("path = %v (%s), want kustomize", p, why)
	}
}

func TestChosenPathFromJustfile(t *testing.T) {
	files := bothPaths()
	files["justfile"] = "up:\n\thelm upgrade --install traefik traefik/traefik\n\thelm upgrade --install ferry helm/ferry\n"
	if p, why := newEnv(t, newRepo(t, files), nil).chosenPath(); p != pathHelm || !strings.Contains(why, "justfile") {
		t.Errorf("path = %v (%s), want helm", p, why)
	}

	// Traefik comes from a chart in both cases and proves nothing.
	files["justfile"] = "up:\n\thelm upgrade --install traefik traefik/traefik\n\tkubectl apply -k k8s/overlays/dev\n"
	if p, why := newEnv(t, newRepo(t, files), nil).chosenPath(); p != pathKustomize {
		t.Errorf("path = %v (%s), want kustomize", p, why)
	}
}

func TestChosenPathOnlyOneDirectory(t *testing.T) {
	files := map[string]string{"k8s/overlays/dev/kustomization.yaml": "resources: []\n"}
	if p, _ := newEnv(t, newRepo(t, files), nil).chosenPath(); p != pathKustomize {
		t.Errorf("path = %v, want kustomize", p)
	}
	if p, _ := newEnv(t, newRepo(t, bothPaths()), nil).chosenPath(); p != pathUnknown {
		t.Errorf("path = %v, want unknown without evidence", p)
	}
}
