// Package diff computes structural graph differences, YAML diffs, and blast-radius risks.
package diff

import (
	"fmt"
	"reflect"
	"sort"
	"strings"

	"github.com/rahmanhanan7/topodiff/internal/ir"
	"gopkg.in/yaml.v3"
)

const (
	StatusAdded     = "added"
	StatusRemoved   = "removed"
	StatusModified  = "modified"
	StatusUnchanged = "unchanged"
)

// RiskFinding highlights a high-impact architectural or operational change.
type RiskFinding struct {
	Severity string `json:"severity"` // "high" | "medium" | "info"
	Code     string `json:"code"`
	Message  string `json:"message"`
	NodeID   string `json:"node_id,omitempty"`
}

// NodeDiff captures the base/head comparison for one canonical node.
type NodeDiff struct {
	ID       string   `json:"id"`
	Status   string   `json:"status"`
	Base     *ir.Node `json:"base"`
	Head     *ir.Node `json:"head"`
	Changes  []string `json:"changes,omitempty"`
	YAMLDiff string   `json:"yaml_diff,omitempty"`
}

// ActiveNode returns the head node if present, otherwise the base node.
func (nd *NodeDiff) ActiveNode() *ir.Node {
	if nd.Head != nil {
		return nd.Head
	}
	return nd.Base
}

// EdgeDiff captures the comparison for a directed edge.
type EdgeDiff struct {
	ID     string   `json:"id"`
	Status string   `json:"status"`
	Edge   *ir.Edge `json:"edge"`
}

// DiffSummary holds aggregated counts across nodes, edges, and risks.
type DiffSummary struct {
	NodesAdded     int `json:"nodes_added"`
	NodesRemoved   int `json:"nodes_removed"`
	NodesModified  int `json:"nodes_modified"`
	NodesUnchanged int `json:"nodes_unchanged"`
	EdgesAdded     int `json:"edges_added"`
	EdgesRemoved   int `json:"edges_removed"`
	EdgesUnchanged int `json:"edges_unchanged"`
	RisksHigh      int `json:"risks_high"`
	RisksMedium    int `json:"risks_medium"`
}

// DiffResult is the complete topology comparison output.
type DiffResult struct {
	BaseLabel   string           `json:"base_label"`
	HeadLabel   string           `json:"head_label"`
	Summary     DiffSummary      `json:"summary"`
	Nodes       []NodeDiff       `json:"nodes"`
	Edges       []EdgeDiff       `json:"edges"`
	Risks       []RiskFinding    `json:"risks"`
	Diagnostics DiagnosticsGroup `json:"diagnostics"`
}

// DiagnosticsGroup retains base and head parser warnings.
type DiagnosticsGroup struct {
	Base []ir.Diagnostic `json:"base"`
	Head []ir.Diagnostic `json:"head"`
}

// HasChanges returns true if any nodes or edges were added, removed, or modified.
func (d *DiffResult) HasChanges() bool {
	s := d.Summary
	return s.NodesAdded > 0 || s.NodesRemoved > 0 || s.NodesModified > 0 || s.EdgesAdded > 0 || s.EdgesRemoved > 0
}

