package adapter

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/rahmanhanan7/topodiff/internal/ir"
)

var sensitiveKeyHints = []string{"password", "secret", "token", "key", "credential", "private"}

// ComposeAdapter parses Docker Compose YAML files into topology Graphs.
type ComposeAdapter struct{}

// Name returns "compose".
func (c *ComposeAdapter) Name() string { return "compose" }

// CanParse detects Docker Compose YAML documents while ignoring Kubernetes manifests.
func (c *ComposeAdapter) CanParse(doc ConfigDocument) bool {
	data := doc.Content
	if data == nil {
		return false
	}
	if _, hasAPI := data["apiVersion"]; hasAPI {
		if _, hasKind := data["kind"]; hasKind {
			return false
		}
	}
	if asMap(data["services"]) != nil {
		return true
	}
	base := strings.ToLower(filepath.Base(doc.FilePath))
	if strings.Contains(base, "compose") {
		for _, k := range []string{"services", "networks", "volumes"} {
			if _, ok := data[k]; ok {
				return true
			}
		}
	}
	return false
}

// Parse converts Compose documents into canonical Nodes, Edges, and Diagnostics.
func (c *ComposeAdapter) Parse(docs []ConfigDocument) *ir.Graph {
	graph := ir.NewGraph()
	definedNetworks := make(map[string]struct{})
	definedVolumes := make(map[string]struct{})
	definedSecrets := make(map[string]struct{})
	definedConfigs := make(map[string]struct{})
	definedServices := make(map[string]struct{})

	// Pass 1: register top-level declarations
	for _, doc := range docs {
		data := doc.Content
		fpath := doc.FilePath

		for netName, rawCfg := range asMap(data["networks"]) {
			cfg := nonNilMap(asMap(rawCfg))
			definedNetworks[netName] = struct{}{}
			graph.AddNode(&ir.Node{
				ID:       "compose:network:" + netName,
				Kind:     "network",
				Name:     netName,
				Source:   c.Name(),
				FilePath: fpath,
				Metadata: map[string]any{
					"driver":   defaultString(asString(cfg["driver"]), "bridge"),
					"internal": boolVal(cfg["internal"]),
					"external": boolVal(cfg["external"]),
				},
				Raw: cfg,
			})
		}

		for volName, rawCfg := range asMap(data["volumes"]) {
			cfg := nonNilMap(asMap(rawCfg))
			definedVolumes[volName] = struct{}{}
			graph.AddNode(&ir.Node{
				ID:       "compose:volume:" + volName,
				Kind:     "volume",
				Name:     volName,
				Source:   c.Name(),
				FilePath: fpath,
				Metadata: map[string]any{
					"driver":   defaultString(asString(cfg["driver"]), "local"),
					"external": boolVal(cfg["external"]),
				},
				Raw: cfg,
			})
		}

		for secName, rawCfg := range asMap(data["secrets"]) {
			cfg := nonNilMap(asMap(rawCfg))
			definedSecrets[secName] = struct{}{}
			raw := cfg
			if f, ok := cfg["file"]; ok {
				raw = map[string]any{"file": f}
			}
			graph.AddNode(&ir.Node{
				ID:       "compose:secret:" + secName,
				Kind:     "secret",
				Name:     secName,
				Source:   c.Name(),
				FilePath: fpath,
				Metadata: map[string]any{"external": boolVal(cfg["external"])},
				Raw:      raw,
			})
		}

		for cfgName, rawCfg := range asMap(data["configs"]) {
			cfg := nonNilMap(asMap(rawCfg))
			definedConfigs[cfgName] = struct{}{}
			graph.AddNode(&ir.Node{
				ID:       "compose:config:" + cfgName,
				Kind:     "config",
				Name:     cfgName,
				Source:   c.Name(),
				FilePath: fpath,
				Metadata: map[string]any{"external": boolVal(cfg["external"])},
				Raw:      cfg,
			})
		}

		for svcName, rawSvc := range asMap(data["services"]) {
			if asMap(rawSvc) != nil {
				definedServices[svcName] = struct{}{}
			}
		}
	}

	// Pass 2: services and edges
	for _, doc := range docs {
		data := doc.Content
		fpath := doc.FilePath
		services := asMap(data["services"])
		for _, svcName := range sortedKeys(services) {
			svcCfg := asMap(services[svcName])
			if svcCfg == nil {
				continue
			}
			svcID := "compose:service:" + svcName
			ports := parseComposePorts(svcCfg["ports"])
			expose := toStrings(svcCfg["expose"])

			deploy := asMap(svcCfg["deploy"])
			replicas := any(1)
			if deploy != nil {
				if r, ok := deploy["replicas"]; ok {
					replicas = r
				}
			}
			var cpuLimit, memLimit string
			if deploy != nil {
				if res := asMap(deploy["resources"]); res != nil {
					if lim := asMap(res["limits"]); lim != nil {
						cpuLimit = scalarStr(lim["cpus"])
						memLimit = scalarStr(lim["memory"])
					}
				}
			}

			var buildLabel string
			if bMap := asMap(svcCfg["build"]); bMap != nil {
				buildLabel = defaultString(asString(bMap["context"]), ".")
			} else if bStr := asString(svcCfg["build"]); bStr != "" {
				buildLabel = bStr
			}

			_, hasHealth := svcCfg["healthcheck"]
			meta := map[string]any{
				"image":           asString(svcCfg["image"]),
				"build":           buildLabel,
				"ports":           ports,
				"expose":          expose,
				"replicas":        replicas,
				"cpu_limit":       cpuLimit,
				"memory_limit":    memLimit,
				"env_keys":        extractComposeEnvKeys(svcCfg["environment"]),
				"privileged":      boolVal(svcCfg["privileged"]),
				"has_healthcheck": hasHealth,
				"public_exposure": len(ports) > 0,
			}

			graph.AddNode(&ir.Node{
				ID:       svcID,
				Kind:     "service",
				Name:     svcName,
				Source:   c.Name(),
				FilePath: fpath,
				Metadata: meta,
				Raw:      redactComposeService(svcCfg),
			})

			// depends_on edges
			for _, dep := range parseDependsOn(svcCfg["depends_on"]) {
				targetID := "compose:service:" + dep.name
				if _, ok := definedServices[dep.name]; !ok {
					graph.AddNode(&ir.Node{
						ID:       targetID,
						Kind:     "external",
						Name:     dep.name,
						Source:   c.Name(),
						FilePath: fpath,
						Metadata: map[string]any{"missing": true},
					})
					graph.Diagnostics = append(graph.Diagnostics, ir.Diagnostic{
						Severity: "warning",
						Code:     "COMPOSE_MISSING_DEPENDENCY",
						Message:  fmt.Sprintf("Service '%s' depends_on undefined service '%s'", svcName, dep.name),
						NodeID:   svcID,
						FilePath: fpath,
					})
				}
				lbl := dep.condition
				if lbl == "" {
					lbl = "depends_on"
				}
				graph.AddEdge(&ir.Edge{
					Source: svcID,
					Target: targetID,
					Kind:   "depends_on",
					Label:  lbl,
				})
			}

			// networks edges
			for _, netName := range parseComposeNetworkNames(svcCfg["networks"]) {
				netID := "compose:network:" + netName
				if _, ok := definedNetworks[netName]; !ok {
					graph.AddNode(&ir.Node{
						ID:       netID,
						Kind:     "network",
						Name:     netName,
						Source:   c.Name(),
						FilePath: fpath,
						Metadata: map[string]any{"undeclared": true},
					})
					graph.Diagnostics = append(graph.Diagnostics, ir.Diagnostic{
						Severity: "warning",
						Code:     "COMPOSE_UNDECLARED_NETWORK",
						Message:  fmt.Sprintf("Service '%s' attaches to undeclared network '%s'", svcName, netName),
						NodeID:   svcID,
						FilePath: fpath,
					})
				}
				graph.AddEdge(&ir.Edge{
					Source: svcID,
					Target: netID,
					Kind:   "network",
					Label:  "network",
				})
			}

			// volumes edges
			for _, volEntry := range asSlice(svcCfg["volumes"]) {
				src, label, isBind := parseComposeVolumeEntry(volEntry)
				if src == "" {
					continue
				}
				var volID string
				if isBind {
					volID = "compose:bind:" + src
					graph.AddNode(&ir.Node{
						ID:       volID,
						Kind:     "volume",
						Name:     src,
						Source:   c.Name(),
						FilePath: fpath,
						Metadata: map[string]any{"bind_mount": true},
					})
				} else {
					volID = "compose:volume:" + src
					if _, ok := definedVolumes[src]; !ok {
						graph.AddNode(&ir.Node{
							ID:       volID,
							Kind:     "volume",
							Name:     src,
							Source:   c.Name(),
							FilePath: fpath,
							Metadata: map[string]any{"undeclared": true},
						})
						graph.Diagnostics = append(graph.Diagnostics, ir.Diagnostic{
							Severity: "warning",
							Code:     "COMPOSE_UNDECLARED_VOLUME",
							Message:  fmt.Sprintf("Service '%s' mounts undeclared named volume '%s'", svcName, src),
							NodeID:   svcID,
							FilePath: fpath,
						})
					}
				}
				graph.AddEdge(&ir.Edge{
					Source: svcID,
					Target: volID,
					Kind:   "volume_mount",
					Label:  label,
				})
			}

			// secrets edges
			for _, secEntry := range asSlice(svcCfg["secrets"]) {
				secName := extractNamedRef(secEntry)
				if secName == "" {
					continue
				}
				secID := "compose:secret:" + secName
				if _, ok := definedSecrets[secName]; !ok {
					graph.AddNode(&ir.Node{
						ID:       secID,
						Kind:     "secret",
						Name:     secName,
						Source:   c.Name(),
						FilePath: fpath,
						Metadata: map[string]any{"undeclared": true},
					})
				}
				graph.AddEdge(&ir.Edge{Source: svcID, Target: secID, Kind: "env_from", Label: "secret"})
			}

			// configs edges
			for _, cfgEntry := range asSlice(svcCfg["configs"]) {
				cfgName := extractNamedRef(cfgEntry)
				if cfgName == "" {
					continue
				}
				cfgID := "compose:config:" + cfgName
				if _, ok := definedConfigs[cfgName]; !ok {
					graph.AddNode(&ir.Node{
						ID:       cfgID,
						Kind:     "config",
						Name:     cfgName,
						Source:   c.Name(),
						FilePath: fpath,
						Metadata: map[string]any{"undeclared": true},
					})
				}
				graph.AddEdge(&ir.Edge{Source: svcID, Target: cfgID, Kind: "env_from", Label: "config"})
			}
		}
	}

	return graph
}

