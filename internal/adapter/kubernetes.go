package adapter

import (
	"fmt"
	"sort"
	"strings"

	"github.com/rahmanhanan7/topodiff/internal/ir"
)

var k8sWorkloadKinds = map[string]bool{
	"Deployment":  true,
	"StatefulSet": true,
	"DaemonSet":   true,
	"Job":         true,
	"CronJob":     true,
	"Pod":         true,
}

var k8sKindToIR = map[string]string{
	"Deployment":              "deployment",
	"StatefulSet":             "statefulset",
	"DaemonSet":               "daemonset",
	"Job":                     "job",
	"CronJob":                 "cronjob",
	"Pod":                     "pod",
	"Service":                 "k8s_service",
	"Ingress":                 "ingress",
	"ConfigMap":               "config",
	"Secret":                  "secret",
	"PersistentVolumeClaim":   "volume",
	"HorizontalPodAutoscaler": "autoscaler",
	"NetworkPolicy":           "network",
}

// KubernetesAdapter parses Kubernetes YAML manifests into topology Graphs.
type KubernetesAdapter struct{}

// Name returns "kubernetes".
func (k *KubernetesAdapter) Name() string { return "kubernetes" }

// CanParse detects Kubernetes manifests (including kind: List).
func (k *KubernetesAdapter) CanParse(doc ConfigDocument) bool {
	data := doc.Content
	if data == nil {
		return false
	}
	if asString(data["kind"]) == "List" && asSlice(data["items"]) != nil {
		return true
	}
	_, hasAPI := data["apiVersion"]
	_, hasKind := data["kind"]
	_, hasMeta := data["metadata"]
	return hasAPI && hasKind && hasMeta
}

type k8sDoc struct {
	filePath string
	manifest map[string]any
}

type k8sWorkload struct {
	nodeID    string
	namespace string
	name      string
	labels    map[string]any
	podSpec   map[string]any
	filePath  string
}

type k8sResource struct {
	nodeID    string
	namespace string
	name      string
	spec      map[string]any
	filePath  string
}

type k8sObjKey struct {
	kind, namespace, name string
}