// Compare computes the structural diff between base and head topology graphs.
func Compare(base, head *ir.Graph, baseLabel, headLabel string) *DiffResult {
	if base == nil {
		base = ir.NewGraph()
	}
	if head == nil {
		head = ir.NewGraph()
	}

	nodeIDSet := make(map[string]struct{}, len(base.Nodes)+len(head.Nodes))
	for id := range base.Nodes {
		nodeIDSet[id] = struct{}{}
	}
	for id := range head.Nodes {
		nodeIDSet[id] = struct{}{}
	}
	allNodeIDs := make([]string, 0, len(nodeIDSet))
	for id := range nodeIDSet {
		allNodeIDs = append(allNodeIDs, id)
	}
	sort.Strings(allNodeIDs)

	var nodeDiffs []NodeDiff
	var summary DiffSummary

	for _, id := range allNodeIDs {
		bn := base.Nodes[id]
		hn := head.Nodes[id]
		switch {
		case bn == nil && hn != nil:
			summary.NodesAdded++
			nodeDiffs = append(nodeDiffs, NodeDiff{
				ID:       id,
				Status:   StatusAdded,
				Head:     hn,
				Changes:  []string{"added"},
				YAMLDiff: buildYAMLDiff(nil, hn, baseLabel, headLabel),
			})
		case bn != nil && hn == nil:
			summary.NodesRemoved++
			nodeDiffs = append(nodeDiffs, NodeDiff{
				ID:       id,
				Status:   StatusRemoved,
				Base:     bn,
				Changes:  []string{"removed"},
				YAMLDiff: buildYAMLDiff(bn, nil, baseLabel, headLabel),
			})
		case bn != nil && hn != nil:
			if !reflect.DeepEqual(bn.Raw, hn.Raw) || !reflect.DeepEqual(bn.Metadata, hn.Metadata) || bn.Kind != hn.Kind {
				summary.NodesModified++
				nodeDiffs = append(nodeDiffs, NodeDiff{
					ID:       id,
					Status:   StatusModified,
					Base:     bn,
					Head:     hn,
					Changes:  extractPropertyChanges(bn, hn),
					YAMLDiff: buildYAMLDiff(bn, hn, baseLabel, headLabel),
				})
			} else {
				summary.NodesUnchanged++
				nodeDiffs = append(nodeDiffs, NodeDiff{
					ID:     id,
					Status: StatusUnchanged,
					Base:   bn,
					Head:   hn,
				})
			}
		}
	}

	edgeIDSet := make(map[string]struct{}, len(base.Edges)+len(head.Edges))
	for id := range base.Edges {
		edgeIDSet[id] = struct{}{}
	}
	for id := range head.Edges {
		edgeIDSet[id] = struct{}{}
	}
	allEdgeIDs := make([]string, 0, len(edgeIDSet))
	for id := range edgeIDSet {
		allEdgeIDs = append(allEdgeIDs, id)
	}
	sort.Strings(allEdgeIDs)

	var edgeDiffs []EdgeDiff
	for _, id := range allEdgeIDs {
		be := base.Edges[id]
		he := head.Edges[id]
		switch {
		case be == nil && he != nil:
			summary.EdgesAdded++
			edgeDiffs = append(edgeDiffs, EdgeDiff{ID: id, Status: StatusAdded, Edge: he})
		case be != nil && he == nil:
			summary.EdgesRemoved++
			edgeDiffs = append(edgeDiffs, EdgeDiff{ID: id, Status: StatusRemoved, Edge: be})
		case he != nil:
			summary.EdgesUnchanged++
			edgeDiffs = append(edgeDiffs, EdgeDiff{ID: id, Status: StatusUnchanged, Edge: he})
		}
	}

	risks := analyzeRisks(base, head, nodeDiffs)
	for _, r := range risks {
		switch r.Severity {
		case "high":
			summary.RisksHigh++
		case "medium":
			summary.RisksMedium++
		}
	}

	return &DiffResult{
		BaseLabel: baseLabel,
		HeadLabel: headLabel,
		Summary:   summary,
		Nodes:     nodeDiffs,
		Edges:     edgeDiffs,
		Risks:     risks,
		Diagnostics: DiagnosticsGroup{
			Base: append([]ir.Diagnostic(nil), base.Diagnostics...),
			Head: append([]ir.Diagnostic(nil), head.Diagnostics...),
		},
	}
}

func dumpNormalized(raw map[string]any) []string {
	if len(raw) == 0 {
		return nil
	}
	b, err := yaml.Marshal(raw)
	if err != nil {
		return nil
	}
	trimmed := strings.TrimRight(string(b), "\n")
	if trimmed == "" {
		return nil
	}
	return strings.Split(trimmed, "\n")
}

func buildYAMLDiff(baseNode, headNode *ir.Node, labelA, labelB string) string {
	var baseLines, headLines []string
	fromFile, toFile := "/dev/null", "/dev/null"
	if baseNode != nil {
		baseLines = dumpNormalized(baseNode.Raw)
		fromFile = labelA + "/" + baseNode.FilePath
	}
	if headNode != nil {
		headLines = dumpNormalized(headNode.Raw)
		toFile = labelB + "/" + headNode.FilePath
	}
	if reflect.DeepEqual(baseLines, headLines) {
		return ""
	}
	return unifiedDiff(baseLines, headLines, fromFile, toFile, 3)
}

