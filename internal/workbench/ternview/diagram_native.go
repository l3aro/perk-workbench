package ternview

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/l3aro/perk-workbench/internal/workbench/diagram"
	"github.com/stencil-hq/tern-sdk/go/tern"
	"github.com/stencil-hq/tern-sdk/go/tern/ui"
)

type diagramField struct{ Name, Type, Badge string }
type diagramLine struct {
	Left, Right diagramField
	Linked      bool
}
type diagramPair struct {
	Left, Right, Caption      string
	LeftCurrent, RightCurrent bool
	Rows                      []diagramLine
}

type diagramPosition struct {
	page, side, row, zoom, pan      int
	expanded, export, overview, fit bool
}

type diagramReturn struct {
	item            SchemaItem
	section         SchemaSection
	depth, scopeRow int
	position        diagramPosition
}

type diagramColumns struct {
	columns []SchemaColumn
	err     error
}

type diagramExplorer struct {
	diagramPosition
	back    *diagramReturn
	graph   diagram.Graph
	depth   int
	section SchemaSection
	source  string
	items   map[string]SchemaItem
	columns map[SchemaItem]diagramColumns
	loading SchemaItem
	cancel  context.CancelFunc
	done    chan diagramColumns
}

func (d *diagramExplorer) reset() {
	if d.cancel != nil {
		d.cancel()
	}
	*d = diagramExplorer{diagramPosition: diagramPosition{row: -1}}
}

func (d *diagramExplorer) reload() {
	d.graph = diagram.Graph{}
	d.items = nil
	d.source = ""
	d.page, d.side, d.row, d.expanded, d.overview = 0, 0, -1, false, false
}

// The graph comes from a snapshot. Only fetch column metadata for the visible
// pair, never for every table in a database. Replacing the channel detaches a
// canceled request even when the driver returns after navigation.
func (v *viewer) syncDiagramColumns(ctx context.Context) {
	d := &v.explorer
	var next SchemaItem
	if v.inspect != nil && !d.export && !d.overview && (v.tableDiagramActive() || v.scopeOpen && v.scopeDone == nil && v.scopeErr == nil) {
		v.prepareDiagram()
		for _, item := range v.diagramTargets() {
			if _, loaded := d.columns[item]; !loaded && inspectable(item) {
				next = item
				break
			}
		}
	}
	if next == d.loading {
		return
	}
	if d.cancel != nil {
		d.cancel()
	}
	d.loading, d.done, d.cancel = next, nil, nil
	if next == (SchemaItem{}) {
		return
	}
	request, cancel := context.WithCancel(ctx)
	d.cancel, d.done = cancel, make(chan diagramColumns, 1)
	done, inspect := d.done, v.inspect
	v.inspectWorkers.Add(1)
	go func() {
		defer v.inspectWorkers.Done()
		data, err := inspect(request, next, SchemaColumns)
		done <- diagramColumns{data.Columns, err}
	}()
}

func (d *diagramExplorer) finishColumns(result diagramColumns) {
	d.cancel()
	if d.columns == nil {
		d.columns = make(map[SchemaItem]diagramColumns)
	}
	d.columns[d.loading] = result
	d.loading, d.done, d.cancel = SchemaItem{}, nil, nil
}

func (v *viewer) prepareDiagram() {
	d := &v.explorer
	depth := max(1, v.diagramDepth)
	if d.items != nil && (d.depth != depth || d.section != v.inspectSection) {
		d.reload()
	}
	d.depth, d.section = depth, v.inspectSection
	// Rebuild the graph from the current snapshot each render so a late
	// foreign-key inspection can add relations when the whole-schema cache is
	// empty; preserve page and selection when the depth did not change.
	d.items = make(map[string]SchemaItem)
	if v.scopeOpen {
		d.graph = scopeDiagramGraph(v.scopeData)
		for _, item := range v.scopeData.Items {
			d.items[scopeItemKey(item)] = item
		}
	} else {
		item := v.snapshot.Schema[v.inspectItem]
		d.graph, _ = v.snapshot.TableDiagram(item, depth, v.inspectSection == SchemaIndexes)
		// Avoid ambiguous short names across databases or schemas.
		for _, candidate := range v.snapshot.Schema {
			if !inspectable(candidate) {
				continue
			}
			d.items[scopeItemTitle(candidate)] = candidate
			if candidate.Database == item.Database {
				d.items[candidate.Name] = candidate
			}
		}
		hub := scopeItemTitle(item)
		for _, node := range d.graph.Nodes {
			if node.Hub {
				hub = node.Key
				break
			}
		}
		d.items[hub] = item
		// A direct inspection can finish before the connection-wide cache.
		if v.inspectSection == SchemaForeignKeys && len(d.graph.Relations) == 0 {
			for _, fk := range v.inspection.ForeignKeys {
				parent := fk.ReferenceTable
				if fk.ReferenceSchema != "" && !strings.Contains(parent, ".") {
					parent = fk.ReferenceSchema + "." + parent
				}
				if strings.EqualFold(parent, item.Name) || fk.ReferenceSchema == "" && strings.EqualFold(diagramBareName(parent), diagramBareName(item.Name)) {
					parent = hub
				}
				d.graph.Relations = append(d.graph.Relations, diagram.Relation{Parent: parent, Child: hub, ParentColumns: fk.ReferenceColumns, ChildColumns: fk.Columns})
			}
		}
	}
	if len(d.graph.Relations) == 0 {
		d.graph.Relations = diagramRelationsFromEdges(d.graph)
	}
	d.source = d.graph.Mermaid()
	d.page = min(d.page, max(0, v.diagramCount()-1))
}