// Parse converts Kubernetes manifests into canonical Nodes, Edges, and Diagnostics.
func (k *KubernetesAdapter) Parse(docs []ConfigDocument) *ir.Graph {
	graph := ir.NewGraph()
	var manifests []k8sDoc
	for _, doc := range docs {
		if asString(doc.Content["kind"]) == "List" {
			for _, item := range asSlice(doc.Content["items"]) {
				if m := asMap(item); m != nil && m["kind"] != nil && m["metadata"] != nil {
					manifests = append(manifests, k8sDoc{doc.FilePath, m})
				}
			}
		} else {
			manifests = append(manifests, k8sDoc{doc.FilePath, doc.Content})
		}
	}

	declared := make(map[k8sObjKey]bool)
	var workloads []k8sWorkload
	var services, ingresses, hpas, netpols []k8sResource

	// Pass 1: register all nodes
	for _, item := range manifests {
		m := item.manifest
		fpath := item.filePath
		kind := defaultString(asString(m["kind"]), "Unknown")
		meta := nonNilMap(asMap(m["metadata"]))
		name := defaultString(asString(meta["name"]), "unnamed")
		namespace := defaultString(asString(meta["namespace"]), "default")
		spec := nonNilMap(asMap(m["spec"]))

		nodeID := k8sNodeID(kind, namespace, name)
		irKind := defaultString(k8sKindToIR[kind], strings.ToLower(kind))
		declared[k8sObjKey{kind, namespace, name}] = true

		nodeMeta := map[string]any{"k8s_kind": kind}

		switch {
		case k8sWorkloadKinds[kind]:
			podSpec, podLabels := extractPodSpecAndLabels(kind, m)
			var images, ports, cpuLimits, memLimits []string
			privileged := false
			for _, cRaw := range asSlice(podSpec["containers"]) {
				c := asMap(cRaw)
				if c == nil {
					continue
				}
				if img := asString(c["image"]); img != "" {
					images = append(images, img)
				}
				for _, pRaw := range asSlice(c["ports"]) {
					if p := asMap(pRaw); p != nil {
						if cp, ok := p["containerPort"]; ok {
							proto := defaultString(asString(p["protocol"]), "TCP")
							ports = append(ports, fmt.Sprintf("%v/%s", cp, proto))
						}
					}
				}
				if res := asMap(c["resources"]); res != nil {
					if lim := asMap(res["limits"]); lim != nil {
						if cpu, ok := lim["cpu"]; ok {
							cpuLimits = append(cpuLimits, scalarStr(cpu))
						}
						if mem, ok := lim["memory"]; ok {
							memLimits = append(memLimits, scalarStr(mem))
						}
					}
				}
				if secCtx := asMap(c["securityContext"]); secCtx != nil && boolVal(secCtx["privileged"]) {
					privileged = true
				}
			}
			nodeMeta["image"] = strings.Join(images, ", ")
			nodeMeta["images"] = images
			nodeMeta["ports"] = ports
			nodeMeta["labels"] = podLabels
			nodeMeta["cpu_limit"] = strings.Join(cpuLimits, ", ")
			nodeMeta["memory_limit"] = strings.Join(memLimits, ", ")
			nodeMeta["privileged"] = privileged
			if kind == "Deployment" || kind == "StatefulSet" {
				if rep, ok := spec["replicas"]; ok {
					nodeMeta["replicas"] = rep
				} else {
					nodeMeta["replicas"] = 1
				}
			}
			workloads = append(workloads, k8sWorkload{nodeID, namespace, name, podLabels, podSpec, fpath})

		case kind == "Service":
			svcType := defaultString(asString(spec["type"]), "ClusterIP")
			var svcPorts []string
			for _, pRaw := range asSlice(spec["ports"]) {
				if p := asMap(pRaw); p != nil {
					port := scalarStr(p["port"])
					tgt := scalarStr(p["targetPort"])
					if tgt == "" {
						tgt = port
					}
					svcPorts = append(svcPorts, port+"->"+tgt)
				}
			}
			nodeMeta["service_type"] = svcType
			nodeMeta["ports"] = svcPorts
			nodeMeta["selector"] = nonNilMap(asMap(spec["selector"]))
			nodeMeta["public_exposure"] = svcType == "LoadBalancer" || svcType == "NodePort"
			if extName := asString(spec["externalName"]); extName != "" {
				nodeMeta["external_name"] = extName
			}
			services = append(services, k8sResource{nodeID, namespace, name, spec, fpath})

		case kind == "Ingress":
			var hosts []string
			for _, rRaw := range asSlice(spec["rules"]) {
				if r := asMap(rRaw); r != nil {
					if h := asString(r["host"]); h != "" {
						hosts = append(hosts, h)
					}
				}
			}
			nodeMeta["ingress_class"] = asString(spec["ingressClassName"])
			nodeMeta["hosts"] = hosts
			nodeMeta["tls"] = len(asSlice(spec["tls"])) > 0
			nodeMeta["public_exposure"] = true
			ingresses = append(ingresses, k8sResource{nodeID, namespace, name, spec, fpath})

		case kind == "ConfigMap":
			nodeMeta["keys"] = sortedKeys(asMap(m["data"]))

		case kind == "Secret":
			keySet := make(map[string]struct{})
			for key := range asMap(m["data"]) {
				keySet[key] = struct{}{}
			}
			for key := range asMap(m["stringData"]) {
				keySet[key] = struct{}{}
			}
			keys := make([]string, 0, len(keySet))
			for key := range keySet {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			nodeMeta["keys"] = keys
			nodeMeta["secret_type"] = defaultString(asString(m["type"]), "Opaque")

		case kind == "PersistentVolumeClaim":
			var storage string
			if res := asMap(spec["resources"]); res != nil {
				if req := asMap(res["requests"]); req != nil {
					storage = scalarStr(req["storage"])
				}
			}
			nodeMeta["storage"] = storage
			nodeMeta["storage_class"] = asString(spec["storageClassName"])
			nodeMeta["access_modes"] = toStrings(spec["accessModes"])

		case kind == "HorizontalPodAutoscaler":
			minRep := any(1)
			if v, ok := spec["minReplicas"]; ok {
				minRep = v
			}
			nodeMeta["min_replicas"] = minRep
			nodeMeta["max_replicas"] = spec["maxReplicas"]
			hpas = append(hpas, k8sResource{nodeID, namespace, name, spec, fpath})

		case kind == "NetworkPolicy":
			nodeMeta["policy_types"] = toStrings(spec["policyTypes"])
			nodeMeta["pod_selector"] = nonNilMap(asMap(spec["podSelector"]))
			netpols = append(netpols, k8sResource{nodeID, namespace, name, spec, fpath})
		}

		graph.AddNode(&ir.Node{
			ID:        nodeID,
			Kind:      irKind,
			Name:      name,
			Namespace: namespace,
			Source:    k.Name(),
			FilePath:  fpath,
			Metadata:  nodeMeta,
			Raw:       redactK8sManifest(kind, m),
		})
	}

	// Pass 2: link workloads -> ConfigMap / Secret / PVC
	for _, w := range workloads {
		var containers []any
		containers = append(containers, asSlice(w.podSpec["containers"])...)
		containers = append(containers, asSlice(w.podSpec["initContainers"])...)
		for _, cRaw := range containers {
			c := asMap(cRaw)
			if c == nil {
				continue
			}
			for _, efRaw := range asSlice(c["envFrom"]) {
				ef := asMap(efRaw)
				if ef == nil {
					continue
				}
				if cm := asMap(ef["configMapRef"]); cm != nil && asString(cm["name"]) != "" {
					k.linkRef(graph, w.nodeID, "ConfigMap", w.namespace, asString(cm["name"]), "env_from", "envFrom", declared, w.filePath)
				}
				if sec := asMap(ef["secretRef"]); sec != nil && asString(sec["name"]) != "" {
					k.linkRef(graph, w.nodeID, "Secret", w.namespace, asString(sec["name"]), "env_from", "envFrom", declared, w.filePath)
				}
			}
			for _, evRaw := range asSlice(c["env"]) {
				ev := asMap(evRaw)
				if ev == nil {
					continue
				}
				vf := asMap(ev["valueFrom"])
				if vf == nil {
					continue
				}
				if cm := asMap(vf["configMapKeyRef"]); cm != nil && asString(cm["name"]) != "" {
					lbl := defaultString(asString(ev["name"]), "env")
					k.linkRef(graph, w.nodeID, "ConfigMap", w.namespace, asString(cm["name"]), "env_from", lbl, declared, w.filePath)
				}
				if sec := asMap(vf["secretKeyRef"]); sec != nil && asString(sec["name"]) != "" {
					lbl := defaultString(asString(ev["name"]), "secret")
					k.linkRef(graph, w.nodeID, "Secret", w.namespace, asString(sec["name"]), "env_from", lbl, declared, w.filePath)
				}
			}
		}

		for _, vRaw := range asSlice(w.podSpec["volumes"]) {
			vol := asMap(vRaw)
			if vol == nil {
				continue
			}
			volName := defaultString(asString(vol["name"]), "vol")
			if pvc := asMap(vol["persistentVolumeClaim"]); pvc != nil && asString(pvc["claimName"]) != "" {
				k.linkRef(graph, w.nodeID, "PersistentVolumeClaim", w.namespace, asString(pvc["claimName"]), "volume_mount", volName, declared, w.filePath)
			} else if cm := asMap(vol["configMap"]); cm != nil && asString(cm["name"]) != "" {
				k.linkRef(graph, w.nodeID, "ConfigMap", w.namespace, asString(cm["name"]), "volume_mount", volName, declared, w.filePath)
			} else if sec := asMap(vol["secret"]); sec != nil && asString(sec["secretName"]) != "" {
				k.linkRef(graph, w.nodeID, "Secret", w.namespace, asString(sec["secretName"]), "volume_mount", volName, declared, w.filePath)
			}
		}
	}

	// Services -> Workloads via selector
	for _, svc := range services {
		selector := asMap(svc.spec["selector"])
		if len(selector) == 0 {
			continue
		}
		matched := 0
		lbl := formatSelector(selector)
		for _, w := range workloads {
			if w.namespace == svc.namespace && labelsMatch(selector, w.labels) {
				matched++
				graph.AddEdge(&ir.Edge{
					Source: svc.nodeID,
					Target: w.nodeID,
					Kind:   "selects",
					Label:  lbl,
				})
			}
		}
		if matched == 0 {
			graph.Diagnostics = append(graph.Diagnostics, ir.Diagnostic{
				Severity: "warning",
				Code:     "K8S_DANGLING_SELECTOR",
				Message:  fmt.Sprintf("Service '%s/%s' selector {%s} matches no workload in parsed manifests", svc.namespace, svc.name, lbl),
				NodeID:   svc.nodeID,
				FilePath: svc.filePath,
			})
		}
	}

	// Ingresses -> Services
	for _, ing := range ingresses {
		type backendRoute struct{ svcName, label string }
		var backends []backendRoute
		if db := asMap(ing.spec["defaultBackend"]); db != nil {
			if sr := asMap(db["service"]); sr != nil && asString(sr["name"]) != "" {
				pLbl := extractIngressPort(asMap(sr["port"]), "*")
				backends = append(backends, backendRoute{asString(sr["name"]), "/*:" + pLbl})
			}
		}
		for _, rRaw := range asSlice(ing.spec["rules"]) {
			rule := asMap(rRaw)
			if rule == nil {
				continue
			}
			host := defaultString(asString(rule["host"]), "*")
			httpCfg := asMap(rule["http"])
			if httpCfg == nil {
				continue
			}
			for _, pRaw := range asSlice(httpCfg["paths"]) {
				pe := asMap(pRaw)
				if pe == nil {
					continue
				}
				pathStr := defaultString(asString(pe["path"]), "/")
				be := asMap(pe["backend"])
				if be == nil {
					continue
				}
				if sr := asMap(be["service"]); sr != nil && asString(sr["name"]) != "" {
					pLbl := extractIngressPort(asMap(sr["port"]), "")
					routeLbl := host + pathStr
					if pLbl != "" {
						routeLbl += ":" + pLbl
					}
					backends = append(backends, backendRoute{asString(sr["name"]), routeLbl})
				} else if svcName := asString(be["serviceName"]); svcName != "" {
					pLbl := scalarStr(be["servicePort"])
					routeLbl := host + pathStr
					if pLbl != "" {
						routeLbl += ":" + pLbl
					}
					backends = append(backends, backendRoute{svcName, routeLbl})
				}
			}
		}

		for _, b := range backends {
			targetID := k8sNodeID("Service", ing.namespace, b.svcName)
			if !declared[k8sObjKey{"Service", ing.namespace, b.svcName}] {
				graph.AddNode(&ir.Node{
					ID:        targetID,
					Kind:      "external",
					Name:      b.svcName,
					Namespace: ing.namespace,
					Source:    k.Name(),
					FilePath:  ing.filePath,
					Metadata:  map[string]any{"k8s_kind": "Service", "missing": true},
				})
				graph.Diagnostics = append(graph.Diagnostics, ir.Diagnostic{
					Severity: "warning",
					Code:     "K8S_MISSING_BACKEND_SERVICE",
					Message:  fmt.Sprintf("Ingress '%s/%s' routes to missing Service '%s/%s'", ing.namespace, ing.name, ing.namespace, b.svcName),
					NodeID:   ing.nodeID,
					FilePath: ing.filePath,
				})
			}
			graph.AddEdge(&ir.Edge{
				Source: ing.nodeID,
				Target: targetID,
				Kind:   "routes_to",
				Label:  b.label,
			})
		}

		// Link Ingress TLS secretName -> Secret
		for _, tlsRaw := range asSlice(ing.spec["tls"]) {
			if tlsMap := asMap(tlsRaw); tlsMap != nil {
				if secName := asString(tlsMap["secretName"]); secName != "" {
					k.linkRef(graph, ing.nodeID, "Secret", ing.namespace, secName, "tls_secret", "tls", declared, ing.filePath)
				}
			}
		}
	}

	// HPAs -> Workloads
	for _, hpa := range hpas {
		if ref := asMap(hpa.spec["scaleTargetRef"]); ref != nil {
			tKind := asString(ref["kind"])
			tName := asString(ref["name"])
			if tKind != "" && tName != "" {
				k.linkRef(graph, hpa.nodeID, tKind, hpa.namespace, tName, "scales", "scales", declared, hpa.filePath)
			}
		}
	}

	// NetworkPolicies -> Workloads
	for _, np := range netpols {
		podSel := asMap(np.spec["podSelector"])
		if podSel == nil {
			continue
		}
		matchLabels := asMap(podSel["matchLabels"])
		for _, w := range workloads {
			if w.namespace != np.namespace {
				continue
			}
			if len(matchLabels) == 0 || labelsMatch(matchLabels, w.labels) {
				graph.AddEdge(&ir.Edge{
					Source: np.nodeID,
					Target: w.nodeID,
					Kind:   "network",
					Label:  "governs",
				})
			}
		}
	}

	return graph
}

func (k *KubernetesAdapter) linkRef(
	graph *ir.Graph,
	sourceID, targetKind, namespace, targetName, edgeKind, label string,
	declared map[k8sObjKey]bool,
	filePath string,
) {
	targetID := k8sNodeID(targetKind, namespace, targetName)
	if !declared[k8sObjKey{targetKind, namespace, targetName}] {
		graph.AddNode(&ir.Node{
			ID:        targetID,
			Kind:      defaultString(k8sKindToIR[targetKind], "external"),
			Name:      targetName,
			Namespace: namespace,
			Source:    k.Name(),
			FilePath:  filePath,
			Metadata:  map[string]any{"k8s_kind": targetKind, "undeclared": true},
		})
	}
	graph.AddEdge(&ir.Edge{
		Source: sourceID,
		Target: targetID,
		Kind:   edgeKind,
		Label:  label,
	})
}

func k8sNodeID(kind, namespace, name string) string {
	return fmt.Sprintf("k8s:%s:%s/%s", kind, namespace, name)
}

func labelsMatch(selector, target map[string]any) bool {
	if len(selector) == 0 {
		return false
	}
	for k, v := range selector {
		if target[k] != v {
			return false
		}
	}
	return true
}

func formatSelector(sel map[string]any) string {
	keys := sortedKeys(sel)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s=%v", k, sel[k]))
	}
	return strings.Join(parts, ", ")
}