// unifiedDiff computes a standard unified diff over line slices using LCS.
// Common prefix and suffix lines are stripped first so large manifests only
// allocate DP state for the changed middle window.
func unifiedDiff(a, b []string, fromFile, toFile string, context int) string {
	prefix := 0
	for prefix < len(a) && prefix < len(b) && a[prefix] == b[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(a)-prefix && suffix < len(b)-prefix && a[len(a)-1-suffix] == b[len(b)-1-suffix] {
		suffix++
	}

	aMid := a[prefix : len(a)-suffix]
	bMid := b[prefix : len(b)-suffix]
	m, n := len(aMid), len(bMid)

	type diffOp struct {
		kind byte // ' ', '+', '-'
		line string
		aIdx int
		bIdx int
	}
	var ops []diffOp
	for k := 0; k < prefix; k++ {
		ops = append(ops, diffOp{' ', a[k], k + 1, k + 1})
	}

	if m*n > 2_000_000 {
		// Guard memory on exceptionally large diffs
		for i, line := range aMid {
			ops = append(ops, diffOp{'-', line, prefix + i + 1, prefix + 1})
		}
		for j, line := range bMid {
			ops = append(ops, diffOp{'+', line, prefix + m + 1, prefix + j + 1})
		}
	} else {
		dp := make([][]int, m+1)
		for i := range dp {
			dp[i] = make([]int, n+1)
		}
		for i := m - 1; i >= 0; i-- {
			for j := n - 1; j >= 0; j-- {
				if aMid[i] == bMid[j] {
					dp[i][j] = dp[i+1][j+1] + 1
				} else if dp[i+1][j] >= dp[i][j+1] {
					dp[i][j] = dp[i+1][j]
				} else {
					dp[i][j] = dp[i][j+1]
				}
			}
		}

		i, j := 0, 0
		for i < m && j < n {
			if aMid[i] == bMid[j] {
				ops = append(ops, diffOp{' ', aMid[i], prefix + i + 1, prefix + j + 1})
				i++
				j++
			} else if dp[i+1][j] >= dp[i][j+1] {
				ops = append(ops, diffOp{'-', aMid[i], prefix + i + 1, prefix + j + 1})
				i++
			} else {
				ops = append(ops, diffOp{'+', bMid[j], prefix + i + 1, prefix + j + 1})
				j++
			}
		}
		for i < m {
			ops = append(ops, diffOp{'-', aMid[i], prefix + i + 1, prefix + j + 1})
			i++
		}
		for j < n {
			ops = append(ops, diffOp{'+', bMid[j], prefix + i + 1, prefix + j + 1})
			j++
		}
	}

	for k := 0; k < suffix; k++ {
		aPos := len(a) - suffix + k + 1
		bPos := len(b) - suffix + k + 1
		ops = append(ops, diffOp{' ', a[aPos-1], aPos, bPos})
	}

	// Group into hunks around changed operations
	type span struct{ start, end int }
	var hunks []span
	for idx, op := range ops {
		if op.kind == ' ' {
			continue
		}
		s := idx - context
		if s < 0 {
			s = 0
		}
		e := idx + context + 1
		if e > len(ops) {
			e = len(ops)
		}
		if len(hunks) > 0 && s <= hunks[len(hunks)-1].end {
			hunks[len(hunks)-1].end = e
		} else {
			hunks = append(hunks, span{s, e})
		}
	}
	if len(hunks) == 0 {
		return ""
	}

	var out strings.Builder
	fmt.Fprintf(&out, "--- %s\n+++ %s\n", fromFile, toFile)
	for _, h := range hunks {
		var aStart, bStart, aCount, bCount int
		for k := h.start; k < h.end; k++ {
			op := ops[k]
			if aStart == 0 {
				aStart = op.aIdx
				bStart = op.bIdx
			}
			switch op.kind {
			case ' ':
				aCount++
				bCount++
			case '-':
				aCount++
			case '+':
				bCount++
			}
		}
		if aCount == 0 && aStart > 0 {
			aStart--
		}
		if bCount == 0 && bStart > 0 {
			bStart--
		}
		fmt.Fprintf(&out, "@@ -%d,%d +%d,%d @@\n", aStart, aCount, bStart, bCount)
		for k := h.start; k < h.end; k++ {
			fmt.Fprintf(&out, "%c%s\n", ops[k].kind, ops[k].line)
		}
	}
	return strings.TrimRight(out.String(), "\n")
}

func extractPropertyChanges(baseNode, headNode *ir.Node) []string {
	var changes []string
	bm := baseNode.Metadata
	hm := headNode.Metadata

	scalars := []struct{ key, label string }{
		{"image", "image"},
		{"replicas", "replicas"},
		{"cpu_limit", "cpu"},
		{"memory_limit", "memory"},
		{"service_type", "service_type"},
		{"storage", "storage"},
		{"ingress_class", "ingress_class"},
		{"min_replicas", "min_replicas"},
		{"max_replicas", "max_replicas"},
		{"privileged", "privileged"},
		{"instance_type", "instance_type"},
		{"engine", "engine"},
		{"engine_version", "engine_version"},
		{"cidr_block", "cidr_block"},
		{"module_source", "source"},
		{"version", "version"},
		{"acl", "acl"},
	}
	for _, f := range scalars {
		bv, bHas := bm[f.key]
		hv, hHas := hm[f.key]
		if (!bHas || isEmptyScalar(bv)) && (!hHas || isEmptyScalar(hv)) {
			continue
		}
		bs := formatScalar(bv)
		hs := formatScalar(hv)
		if bs != hs {
			changes = append(changes, fmt.Sprintf("%s: %s -> %s", f.label, bs, hs))
		}
	}

	lists := []struct{ key, label string }{
		{"ports", "ports"},
		{"hosts", "hosts"},
		{"env_keys", "env"},
		{"keys", "keys"},
	}
	for _, f := range lists {
		bset := toStringSet(bm[f.key])
		hset := toStringSet(hm[f.key])
		var added, removed []string
		for k := range hset {
			if _, ok := bset[k]; !ok {
				added = append(added, k)
			}
		}
		for k := range bset {
			if _, ok := hset[k]; !ok {
				removed = append(removed, k)
			}
		}
		sort.Strings(added)
		sort.Strings(removed)
		if len(added) > 0 {
			changes = append(changes, fmt.Sprintf("%s +%s", f.label, strings.Join(added, ", ")))
		}
		if len(removed) > 0 {
			changes = append(changes, fmt.Sprintf("%s -%s", f.label, strings.Join(removed, ", ")))
		}
	}

	if len(changes) == 0 && !reflect.DeepEqual(baseNode.Raw, headNode.Raw) {
		changes = append(changes, "config updated")
	}
	return changes
}

func isEmptyScalar(v any) bool {
	return v == nil || v == ""
}

func formatScalar(v any) string {
	if isEmptyScalar(v) {
		return "none"
	}
	return fmt.Sprintf("%v", v)
}

func toStringSet(v any) map[string]struct{} {
	res := make(map[string]struct{})
	if v == nil {
		return res
	}
	switch s := v.(type) {
	case []string:
		for _, item := range s {
			res[item] = struct{}{}
		}
	case []any:
		for _, item := range s {
			res[fmt.Sprintf("%v", item)] = struct{}{}
		}
	}
	return res
}

func toBool(v any) bool {
	b, ok := v.(bool)
	return ok && b
}

func toInt(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case uint64:
		return int(n), true
	case float64:
		return int(n), true
	default:
		return 0, false
	}
}

