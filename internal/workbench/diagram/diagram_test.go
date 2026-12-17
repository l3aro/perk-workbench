package diagram

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestMermaidFlowchartUsesStableIDsHubShapeAndShortEdges(t *testing.T) {
	graph := Graph{
		Direction: "TD",
		Nodes: []Node{
			{Key: "customers", Title: "office.customers"},
			{Key: "orders", Title: "office.orders", Rows: []string{"customer_id → customers.id"}, Hub: true},
		},
		Edges: []Edge{{From: "customers", To: "orders", Cardinality: "1 : N"}},
	}
	source := graph.Mermaid()
	want := "flowchart TD\n" +
		"    n0[\"office.customers\"]\n" +
		"    n1([\"office.orders<br/>customer_id → customers.id\"])\n" +
		"    n0 -->|1 : N| n1"
	if source != want {
		t.Fatalf("mermaid =\n%s\nwant\n%s", source, want)
	}
	if again := graph.Mermaid(); again != source {
		t.Fatalf("mermaid output is not deterministic:\n%s\nvs\n%s", source, again)
	}
}

func TestMermaidSanitizesLabelsAndSkipsSelfEdges(t *testing.T) {
	graph := Graph{Nodes: []Node{{Key: "t", Title: `bad "name" [x] | <y> %%`}}, Edges: []Edge{{From: "t", To: "t", Cardinality: "1 : N"}}}
	source := graph.Mermaid()
	if strings.Contains(source, "-->") {
		t.Fatalf("self edge leaked into mermaid: %q", source)
	}
	if strings.Contains(source, `"")`) || strings.Contains(source, "bad \"name\"") {
		t.Fatalf("unsafe characters leaked into label: %q", source)
	}
	for _, safe := range []string{"'name'", "(x)", "/", "‹y›", "% %"} {
		if !strings.Contains(source, safe) {
			t.Fatalf("sanitized label misses %q: %q", safe, source)
		}
	}
}

func TestMermaidAddsMissingEndpointNode(t *testing.T) {
	graph := Graph{Nodes: []Node{{Key: "child", Title: "child"}}, Edges: []Edge{{From: "parent", To: "child", Cardinality: "1 : 1"}}}
	source := graph.Mermaid()
	if !strings.Contains(source, "n1[\"parent\"]") || !strings.Contains(source, "n1 -->|1 : 1| n0") {
		t.Fatalf("missing endpoint was not added: %q", source)
	}
}

func TestCardinality(t *testing.T) {
	if got := Cardinality(false, false); got != "" {
		t.Fatalf("unknown cardinality = %q, want empty", got)
	}
	if got := Cardinality(true, true); got != "1 : 1" {
		t.Fatalf("unique cardinality = %q", got)
	}
	if got := Cardinality(false, true); got != "1 : N" {
		t.Fatalf("non-unique cardinality = %q", got)
	}
}

func TestRenderTerminalDrawsFlowchartWithinWidth(t *testing.T) {
	source := Graph{
		Direction: "TD",
		Nodes: []Node{
			{Key: "customers", Title: "customers"},
			{Key: "orders", Title: "orders", Rows: []string{"customer_id → customers.id"}},
		},
		Edges: []Edge{{From: "customers", To: "orders", Cardinality: "1 : N"}},
	}.Mermaid()
	art, err := RenderTerminal(source, 60)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"customers", "orders", "customer_id → customers.id", "1 : N", "▼"} {
		if !strings.Contains(art, want) {
			t.Fatalf("terminal art misses %q:\n%s", want, art)
		}
	}
	for _, line := range strings.Split(art, "\n") {
		if width := ansi.StringWidth(line); width > 60 {
			t.Fatalf("line width %d > 60: %q", width, line)
		}
	}
}

func TestPadNodeLabelsPadsEveryLineWithoutChangingLineCount(t *testing.T) {
	graph := Graph{
		Nodes: []Node{
			{Key: "even", Title: "artists", Rows: []string{"PK ArtistId"}},
			{Key: "odd", Title: "albums", Rows: []string{"PK AlbumId", "IDX IFK_AlbumArtistId"}},
		},
	}
	for _, line := range strings.Split(padNodeLabels(graph.Mermaid()), "\n") {
		trimmed := strings.TrimSpace(line)
		open := strings.Index(trimmed, "[\"")
		if open < 0 {
			continue
		}
		suffix := "\"]"
		if open > 0 && trimmed[open-1] == '(' {
			suffix = "\"])"
		}
		if !strings.HasSuffix(trimmed, suffix) {
			t.Fatalf("unexpected node line: %q", line)
		}
		label := trimmed[open+2 : len(trimmed)-len(suffix)]
		parts := strings.Split(label, "<br/>")
		for _, part := range parts {
			if !strings.HasPrefix(part, " ") || !strings.HasSuffix(part, " ") {
				t.Fatalf("label line is not padded: %q in %q", part, label)
			}
		}
		if strings.Contains(label, "───") {
			t.Fatalf("label gained a divider: %q", label)
		}
	}
}
