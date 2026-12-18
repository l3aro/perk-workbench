// Package diagram builds presentation-neutral schema graphs and renders
// them as Mermaid flowchart source. The terminal renders that source to
// Unicode/ANSI art with mermaidascii, while Tern explores the same graph as
// native cards and exposes the Mermaid source as a secondary export.
package diagram

import (
	"fmt"
	"strings"

	"github.com/coreequip/mermaidascii"
)

// Node is one table or view box in a schema diagram.
type Node struct {
	// Key is the stable identity edges reference. It is never shown.
	Key string
	// Title is the table/view name shown at the top of the box.
	Title string
	// Rows are short annotations under the title (key columns, index markers,
	// self-referencing foreign keys).
	Rows []string
	// Hub marks the selected table in a focus diagram; it draws with a
	// stadium shape so it stays distinguishable without relying on color.
	Hub bool
}

// Edge is one parent-to-child relationship (the arrow points from the
// referenced table to the table holding the foreign key).
type Edge struct {
	From string
	To   string
	// Cardinality is the parent-to-child cardinality ("1 : 1" or "1 : N");
	// empty omits it when the index cache cannot answer.
	Cardinality string
}

// Relation is one foreign key between two nodes. Parent and Child match
// Node.Key; ParentColumns are the referenced columns on the parent and
// ChildColumns are the referencing columns on the child, in declaration order.
type Relation struct {
	Parent        string
	Child         string
	Cardinality   string
	ParentColumns []string
	ChildColumns  []string
}

// Graph is one schema diagram.
type Graph struct {
	// Direction is the Mermaid flowchart direction; empty means LR.
	Direction string
	Nodes     []Node
	Edges     []Edge
	// Relations lists every foreign key behind the diagram, including self
	// references and each key when several join the same pair of nodes. Edges
	// keep the aggregated terminal/Mermaid view; Relations give consumers the
	// per-foreign-key column pairs.
	Relations []Relation
}

// Mermaid returns the canonical Mermaid flowchart source for the graph.
// The output is deterministic for the same graph and stays inside the syntax
// subset both Mermaid and the terminal renderer understand: quoted node
// labels, unquoted edge labels, rectangular and stadium nodes.
func (g Graph) Mermaid() string {
	direction := strings.ToUpper(strings.TrimSpace(g.Direction))
	if direction == "" {
		direction = "LR"
	}
	nodes := make([]Node, len(g.Nodes))
	copy(nodes, g.Nodes)
	ids := make(map[string]string, len(nodes)+4)
	for i := range nodes {
		ids[nodes[i].Key] = fmt.Sprintf("n%d", i)
	}
	ensure := func(key string) string {
		if id, ok := ids[key]; ok {
			return id
		}
		title := key
		if title == "" {
			title = "?"
		}
		nodes = append(nodes, Node{Key: key, Title: title})
		id := fmt.Sprintf("n%d", len(nodes)-1)
		ids[key] = id
		return id
	}

	// Resolve edge endpoints first so a missing endpoint node is declared
	// above the edges that reference it.
	for _, e := range g.Edges {
		if e.From == e.To {
			// The terminal renderer does not draw self loops; builders put
			// them in the node rows instead. Skip defensively so the two
			// surfaces never disagree.
			continue
		}
		ensure(e.From)
		ensure(e.To)
	}
	var b strings.Builder
	b.WriteString("flowchart ")
	b.WriteString(direction)
	for i := range nodes {
		n := nodes[i]
		id := fmt.Sprintf("n%d", i)
		label := nodeLabel(n)
		// Stadium for the hub, rectangle for every other table. Quoting the
		// label lets Mermaid keep spaces, colons and arrows intact.
		if n.Hub {
			fmt.Fprintf(&b, "\n    %s([%q])", id, label)
		} else {
			fmt.Fprintf(&b, "\n    %s[%q]", id, label)
		}
	}
	for _, e := range g.Edges {
		if e.From == e.To {
			continue
		}
		from, to := ids[e.From], ids[e.To]
		label := edgeLabel(e)
		if label == "" {
			fmt.Fprintf(&b, "\n    %s --> %s", from, to)
		} else {
			fmt.Fprintf(&b, "\n    %s -->|%s| %s", from, label, to)
		}
	}
	return b.String()
}

// Cardinality returns the parent-to-child label for one relation. known is
// false when the index cache cannot answer, in which case the label is empty
// instead of guessing a many-to-one relation.
func Cardinality(unique, known bool) string {
	if !known {
		return ""
	}
	if unique {
		return "1 : 1"
	}
	return "1 : N"
}

func nodeLabel(n Node) string {
	parts := make([]string, 0, len(n.Rows)+1)
	if title := Sanitize(n.Title); title != "" {
		parts = append(parts, title)
	}
	for _, row := range n.Rows {
		if row = Sanitize(row); row != "" {
			parts = append(parts, row)
		}
	}
	return strings.Join(parts, "<br/>")
}

func edgeLabel(e Edge) string {
	return Sanitize(e.Cardinality)
}

var labelReplacer = strings.NewReplacer(
	"\r", " ",
	"\n", " ",
	"\t", " ",
	`"`, "'",
	"[", "(",
	"]", ")",
	"|", "/",
	"<", "‹",
	">", "›",
	"`", "'",
	"%%", "% %",
)

// Sanitize makes a schema identifier safe for both Mermaid's quoted labels
// and mermaidascii's simpler parser. It is shared so the raw source Tern
// shows matches what the terminal draws.
func Sanitize(text string) string {
	return strings.TrimSpace(labelReplacer.Replace(text))
}

// RenderTerminal draws Mermaid source as compact Unicode terminal art. width
// bounds the drawing; the renderer narrows labels and spacing first and the
// caller decides whether the result actually fits.
func RenderTerminal(source string, width int) (string, error) {
	options := []mermaidascii.Option{
		mermaidascii.WithSpacing(2, 4),
		mermaidascii.WithPadding(0),
	}
	if width > 0 {
		options = append(options, mermaidascii.WithMaxWidth(width))
	}
	// Keep the vertical padding compact but leave one cell of breathing room
	// beside each box border; mermaidascii's Padding would add blank rows too.
	art, err := mermaidascii.Render(padNodeLabels(source), options...)
	if err != nil {
		return "", err
	}
	lines := strings.Split(art, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimRight(line, " ")
	}
	return strings.Join(lines, "\n"), nil
}

// padNodeLabels adds one horizontal cell inside every quoted node label so
// text never touches the box border. It runs only for the terminal renderer;
// the canonical Mermaid source stays clean for Tern's Source toggle.
func padNodeLabels(source string) string {
	lines := strings.Split(source, "\n")
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		open := strings.Index(trimmed, "[\"")
		if open < 0 {
			continue
		}
		labelStart := open + 2
		suffix := "\"]"
		if open > 0 && trimmed[open-1] == '(' {
			suffix = "\"])"
		}
		if !strings.HasSuffix(trimmed, suffix) || len(trimmed) < labelStart+len(suffix) {
			continue
		}
		label := trimmed[labelStart : len(trimmed)-len(suffix)]
		parts := strings.Split(label, "<br/>")
		for j, part := range parts {
			parts[j] = " " + part + " "
		}
		indent := line[:len(line)-len(strings.TrimLeft(line, " "))]
		lines[i] = indent + trimmed[:labelStart] + strings.Join(parts, "<br/>") + suffix
	}
	return strings.Join(lines, "\n")
}