type depItem struct {
	name      string
	condition string
}

func parseDependsOn(v any) []depItem {
	var out []depItem
	if list := asSlice(v); list != nil {
		for _, item := range list {
			if name := scalarStr(item); name != "" {
				out = append(out, depItem{name: name})
			}
		}
		return out
	}
	if m := asMap(v); m != nil {
		for _, k := range sortedKeys(m) {
			cond := ""
			if cfg := asMap(m[k]); cfg != nil {
				cond = asString(cfg["condition"])
			}
			out = append(out, depItem{name: k, condition: cond})
		}
	}
	return out
}

func parseComposeNetworkNames(v any) []string {
	if list := asSlice(v); list != nil {
		return toStrings(list)
	}
	if m := asMap(v); m != nil {
		return sortedKeys(m)
	}
	return nil
}

func parseComposePorts(v any) []string {
	list := asSlice(v)
	if list == nil {
		return nil
	}
	var res []string
	for _, p := range list {
		if m := asMap(p); m != nil {
			pub := scalarStr(m["published"])
			tgt := scalarStr(m["target"])
			proto := asString(m["protocol"])
			base := tgt
			if pub != "" {
				base = pub + ":" + tgt
			}
			if proto != "" && proto != "tcp" {
				base += "/" + proto
			}
			res = append(res, base)
		} else {
			res = append(res, scalarStr(p))
		}
	}
	return res
}

