package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rahmanhanan7/topodiff/internal/render"
)

func TestServeGitModeLazyNodeDiff(t *testing.T) {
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
	_ = os.WriteFile(composePath, []byte("services:\n  api:\n    image: app:1.0\n"), 0o644)
	runGit("add", ".")
	runGit("commit", "-m", "v1")

	_ = os.WriteFile(composePath, []byte("services:\n  api:\n    image: app:2.0\n"), 0o644)

	srv := New(Config{
		Mode:        "git",
		RepoRoot:    repo,
		DefaultBase: "HEAD",
		DefaultHead: "working-tree",
	})
	h := srv.Handler()

	// 1. Index HTML
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `APP_MODE = "serve"`) {
		t.Fatalf("unexpected index response (%d)", rec.Code)
	}

	// 2. Refs endpoint
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/refs", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("refs failed: %d", rec.Code)
	}
	var refsResp struct {
		Mode        string   `json:"mode"`
		Refs        []string `json:"refs"`
		DefaultBase string   `json:"default_base"`
		DefaultHead string   `json:"default_head"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &refsResp); err != nil {
		t.Fatal(err)
	}
	if refsResp.Mode != "git" || len(refsResp.Refs) < 2 {
		t.Fatalf("unexpected refs payload: %+v", refsResp)
	}

	// 3. Initial diff omits yaml_diff
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/diff?base=HEAD&head=working-tree", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("diff failed: %d", rec.Code)
	}
	var payload render.ViewerPayload
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Summary.NodesModified != 1 || payload.Nodes[0].YAMLDiff != "" {
		t.Fatalf("expected 1 modified node with empty lazy yaml_diff, got %+v", payload.Nodes)
	}

	// 4. Lazy node diff endpoint returns yaml_diff
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/node?id=compose:service:api&base=HEAD&head=working-tree", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("node endpoint failed: %d", rec.Code)
	}
	var nodeResp struct {
		ID       string `json:"id"`
		YAMLDiff string `json:"yaml_diff"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &nodeResp); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(nodeResp.YAMLDiff, "app:2.0") {
		t.Fatalf("expected lazy yaml_diff to include app:2.0, got %q", nodeResp.YAMLDiff)
	}

	// 5. Unknown node returns 404
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/node?id=missing", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown node, got %d", rec.Code)
	}
}
