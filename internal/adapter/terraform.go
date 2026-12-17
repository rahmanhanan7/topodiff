package adapter

import (
	"fmt"
	"math/big"
	"sort"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclparse"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/rahmanhanan7/topodiff/internal/ir"
	"github.com/zclconf/go-cty/cty"
)

var tfIgnoredRoots = map[string]bool{
	"var":       true,
	"local":     true,
	"each":      true,
	"self":      true,
	"count":     true,
	"path":      true,
	"terraform": true,
	"null":      true,
	"true":      true,
	"false":     true,
}

// TerraformAdapter parses .tf (HCL), .tf.json, and terraform show -json plan files.
type TerraformAdapter struct{}

// Name returns "terraform".
func (t *TerraformAdapter) Name() string { return "terraform" }

// CanParse detects Terraform HCL, .tf.json, and Terraform plan JSON documents.
func (t *TerraformAdapter) CanParse(doc ConfigDocument) bool {
	if doc.Format == "hcl" || doc.Format == "tfjson" {
		return true
	}
	if doc.Content != nil {
		if _, hasFmt := doc.Content["format_version"]; hasFmt {
			if _, hasPlanned := doc.Content["planned_values"]; hasPlanned {
				return true
			}
			if _, hasChanges := doc.Content["resource_changes"]; hasChanges {
				return true
			}
		}
	}
	return false
}

type tfPendingEdge struct {
	sourceID   string
	targetID   string
	targetKind string
	targetName string
	edgeKind   string
	label      string
	filePath   string
}

// Parse converts Terraform documents into canonical topology Nodes, Edges, and Diagnostics.
func (t *TerraformAdapter) Parse(docs []ConfigDocument) *ir.Graph {
	graph := ir.NewGraph()
	declared := make(map[string]bool)
	var pendingEdges []tfPendingEdge

	parser := hclparse.NewParser()

	for _, doc := range docs {
		if doc.Format == "hcl" {
			file, diags := parser.ParseHCL(doc.RawBytes, doc.FilePath)
			if diags.HasErrors() && file == nil {
				graph.Diagnostics = append(graph.Diagnostics, ir.Diagnostic{
					Severity: "warning",
					Code:     "TF_PARSE_ERROR",
					Message:  diags.Error(),
					FilePath: doc.FilePath,
				})
				continue
			}
			if file == nil {
				continue
			}
			if body, ok := file.Body.(*hclsyntax.Body); ok {
				t.parseHCLBody(graph, body, doc.RawBytes, doc.FilePath, declared, &pendingEdges)
			}
			continue
		}

		if doc.Format == "tfjson" && doc.Content != nil {
			t.parseTFJSON(graph, doc.Content, doc.FilePath, declared, &pendingEdges)
			continue
		}

		if doc.Content != nil {
			t.parsePlanJSON(graph, doc.Content, doc.FilePath, declared, &pendingEdges)
		}
	}

	// Resolve edges & warn on undeclared internal references
	for _, pe := range pendingEdges {
		if !declared[pe.targetID] {
			graph.AddNode(&ir.Node{
				ID:       pe.targetID,
				Kind:     pe.targetKind,
				Name:     pe.targetName,
				Source:   t.Name(),
				FilePath: pe.filePath,
				Metadata: map[string]any{"undeclared": true},
			})
			graph.Diagnostics = append(graph.Diagnostics, ir.Diagnostic{
				Severity: "warning",
				Code:     "TF_UNDECLARED_REFERENCE",
				Message:  fmt.Sprintf("Referenced Terraform %s %q is not declared in parsed files", pe.targetKind, pe.targetName),
				NodeID:   pe.sourceID,
				FilePath: pe.filePath,
			})
		}
		graph.AddEdge(&ir.Edge{
			Source: pe.sourceID,
			Target: pe.targetID,
			Kind:   pe.edgeKind,
			Label:  pe.label,
		})
	}

	return graph
}

