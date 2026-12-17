// Package ir defines the canonical Intermediate Representation for infrastructure topology graphs.
package ir

import (
	"fmt"
	"sort"
)

// Node represents an infrastructure component (service, deployment, ingress, volume, etc.).
type Node struct {
	ID        string         `json:"id"`
	Kind      string         `json:"kind"`
	Name      string         `json:"name"`
	Source    string         `json:"source"`
	Namespace string         `json:"namespace,omitempty"`
	FilePath  string         `json:"file_path,omitempty"`
	Metadata  map[string]any `json:"metadata,omitempty"`
	Raw       map[string]any `json:"raw,omitempty"`
}

// Edge represents a directed architectural relationship between two nodes.
type Edge struct {
	Source   string         `json:"source"`
	Target   string         `json:"target"`
	Kind     string         `json:"kind"`
	Label    string         `json:"label,omitempty"`
	Metadata map[string]any `json:"metadata,omitempty"`
}

// ID returns the canonical deduplication identifier for an edge.
func (e *Edge) ID() string {
	return fmt.Sprintf("%s--[%s:%s]-->%s", e.Source, e.Kind, e.Label, e.Target)
}

// Diagnostic represents a structural warning or broken-link notice emitted during parsing.
type Diagnostic struct {
	Severity string `json:"severity"` // "warning" | "info"
	Code     string `json:"code"`
	Message  string `json:"message"`
	NodeID   string `json:"node_id,omitempty"`
	FilePath string `json:"file_path,omitempty"`
}

// Graph holds the unified topology produced by one or more adapters.
type Graph struct {
	Nodes       map[string]*Node
	Edges       map[string]*Edge
	Diagnostics []Diagnostic
}

// NewGraph creates an empty Graph.
func NewGraph() *Graph {
	return &Graph{
		Nodes: make(map[string]*Node),
		Edges: make(map[string]*Edge),
	}
}

// AddNode inserts or merges a node into the graph.
func (g *Graph) AddNode(n *Node) *Node {
	if n.Metadata == nil {
		n.Metadata = make(map[string]any)
	}
	existing, ok := g.Nodes[n.ID]
	if !ok {
		g.Nodes[n.ID] = n
		return n
	}
	for k, v := range n.Metadata {
		existing.Metadata[k] = v
	}
	if len(n.Raw) > 0 {
		existing.Raw = n.Raw
	}
	if n.FilePath != "" {
		existing.FilePath = n.FilePath
	}
	if n.Kind != "" && n.Kind != "external" {
		existing.Kind = n.Kind
	}
	return existing
}

// AddEdge inserts an edge deduplicated by its canonical ID.
func (g *Graph) AddEdge(e *Edge) *Edge {
	g.Edges[e.ID()] = e
	return e
}

// Merge absorbs another Graph into g.
func (g *Graph) Merge(other *Graph) {
	if other == nil {
		return
	}
	for _, n := range other.Nodes {
		g.AddNode(n)
	}
	for _, e := range other.Edges {
		g.AddEdge(e)
	}
	g.Diagnostics = append(g.Diagnostics, other.Diagnostics...)
}

// SortedNodeIDs returns deterministic ascending node IDs.
func (g *Graph) SortedNodeIDs() []string {
	ids := make([]string, 0, len(g.Nodes))
	for id := range g.Nodes {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}
