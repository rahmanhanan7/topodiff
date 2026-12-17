# topodiff

**Visual architecture and topology diff for Kubernetes, Docker Compose, and Terraform.**

Instead of reviewing hundreds of lines of YAML in a pull request, `topodiff` parses your infrastructure configs before and after a change, computes a structural graph diff, flags blast-radius risks, and ships as a single static binary with an embedded HiDPI Canvas UI:

- **Terminal summary** with colorized component & edge deltas
- **GitHub-native Mermaid diagrams & PR Markdown reports**
- **Self-contained interactive HTML topology viewer** (embedded via `//go:embed`, zero external CDNs, gzip-compressed payload, 60 FPS Canvas pan/zoom, per-node YAML diff inspector)
- **Live local web UI (`topodiff serve`)** with Git branch switching, live auto-refresh, and lazy YAML diff loading
- **Deterministic JSON** for custom CI gates

---

## Why `topodiff`?

Existing tools either render a **static snapshot** (no `base` vs `head` diff) or print a **text diff** (no visual topology). `topodiff` is:

- **Single static Go binary:** Fast in CI, zero runtime dependencies.
- **Local-first & deterministic:** Zero LLMs, zero SaaS logins, zero cluster access required.
- **Git-native:** Reads directly from `git ls-tree` / `git show` without touching your working tree.
- **Secret-safe:** Redacts Kubernetes `Secret` (`data` / `stringData`) and sensitive Docker Compose env vars automatically before diffing or rendering HTML.
- **Risk-aware:** Highlights new public exposures (`Ingress`, `LoadBalancer`, published ports), orphaned dependencies, removed persistent storage, replicas scaled to `0`, privileged containers, and dangling selectors.

---

## Installation

### 1. `go install`
```bash
go install github.com/rahmanhanan7/topodiff/cmd/topodiff@latest
```

### 2. Quick Install Script (Linux & macOS)
```bash
curl -fsSL https://raw.githubusercontent.com/rahmanhanan7/topodiff/main/scripts/install.sh | sh
```

### 3. Prebuilt Binaries
Download static archives + SHA256 checksums for Linux, macOS, and Windows from [GitHub Releases](https://github.com/rahmanhanan7/topodiff/releases).

### 4. Docker (`ghcr.io`)
```bash
docker run --rm -v "$PWD:/workspace" ghcr.io/rahmanhanan7/topodiff:latest git main..HEAD
```

### 5. GitHub Action (PR Comments + Interactive HTML Artifact)
Add `.github/workflows/topodiff.yml` to any repository:
```yaml
name: Architecture Topology Diff
on:
  pull_request:
    paths: ["**/*.yml", "**/*.yaml"]

permissions:
  contents: read
  pull-requests: write

jobs:
  topodiff:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
        with:
          fetch-depth: 0
      - uses: rahmanhanan7/topodiff@v0.1.0
```

### 6. Build from Source
```bash
git clone https://github.com/rahmanhanan7/topodiff.git
cd topodiff
go build -o topodiff ./cmd/topodiff
```

---

## Quick Start

```bash
# 1. Compare two directories or files in terminal (Kubernetes, Docker Compose, or Terraform)
topodiff diff examples/base examples/head
topodiff diff examples/terraform/base examples/terraform/head

# 2. Generate a self-contained, gzip-compressed interactive HTML viewer
topodiff diff examples/base examples/head --format html -o demo-diff.html

# 3. Launch the live local web UI (Git branch selector, auto-refresh, lazy YAML diffs)
topodiff serve examples/base examples/head --open
topodiff serve --repo /path/to/your/repo --open

# 4. Generate a GitHub PR Markdown report with Mermaid diagram
topodiff diff examples/base examples/head --format markdown

# 5. Compare Git branches or commits (or a branch vs. your working tree)
topodiff git main..HEAD --format html -o pr-diff.html
topodiff git main --path deploy/ --fail-on-high-risk
```

---

## Supported Formats (V1) & Adapter Architecture

`topodiff` compiles every format into a canonical Intermediate Representation (`internal/ir`):

| Adapter | Status | Extracted Topology & Links |
| :--- | :---: | :--- |
| **Kubernetes** | V1 | `Deployment`, `StatefulSet`, `DaemonSet`, `Job`, `CronJob`, `Pod`, `Service` (label selector matching, `ExternalName`), `Ingress` (routes + TLS `Secret` links), `ConfigMap`, `Secret`, `PersistentVolumeClaim`, `HorizontalPodAutoscaler`, `NetworkPolicy`, dangling selector checks |
| **Docker Compose** | V1 | `services`, `depends_on` (with conditions), `networks`, named `volumes` & bind mounts, `configs`, `secrets`, `ports`, `deploy` replicas/limits |
| **Terraform** (`.tf`, `.tf.json`, `plan.json`) | V1 | `resource`, `module`, `data` traversal edges & `depends_on`, public exposure detection (`0.0.0.0/0`, public LB/S3/IP), storage/DB removal risks, secret redaction |
| **Helm / Kustomize** | Works today | Pipe `helm template` / `kubectl kustomize` output into directories and run `topodiff diff` |

### Adding a New Format Adapter

Implement the `Adapter` interface in `internal/adapter/adapter.go`:

```go
type Adapter interface {
    Name() string
    CanParse(doc ConfigDocument) bool
    Parse(docs []ConfigDocument) *ir.Graph
}
```

Register it in `DefaultAdapters()` and it automatically inherits graph diffing, risk detection, Mermaid PR reports, and the embedded HTML viewer.

---

## Running Tests

```bash
go test -race -cover ./...
```
