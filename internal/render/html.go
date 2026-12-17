package render

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"html"
	"strings"

	"github.com/rahmanhanan7/topodiff/internal/diff"
	"github.com/rahmanhanan7/topodiff/internal/ir"
)

//go:embed viewer.html
var viewerHTML string

// ViewerNode strips bulky Raw YAML maps from the embedded viewer payload since
// the UI renders precomputed YAMLDiff and Metadata.
type ViewerNode struct {
	ID        string         `json:"id"`
	Kind      string         `json:"kind"`
	Name      string         `json:"name"`
	Source    string         `json:"source"`
	Namespace string         `json:"namespace,omitempty"`
	FilePath  string         `json:"file_path,omitempty"`
	Metadata  map[string]any `json:"metadata,omitempty"`
}

// ViewerNodeDiff is the compact node diff sent to the web UI.
type ViewerNodeDiff struct {
	ID       string      `json:"id"`
	Status   string      `json:"status"`
	Base     *ViewerNode `json:"base,omitempty"`
	Head     *ViewerNode `json:"head,omitempty"`
	Changes  []string    `json:"changes,omitempty"`
	YAMLDiff string      `json:"yaml_diff,omitempty"`
}

// ViewerPayload is the compact JSON schema consumed by viewer.html.
type ViewerPayload struct {
	BaseLabel   string                `json:"base_label"`
	HeadLabel   string                `json:"head_label"`
	Summary     diff.DiffSummary      `json:"summary"`
	Nodes       []ViewerNodeDiff      `json:"nodes"`
	Edges       []diff.EdgeDiff       `json:"edges"`
	Risks       []diff.RiskFinding    `json:"risks"`
	Diagnostics diff.DiagnosticsGroup `json:"diagnostics"`
}

func toViewerNode(n *ir.Node) *ViewerNode {
	if n == nil {
		return nil
	}
	return &ViewerNode{
		ID:        n.ID,
		Kind:      n.Kind,
		Name:      n.Name,
		Source:    n.Source,
		Namespace: n.Namespace,
		FilePath:  n.FilePath,
		Metadata:  n.Metadata,
	}
}

// ToViewerPayload builds a compact ViewerPayload, optionally omitting yaml_diff for lazy loading.
func ToViewerPayload(d *diff.DiffResult, includeYAMLDiff bool) ViewerPayload {
	nodes := make([]ViewerNodeDiff, 0, len(d.Nodes))
	for _, nd := range d.Nodes {
		yd := ""
		if includeYAMLDiff {
			yd = nd.YAMLDiff
		}
		nodes = append(nodes, ViewerNodeDiff{
			ID:       nd.ID,
			Status:   nd.Status,
			Base:     toViewerNode(nd.Base),
			Head:     toViewerNode(nd.Head),
			Changes:  nd.Changes,
			YAMLDiff: yd,
		})
	}
	return ViewerPayload{
		BaseLabel:   d.BaseLabel,
		HeadLabel:   d.HeadLabel,
		Summary:     d.Summary,
		Nodes:       nodes,
		Edges:       d.Edges,
		Risks:       d.Risks,
		Diagnostics: d.Diagnostics,
	}
}

// ViewerTemplate returns the embedded viewer.html configured for either static or live serve mode.
func ViewerTemplate(title, mode, gzipB64 string) string {
	out := strings.Replace(viewerHTML, "__TITLE__", html.EscapeString(title), 1)
	out = strings.Replace(out, "__MODE__", mode, 1)
	out = strings.Replace(out, "__DIFF_GZIP__", gzipB64, 1)
	return out
}

// HTML renders a self-contained interactive topology diff viewer with a gzip-compressed payload.
func HTML(d *diff.DiffResult) (string, error) {
	payload := ToViewerPayload(d, true)
	rawJSON, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}

	var buf bytes.Buffer
	gz, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return "", err
	}
	if _, err := gz.Write(rawJSON); err != nil {
		return "", err
	}
	if err := gz.Close(); err != nil {
		return "", err
	}

	b64 := base64.StdEncoding.EncodeToString(buf.Bytes())
	return ViewerTemplate(d.BaseLabel+" -> "+d.HeadLabel, "static", b64), nil
}
