package loader

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadFromPathIgnoresDirsAndNonYAML(t *testing.T) {
	tmp := t.TempDir()
	_ = os.MkdirAll(filepath.Join(tmp, ".git"), 0o755)
	_ = os.MkdirAll(filepath.Join(tmp, "node_modules"), 0o755)

	// Ignored directories should not be walked
	_ = os.WriteFile(filepath.Join(tmp, ".git", "broken.yaml"), []byte(":::invalid:::"), 0o644)
	_ = os.WriteFile(filepath.Join(tmp, "node_modules", "ignored.yml"), []byte("services:\n  bad: {}\n"), 0o644)
	_ = os.WriteFile(filepath.Join(tmp, "README.txt"), []byte("hello"), 0o644)
	_ = os.WriteFile(filepath.Join(tmp, "docker-compose.yml"), []byte("services:\n  web:\n    image: nginx:1.27\n"), 0o644)

	g, err := LoadFromPath(tmp)
	if err != nil {
		t.Fatalf("LoadFromPath failed: %v", err)
	}
	if g.Nodes["compose:service:web"] == nil || len(g.Nodes) != 1 {
		t.Fatalf("expected only compose:service:web node, got %+v", g.Nodes)
	}

	// Non-YAML single file returns empty graph cleanly
	emptyG, err := LoadFromPath(filepath.Join(tmp, "README.txt"))
	if err != nil || len(emptyG.Nodes) != 0 {
		t.Fatalf("expected empty graph for non-YAML file, got %+v, err=%v", emptyG, err)
	}
}

func TestLoadFromPathInvalidYAMLReturnsError(t *testing.T) {
	tmp := t.TempDir()
	_ = os.WriteFile(filepath.Join(tmp, "bad.yaml"), []byte("services:\n  web: [\n"), 0o644)
	_, err := LoadFromPath(tmp)
	if err == nil || !strings.Contains(err.Error(), "bad.yaml") {
		t.Fatalf("expected parse error mentioning bad.yaml, got %v", err)
	}
}

func TestResolveAndListGitRefs(t *testing.T) {
	repo := t.TempDir()
	runGit := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	runGit("init", "-b", "main")
	runGit("config", "user.email", "test@example.com")
	runGit("config", "user.name", "Test User")
	_ = os.WriteFile(filepath.Join(repo, "compose.yml"), []byte("services:\n  app:\n    image: app:1.0\n"), 0o644)
	runGit("add", ".")
	runGit("commit", "-m", "init")

	sub := filepath.Join(repo, "nested")
	_ = os.MkdirAll(sub, 0o755)
	root, err := ResolveGitRepoRoot(sub)
	if err != nil {
		t.Fatal(err)
	}
	if root != repo {
		t.Fatalf("expected repo root %q, got %q", repo, root)
	}

	refs, err := ListGitRefs(repo)
	if err != nil {
		t.Fatal(err)
	}
	if len(refs) < 2 || refs[0] != "working-tree" {
		t.Fatalf("unexpected refs: %v", refs)
	}
}
