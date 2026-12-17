package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rahmanhanan7/topodiff/internal/diff"
	"github.com/rahmanhanan7/topodiff/internal/loader"
	"github.com/rahmanhanan7/topodiff/internal/render"
)

func examplesDir(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Clean(filepath.Join(wd, "..", "..", "examples"))
}

func TestComposeAdapterDiff(t *testing.T) {
	ex := examplesDir(t)
	base, err := loader.LoadFromPath(filepath.Join(ex, "base", "docker-compose.yml"))
	if err != nil {
		t.Fatal(err)
	}
	head, err := loader.LoadFromPath(filepath.Join(ex, "head", "docker-compose.yml"))
	if err != nil {
		t.Fatal(err)
	}

	res := diff.Compare(base, head, "base", "head")
	if res.Summary.NodesAdded != 1 {
		t.Fatalf("expected 1 added node (cache), got %d", res.Summary.NodesAdded)
	}
	if res.Summary.NodesRemoved != 0 {
		t.Fatalf("expected 0 removed nodes, got %d", res.Summary.NodesRemoved)
	}
	if res.Summary.NodesModified != 3 {
		t.Fatalf("expected 3 modified nodes, got %d", res.Summary.NodesModified)
	}

	var apiDiff *diff.NodeDiff
	for i := range res.Nodes {
		if res.Nodes[i].ID == "compose:service:api" {
			apiDiff = &res.Nodes[i]
			break
		}
	}
	if apiDiff == nil {
		t.Fatal("missing compose:service:api diff")
	}
	if strings.Contains(apiDiff.YAMLDiff, "rotated-secret-value") {
		t.Fatal("sensitive env value leaked into YAMLDiff")
	}
	if !strings.Contains(apiDiff.YAMLDiff, "<redacted>") {
		t.Fatal("expected <redacted> placeholder in YAMLDiff")
	}
}