func parseComposeVolumeEntry(v any) (src, label string, isBind bool) {
	if m := asMap(v); m != nil {
		src = scalarStr(m["source"])
		tgt := scalarStr(m["target"])
		vtype := defaultString(asString(m["type"]), "volume")
		isBind = vtype == "bind" || strings.HasPrefix(src, ".") || strings.HasPrefix(src, "/") || strings.HasPrefix(src, "~")
		label = src
		if tgt != "" {
			label = src + ":" + tgt
		}
		return src, label, isBind
	}
	text := scalarStr(v)
	parts := strings.Split(text, ":")
	if len(parts) >= 2 {
		src = parts[0]
		tgt := parts[1]
		isBind = strings.HasPrefix(src, ".") || strings.HasPrefix(src, "/") || strings.HasPrefix(src, "~")
		return src, src + ":" + tgt, isBind
	}
	return text, text, false
}

func extractNamedRef(v any) string {
	if m := asMap(v); m != nil {
		return scalarStr(m["source"])
	}
	return scalarStr(v)
}

func isSensitiveKey(k string) bool {
	low := strings.ToLower(k)
	for _, h := range sensitiveKeyHints {
		if strings.Contains(low, h) {
			return true
		}
	}
	return false
}

func extractComposeEnvKeys(v any) []string {
	var keys []string
	if m := asMap(v); m != nil {
		return sortedKeys(m)
	}
	if list := asSlice(v); list != nil {
		seen := make(map[string]struct{})
		for _, item := range list {
			k := strings.SplitN(scalarStr(item), "=", 2)[0]
			if k != "" {
				if _, ok := seen[k]; !ok {
					seen[k] = struct{}{}
					keys = append(keys, k)
				}
			}
		}
		sort.Strings(keys)
	}
	return keys
}

