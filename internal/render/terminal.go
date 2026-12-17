// Package render formats DiffResult outputs for terminal, Mermaid, PR Markdown, and HTML.
package render

import (
	"fmt"
	"os"
	"strings"

	"github.com/rahmanhanan7/topodiff/internal/diff"
	"github.com/rahmanhanan7/topodiff/internal/ir"
)

func colorize(code, text string, enabled bool) string {
	if !enabled {
		return text
	}
	return "\033[" + code + "m" + text + "\033[0m"
}

// IsTerminalTTY reports whether stdout is an interactive terminal with color enabled.
func IsTerminalTTY() bool {
	if _, noColor := os.LookupEnv("NO_COLOR"); noColor {
		return false
	}
	fi, err := os.Stdout.Stat()
	if err != nil {
		return false
	}
	return (fi.Mode() & os.ModeCharDevice) != 0
}

// Terminal renders a colorized topology diff summary for CLI output.
func Terminal(d *diff.DiffResult, color bool, changedOnly bool) string {
	s := d.Summary
	var lines []string

	lines = append(lines, colorize("1;36", fmt.Sprintf("topodiff: %s -> %s", d.BaseLabel, d.HeadLabel), color))
	lines = append(lines, fmt.Sprintf(
		"  Nodes: %s, %s, %s, =%d unchanged",
		colorize("32", fmt.Sprintf("+%d added", s.NodesAdded), color),
		colorize("33", fmt.Sprintf("~%d modified", s.NodesModified), color),
		colorize("31", fmt.Sprintf("-%d removed", s.NodesRemoved), color),
		s.NodesUnchanged,
	))
	lines = append(lines, fmt.Sprintf(
		"  Edges: %s, %s, =%d unchanged",
		colorize("32", fmt.Sprintf("+%d added", s.EdgesAdded), color),
		colorize("31", fmt.Sprintf("-%d removed", s.EdgesRemoved), color),
		s.EdgesUnchanged,
	))

	if len(d.Risks) > 0 {
		lines = append(lines, "")
		lines = append(lines, colorize("1", "Risks & Blast Radius:", color))
		for _, r := range d.Risks {
			badgeCode := "36"
			if r.Severity == "high" {
				badgeCode = "31;1"
			} else if r.Severity == "medium" {
				badgeCode = "33;1"
			}
			badge := colorize(badgeCode, "["+strings.ToUpper(r.Severity)+"]", color)
			lines = append(lines, fmt.Sprintf("  %s %s: %s", badge, r.Code, r.Message))
		}
	}

	var changedNodes []diff.NodeDiff
	for _, nd := range d.Nodes {
		if nd.Status != diff.StatusUnchanged {
			changedNodes = append(changedNodes, nd)
		}
	}
	if len(changedNodes) > 0 {
		lines = append(lines, "")
		lines = append(lines, colorize("1", "Component Changes:", color))
		for _, nd := range changedNodes {
			node := nd.ActiveNode()
			nsPrefix := ""
			if node.Namespace != "" {
				nsPrefix = node.Namespace + "/"
			}
			label := fmt.Sprintf("%s %s%s", node.Kind, nsPrefix, node.Name)
			switch nd.Status {
			case diff.StatusAdded:
				lines = append(lines, "  "+colorize("32", "+ "+label, color))
			case diff.StatusRemoved:
				lines = append(lines, "  "+colorize("31", "- "+label, color))
			case diff.StatusModified:
				delta := ""
				if len(nd.Changes) > 0 {
					delta = " (" + strings.Join(nd.Changes, "; ") + ")"
				}
				lines = append(lines, "  "+colorize("33", "~ "+label, color)+delta)
			}
		}
	}

	var changedEdges []diff.EdgeDiff
	for _, ed := range d.Edges {
		if ed.Status != diff.StatusUnchanged {
			changedEdges = append(changedEdges, ed)
		}
	}
	if len(changedEdges) > 0 {
		lines = append(lines, "")
		lines = append(lines, colorize("1", "Topology Edge Changes:", color))
		nodeLookup := make(map[string]*ir.Node, len(d.Nodes))
		for i := range d.Nodes {
			nodeLookup[d.Nodes[i].ID] = d.Nodes[i].ActiveNode()
		}
		for _, ed := range changedEdges {
			srcName, tgtName := ed.Edge.Source, ed.Edge.Target
			if sn, ok := nodeLookup[ed.Edge.Source]; ok {
				srcName = sn.Name
			}
			if tn, ok := nodeLookup[ed.Edge.Target]; ok {
				tgtName = tn.Name
			}
			lbl := ""
			if ed.Edge.Label != "" {
				lbl = ":" + ed.Edge.Label
			}
			desc := fmt.Sprintf("[%s%s] %s -> %s", ed.Edge.Kind, lbl, srcName, tgtName)
			if ed.Status == diff.StatusAdded {
				lines = append(lines, "  "+colorize("32", "+ "+desc, color))
			} else {
				lines = append(lines, "  "+colorize("31", "- "+desc, color))
			}
		}
	}

	if !d.HasChanges() && !changedOnly {
		lines = append(lines, "")
		lines = append(lines, colorize("2", "No architectural topology differences detected.", color))
	}

	return strings.Join(lines, "\n")
}