func diagramBareName(name string) string {
	if dot := strings.LastIndex(name, "."); dot >= 0 {
		return name[dot+1:]
	}
	return name
}

func (v *viewer) diagramCount() int {
	if !v.scopeOpen && v.inspectSection == SchemaIndexes {
		return len(v.inspection.Indexes)
	}
	return len(v.explorer.graph.Relations)
}

func (v *viewer) diagramTargets() [2]SchemaItem {
	d := &v.explorer
	if !v.scopeOpen && v.inspectSection == SchemaIndexes {
		return [2]SchemaItem{v.snapshot.Schema[v.inspectItem]}
	}
	if d.page >= len(d.graph.Relations) {
		return [2]SchemaItem{}
	}
	r := d.graph.Relations[d.page]
	return [2]SchemaItem{d.items[r.Parent], d.items[r.Child]}
}

func (d *diagramExplorer) title(key string) string {
	if item, ok := d.items[key]; ok {
		return diagramName(item.Name)
	}
	for _, node := range d.graph.Nodes {
		if node.Key == key {
			return diagramName(node.Title)
		}
	}
	return diagramName(key)
}

func diagramColumn(c SchemaColumn) diagramField {
	f := diagramField{Name: diagramName(c.Name), Type: diagramName(c.Type)}
	if c.PrimaryKey > 0 {
		f.Badge = "PK"
	}
	return f
}

func mappedField(columns []SchemaColumn, name string, fk bool) diagramField {
	field := diagramField{Name: diagramName(name)}
	for _, c := range columns {
		if strings.EqualFold(c.Name, name) {
			field = diagramColumn(c)
			break
		}
	}
	if fk {
		field.Badge = strings.TrimSpace(field.Badge + " FK")
	}
	return field
}

func (v *viewer) diagramPair() diagramPair {
	d := &v.explorer
	targets := v.diagramTargets()
	var p diagramPair
	if v.diagramCount() == 0 {
		return p
	}
	left, right := d.columns[targets[0]].columns, d.columns[targets[1]].columns
	var a, b []string
	indexMode := !v.scopeOpen && v.inspectSection == SchemaIndexes
	if indexMode {
		idx := v.inspection.Indexes[d.page]
		p.Left, p.Right, p.LeftCurrent = diagramName(targets[0].Name), diagramName(idx.Name), true
		if idx.PrimaryKey && (idx.Name == "" || strings.EqualFold(idx.Name, "PRIMARY")) {
			p.Right = "Primary key"
		}
		p.Caption = "Index"
		if idx.PrimaryKey {
			p.Caption = "Primary key"
		} else if idx.Unique {
			p.Caption = "Unique index"
		}
		a, b = idx.Columns, idx.Columns
		if len(a) == 0 {
			p.Rows = append(p.Rows, diagramLine{Right: diagramField{Name: "Column details unavailable"}})
		}
	} else {
		r := d.graph.Relations[d.page]
		p.Left, p.Right, p.Caption = d.title(r.Parent), d.title(r.Child), r.Cardinality
		if p.Caption == "" {
			p.Caption = "References"
		}
		if targets[0] == targets[1] {
			p.Caption = "Self reference · " + p.Caption
			p.LeftCurrent, p.RightCurrent = true, false
		}
		if !v.scopeOpen {
			current := v.snapshot.Schema[v.inspectItem]
			p.LeftCurrent, p.RightCurrent = targets[0] == current, targets[1] == current
		}
		if prefix, _, ok := strings.Cut(p.Left, "."); ok && strings.HasPrefix(p.Right, prefix+".") {
			p.Left, p.Right = strings.TrimPrefix(p.Left, prefix+"."), strings.TrimPrefix(p.Right, prefix+".")
		}
		a, b = r.ParentColumns, r.ChildColumns
	}
	for i := range max(len(a), len(b)) {
		line := diagramLine{Linked: i < len(a) && i < len(b)}
		if i < len(a) {
			line.Left = mappedField(left, a[i], false)
		} else {
			line.Left.Name = "Referenced key"
		}
		if i < len(b) {
			if indexMode {
				line.Right = diagramField{Name: diagramName(b[i]), Badge: fmt.Sprintf("%02d", i+1)}
				if v.inspection.Indexes[d.page].PrimaryKey {
					line.Left.Badge = "PK"
				}
			} else {
				line.Right = mappedField(right, b[i], true)
			}
		}
		p.Rows = append(p.Rows, line)
	}
	if d.expanded {
		start := len(p.Rows)
		for side, cols := range [][]SchemaColumn{left, right} {
			n := start
			for _, c := range cols {
				if side == 0 && slices.Contains(a, c.Name) || side == 1 && slices.Contains(b, c.Name) {
					continue
				}
				if n == len(p.Rows) {
					p.Rows = append(p.Rows, diagramLine{})
				}
				if side == 0 {
					p.Rows[n].Left = diagramColumn(c)
				} else {
					p.Rows[n].Right = diagramColumn(c)
				}
				n++
			}
		}
	}
	return p
}