func extractIngressPort(portMap map[string]any, fallback string) string {
	if portMap == nil {
		return fallback
	}
	if num, ok := portMap["number"]; ok {
		return scalarStr(num)
	}
	if name := asString(portMap["name"]); name != "" {
		return name
	}
	return fallback
}

func extractPodSpecAndLabels(kind string, manifest map[string]any) (map[string]any, map[string]any) {
	spec := nonNilMap(asMap(manifest["spec"]))
	if kind == "Pod" {
		meta := nonNilMap(asMap(manifest["metadata"]))
		return spec, nonNilMap(asMap(meta["labels"]))
	}
	var tmpl map[string]any
	if kind == "CronJob" {
		if jt := asMap(spec["jobTemplate"]); jt != nil {
			if js := asMap(jt["spec"]); js != nil {
				tmpl = asMap(js["template"])
			}
		}
	} else {
		tmpl = asMap(spec["template"])
	}
	if tmpl == nil {
		return map[string]any{}, map[string]any{}
	}
	tmplMeta := nonNilMap(asMap(tmpl["metadata"]))
	return nonNilMap(asMap(tmpl["spec"])), nonNilMap(asMap(tmplMeta["labels"]))
}

func redactK8sManifest(kind string, manifest map[string]any) map[string]any {
	if kind == "Secret" {
		copied := cloneMap(manifest)
		for _, field := range []string{"data", "stringData"} {
			if m := asMap(copied[field]); m != nil {
				redacted := make(map[string]any, len(m))
				for k := range m {
					redacted[k] = "<redacted>"
				}
				copied[field] = redacted
			}
		}
		return copied
	}
	if !k8sWorkloadKinds[kind] {
		return manifest
	}
	return redactWorkloadEnv(manifest).(map[string]any)
}

func cloneMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func redactWorkloadEnv(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			if k == "env" {
				out[k] = redactEnvSlice(val)
			} else {
				out[k] = redactWorkloadEnv(val)
			}
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = redactWorkloadEnv(val)
		}
		return out
	default:
		return v
	}
}

func redactEnvSlice(v any) any {
	list := asSlice(v)
	if list == nil {
		return v
	}
	out := make([]any, len(list))
	for i, item := range list {
		ev := asMap(item)
		if ev != nil {
			if name := asString(ev["name"]); name != "" && isSensitiveKey(name) {
				if _, hasVal := ev["value"]; hasVal {
					cp := cloneMap(ev)
					cp["value"] = "<redacted>"
					out[i] = cp
					continue
				}
			}
		}
		out[i] = item
	}
	return out
}
