# AGENT.md — Project Guide & Living Architecture Log for `topodiff`

> **Standing Rule for All Agents:** Read this file before modifying code in this repository, and **automatically update the Architecture, Invariants, and Recent Changes sections whenever you add features, adapters, flags, or structural changes**—even if the user does not explicitly ask you to update `AGENT.md`.

---

## 1. What `topodiff` Is
`topodiff` is a local-first, deterministic Go CLI that compares infrastructure configurations (Kubernetes manifests and Docker Compose YAML in V1) between two directories/files or Git refs and outputs:
- Colorized terminal summaries
- GitHub-ready Mermaid diagrams and Pull Request Markdown reports
- A zero-CDN, self-contained interactive HTML topology diff viewer (`//go:embed`)
- Deterministic JSON for CI gates (`--fail-on-high-risk` exits with code `2`)

**Tech Stack:** Go (`go.mod` module `github.com/rahmanhanan7/topodiff`, Go 1.25), `gopkg.in/yaml.v3`, and `github.com/hashicorp/hcl/v2`.  
**GitHub Remote:** `git@github.com:rahmanhanan7/topodiff.git` (not yet initialized/pushed locally).

---

## 2. Pipeline & Repository Layout

```text
[ loader ] ──▶ [ adapters ] ──▶ [ ir.Graph ] ──▶ [ diff.Compare ] ──▶ [ render ]
  YAML/Git       K8s / Compose    Nodes/Edges       Deltas + Risks      Terminal /
                                  Diagnostics       YAML Unified Diff   Mermaid / HTML
```

| Path | Responsibility |
| :--- | :--- |
| `cmd/topodiff/main.go` | CLI entrypoint (`diff`, `git`, `serve`), intermixed flag parsing (`parseIntermixed`), output routing |
| `cmd/topodiff/main_test.go` | End-to-end integration tests for Compose, K8s, dangling selectors, renderers, and Git CLI |
| `internal/ir/ir.go` | Canonical `Node`, `Edge`, `Diagnostic`, and `Graph` structs (`Merge`, `AddNode`, `AddEdge`) |
| `internal/adapter/adapter.go` | `Adapter` interface, `DefaultAdapters()`, and `ParseDocuments()` dispatcher |
| `internal/adapter/compose.go` | Docker Compose adapter (`services`, `depends_on`, `networks`, named/bind `volumes`, `configs`, `secrets`) |
| `internal/adapter/kubernetes.go` | Kubernetes multi-doc + `List` adapter (workloads, `Service` selector matching, `Ingress` routes & TLS secrets, `ConfigMap`, `Secret`, `PVC`, `HPA`, `NetworkPolicy`) |
| `internal/adapter/terraform.go` | Terraform adapter for `.tf` (HCL v2), `.tf.json`, and `terraform show -json` plans (extracts `resource`, `module`, `data` traversals, `depends_on`, public exposure, and secret redaction) |
| `internal/loader/loader.go` | Recursive `.yml`/`.yaml`/`.tf`/`.tf.json` loader (and explicit `plan.json`), read-only Git loader (`git ls-tree` + `git show`), `ListGitRefs`, recursive YAML map key normalization |
| `internal/diff/diff.go` | `Compare()`, property delta extraction, common-prefix/suffix trimmed LCS `unifiedDiff()`, and blast-radius risk analysis |
| `internal/render/terminal.go` | ANSI terminal summary renderer (`NO_COLOR` aware) |
| `internal/render/mermaid.go` | Mermaid `flowchart LR` and GitHub PR Markdown (`PRMarkdown`) renderer |
| `internal/render/html.go` | Embeds `viewer.html` via `//go:embed`, strips bulky `Raw` maps via `ViewerPayload`, and gzip+base64 compresses static HTML payloads |
| `internal/render/viewer.html` | Zero-CDN minimal HiDPI `<canvas>` web UI (full-bleed canvas with swimlanes, staggered edges, quiet labels on hover/select, floating risk alerts, minimal zoom HUD, focused inspector with Changes/Connections/YAML Diff, static gzip & `serve` mode) |
| `internal/server/server.go` | Local HTTP server for `topodiff serve` (`/`, `/api/refs`, `/api/diff`, lazy `/api/node`) supporting Git branch switching and directory live reload |
| `examples/base`, `examples/head` | Demo fixtures covering both Docker Compose and Kubernetes |
| `.github/workflows/` | `ci.yml` (`go test -race`, `go build`), `release.yml` (GoReleaser + multi-arch `ghcr.io` Docker publish on `v*` tags), `arch-diff-example.yml` |
| `action.yml`, `Dockerfile`, `.goreleaser.yaml`, `scripts/install.sh` | Packaging & distribution (GitHub Action, container image, cross-platform release binaries, POSIX curl installer) |
| `Makefile` | Convenience targets: `make build`, `make test`, `make vet`, `make demo`, `make clean` |