func redactComposeService(svc map[string]any) map[string]any {
	copied := make(map[string]any, len(svc))
	for k, v := range svc {
		copied[k] = v
	}
	env := svc["environment"]
	if m := asMap(env); m != nil {
		redacted := make(map[string]any, len(m))
		for k, v := range m {
			if isSensitiveKey(k) {
				redacted[k] = "<redacted>"
			} else {
				redacted[k] = v
			}
		}
		copied["environment"] = redacted
	} else if list := asSlice(env); list != nil {
		redacted := make([]any, 0, len(list))
		for _, item := range list {
			text := scalarStr(item)
			if k, _, hasEq := strings.Cut(text, "="); hasEq && isSensitiveKey(k) {
				redacted = append(redacted, k+"=<redacted>")
			} else {
				redacted = append(redacted, text)
			}
		}
		copied["environment"] = redacted
	}
	return copied
}

func nonNilMap(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	return m
}

func defaultString(val, fallback string) string {
	if val == "" {
		return fallback
	}
	return val
}

func boolVal(v any) bool {
	b, ok := v.(bool)
	return ok && b
}

func scalarStr(v any) string {
	if v == nil {
		return ""
	}
	return fmt.Sprintf("%v", v)
}

func toStrings(v any) []string {
	list := asSlice(v)
	if list == nil {
		return nil
	}
	out := make([]string, 0, len(list))
	for _, item := range list {
		out = append(out, scalarStr(item))
	}
	return out
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
