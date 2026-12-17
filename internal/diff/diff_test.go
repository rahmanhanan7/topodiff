package diff

import (
	"strings"
	"testing"

	"github.com/rahmanhanan7/topodiff/internal/ir"
)

func TestScaledToZeroAndPrivilegedRisks(t *testing.T) {
	base := ir.NewGraph()
	base.AddNode(&ir.Node{
		ID:       "k8s:Deployment:default/app",
		Kind:     "deployment",
		Name:     "app",
		Source:   "kubernetes",
		Metadata: map[string]any{"replicas": 3, "privileged": false},
		Raw:      map[string]any{"replicas": 3},
	})

	head := ir.NewGraph()
	head.AddNode(&ir.Node{
		ID:       "k8s:Deployment:default/app",
		Kind:     "deployment",
		Name:     "app",
		Source:   "kubernetes",
		Metadata: map[string]any{"replicas": uint64(0), "privileged": true},
		Raw:      map[string]any{"replicas": 0, "privileged": true},
	})

	res := Compare(base, head, "v1", "v2")
	codes := map[string]bool{}
	for _, r := range res.Risks {
		codes[r.Code] = true
	}
	if !codes["SCALED_TO_ZERO"] {
		t.Fatal("expected SCALED_TO_ZERO risk")
	}
	if !codes["PRIVILEGED_ENABLED"] {
		t.Fatal("expected PRIVILEGED_ENABLED risk")
	}
}

func TestUnifiedDiffTrimsCommonPrefixAndSuffix(t *testing.T) {
	a := []string{"k1: 1", "k2: 2", "k3: old", "k4: 4", "k5: 5"}
	b := []string{"k1: 1", "k2: 2", "k3: new", "k4: 4", "k5: 5"}
	out := unifiedDiff(a, b, "a.yaml", "b.yaml", 1)
	if !strings.Contains(out, "-k3: old") || !strings.Contains(out, "+k3: new") {
		t.Fatalf("unexpected diff:\n%s", out)
	}
	if strings.Contains(out, "k1: 1") || strings.Contains(out, "k5: 5") {
		t.Fatalf("expected context=1 to omit distant lines:\n%s", out)
	}
}