func (t *TerraformAdapter) parseHCLBody(
	graph *ir.Graph,
	body *hclsyntax.Body,
	src []byte,
	filePath string,
	declared map[string]bool,
	pending *[]tfPendingEdge,
) {
	for _, blk := range body.Blocks {
		switch blk.Type {
		case "resource":
			if len(blk.Labels) < 2 {
				continue
			}
			resType, resName := blk.Labels[0], blk.Labels[1]
			fullName := resType + "." + resName
			nodeID := "tf:resource:" + fullName
			declared[nodeID] = true

			rawMap := hclBlockToMap(blk.Body, src)
			irKind := classifyTerraformKind(resType)
			meta := extractTerraformMeta(resType, rawMap)

			graph.AddNode(&ir.Node{
				ID:       nodeID,
				Kind:     irKind,
				Name:     fullName,
				Source:   t.Name(),
				FilePath: filePath,
				Metadata: meta,
				Raw:      rawMap,
			})
			collectHCLRefs(nodeID, blk.Body, filePath, pending)

		case "module":
			if len(blk.Labels) < 1 {
				continue
			}
			modName := blk.Labels[0]
			fullName := "module." + modName
			nodeID := "tf:module:" + modName
			declared[nodeID] = true

			rawMap := hclBlockToMap(blk.Body, src)
			meta := map[string]any{
				"tf_type":       "module",
				"module_source": scalarStr(rawMap["source"]),
				"version":       scalarStr(rawMap["version"]),
			}
			graph.AddNode(&ir.Node{
				ID:       nodeID,
				Kind:     "tf_module",
				Name:     fullName,
				Source:   t.Name(),
				FilePath: filePath,
				Metadata: meta,
				Raw:      rawMap,
			})
			collectHCLRefs(nodeID, blk.Body, filePath, pending)

		case "data":
			if len(blk.Labels) < 2 {
				continue
			}
			dataType, dataName := blk.Labels[0], blk.Labels[1]
			fullName := "data." + dataType + "." + dataName
			nodeID := "tf:data:" + dataType + "." + dataName
			declared[nodeID] = true

			rawMap := hclBlockToMap(blk.Body, src)
			meta := map[string]any{"tf_type": "data." + dataType}
			graph.AddNode(&ir.Node{
				ID:       nodeID,
				Kind:     "tf_data",
				Name:     fullName,
				Source:   t.Name(),
				FilePath: filePath,
				Metadata: meta,
				Raw:      rawMap,
			})
			collectHCLRefs(nodeID, blk.Body, filePath, pending)
		}
	}
}

func collectHCLRefs(sourceID string, body *hclsyntax.Body, filePath string, pending *[]tfPendingEdge) {
	seen := make(map[string]bool)
	addRef := func(targetID, targetKind, targetName, edgeKind, label string) {
		if targetID == sourceID {
			return
		}
		key := targetID + "|" + edgeKind
		if seen[key] {
			return
		}
		seen[key] = true
		*pending = append(*pending, tfPendingEdge{
			sourceID:   sourceID,
			targetID:   targetID,
			targetKind: targetKind,
			targetName: targetName,
			edgeKind:   edgeKind,
			label:      label,
			filePath:   filePath,
		})
	}

	var walk func(b *hclsyntax.Body)
	walk = func(b *hclsyntax.Body) {
		for _, attrName := range sortedHCLAttrKeys(b.Attributes) {
			attr := b.Attributes[attrName]
			edgeKind := "uses"
			if attrName == "depends_on" {
				edgeKind = "depends_on"
			}
			for _, tr := range attr.Expr.Variables() {
				if len(tr) < 2 {
					continue
				}
				root := tr.RootName()
				if tfIgnoredRoots[root] {
					continue
				}
				step1 := traversalAttr(tr[1])
				if step1 == "" {
					continue
				}
				switch root {
				case "module":
					addRef("tf:module:"+step1, "tf_module", "module."+step1, edgeKind, attrName)
				case "data":
					if len(tr) >= 3 {
						step2 := traversalAttr(tr[2])
						if step2 != "" {
							full := step1 + "." + step2
							addRef("tf:data:"+full, "tf_data", "data."+full, "reads", attrName)
						}
					}
				default:
					full := root + "." + step1
					addRef("tf:resource:"+full, classifyTerraformKind(root), full, edgeKind, attrName)
				}
			}
		}
		for _, sub := range b.Blocks {
			walk(sub.Body)
		}
	}
	walk(body)
}

func traversalAttr(s hcl.Traverser) string {
	if a, ok := s.(hcl.TraverseAttr); ok {
		return a.Name
	}
	return ""
}

func sortedHCLAttrKeys(m hclsyntax.Attributes) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func hclBlockToMap(body *hclsyntax.Body, src []byte) map[string]any {
	out := make(map[string]any)
	for _, k := range sortedHCLAttrKeys(body.Attributes) {
		attr := body.Attributes[k]
		if isSensitiveKey(k) {
			out[k] = "<redacted>"
			continue
		}
		out[k] = hclExprToValue(attr.Expr, src)
	}

	blockGroups := make(map[string][]map[string]any)
	for _, sub := range body.Blocks {
		subMap := hclBlockToMap(sub.Body, src)
		if len(sub.Labels) > 0 {
			subMap["_labels"] = sub.Labels
		}
		blockGroups[sub.Type] = append(blockGroups[sub.Type], subMap)
	}
	for bType, items := range blockGroups {
		if len(items) == 1 {
			out[bType] = items[0]
		} else {
			out[bType] = items
		}
	}
	return out
}

