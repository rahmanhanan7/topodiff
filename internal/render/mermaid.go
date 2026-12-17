package render

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"

	"github.com/rahmanhanan7/topodiff/internal/diff"
)

func mermaidID(canonicalID string) string {
	sum := sha1.Sum([]byte(canonicalID))
	return "n_" + hex.EncodeToString(sum[:])[:10]
}

func escapeMermaid(text string) string {
	r := strings.NewReplacer(
		`"`, `'`,
		`[`, `(`,
		`]`, `)`,
		`<`, `&lt;`,
		`>`, `&gt;`,
	)
	return r.Replace(text)
}

func mermaidNodeLabel(nd diff.NodeDiff) string {
	node := nd.ActiveNode()
	prefix := map[string]string{
		diff.StatusAdded:     "+ ",
		diff.StatusRemoved:   "- ",
		diff.StatusModified:  "~ ",
		diff.StatusUnchanged: "",
	}[nd.Status]

	title := escapeMermaid(fmt.Sprintf("%s%s: %s", prefix, node.Kind, node.Name))
	var extras []string
	if rep, ok := node.Metadata["replicas"]; ok && rep != nil {
		if node.Kind == "deployment" || node.Kind == "statefulset" || node.Kind == "service" {
			extras = append(extras, fmt.Sprintf("x%v", rep))
		}
	}
	if nd.Status == diff.StatusModified && len(nd.Changes) > 0 {
		extras = append(extras, nd.Changes[0])
	}
	if len(extras) > 0 {
		return title + "<br/>" + escapeMermaid(strings.Join(extras, "; "))
	}
	return title
}

// Mermaid renders a GitHub-compatible flowchart LR diagram highlighting topology changes.
func Mermaid(d *diff.DiffResult, changedOnly bool) string {
	visible := make(map[string]bool)
	if changedOnly {
		for _, nd := range d.Nodes {
			if nd.Status != diff.StatusUnchanged {
				visible[nd.ID] = true
			}
		}
		for _, ed := range d.Edges {
			if ed.Status != diff.StatusUnchanged {
				visible[ed.Edge.Source] = true
				visible[ed.Edge.Target] = true
			}
		}
	} else {
		for _, nd := range d.Nodes {
			visible[nd.ID] = true
		}
	}

	var nodesToRender []diff.NodeDiff
	for _, nd := range d.Nodes {
		if visible[nd.ID] {
			nodesToRender = append(nodesToRender, nd)
		}
	}
	if len(nodesToRender) == 0 {
		return "flowchart LR\n  empty[\"No topology changes\"]"
	}

	lines := []string{
		"flowchart LR",
		"  classDef added fill:#dcfce7,stroke:#16a34a,stroke-width:2px,color:#14532d;",
		"  classDef removed fill:#fee2e2,stroke:#dc2626,stroke-width:2px,stroke-dasharray: 5 5,color:#7f1d1d;",
		"  classDef modified fill:#fef3c7,stroke:#d97706,stroke-width:2px,color:#78350f;",
		"  classDef unchanged fill:#f8fafc,stroke:#64748b,color:#1e293b;",
	}

	grouped := make(map[string][]diff.NodeDiff)
	for _, nd := range nodesToRender {
		node := nd.ActiveNode()
		gk := node.Source
		if node.Namespace != "" {
			gk += ":" + node.Namespace
		}
		grouped[gk] = append(grouped[gk], nd)
	}

	groupKeys := make([]string, 0, len(grouped))
	for k := range grouped {
		groupKeys = append(groupKeys, k)
	}
	sort.Strings(groupKeys)

	useSubgraphs := len(groupKeys) > 1
	for _, gk := range groupKeys {
		indent := "  "
		if useSubgraphs {
			sgID := mermaidID("sg:" + gk)
			lines = append(lines, fmt.Sprintf(`  subgraph %s["%s"]`, sgID, escapeMermaid(gk)))
			indent = "    "
		}
		for _, nd := range grouped[gk] {
			lines = append(lines, fmt.Sprintf(`%s%s["%s"]:::%s`, indent, mermaidID(nd.ID), mermaidNodeLabel(nd), nd.Status))
		}
		if useSubgraphs {
			lines = append(lines, "  end")
		}
	}

	edgeIdx := 0
	var addedIdx, removedIdx []int
	for _, ed := range d.Edges {
		if !visible[ed.Edge.Source] || !visible[ed.Edge.Target] {
			continue
		}
		src := mermaidID(ed.Edge.Source)
		tgt := mermaidID(ed.Edge.Target)
		lblText := ed.Edge.Kind
		if ed.Edge.Label != "" && ed.Edge.Label != ed.Edge.Kind {
			lblText += ": " + ed.Edge.Label
		}
		lbl := escapeMermaid(lblText)

		switch ed.Status {
		case diff.StatusAdded:
			lines = append(lines, fmt.Sprintf(`  %s ==>|"+ %s"| %s`, src, lbl, tgt))
			addedIdx = append(addedIdx, edgeIdx)
		case diff.StatusRemoved:
			lines = append(lines, fmt.Sprintf(`  %s -.->|"- %s"| %s`, src, lbl, tgt))
			removedIdx = append(removedIdx, edgeIdx)
		default:
			lines = append(lines, fmt.Sprintf(`  %s -->|"%s"| %s`, src, lbl, tgt))
		}
		edgeIdx++
	}

	for _, idx := range addedIdx {
		lines = append(lines, fmt.Sprintf("  linkStyle %d stroke:#16a34a,stroke-width:2.5px;", idx))
	}
	for _, idx := range removedIdx {
		lines = append(lines, fmt.Sprintf("  linkStyle %d stroke:#dc2626,stroke-width:2px,stroke-dasharray:5 5;", idx))
	}

	return strings.Join(lines, "\n")
}

