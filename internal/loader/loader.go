// Package loader discovers and parses YAML infrastructure configs from paths or Git refs.
package loader

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/rahmanhanan7/topodiff/internal/adapter"
	"github.com/rahmanhanan7/topodiff/internal/ir"
	"gopkg.in/yaml.v3"
)

var ignoreDirs = map[string]bool{
	".git":         true,
	"node_modules": true,
	".venv":        true,
	"venv":         true,
	"__pycache__":  true,
	".terraform":   true,
}

func isYAMLFile(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	return ext == ".yml" || ext == ".yaml"
}

func parseYAMLStream(filePath string, data []byte) ([]adapter.ConfigDocument, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var docs []adapter.ConfigDocument
	for {
		var obj any
		err := dec.Decode(&obj)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("failed to parse YAML in %q: %w", filePath, err)
		}
		if m, ok := normalizeYAMLValue(obj).(map[string]any); ok {
			docs = append(docs, adapter.ConfigDocument{
				FilePath: filepath.ToSlash(filePath),
				Content:  m,
			})
		}
	}
	return docs, nil
}

// normalizeYAMLValue guarantees map[string]any recursively for consistent reflection/JSON marshaling.
func normalizeYAMLValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = normalizeYAMLValue(val)
		}
		return out
	case map[any]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[fmt.Sprintf("%v", k)] = normalizeYAMLValue(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = normalizeYAMLValue(val)
		}
		return out
	default:
		return v
	}
}

// LoadFromPath recursively reads YAML files from a file or directory.
func LoadFromPath(target string) (*ir.Graph, error) {
	info, err := os.Stat(target)
	if err != nil {
		return nil, fmt.Errorf("path does not exist: %w", err)
	}

	var docs []adapter.ConfigDocument
	if !info.IsDir() {
		if !isYAMLFile(target) {
			return ir.NewGraph(), nil
		}
		raw, err := os.ReadFile(target)
		if err != nil {
			return nil, err
		}
		parsed, err := parseYAMLStream(filepath.Base(target), raw)
		if err != nil {
			return nil, err
		}
		docs = append(docs, parsed...)
		return adapter.ParseDocuments(docs), nil
	}

	var files []string
	err = filepath.WalkDir(target, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if ignoreDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if isYAMLFile(d.Name()) {
			files = append(files, p)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(files)

	for _, fullPath := range files {
		rel, err := filepath.Rel(target, fullPath)
		if err != nil {
			rel = fullPath
		}
		raw, err := os.ReadFile(fullPath)
		if err != nil {
			return nil, err
		}
		parsed, err := parseYAMLStream(rel, raw)
		if err != nil {
			return nil, err
		}
		docs = append(docs, parsed...)
	}

	return adapter.ParseDocuments(docs), nil
}

func runGit(repo string, args ...string) ([]byte, error) {
	cmdArgs := append([]string{"-C", repo}, args...)
	cmd := exec.Command("git", cmdArgs...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("git %s failed: %s", strings.Join(args, " "), strings.TrimSpace(stderr.String()))
	}
	return stdout.Bytes(), nil
}

// ResolveGitRepoRoot returns the top-level Git directory containing start.
func ResolveGitRepoRoot(start string) (string, error) {
	out, err := runGit(start, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// ListGitRefs returns local branches, tags, and recent commit SHAs for UI selection.
func ListGitRefs(repoPath string) ([]string, error) {
	seen := make(map[string]bool)
	var refs []string
	addRef := func(r string) {
		r = strings.TrimSpace(r)
		if r == "" || seen[r] {
			return
		}
		seen[r] = true
		refs = append(refs, r)
	}

	addRef("working-tree")
	if out, err := runGit(repoPath, "rev-parse", "--abbrev-ref", "HEAD"); err == nil {
		if cur := strings.TrimSpace(string(out)); cur != "" && cur != "HEAD" {
			addRef(cur)
		}
	}
	if out, err := runGit(repoPath, "for-each-ref", "--format=%(refname:short)", "refs/heads", "refs/tags"); err == nil {
		for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			addRef(line)
		}
	}
	if out, err := runGit(repoPath, "log", "-n", "10", "--format=%h"); err == nil {
		for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			addRef(line)
		}
	}
	return refs, nil
}

// LoadFromGit reads YAML configs from a Git ref without modifying the working tree.
func LoadFromGit(repoPath, ref, subpath string) (*ir.Graph, error) {
	treeArgs := []string{"ls-tree", "-r", "--name-only", ref}
	if subpath != "" {
		treeArgs = append(treeArgs, "--", subpath)
	}
	out, err := runGit(repoPath, treeArgs...)
	if err != nil {
		return nil, err
	}

	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	sort.Strings(lines)

	var docs []adapter.ConfigDocument
	for _, relPath := range lines {
		if relPath == "" || !isYAMLFile(relPath) {
			continue
		}
		skip := false
		for _, part := range strings.Split(filepath.ToSlash(relPath), "/") {
			if ignoreDirs[part] {
				skip = true
				break
			}
		}
		if skip {
			continue
		}
		content, err := runGit(repoPath, "show", fmt.Sprintf("%s:%s", ref, relPath))
		if err != nil {
			return nil, err
		}
		parsed, err := parseYAMLStream(relPath, content)
		if err != nil {
			return nil, err
		}
		docs = append(docs, parsed...)
	}

	return adapter.ParseDocuments(docs), nil
}
