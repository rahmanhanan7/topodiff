package ir

import "testing"

func TestGraphAddMergeAndDeduplication(t *testing.T) {
	g1 := NewGraph()
	g1.AddNode(&Node{
		ID:       "compose:service:api",
		Kind:     "external",
		Name:     "api",
		Source:   "compose",
		Metadata: map[string]any{"missing": true},
	})
	// Re-adding with concrete kind and metadata should merge cleanly
	merged := g1.AddNode(&Node{
		ID:       "compose:service:api",
		Kind:     "service",
		Name:     "api",
		Source:   "compose",
		FilePath: "docker-compose.yml",
		Metadata: map[string]any{"image": "acme/api:1.0"},
		Raw:      map[string]any{"image": "acme/api:1.0"},
	})
	if merged.Kind != "service" || merged.FilePath != "docker-compose.yml" {
		t.Fatalf("unexpected merged node: %+v", merged)
	}
	if merged.Metadata["image"] != "acme/api:1.0" || merged.Metadata["missing"] != true {
		t.Fatalf("expected merged metadata, got %+v", merged.Metadata)
	}

	e := &Edge{Source: "compose:service:api", Target: "compose:service:db", Kind: "depends_on", Label: "depends_on"}
	g1.AddEdge(e)
	g1.AddEdge(e) // duplicate should deduplicate by ID
	if len(g1.Edges) != 1 {
		t.Fatalf("expected 1 deduplicated edge, got %d", len(g1.Edges))
	}

	g2 := NewGraph()
	g2.AddNode(&Node{ID: "compose:service:db", Kind: "service", Name: "db", Source: "compose"})
	g2.Diagnostics = append(g2.Diagnostics, Diagnostic{Severity: "info", Code: "TEST", Message: "ok"})
	g1.Merge(g2)

	ids := g1.SortedNodeIDs()
	if len(ids) != 2 || ids[0] != "compose:service:api" || ids[1] != "compose:service:db" {
		t.Fatalf("unexpected SortedNodeIDs: %v", ids)
	}
	if len(g1.Diagnostics) != 1 {
		t.Fatalf("expected merged diagnostics, got %d", len(g1.Diagnostics))
	}
}