// PRMarkdown renders a GitHub Pull Request comment report with summary table, risk alerts, and Mermaid diagram.
func PRMarkdown(d *diff.DiffResult, changedOnly bool) string {
	s := d.Summary
	lines := []string{
		fmt.Sprintf("## Architecture Topology Diff (`%s` → `%s`)", d.BaseLabel, d.HeadLabel),
		"",
		"| Metric | Added | Modified | Removed | Unchanged |",
		"| :--- | :---: | :---: | :---: | :---: |",
		fmt.Sprintf("| **Components** | +%d | ~%d | -%d | %d |", s.NodesAdded, s.NodesModified, s.NodesRemoved, s.NodesUnchanged),
		fmt.Sprintf("| **Connections** | +%d | — | -%d | %d |", s.EdgesAdded, s.EdgesRemoved, s.EdgesUnchanged),
		"",
	}

	if len(d.Risks) > 0 {
		lines = append(lines, "### Blast Radius & Risk Alerts")
		for _, r := range d.Risks {
			icon := "ℹ️"
			if r.Severity == "high" {
				icon = "🔴"
			} else if r.Severity == "medium" {
				icon = "🟡"
			}
			lines = append(lines, fmt.Sprintf("- %s **`%s`**: %s", icon, r.Code, r.Message))
		}
		lines = append(lines, "")
	}

	lines = append(lines, "```mermaid", Mermaid(d, changedOnly), "```", "")

	var changed []diff.NodeDiff
	for _, nd := range d.Nodes {
		if nd.Status != diff.StatusUnchanged {
			changed = append(changed, nd)
		}
	}
	if len(changed) > 0 {
		lines = append(lines, "<details>")
		lines = append(lines, fmt.Sprintf("<summary>Component Change Details (%d changed)</summary>", len(changed)))
		lines = append(lines, "")
		lines = append(lines, "| Status | Component | Kind | Details |")
		lines = append(lines, "| :--- | :--- | :--- | :--- |")
		for _, nd := range changed {
			node := nd.ActiveNode()
			ns := ""
			if node.Namespace != "" {
				ns = node.Namespace + "/"
			}
			details := nd.Status
			if len(nd.Changes) > 0 {
				details = strings.Join(nd.Changes, "; ")
			}
			lines = append(lines, fmt.Sprintf("| `%s` | `%s%s` | `%s` | %s |", nd.Status, ns, node.Name, node.Kind, details))
		}
		lines = append(lines, "", "</details>")
	}

	return strings.Join(lines, "\n")
}