func hclExprToValue(expr hclsyntax.Expression, src []byte) any {
	if len(expr.Variables()) == 0 {
		val, diags := expr.Value(nil)
		if !diags.HasErrors() && val.IsWhollyKnown() {
			return ctyToGo(val)
		}
	}
	rng := expr.Range()
	if rng.Start.Byte >= 0 && rng.End.Byte <= len(src) && rng.Start.Byte <= rng.End.Byte {
		return strings.TrimSpace(string(src[rng.Start.Byte:rng.End.Byte]))
	}
	return "<expr>"
}

func ctyToGo(val cty.Value) any {
	if val.IsNull() {
		return nil
	}
	ty := val.Type()
	switch {
	case ty == cty.String:
		return val.AsString()
	case ty == cty.Bool:
		return val.True()
	case ty == cty.Number:
		bf := val.AsBigFloat()
		if bf.IsInt() {
			if i, acc := bf.Int64(); acc == big.Exact {
				return int(i)
			}
		}
		f, _ := bf.Float64()
		return f
	case ty.IsListType() || ty.IsTupleType() || ty.IsSetType():
		var arr []any
		it := val.ElementIterator()
		for it.Next() {
			_, ev := it.Element()
			arr = append(arr, ctyToGo(ev))
		}
		return arr
	case ty.IsMapType() || ty.IsObjectType():
		m := make(map[string]any)
		it := val.ElementIterator()
		for it.Next() {
			ek, ev := it.Element()
			m[ek.AsString()] = ctyToGo(ev)
		}
		return m
	default:
		return val.GoString()
	}
}

func (t *TerraformAdapter) parseTFJSON(
	graph *ir.Graph,
	content map[string]any,
	filePath string,
	declared map[string]bool,
	pending *[]tfPendingEdge,
) {
	for resType, rawByName := range asMap(content["resource"]) {
		for resName, rawCfg := range asMap(rawByName) {
			cfg := nonNilMap(asMap(rawCfg))
			redacted := redactGenericMap(cfg)
			fullName := resType + "." + resName
			nodeID := "tf:resource:" + fullName
			declared[nodeID] = true

			graph.AddNode(&ir.Node{
				ID:       nodeID,
				Kind:     classifyTerraformKind(resType),
				Name:     fullName,
				Source:   t.Name(),
				FilePath: filePath,
				Metadata: extractTerraformMeta(resType, redacted),
				Raw:      redacted,
			})
			for _, dep := range toStrings(cfg["depends_on"]) {
				t.addStringRef(nodeID, dep, "depends_on", "depends_on", filePath, pending)
			}
		}
	}

	for modName, rawCfg := range asMap(content["module"]) {
		cfg := nonNilMap(asMap(rawCfg))
		redacted := redactGenericMap(cfg)
		nodeID := "tf:module:" + modName
		declared[nodeID] = true
		graph.AddNode(&ir.Node{
			ID:       nodeID,
			Kind:     "tf_module",
			Name:     "module." + modName,
			Source:   t.Name(),
			FilePath: filePath,
			Metadata: map[string]any{
				"tf_type":       "module",
				"module_source": scalarStr(redacted["source"]),
				"version":       scalarStr(redacted["version"]),
			},
			Raw: redacted,
		})
	}
}

func (t *TerraformAdapter) parsePlanJSON(
	graph *ir.Graph,
	content map[string]any,
	filePath string,
	declared map[string]bool,
	pending *[]tfPendingEdge,
) {
	planned := asMap(content["planned_values"])
	rootMod := asMap(planned["root_module"])
	if rootMod == nil {
		return
	}
	var walkMod func(mod map[string]any)
	walkMod = func(mod map[string]any) {
		for _, rRaw := range asSlice(mod["resources"]) {
			r := asMap(rRaw)
			if r == nil {
				continue
			}
			addr := asString(r["address"])
			resType := asString(r["type"])
			if addr == "" {
				addr = resType + "." + asString(r["name"])
			}
			vals := redactGenericMap(nonNilMap(asMap(r["values"])))
			nodeID := "tf:resource:" + addr
			declared[nodeID] = true

			graph.AddNode(&ir.Node{
				ID:       nodeID,
				Kind:     classifyTerraformKind(resType),
				Name:     addr,
				Source:   t.Name(),
				FilePath: filePath,
				Metadata: extractTerraformMeta(resType, vals),
				Raw:      vals,
			})
			for _, dep := range toStrings(r["depends_on"]) {
				t.addStringRef(nodeID, dep, "depends_on", "depends_on", filePath, pending)
			}
		}
		for _, childRaw := range asSlice(mod["child_modules"]) {
			if cm := asMap(childRaw); cm != nil {
				walkMod(cm)
			}
		}
	}
	walkMod(rootMod)
}

