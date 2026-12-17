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

func TestKubernetesWorkloadEnvRedaction(t *testing.T) {
	docs := []ConfigDocument{
		{
			FilePath: "deploy.yaml",
			Content: map[string]any{
				"apiVersion": "apps/v1",
				"kind":       "Deployment",
				"metadata":   map[string]any{"name": "api", "namespace": "default"},
				"spec": map[string]any{
					"template": map[string]any{
						"spec": map[string]any{
							"containers": []any{
								map[string]any{
									"name":  "api",
									"image": "api:1.0",
									"env": []any{
										map[string]any{"name": "LOG_LEVEL", "value": "info"},
										map[string]any{"name": "DB_PASSWORD", "value": "hunter2"},
									},
								},
							},
						},
					},
				},
			},
		},
	}

	g := ParseDocuments(docs)
	node := g.Nodes["k8s:Deployment:default/api"]
	if node == nil {
		t.Fatal("expected k8s deployment node")
	}
	spec := node.Raw["spec"].(map[string]any)
	tmpl := spec["template"].(map[string]any)
	podSpec := tmpl["spec"].(map[string]any)
	containers := podSpec["containers"].([]any)
	env := containers[0].(map[string]any)["env"].([]any)
	if env[0].(map[string]any)["value"] != "info" {
		t.Fatalf("unexpected non-sensitive env value: %+v", env[0])
	}
	if env[1].(map[string]any)["value"] != "<redacted>" {
		t.Fatalf("expected DB_PASSWORD value to be redacted, got %+v", env[1])
	}
}

func TestTerraformHCLModuleDataEdgesAndSecretRedaction(t *testing.T) {
	tfSrc := `
data "aws_ami" "ubuntu" {
  most_recent = true
}

module "vpc" {
  source  = "terraform-aws-modules/vpc/aws"
  version = "~> 5.0"
}

resource "aws_security_group" "web_sg" {
  ingress {
    from_port   = 443
    to_port     = 443
    protocol    = "tcp"
    cidr_blocks = ["0.0.0.0/0"]
  }
}

resource "aws_instance" "web" {
  ami                    = data.aws_ami.ubuntu.id
  instance_type          = "t3.small"
  vpc_security_group_ids = [aws_security_group.web_sg.id]
  depends_on             = [module.vpc]
}

resource "aws_db_instance" "db" {
  engine         = "postgres"
  engine_version = "16.2"
  password       = "my-ultra-secret"
}
`
	g := ParseDocuments([]ConfigDocument{{
		FilePath: "main.tf",
		Format:   "hcl",
		RawBytes: []byte(tfSrc),
	}})

	if len(g.Diagnostics) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", g.Diagnostics)
	}
	web := g.Nodes["tf:resource:aws_instance.web"]
	if web == nil || web.Kind != "tf_compute" || web.Metadata["instance_type"] != "t3.small" {
		t.Fatalf("unexpected aws_instance.web node: %+v", web)
	}
	sg := g.Nodes["tf:resource:aws_security_group.web_sg"]
	if sg == nil || sg.Metadata["public_exposure"] != true {
		t.Fatalf("expected public_exposure=true on open 0.0.0.0/0 security group: %+v", sg)
	}
	db := g.Nodes["tf:resource:aws_db_instance.db"]
	if db == nil || db.Kind != "tf_database" || db.Raw["password"] != "<redacted>" {
		t.Fatalf("expected redacted password on aws_db_instance.db: %+v", db)
	}
	if g.Edges["tf:resource:aws_instance.web--[depends_on:depends_on]-->tf:module:vpc"] == nil {
		t.Fatal("missing depends_on edge from aws_instance.web to module.vpc")
	}
	if g.Edges["tf:resource:aws_instance.web--[reads:ami]-->tf:data:aws_ami.ubuntu"] == nil {
		t.Fatal("missing reads edge from aws_instance.web to data.aws_ami.ubuntu")
	}
	if g.Edges["tf:resource:aws_instance.web--[uses:vpc_security_group_ids]-->tf:resource:aws_security_group.web_sg"] == nil {
		t.Fatal("missing uses edge from aws_instance.web to aws_security_group.web_sg")
	}
}

func TestTerraformJSONAndPlanJSON(t *testing.T) {
	tfJSON := ConfigDocument{
		FilePath: "main.tf.json",
		Format:   "tfjson",
		Content: map[string]any{
			"resource": map[string]any{
				"aws_s3_bucket": map[string]any{
					"logs": map[string]any{"bucket": "my-logs", "acl": "public-read"},
				},
			},
		},
	}
	g1 := ParseDocuments([]ConfigDocument{tfJSON})
	b := g1.Nodes["tf:resource:aws_s3_bucket.logs"]
	if b == nil || b.Kind != "tf_storage" || b.Metadata["public_exposure"] != true {
		t.Fatalf("expected tf_storage public_exposure=true from .tf.json, got %+v", b)
	}

	planJSON := ConfigDocument{
		FilePath: "plan.json",
		Format:   "json",
		Content: map[string]any{
			"format_version": "1.2",
			"planned_values": map[string]any{
				"root_module": map[string]any{
					"resources": []any{
						map[string]any{
							"address": "aws_instance.app",
							"type":    "aws_instance",
							"name":    "app",
							"values":  map[string]any{"instance_type": "t3.medium"},
						},
					},
				},
			},
		},
	}
	g2 := ParseDocuments([]ConfigDocument{planJSON})
	if g2.Nodes["tf:resource:aws_instance.app"] == nil {
		t.Fatal("expected aws_instance.app from terraform plan.json")
	}
}
