package render

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"io"
	"regexp"
	"strings"
	"testing"

	"github.com/rahmanhanan7/topodiff/internal/diff"
	"github.com/rahmanhanan7/topodiff/internal/ir"
)

func TestAllRenderersAndGzipHTMLPayload(t *testing.T) {
	base := ir.NewGraph()
	head := ir.NewGraph()
	unchangedNode := &ir.Node{
		ID:       "compose:service:db",
		Kind:     "service",
		Name:     "db",
		Source:   "compose",
		Metadata: map[string]any{"image": "postgres:16"},
		Raw:      map[string]any{"very_large_unused_field": "should-be-stripped"},
	}
	base.AddNode(unchangedNode)
	head.AddNode(&ir.Node{
		ID:       "compose:service:db",
		Kind:     "service",
		Name:     "db",
		Source:   "compose",
		Metadata: map[string]any{"image": "postgres:16"},
		Raw:      map[string]any{"very_large_unused_field": "should-be-stripped"},
	})
	head.AddNode(&ir.Node{
		ID:       "compose:service:api",
		Kind:     "service",
		Name:     "api",
		Source:   "compose",
		Metadata: map[string]any{"image": "acme/api:1.0", "replicas": 2},
		Raw:      map[string]any{"image": "acme/api:1.0"},
	})
	res := diff.Compare(base, head, "base", "head")

	if out := Terminal(res, false, false); !strings.Contains(out, "+ service api") {
		t.Fatalf("unexpected terminal output:\n%s", out)
	}
	if out := Mermaid(res, false); !strings.Contains(out, "flowchart LR") {
		t.Fatalf("unexpected mermaid output:\n%s", out)
	}
	if out := PRMarkdown(res, false); !strings.Contains(out, "| **Components** | +1 |") {
		t.Fatalf("unexpected markdown output:\n%s", out)
	}

	htmlOut, err := HTML(res)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(htmlOut, "DecompressionStream") || !strings.Contains(htmlOut, `APP_MODE = "static"`) {
		t.Fatal("expected static gzip viewer HTML")
	}

	re := regexp.MustCompile(`const DIFF_GZIP_B64 = "([^"]+)";`)
	m := re.FindStringSubmatch(htmlOut)
	if len(m) != 2 {
		t.Fatal("could not find DIFF_GZIP_B64 in rendered HTML")
	}
	gzBytes, err := base64.StdEncoding.DecodeString(m[1])
	if err != nil {
		t.Fatal(err)
	}
	zr, err := gzip.NewReader(bytes.NewReader(gzBytes))
	if err != nil {
		t.Fatal(err)
	}
	rawJSON, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	_ = zr.Close()

	if strings.Contains(string(rawJSON), "should-be-stripped") || strings.Contains(string(rawJSON), `"raw":`) {
		t.Fatal("expected bulky Raw field to be stripped from viewer payload")
	}
	var decoded ViewerPayload
	if err := json.Unmarshal(rawJSON, &decoded); err != nil {
		t.Fatal(err)
	}
	if len(decoded.Nodes) != 2 || !strings.Contains(decoded.Nodes[0].YAMLDiff, "acme/api:1.0") {
		t.Fatalf("unexpected decoded viewer payload: %+v", decoded)
	}
}

func TestViewerHTMLIntegrity(t *testing.T) {
	if strings.Count(viewerHTML, "<style>") != 1 || strings.Count(viewerHTML, "</style>") != 1 {
		t.Fatal("viewer.html must contain exactly one <style>...</style> block")
	}
	if strings.Count(viewerHTML, "<script>") != 1 || strings.Count(viewerHTML, "</script>") != 1 {
		t.Fatal("viewer.html must contain exactly one <script>...</script> block")
	}

	styleEnd := strings.Index(viewerHTML, "</style>")
	scriptStart := strings.Index(viewerHTML, "<script>")
	scriptEnd := strings.Index(viewerHTML, "</script>")
	if !(styleEnd < scriptStart && scriptStart < scriptEnd) {
		t.Fatal("invalid <style>/<script> ordering in viewer.html")
	}

	stylePart := viewerHTML[:styleEnd]
	if strings.Contains(stylePart, "const ") || strings.Contains(stylePart, "function ") {
		t.Fatal("JS code found inside <style> block in viewer.html")
	}

	scriptPart := viewerHTML[scriptStart:scriptEnd]
	for _, sym := range []string{"const KIND_PRIORITY", "function drawSourceIcon(", "function sourceSVG(", "function drawCanvas(", "async function init()"} {
		if c := strings.Count(scriptPart, sym); c != 1 {
			t.Fatalf("expected %q to appear exactly once in <script>, found %d", sym, c)
		}
	}
}