---

## 3. Core Invariants (Do Not Break)
1. **Secret Redaction:** Kubernetes `Secret` (`data`, `stringData`), sensitive inline Kubernetes container `env[].value` entries, sensitive Docker Compose `environment` keys, and sensitive Terraform attributes (`password`, `secret`, `token`, `key`, `credential`, `private`) must always be redacted to `<redacted>` during parsing so secrets never appear in `Node.Raw`, JSON output, or `viewer.html`.
2. **Intermixed CLI Flags:** Keep `parseIntermixed` in `cmd/topodiff/main.go` so users can pass flags either before or after positional arguments (e.g., `topodiff diff base head --format html -o out.html`).
3. **Read-Only Git Diffing:** `loader.LoadFromGit` uses `git ls-tree` and `git show` only—never `git checkout` or mutate the user's working tree.
4. **Orphaned Dependency Check:** In `internal/diff/diff.go`, `ORPHANED_DEPENDENCY` must only fire when a surviving node in `head` **still** references the removed node (via an edge in `head.Edges` or an unchanged `selects` selector)—never when the caller cleanly removed the reference in the same change.
5. **Self-Contained & High-Efficiency Web UI:** `internal/render/viewer.html` must remain zero-CDN (100% offline). Static `--format html` builds a lean `ViewerPayload` (without `Node.Raw`) compressed via `gzip` + base64 and decoded in-browser via `DecompressionStream('gzip')`. Graph rendering uses HiDPI `<canvas>` (`requestAnimationFrame` + bounding-box hit-testing) for 60 FPS pan/zoom on large topologies.
6. **Lazy Live Server (`topodiff serve`):** `/api/diff` omits `yaml_diff` so initial graph loads stay small; clicking a node fetches `/api/node?id=...` on demand. Avoid caching when `"working-tree"` is active so local file edits appear immediately.
7. **Extensible Adapters:** New formats (Terraform HCL/`plan.json`, Helm, Ansible inventory/playbooks) should implement `adapter.Adapter` and register in `DefaultAdapters()`.

---

## 4. Development & Verification Commands
```bash
go vet ./...
go test -race -cover ./...
go build -o topodiff ./cmd/topodiff
./topodiff diff examples/base examples/head --format html -o demo-diff.html
```

---