func diagramButton(action, label string, on bool) ui.Button {
	return compactButton(ui.Button{Common: ui.Common{Key: action, Role: "perk-erd-btn-" + action, Actions: &ui.Actions{Click: "erd-" + action}}, Text: label, On: on})
}

func diagramRelationsFromEdges(graph diagram.Graph) []diagram.Relation {
	rows := make(map[string][]string, len(graph.Nodes))
	self := make(map[string][]string, len(graph.Nodes))
	for _, node := range graph.Nodes {
		for _, row := range node.Rows {
			if strings.HasPrefix(row, "↺ ") {
				self[node.Key] = append(self[node.Key], strings.TrimPrefix(row, "↺ "))
				continue
			}
			if strings.Contains(row, "→") {
				rows[node.Key] = append(rows[node.Key], row)
			}
		}
	}
	var relations []diagram.Relation
	parse := func(child, row string) (string, string) {
		left, right, _ := strings.Cut(row, "→")
		return strings.TrimSpace(left), strings.TrimSpace(right)
	}
	// Legacy snapshot graphs carry mappings only as node rows. Resolve the
	// referenced table by the prefix before the column so multiple parents
	// attached to one child do not cross-link.
	byName := map[string]string{}
	for _, node := range graph.Nodes {
		byName[strings.ToLower(node.Title)] = node.Key
		byName[strings.ToLower(node.Key)] = node.Key
	}
	edges := map[string]diagram.Edge{}
	for _, edge := range graph.Edges {
		edges[edge.From+"\x00"+edge.To] = edge
	}
	for _, node := range graph.Nodes {
		for _, row := range rows[node.Key] {
			child, reference := parse(node.Key, row)
			parentName := ""
			if dot := strings.LastIndex(reference, "."); dot >= 0 {
				parentName, reference = reference[:dot], reference[dot+1:]
			}
			parentKey := byName[strings.ToLower(parentName)]
			if parentKey == "" || edges[parentKey+"\x00"+node.Key].From == "" {
				continue
			}
			relation := diagram.Relation{Parent: parentKey, Child: node.Key, Cardinality: edges[parentKey+"\x00"+node.Key].Cardinality, ParentColumns: []string{reference}, ChildColumns: []string{child}}
			relations = append(relations, relation)
		}
	}
	for _, node := range graph.Nodes {
		for _, row := range self[node.Key] {
			child, parent := parse(node.Key, row)
			if dot := strings.LastIndex(parent, "."); dot >= 0 {
				parent = parent[dot+1:]
			}
			relations = append(relations, diagram.Relation{Parent: node.Key, Child: node.Key, Cardinality: "1 : N", ParentColumns: []string{parent}, ChildColumns: []string{child}})
		}
	}
	return relations
}

func (v *viewer) diagramSwitch() ui.Row {
	active := v.tableDiagramActive()
	return ui.Row{Wrap: true, Children: tern.Nodes{diagramButton("table", "Table", !active), diagramButton("diagram", "Diagram", active)}}
}
