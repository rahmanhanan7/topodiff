package adapter

import "testing"

func TestKubernetesTLSSecretAndCronJobAndNetworkPolicy(t *testing.T) {
	docs := []ConfigDocument{
		{
			FilePath: "k8s.yaml",
			Content: map[string]any{
				"apiVersion": "v1",
				"kind":       "List",
				"items": []any{
					map[string]any{
						"apiVersion": "batch/v1",
						"kind":       "CronJob",
						"metadata":   map[string]any{"name": "nightly-sync", "namespace": "ops"},
						"spec": map[string]any{
							"jobTemplate": map[string]any{
								"spec": map[string]any{
									"template": map[string]any{
										"metadata": map[string]any{"labels": map[string]any{"job": "sync"}},
										"spec": map[string]any{
											"containers": []any{
												map[string]any{"name": "sync", "image": "alpine:3.20"},
											},
										},
									},
								},
							},
						},
					},
					map[string]any{
						"apiVersion": "networking.k8s.io/v1",
						"kind":       "Ingress",
						"metadata":   map[string]any{"name": "edge-ing", "namespace": "ops"},
						"spec": map[string]any{
							"tls": []any{
								map[string]any{"hosts": []any{"ops.example.com"}, "secretName": "ops-tls"},
							},
							"rules": []any{
								map[string]any{
									"host": "ops.example.com",
									"http": map[string]any{
										"paths": []any{
											map[string]any{
												"path": "/",
												"backend": map[string]any{
													"service": map[string]any{
														"name": "ops-svc",
														"port": map[string]any{"number": 80},
													},
												},
											},
										},
									},
								},
							},
						},
					},
					map[string]any{
						"apiVersion": "v1",
						"kind":       "Service",
						"metadata":   map[string]any{"name": "ext-db", "namespace": "ops"},
						"spec": map[string]any{
							"type":         "ExternalName",
							"externalName": "db.internal.example.com",
						},
					},
				},
			},
		},
	}

	g := ParseDocuments(docs)
	if g.Nodes["k8s:CronJob:ops/nightly-sync"] == nil {
		t.Fatal("expected CronJob node from List expansion")
	}
	ext := g.Nodes["k8s:Service:ops/ext-db"]
	if ext == nil || ext.Metadata["external_name"] != "db.internal.example.com" {
		t.Fatalf("expected ExternalName metadata on service, got %+v", ext)
	}
	tlsEdgeID := "k8s:Ingress:ops/edge-ing--[tls_secret:tls]-->k8s:Secret:ops/ops-tls"
	if g.Edges[tlsEdgeID] == nil {
		t.Fatalf("expected tls_secret edge %q", tlsEdgeID)
	}
}

func TestComposeDiagnosticsAndBindMounts(t *testing.T) {
	docs := []ConfigDocument{
		{
			FilePath: "compose.yml",
			Content: map[string]any{
				"services": map[string]any{
					"web": map[string]any{
						"image":      "nginx:1.27",
						"depends_on": []any{"ghost"},
						"networks":   []any{"undeclared_net"},
						"volumes":    []any{"./html:/usr/share/nginx/html", "undeclared_vol:/data"},
					},
				},
			},
		},
	}

	g := ParseDocuments(docs)
	codes := map[string]bool{}
	for _, d := range g.Diagnostics {
		codes[d.Code] = true
	}
	for _, want := range []string{"COMPOSE_MISSING_DEPENDENCY", "COMPOSE_UNDECLARED_NETWORK", "COMPOSE_UNDECLARED_VOLUME"} {
		if !codes[want] {
			t.Fatalf("expected diagnostic %s, got %+v", want, g.Diagnostics)
		}
	}
	if g.Nodes["compose:bind:./html"] == nil {
		t.Fatal("expected bind mount node compose:bind:./html")
	}
}