func (t *TerraformAdapter) addStringRef(sourceID, refAddr, edgeKind, label, filePath string, pending *[]tfPendingEdge) {
	parts := strings.Split(refAddr, ".")
	if len(parts) < 2 {
		return
	}
	switch parts[0] {
	case "module":
		*pending = append(*pending, tfPendingEdge{
			sourceID: sourceID, targetID: "tf:module:" + parts[1], targetKind: "tf_module",
			targetName: "module." + parts[1], edgeKind: edgeKind, label: label, filePath: filePath,
		})
	case "data":
		if len(parts) >= 3 {
			full := parts[1] + "." + parts[2]
			*pending = append(*pending, tfPendingEdge{
				sourceID: sourceID, targetID: "tf:data:" + full, targetKind: "tf_data",
				targetName: "data." + full, edgeKind: "reads", label: label, filePath: filePath,
			})
		}
	default:
		full := parts[0] + "." + parts[1]
		*pending = append(*pending, tfPendingEdge{
			sourceID: sourceID, targetID: "tf:resource:" + full, targetKind: classifyTerraformKind(parts[0]),
			targetName: full, edgeKind: edgeKind, label: label, filePath: filePath,
		})
	}
}

func redactGenericMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		if isSensitiveKey(k) {
			out[k] = "<redacted>"
			continue
		}
		if sub := asMap(v); sub != nil {
			out[k] = redactGenericMap(sub)
		} else {
			out[k] = v
		}
	}
	return out
}

func classifyTerraformKind(resType string) string {
	low := strings.ToLower(resType)
	switch {
	case containsAny(low, "lb", "alb", "nlb", "elb", "api_gateway", "apigateway", "cloudfront", "route53", "ingress"):
		return "tf_ingress"
	case containsAny(low, "vpc", "subnet", "security_group", "route_table", "nat_gateway", "internet_gateway", "network", "firewall", "eip"):
		return "tf_network"
	case containsAny(low, "iam_", "kms_", "acm_", "secret", "ssm_parameter"):
		return "tf_iam"
	case containsAny(low, "db_", "rds", "aurora", "dynamodb", "elasticache", "redshift", "sql_database", "cosmosdb", "bigquery", "spanner", "redis"):
		return "tf_database"
	case containsAny(low, "s3_bucket", "ebs_", "efs_", "storage_bucket", "storage_account", "glacier"):
		return "tf_storage"
	case containsAny(low, "instance", "ecs_", "eks_", "lambda", "autoscaling", "launch_template", "gke_", "aks_", "cloud_run", "function", "container"):
		return "tf_compute"
	default:
		return "tf_resource"
	}
}

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

func extractTerraformMeta(resType string, raw map[string]any) map[string]any {
	meta := map[string]any{"tf_type": resType}
	for _, key := range []string{"instance_type", "engine", "engine_version", "cidr_block", "acl", "runtime"} {
		if v, ok := raw[key]; ok && scalarStr(v) != "" {
			meta[key] = scalarStr(v)
		}
	}
	if dc, ok := raw["desired_capacity"]; ok {
		meta["replicas"] = dc
	} else if cnt, ok := raw["count"]; ok {
		meta["replicas"] = cnt
	}
	if isTerraformPubliclyExposed(resType, raw) {
		meta["public_exposure"] = true
	}
	return meta
}

func isTerraformPubliclyExposed(resType string, raw map[string]any) bool {
	low := strings.ToLower(resType)
	if boolVal(raw["associate_public_ip_address"]) {
		return true
	}
	if containsAny(low, "lb", "alb", "elb") && !boolVal(raw["internal"]) {
		return true
	}
	if acl := strings.ToLower(asString(raw["acl"])); acl == "public-read" || acl == "public-read-write" {
		return true
	}
	if strings.Contains(low, "s3_bucket_public_access_block") {
		if b, ok := raw["block_public_acls"].(bool); ok && !b {
			return true
		}
	}
	if strings.Contains(low, "security_group") {
		if hasOpenCIDR(raw["ingress"]) {
			return true
		}
		if strings.EqualFold(asString(raw["type"]), "ingress") && hasOpenCIDR(raw) {
			return true
		}
	}
	return false
}

func hasOpenCIDR(v any) bool {
	checkList := func(items any) bool {
		for _, item := range asSlice(items) {
			s := scalarStr(item)
			if s == "0.0.0.0/0" || s == "::/0" {
				return true
			}
		}
		return false
	}
	if m := asMap(v); m != nil {
		return checkList(m["cidr_blocks"]) || checkList(m["cidr_ipv6_blocks"])
	}
	for _, entry := range asSlice(v) {
		if m := asMap(entry); m != nil {
			if checkList(m["cidr_blocks"]) || checkList(m["cidr_ipv6_blocks"]) {
				return true
			}
		}
	}
	return false
}