func analyzeRisks(base, head *ir.Graph, nodeDiffs []NodeDiff) []RiskFinding {
	var risks []RiskFinding
	diffByID := make(map[string]NodeDiff, len(nodeDiffs))
	for _, nd := range nodeDiffs {
		diffByID[nd.ID] = nd
	}

	for _, nd := range nodeDiffs {
		switch nd.Status {
		case StatusAdded:
			hn := nd.Head
			if toBool(hn.Metadata["public_exposure"]) {
				risks = append(risks, RiskFinding{
					Severity: "medium",
					Code:     "NEW_PUBLIC_EXPOSURE",
					Message:  fmt.Sprintf("Added publicly exposed %s '%s'", hn.Kind, hn.Name),
					NodeID:   hn.ID,
				})
			}
			if toBool(hn.Metadata["privileged"]) {
				risks = append(risks, RiskFinding{
					Severity: "high",
					Code:     "PRIVILEGED_CONTAINER",
					Message:  fmt.Sprintf("Added privileged workload '%s'", hn.Name),
					NodeID:   hn.ID,
				})
			}

		case StatusRemoved:
			bn := nd.Base
			callerSeen := make(map[string]struct{})
			var callerNames []string
			for _, e := range base.Edges {
				if e.Target != bn.ID {
					continue
				}
				headCaller, ok := head.Nodes[e.Source]
				if !ok || diffByID[e.Source].Status == StatusRemoved {
					continue
				}
				_, stillPoints := head.Edges[e.ID()]
				unchangedSelector := e.Kind == "selects" && diffByID[e.Source].Status == StatusUnchanged
				if stillPoints || unchangedSelector {
					if _, dup := callerSeen[headCaller.ID]; !dup {
						callerSeen[headCaller.ID] = struct{}{}
						callerNames = append(callerNames, headCaller.Name)
					}
				}
			}
			sort.Strings(callerNames)
			if len(callerNames) > 0 {
				risks = append(risks, RiskFinding{
					Severity: "high",
					Code:     "ORPHANED_DEPENDENCY",
					Message:  fmt.Sprintf("Removed '%s' while still referenced by: %s", bn.Name, strings.Join(callerNames, ", ")),
					NodeID:   bn.ID,
				})
			}
			if bn.Kind == "volume" || bn.Kind == "tf_storage" || bn.Kind == "tf_database" {
				risks = append(risks, RiskFinding{
					Severity: "high",
					Code:     "STORAGE_REMOVED",
					Message:  fmt.Sprintf("Persistent storage '%s' was removed", bn.Name),
					NodeID:   bn.ID,
				})
			}

		case StatusModified:
			bn := nd.Base
			hn := nd.Head
			if !toBool(bn.Metadata["public_exposure"]) && toBool(hn.Metadata["public_exposure"]) {
				risks = append(risks, RiskFinding{
					Severity: "medium",
					Code:     "NEW_PUBLIC_EXPOSURE",
					Message:  fmt.Sprintf("'%s' became publicly exposed", hn.Name),
					NodeID:   hn.ID,
				})
			}
			if !toBool(bn.Metadata["privileged"]) && toBool(hn.Metadata["privileged"]) {
				risks = append(risks, RiskFinding{
					Severity: "high",
					Code:     "PRIVILEGED_ENABLED",
					Message:  fmt.Sprintf("Privileged mode enabled on '%s'", hn.Name),
					NodeID:   hn.ID,
				})
			}
			bRep, bOK := toInt(bn.Metadata["replicas"])
			hRep, hOK := toInt(hn.Metadata["replicas"])
			if bOK && hOK && bRep > 0 && hRep == 0 {
				risks = append(risks, RiskFinding{
					Severity: "high",
					Code:     "SCALED_TO_ZERO",
					Message:  fmt.Sprintf("Workload '%s' scaled from %d to 0 replicas", hn.Name, bRep),
					NodeID:   hn.ID,
				})
			}
		}
	}

	type diagKey struct{ code, nodeID, msg string }
	baseDiags := make(map[diagKey]struct{}, len(base.Diagnostics))
	for _, d := range base.Diagnostics {
		baseDiags[diagKey{d.Code, d.NodeID, d.Message}] = struct{}{}
	}
	for _, d := range head.Diagnostics {
		if _, exists := baseDiags[diagKey{d.Code, d.NodeID, d.Message}]; !exists {
			sev := "info"
			if d.Severity == "warning" {
				sev = "medium"
			}
			risks = append(risks, RiskFinding{
				Severity: sev,
				Code:     d.Code,
				Message:  d.Message,
				NodeID:   d.NodeID,
			})
		}
	}

	return risks
}