## 5. Living Changelog (Keep Updated Automatically)
- **V1 Initial Build (Go):** Implemented canonical Graph IR, Docker Compose + Kubernetes adapters, Git ref loader, risk analyzer, Terminal/Mermaid/Markdown/HTML renderers, and CLI.
- **UI/UX Redesign (`viewer.html`):** Upgraded to a 3-pane DevTool UI (Light/Dark toggle, left risk & component sidebar, separate stack/namespace swimlanes, left-to-right topological column layout, decluttered edge labels, and hover overlay).
- **Hardening & Coverage Pass:** Added common-prefix/suffix trimming to `unifiedDiff` for large manifests, `uint64` support in `toInt`, Kubernetes `Ingress` TLS `Secret` edges (`tls_secret`) + `ExternalName` metadata, empty-canvas click-to-deselect + non-flickering hover in `viewer.html`, `Makefile`, and unit tests across `internal/adapter`, `internal/diff`, and `internal/render`.
- **High-Efficiency Canvas UI, Gzip Payloads & `topodiff serve`:** Upgraded `viewer.html` to a 60 FPS HiDPI `<canvas>` renderer with cursor-centered zoom and sidebar auto-pan; stripped `Node.Raw` and gzip-compressed static HTML payloads (`DecompressionStream`); added `internal/server` + `topodiff serve` with Git ref dropdowns, 2s live auto-refresh, and lazy `/api/node` YAML diff loading.
- **Release & Packaging Setup:** Aligned module path to `github.com/rahmanhanan7/topodiff` (`go 1.23`), added `-ldflags "-X main.version=..."` support, `.goreleaser.yaml`, `.github/workflows/release.yml` (GitHub Releases + `ghcr.io` multi-arch Docker), `Dockerfile` + `.dockerignore`, reusable `action.yml`, and `scripts/install.sh`.
- **Web App UI Overhaul (`feat/ui-overhaul`):** Simplified `viewer.html` to a distraction-free full-bleed HiDPI `<canvas>` web app (clean header with segmented status filters, calm 3-line cards with 4px status accent bar, staggered multi-port edges with labels only on hover/selection, compact floating risk alerts, minimal zoom HUD, and focused right inspector with Changes, Connections, and YAML Diff).
- **Code Review Fixes & Coverage:** Replaced inline `onclick` handlers in `viewer.html` with `data-node-id` listeners, added top clearance in `fitView()` for `.risk-bar`, fixed `server.go` empty `?base=` fallback and `dir`-mode snapshot caching for `/api/node`, and added direct unit tests for `internal/ir` and `internal/loader` plus server edge cases.
- **Ecosystem Logos (`viewer.html`):** Added inline vector logos for Docker Compose, Kubernetes, and Terraform in the top bar (clickable stack filter pills), swimlane headers, node cards, and inspector header.
- **Terraform Adapter (`feat/terraform`):** Added `internal/adapter/terraform.go` using `github.com/hashicorp/hcl/v2` to parse `.tf`, `.tf.json`, and `terraform show -json` plans; extracts resource/module/data dependency edges, `depends_on`, public exposure (`0.0.0.0/0`, public LB/S3/IP), storage destruction risks (`tf_storage`/`tf_database`), and scalar deltas (`instance_type`, `engine_version`, `version`, etc.), plus `examples/terraform/`.
- **Viewer Integrity Fix & Full Codebase Review:** Rewrote corrupted `viewer.html` cleanly and added `TestViewerHTMLIntegrity` in `render_test.go` (verifies single `<style>`/`<script>` blocks and no JS inside CSS); added inline K8s container `env` secret redaction in `kubernetes.go`; fixed `centerOnNode` ordering after opening `#inspector`.
- **Ecosystem Logos (`viewer.html`):** Added inline vector logos for Docker Compose, Kubernetes, and Terraform in the top bar (clickable stack filter pills), swimlane headers, node cards, and inspector header.
- **Terraform Adapter (`feat/terraform`):** Added `internal/adapter/terraform.go` using `github.com/hashicorp/hcl/v2` to parse `.tf`, `.tf.json`, and `terraform show -json` plans; extracts resource/module/data dependency edges, `depends_on`, public exposure (`0.0.0.0/0`, public LB/S3/IP), storage destruction risks (`tf_storage`/`tf_database`), and scalar deltas (`instance_type`, `engine_version`, `version`, etc.), plus `examples/terraform/`.
- **Viewer Integrity Fix & Full Codebase Review:** Rewrote corrupted `viewer.html` cleanly and added `TestViewerHTMLIntegrity` in `render_test.go` (verifies single `<style>`/`<script>` blocks and no JS inside CSS); added inline K8s container `env` secret redaction in `kubernetes.go`; fixed `centerOnNode` ordering after opening `#inspector`.
