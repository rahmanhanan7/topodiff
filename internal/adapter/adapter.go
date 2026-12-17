// Package adapter defines the pluggable parser interface for infrastructure formats.
package adapter

import "github.com/rahmanhanan7/topodiff/internal/ir"

// ConfigDocument holds a single parsed configuration document and its source file path.
type ConfigDocument struct {
	FilePath string
	Format   string         // "" / "yaml" | "hcl" | "tfjson" | "tfplan"
	RawBytes []byte         // raw file bytes (used by HCL parser)
	Content  map[string]any // parsed object map (used by YAML/JSON adapters)
}

// Adapter converts matching infrastructure configuration documents into a topology Graph.
// To support additional formats (such as Ansible), implement Adapter and register
// it in DefaultAdapters.
type Adapter interface {
	Name() string
	CanParse(doc ConfigDocument) bool
	Parse(docs []ConfigDocument) *ir.Graph
}

// DefaultAdapters returns the built-in infrastructure adapters in detection order.
func DefaultAdapters() []Adapter {
	return []Adapter{
		&KubernetesAdapter{},
		&ComposeAdapter{},
		&TerraformAdapter{},
	}
}

// ParseDocuments dispatches documents across matching adapters and merges the resulting graph.
func ParseDocuments(docs []ConfigDocument, adapters ...Adapter) *ir.Graph {
	if len(adapters) == 0 {
		adapters = DefaultAdapters()
	}
	buckets := make(map[string][]ConfigDocument, len(adapters))
	byName := make(map[string]Adapter, len(adapters))
	order := make([]string, 0, len(adapters))
	for _, a := range adapters {
		name := a.Name()
		byName[name] = a
		order = append(order, name)
	}

	for _, doc := range docs {
		for _, a := range adapters {
			if a.CanParse(doc) {
				buckets[a.Name()] = append(buckets[a.Name()], doc)
				break
			}
		}
	}

	out := ir.NewGraph()
	for _, name := range order {
		if b := buckets[name]; len(b) > 0 {
			out.Merge(byName[name].Parse(b))
		}
	}
	return out
}

func asMap(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return nil
}

func asSlice(v any) []any {
	if s, ok := v.([]any); ok {
		return s
	}
	return nil
}

func asString(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}