func TestKubernetesLinksAndSecretRedaction(t *testing.T) {
	ex := examplesDir(t)
	base, err := loader.LoadFromPath(filepath.Join(ex, "base", "k8s.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	head, err := loader.LoadFromPath(filepath.Join(ex, "head", "k8s.yaml"))
	if err != nil {
		t.Fatal(err)
	}

	res := diff.Compare(base, head, "base", "head")
	if res.Summary.NodesAdded != 4 {
		t.Fatalf("expected 4 added k8s nodes (Ingress, Secret, HPA, TLS Secret), got %d", res.Summary.NodesAdded)
	}
	if res.Summary.NodesModified != 3 {
		t.Fatalf("expected 3 modified k8s nodes, got %d", res.Summary.NodesModified)
	}

	hasEdge := func(src, tgt, kind, status string) bool {
		for _, ed := range res.Edges {
			if ed.Edge.Source == src && ed.Edge.Target == tgt && ed.Edge.Kind == kind && ed.Status == status {
				return true
			}
		}
		return false
	}

	if !hasEdge("k8s:Ingress:prod/web-api-ingress", "k8s:Service:prod/web-api-svc", "routes_to", diff.StatusAdded) {
		t.Fatal("missing added routes_to edge from Ingress to Service")
	}
	if !hasEdge("k8s:Ingress:prod/web-api-ingress", "k8s:Secret:prod/api-tls", "tls_secret", diff.StatusAdded) {
		t.Fatal("missing added tls_secret edge from Ingress to TLS Secret")
	}
	if !hasEdge("k8s:Service:prod/web-api-svc", "k8s:Deployment:prod/web-api", "selects", diff.StatusUnchanged) {
		t.Fatal("missing unchanged selects edge from Service to Deployment")
	}
	if !hasEdge("k8s:HorizontalPodAutoscaler:prod/web-api-hpa", "k8s:Deployment:prod/web-api", "scales", diff.StatusAdded) {
		t.Fatal("missing added scales edge from HPA to Deployment")
	}

	for _, nd := range res.Nodes {
		if nd.ID == "k8s:Secret:prod/api-secrets" {
			if strings.Contains(nd.YAMLDiff, "top-secret-token") {
				t.Fatal("k8s Secret value leaked into YAMLDiff")
			}
			if !strings.Contains(nd.YAMLDiff, "<redacted>") {
				t.Fatal("expected <redacted> in k8s Secret YAMLDiff")
			}
		}
	}
}

func TestDanglingSelectorAndOrphanedDependency(t *testing.T) {
	tmp := t.TempDir()
	baseDir := filepath.Join(tmp, "base")
	headDir := filepath.Join(tmp, "head")
	_ = os.MkdirAll(baseDir, 0o755)
	_ = os.MkdirAll(headDir, 0o755)

	baseYAML := `apiVersion: apps/v1
kind: Deployment
metadata:
  name: worker
spec:
  replicas: 2
  template:
    metadata:
      labels:
        app: worker
    spec:
      containers:
        - name: worker
          image: worker:1.0
---
apiVersion: v1
kind: Service
metadata:
  name: worker-svc
spec:
  selector:
    app: worker
  ports:
    - port: 80
`
	headYAML := `apiVersion: v1
kind: Service
metadata:
  name: worker-svc
spec:
  selector:
    app: worker
  ports:
    - port: 80
`
	if err := os.WriteFile(filepath.Join(baseDir, "app.yaml"), []byte(baseYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(headDir, "app.yaml"), []byte(headYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	base, err := loader.LoadFromPath(baseDir)
	if err != nil {
		t.Fatal(err)
	}
	head, err := loader.LoadFromPath(headDir)
	if err != nil {
		t.Fatal(err)
	}

	res := diff.Compare(base, head, "base", "head")
	codes := map[string]bool{}
	for _, r := range res.Risks {
		codes[r.Code] = true
	}
	if !codes["ORPHANED_DEPENDENCY"] {
		t.Fatal("expected ORPHANED_DEPENDENCY risk")
	}
	if !codes["K8S_DANGLING_SELECTOR"] {
		t.Fatal("expected K8S_DANGLING_SELECTOR risk")
	}
	if res.Summary.RisksHigh == 0 {
		t.Fatal("expected RisksHigh > 0")
	}
}

func TestRenderersAndGitCLI(t *testing.T) {
	ex := examplesDir(t)
	base, _ := loader.LoadFromPath(filepath.Join(ex, "base"))
	head, _ := loader.LoadFromPath(filepath.Join(ex, "head"))
	res := diff.Compare(base, head, "v1", "v2")

	term := render.Terminal(res, false, false)
	if !strings.Contains(term, "topodiff: v1 -> v2") || !strings.Contains(term, "NEW_PUBLIC_EXPOSURE") {
		t.Fatalf("unexpected terminal output:\n%s", term)
	}

	mmd := render.Mermaid(res, true)
	if !strings.HasPrefix(mmd, "flowchart LR") || !strings.Contains(mmd, "<br/>") || strings.Contains(mmd, "&lt;br/&gt;") {
		t.Fatalf("unexpected mermaid output:\n%s", mmd)
	}

	md := render.PRMarkdown(res, false)
	if !strings.Contains(md, "```mermaid") || !strings.Contains(md, "Blast Radius & Risk Alerts") {
		t.Fatalf("unexpected markdown output:\n%s", md)
	}

	htmlOut, err := render.HTML(res)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(htmlOut, "<!DOCTYPE html>") || !strings.Contains(htmlOut, "DecompressionStream") {
		t.Fatal("unexpected HTML output")
	}
	if strings.Contains(htmlOut, "top-secret-token") {
		t.Fatal("secret leaked into HTML payload")
	}

	// Test git commit range + --fail-on-high-risk
	repo := t.TempDir()
	runGit := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	runGit("init")
	runGit("config", "user.email", "test@example.com")
	runGit("config", "user.name", "Test User")

	composePath := filepath.Join(repo, "docker-compose.yml")
	_ = os.WriteFile(composePath, []byte("services:\n  api:\n    image: app:1.0\n    volumes:\n      - data:/data\nvolumes:\n  data:\n"), 0o644)
	runGit("add", ".")
	runGit("commit", "-m", "init")

	_ = os.WriteFile(composePath, []byte("services:\n  api:\n    image: app:2.0\n"), 0o644)
	runGit("add", ".")
	runGit("commit", "-m", "drop volume")

	outJSON := filepath.Join(repo, "out.json")
	code := run([]string{"git", "HEAD~1..HEAD", "--repo", repo, "--format", "json", "-o", outJSON, "--fail-on-high-risk"})
	if code != 2 {
		t.Fatalf("expected exit code 2 on high risk, got %d", code)
	}
	raw, err := os.ReadFile(outJSON)
	if err != nil {
		t.Fatal(err)
	}
	var parsed diff.DiffResult
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed.Summary.RisksHigh != 1 {
		t.Fatalf("expected exactly 1 high risk (STORAGE_REMOVED), got %d", parsed.Summary.RisksHigh)
	}
}
