// Package server provides a live local HTTP UI and JSON API for topodiff serve.
package server

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"sync"
	"time"

	"github.com/rahmanhanan7/topodiff/internal/diff"
	"github.com/rahmanhanan7/topodiff/internal/ir"
	"github.com/rahmanhanan7/topodiff/internal/loader"
	"github.com/rahmanhanan7/topodiff/internal/render"
)

// Config configures the live topodiff HTTP server in either directory or Git mode.
type Config struct {
	Mode        string // "dir" | "git"
	BasePath    string // used when Mode == "dir"
	HeadPath    string // used when Mode == "dir"
	RepoRoot    string // used when Mode == "git"
	SubPath     string // optional subdirectory when Mode == "git"
	DefaultBase string
	DefaultHead string
}

// Server serves the interactive topology UI and lazy diff APIs.
type Server struct {
	cfg   Config
	mu    sync.RWMutex
	cache map[string]*diff.DiffResult
}

// New creates a new topodiff HTTP Server.
func New(cfg Config) *Server {
	if cfg.Mode == "" {
		cfg.Mode = "dir"
	}
	return &Server{
		cfg:   cfg,
		cache: make(map[string]*diff.DiffResult),
	}
}

// Handler returns the HTTP handler for the server.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleIndex)
	mux.HandleFunc("/api/refs", s.handleRefs)
	mux.HandleFunc("/api/diff", s.handleDiff)
	mux.HandleFunc("/api/node", s.handleNode)
	return mux
}

// ListenAndServe starts the HTTP server on addr.
func (s *Server) ListenAndServe(addr string) error {
	srv := &http.Server{
		Addr:              addr,
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	return srv.ListenAndServe()
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(render.ViewerTemplate("live", "serve", "")))
}

func (s *Server) handleRefs(w http.ResponseWriter, _ *http.Request) {
	if s.cfg.Mode == "dir" {
		writeJSON(w, http.StatusOK, map[string]any{
			"mode":         "dir",
			"refs":         []string{s.cfg.BasePath, s.cfg.HeadPath},
			"default_base": s.cfg.BasePath,
			"default_head": s.cfg.HeadPath,
		})
		return
	}

	refs, err := loader.ListGitRefs(s.cfg.RepoRoot)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defBase := s.cfg.DefaultBase
	if defBase == "" {
		defBase = pickDefaultBase(refs)
	}
	defHead := s.cfg.DefaultHead
	if defHead == "" {
		defHead = "working-tree"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"mode":         "git",
		"refs":         refs,
		"default_base": defBase,
		"default_head": defHead,
	})
}

func pickDefaultBase(refs []string) string {
	for _, candidate := range []string{"main", "master", "HEAD"} {
		for _, r := range refs {
			if r == candidate {
				return r
			}
		}
	}
	for _, r := range refs {
		if r != "working-tree" {
			return r
		}
	}
	return "HEAD"
}

func (s *Server) computeDiff(baseRef, headRef string, allowCache bool) (*diff.DiffResult, error) {
	if s.cfg.Mode == "dir" {
		if allowCache {
			s.mu.RLock()
			cached, ok := s.cache["dir"]
			s.mu.RUnlock()
			if ok {
				return cached, nil
			}
		}
		b, err := loader.LoadFromPath(s.cfg.BasePath)
		if err != nil {
			return nil, err
		}
		h, err := loader.LoadFromPath(s.cfg.HeadPath)
		if err != nil {
			return nil, err
		}
		res := diff.Compare(b, h, s.cfg.BasePath, s.cfg.HeadPath)
		s.mu.Lock()
		s.cache["dir"] = res
		s.mu.Unlock()
		return res, nil
	}

	if baseRef == "" {
		baseRef = s.cfg.DefaultBase
	}
	if baseRef == "" {
		refs, err := loader.ListGitRefs(s.cfg.RepoRoot)
		if err == nil {
			baseRef = pickDefaultBase(refs)
		} else {
			baseRef = "HEAD"
		}
	}
	if headRef == "" {
		headRef = s.cfg.DefaultHead
	}
	if headRef == "" {
		headRef = "working-tree"
	}

	cacheKey := baseRef + ".." + headRef
	if allowCache && baseRef != "working-tree" && headRef != "working-tree" {
		s.mu.RLock()
		cached, ok := s.cache[cacheKey]
		s.mu.RUnlock()
		if ok {
			return cached, nil
		}
	}

	loadGitOrWorktree := func(ref string) (*ir.Graph, error) {
		if ref == "working-tree" {
			target := s.cfg.RepoRoot
			if s.cfg.SubPath != "" {
				target = filepath.Join(s.cfg.RepoRoot, s.cfg.SubPath)
			}
			return loader.LoadFromPath(target)
		}
		return loader.LoadFromGit(s.cfg.RepoRoot, ref, s.cfg.SubPath)
	}

	b, err := loadGitOrWorktree(baseRef)
	if err != nil {
		return nil, err
	}
	h, err := loadGitOrWorktree(headRef)
	if err != nil {
		return nil, err
	}
	res := diff.Compare(b, h, baseRef, headRef)

	if baseRef != "working-tree" && headRef != "working-tree" {
		s.mu.Lock()
		s.cache[cacheKey] = res
		s.mu.Unlock()
	}
	return res, nil
}

func (s *Server) handleDiff(w http.ResponseWriter, r *http.Request) {
	baseRef := r.URL.Query().Get("base")
	headRef := r.URL.Query().Get("head")
	// Refresh dir mode on explicit /api/diff calls; Git committed refs still use cache.
	allowCache := s.cfg.Mode != "dir"
	res, err := s.computeDiff(baseRef, headRef, allowCache)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	// Omit yaml_diff from initial graph load for fast rendering; /api/node fetches on demand.
	writeJSON(w, http.StatusOK, render.ToViewerPayload(res, false))
}

func (s *Server) handleNode(w http.ResponseWriter, r *http.Request) {
	nodeID := r.URL.Query().Get("id")
	if nodeID == "" {
		writeError(w, http.StatusBadRequest, "missing node id")
		return
	}
	baseRef := r.URL.Query().Get("base")
	headRef := r.URL.Query().Get("head")
	res, err := s.computeDiff(baseRef, headRef, true)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	for _, nd := range res.Nodes {
		if nd.ID == nodeID {
			writeJSON(w, http.StatusOK, map[string]any{
				"id":        nd.ID,
				"yaml_diff": nd.YAMLDiff,
			})
			return
		}
	}
	writeError(w, http.StatusNotFound, "node not found")
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
