package schema

import (
	"fmt"
	"sort"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/l3aro/perk-workbench/internal/chrome"
	"github.com/l3aro/perk-workbench/internal/core"
	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
	"github.com/l3aro/perk-workbench/internal/workbench/diagram"
	"github.com/l3aro/perk-workbench/internal/workbench/uikit"
)

// RelationshipView renders the selected table's foreign-key focus diagram
// from the shared Mermaid flowchart graph. The diagram is drawn by the pure-Go
// renderer with themed role colors; when it cannot fit the workspace it falls
// back to the flat relationship list.
func (m Model) RelationshipView(layout uikit.Layout, snapshot Snapshot) string {
	graph, ok := m.focusDiagramGraph(snapshot, false)
	if ok && len(graph.Nodes) > 0 {
		if art, fits := renderMermaidDiagram(graph.Mermaid(), layout); fits {
			return art
		}
	}
	return m.relationshipListView(layout, snapshot) + "\n" + fullscreenDiagramHint(layout)
}

// IndexDiagramView renders the indexes-tab focus diagram: the same FK
// topology as the relationship diagram with compact index annotations per
// table (PK/UQ/IDX), capped so large tables do not explode the boxes. The
// complete index list stays available by toggling the diagram off.
func (m Model) IndexDiagramView(layout uikit.Layout, snapshot Snapshot) string {
	graph, ok := m.focusDiagramGraph(snapshot, true)
	if ok && len(graph.Nodes) > 0 {
		if art, fits := renderMermaidDiagram(graph.Mermaid(), layout); fits {
			return art
		}
	}
	return m.indexDiagramList(layout, snapshot) + "\n" + fullscreenDiagramHint(layout)
}

// ScopeDiagramView renders the database/schema relationship overview as a
// Mermaid flowchart. It falls back to the flat relationship list when the
// drawing does not fit the workspace, and keeps the loading/empty states of
// the previous scope renderer.
func (m Model) ScopeDiagramView(layout uikit.Layout, snapshot Snapshot) string {
	if snapshot.ForeignKeysAll == nil || snapshot.IndexesAll == nil {
		return scopeDiagramStatus(layout, "loading schema…")
	}
	graph, ok := m.scopeDiagramGraph(snapshot)
	if !ok || len(graph.Nodes) == 0 {
		return scopeDiagramStatus(layout, "no tables in scope")
	}
	if art, fits := renderMermaidDiagram(graph.Mermaid(), layout); fits {
		return art
	}
	return m.scopeDiagramList(layout, snapshot, graph) + "\n" + fullscreenDiagramHint(layout)
}

func fullscreenDiagramHint(layout uikit.Layout) string {
	return chrome.PaneStatus("", uikit.StatusStyle.Render("Press f for full-screen diagram"), layout.ViewportWidth)
}

// renderMermaidDiagram renders the canonical Mermaid source with the compact
// pure-Go renderer and accepts it only when every line fits the viewport and
// the whole drawing fits the workspace height.
func renderMermaidDiagram(source string, layout uikit.Layout) (string, bool) {
	width := max(layout.ViewportWidth, 1)
	height := max(layout.Height-2, 1)
	art, err := diagram.RenderTerminal(source, width)
	if err != nil || strings.TrimSpace(art) == "" {
		return "", false
	}
	lines := strings.Split(art, "\n")
	if len(lines) > height {
		return "", false
	}
	for _, line := range lines {
		if ansi.StringWidth(line) > width {
			return "", false
		}
	}
	return styleDiagram(art), true
}

// styleDiagram applies the schema theme to the terminal drawing. Box borders
// and connectors take the primary border color and arrowheads use the accent
// color; label text stays in the default foreground so values keep contrast.
func styleDiagram(art string) string {
	const (
		plain = iota
		border
		accent
	)
	styleOf := func(r rune) int {
		if strings.ContainsRune("─│┌┐└┘├┤┬┴┼╭╮╰╯", r) {
			return border
		}
		if strings.ContainsRune("▲▼◄►", r) {
			return accent
		}
		return plain
	}
	lines := strings.Split(art, "\n")
	for lineIndex, line := range lines {
		var out strings.Builder
		var run strings.Builder
		current := plain
		flush := func() {
			if run.Len() == 0 {
				return
			}
			text := run.String()
			run.Reset()
			switch current {
			case border:
				out.WriteString(diagramBorderStyle.Render(text))
			case accent:
				out.WriteString(diagramAccentStyle.Render(text))
			default:
				out.WriteString(text)
			}
		}
		for _, r := range line {
			kind := styleOf(r)
			if kind != current {
				flush()
				current = kind
			}
			run.WriteRune(r)
		}
		flush()
		lines[lineIndex] = out.String()
	}
	return strings.Join(lines, "\n")
}

// scopeEdge is one relationship between two in-scope tables: the referenced
// table and every foreign key connecting the declaring table to it. unique is
// the edge-level FK uniqueness (1:1 only when every FK between the two tables
// is unique); uniqueOK is false when the index cache cannot answer.
type scopeEdge struct {
	table    string
	unique   bool
	uniqueOK bool
}

// scopeDiagramObjects returns the in-scope table/view objects of the
// snapshot's workspace target, in sidebar order.
func (m Model) scopeDiagramObjects(snapshot Snapshot) (objects []sharedsql.SchemaObject, inScope map[string]bool, ok bool) {
	var prefix string
	switch snapshot.WorkspaceTarget.Kind {
	case core.WorkspaceDatabase:
		switch snapshot.Database.Product {
		case "MySQL":
			prefix = snapshot.WorkspaceTarget.Database + "."
		case "PostgreSQL":
			// Every loaded table/view belongs to the connected database.
		default:
			return nil, nil, false
		}
	case core.WorkspaceSchema:
		if snapshot.Database.Product != "PostgreSQL" {
			return nil, nil, false
		}
		prefix = snapshot.WorkspaceTarget.Schema + "."
	default:
		return nil, nil, false
	}
	inScope = map[string]bool{}
	for _, object := range m.Objects {
		if object.Type != "table" && object.Type != "view" {
			continue
		}
		if snapshot.Database.Product == "PostgreSQL" &&
			object.Database != snapshot.WorkspaceTarget.Database {
			continue
		}
		name := object.Name
		if snapshot.Database.Product == "MySQL" {
			name = object.Database + "." + object.Name
		}
		if prefix != "" && !strings.HasPrefix(name, prefix) {
			continue
		}
		objects = append(objects, object)
		inScope[strings.ToLower(name)] = true
	}
	return objects, inScope, true
}

// scopeDiagramGraph builds the scope diagram's nodes and internal edges.
// Every in-scope table/view is a node and an edge exists only when both the
// declaring and referenced tables are in scope; outside references are
// ignored. Self references stay as a row on their table because the terminal
// renderer does not draw self loops.
func (m Model) scopeDiagramGraph(snapshot Snapshot) (diagram.Graph, bool) {
	objects, inScope, ok := m.scopeDiagramObjects(snapshot)
	if !ok || len(objects) == 0 {
		return diagram.Graph{}, false
	}
	names := make([]string, len(objects))
	displayByLower := make(map[string]string, len(objects))
	for index, object := range objects {
		from := object.Name
		if snapshot.Database.Product == "MySQL" {
			from = object.Database + "." + object.Name
		}
		names[index] = from
		displayByLower[strings.ToLower(from)] = from
	}
	nodeRows := make(map[string][]string, len(names))
	merged := make(map[string]map[string]*scopeEdge, len(names))
	for _, from := range names {
		merged[from] = map[string]*scopeEdge{}
		for _, foreignKey := range snapshot.ForeignKeysAll[from] {
			if strings.EqualFold(foreignKey.ReferenceTable, from) {
				nodeRows[from] = appendUnique(nodeRows[from], selfMappingRows(foreignKey))
				continue
			}
			target, in := displayByLower[strings.ToLower(foreignKey.ReferenceTable)]
			if !in || !inScope[strings.ToLower(foreignKey.ReferenceTable)] {
				continue // outside the scope: no edge
			}
			nodeRows[from] = appendUnique(nodeRows[from], foreignKeyMappingRows(foreignKey, target))
			targetKey := strings.ToLower(target)
			edge, exists := merged[from][targetKey]
			if !exists {
				edge = &scopeEdge{table: target, unique: true}
				merged[from][targetKey] = edge
			}
			unique, answerable := fkCardinality(snapshot.IndexesAll, from, foreignKey.Columns)
			edge.uniqueOK = edge.uniqueOK || answerable
			edge.unique = edge.unique && unique
		}
	}
	graph := diagram.Graph{Direction: "TD"}
	for _, from := range names {
		graph.Nodes = append(graph.Nodes, diagram.Node{
			Key:   from,
			Title: from,
			Rows:  nodeRows[from],
		})
	}
	for _, child := range names {
		targets := make([]string, 0, len(merged[child]))
		for key := range merged[child] {
			targets = append(targets, key)
		}
		sort.Strings(targets)
		for _, key := range targets {
			edge := merged[child][key]
			graph.Edges = append(graph.Edges, diagram.Edge{
				From:        edge.table,
				To:          child,
				Cardinality: diagram.Cardinality(edge.unique, edge.uniqueOK),
			})
		}
	}
	return graph, true
}

// scopeDiagramList is the fit fallback for the scope diagram: one line per
// internal relationship, in sidebar order.
func (m Model) scopeDiagramList(layout uikit.Layout, snapshot Snapshot, graph diagram.Graph) string {
	title := snapshot.WorkspaceTarget.Database
	if snapshot.WorkspaceTarget.Kind == core.WorkspaceSchema {
		title = snapshot.WorkspaceTarget.Schema
	}
	lines := []string{uikit.HeaderStyle.Render(relationshipLine(title+" relationships", max(layout.ViewportWidth-2, 1)))}
	for _, edge := range graph.Edges {
		lines = append(lines, relationshipLine(nodeTitle(graph, edge.To)+" → "+nodeTitle(graph, edge.From), layout.ViewportWidth))
	}
	return strings.Join(lines[:min(len(lines), max(layout.Height-3, 0))], "\n")
}

func scopeDiagramStatus(layout uikit.Layout, message string) string {
	return chrome.PaneStatus("", uikit.StatusStyle.Render(message), layout.ViewportWidth)
}

// FocusDiagramGraph builds the selected table's focus diagram for the given
// depth without mutating the component. The Tern viewer calls it on demand
// for its native table diagrams, sharing the exact graph TUI renders.
func (m Model) FocusDiagramGraph(snapshot Snapshot, depth int, indexMode bool) (diagram.Graph, bool) {
	view := m
	view.Structure.DiagramDepth = min(max(depth, 1), MaxDiagramDepth)
	return view.focusDiagramGraph(snapshot, indexMode)
}

// focusDiagramGraph builds the hub-and-rings diagram for the selected table.
// The node set is the hub plus the foreign-key rings within DiagramDepth; all
// foreign keys between selected tables become labeled edges, so deeper rings
// stay accurate too. When the whole-schema caches are absent it degrades to
// the selected table's own loaded foreign keys.
func (m Model) focusDiagramGraph(snapshot Snapshot, indexMode bool) (diagram.Graph, bool) {
	hub := snapshot.SelectedTable
	if hub == "" {
		return diagram.Graph{}, false
	}
	if len(snapshot.ForeignKeysAll) > 0 {
		return m.cachedFocusGraph(snapshot, hub, indexMode), true
	}
	return m.uncachedFocusGraph(snapshot, hub, indexMode), true
}

type focusEdgeGroup struct {
	from, to string
	unique   bool
	known    bool
}

func (m Model) cachedFocusGraph(snapshot Snapshot, hub string, indexMode bool) diagram.Graph {
	sourceKeys := make([]string, 0, len(snapshot.ForeignKeysAll))
	for source := range snapshot.ForeignKeysAll {
		sourceKeys = append(sourceKeys, source)
	}
	sort.Strings(sourceKeys)

	// Resolve every table reference against the cache's schema-qualified keys
	// before computing rings so an unqualified reference does not become a
	// second node for a table already present under schema.table.
	known := map[string]string{}
	addKnown := func(name string) {
		if name == "" {
			return
		}
		if _, exists := known[strings.ToLower(name)]; !exists {
			known[strings.ToLower(name)] = name
		}
	}
	for _, source := range sourceKeys {
		addKnown(source)
	}
	hubKey := diagramHubKey(snapshot.ForeignKeysAll, hub)
	if canonical, ok := known[strings.ToLower(hubKey)]; ok {
		hubKey = canonical
	}
	addKnown(hubKey)
	addKnown(hub)
	bareKnown := map[string]map[string]struct{}{}
	for _, canonical := range known {
		bare := strings.ToLower(bareTableName(canonical))
		if bareKnown[bare] == nil {
			bareKnown[bare] = map[string]struct{}{}
		}
		bareKnown[bare][strings.ToLower(canonical)] = struct{}{}
	}
	resolveName := func(name, referenceSchema, sourceTable string) string {
		if name == "" {
			return ""
		}
		if strings.Contains(name, ".") {
			if canonical, ok := known[strings.ToLower(name)]; ok {
				return canonical
			}
			return name
		}
		schema := referenceSchema
		if schema == "" {
			schema = tableSchema(sourceTable)
		}
		if schema != "" {
			if canonical, ok := known[strings.ToLower(schema+"."+name)]; ok {
				return canonical
			}
		}
		if canonical, ok := known[strings.ToLower(name)]; ok {
			return canonical
		}
		if matches := bareKnown[strings.ToLower(name)]; len(matches) == 1 {
			for match := range matches {
				if canonical, ok := known[match]; ok {
					return canonical
				}
			}
		}
		if schema != "" {
			return schema + "." + name
		}
		return name
	}
	normalized := make(map[string][]sharedsql.ForeignKeyInfo, len(sourceKeys))
	for _, source := range sourceKeys {
		keys := snapshot.ForeignKeysAll[source]
		if len(keys) == 0 {
			continue
		}
		list := make([]sharedsql.ForeignKeyInfo, len(keys))
		for index, foreignKey := range keys {
			foreignKey.ReferenceTable = resolveName(foreignKey.ReferenceTable, foreignKey.ReferenceSchema, source)
			list[index] = foreignKey
		}
		normalized[source] = list
	}

	depth := max(m.Structure.DiagramDepth, 1)
	top, bottom := ringsFromMap(normalized, hubKey, depth)

	hubNode := hub
	order := []string{hubNode}
	byLower := map[string]string{strings.ToLower(hubNode): hubNode}
	if hubKey != "" {
		byLower[strings.ToLower(hubKey)] = hubNode
	}
	bareNodes := map[string]map[string]string{
		strings.ToLower(bareTableName(hubNode)): {strings.ToLower(hubNode): hubNode},
	}
	addNode := func(name string) string {
		if name == "" {
			return ""
		}
		lower := strings.ToLower(name)
		if key, ok := byLower[lower]; ok {
			return key
		}
		byLower[lower] = name
		order = append(order, name)
		bare := strings.ToLower(bareTableName(name))
		if bareNodes[bare] == nil {
			bareNodes[bare] = map[string]string{}
		}
		bareNodes[bare][lower] = name
		return name
	}
	lookup := func(name string) (string, bool) {
		if name == "" {
			return "", false
		}
		if key, ok := byLower[strings.ToLower(name)]; ok {
			return key, true
		}
		// Only an unqualified name may fall back to a unique bare-table
		// match; a qualified name must never attach to another schema.
		if !strings.Contains(name, ".") {
			if matches := bareNodes[strings.ToLower(name)]; len(matches) == 1 {
				for _, key := range matches {
					return key, true
				}
			}
		}
		return "", false
	}
	for _, level := range top {
		for _, name := range level {
			addNode(name)
		}
	}
	for _, level := range bottom {
		for _, name := range level {
			addNode(name)
		}
	}

	groups := map[string]*focusEdgeGroup{}
	nodeRows := map[string][]string{}
	var relations []diagram.Relation
	addRelation := func(childTable string, foreignKey sharedsql.ForeignKeyInfo) {
		childKey, ok := lookup(childTable)
		if !ok {
			return
		}
		parentKey, ok := lookup(foreignKey.ReferenceTable)
		if !ok {
			return
		}
		unique, answerable := fkCardinality(snapshot.IndexesAll, childTable, foreignKey.Columns)
		relations = append(relations, diagram.Relation{
			Parent:        parentKey,
			Child:         childKey,
			Cardinality:   diagram.Cardinality(unique, answerable),
			ParentColumns: cloneDiagramColumns(foreignKey.ReferenceColumns),
			ChildColumns:  cloneDiagramColumns(foreignKey.Columns),
		})
		if childKey == parentKey {
			nodeRows[childKey] = appendUnique(nodeRows[childKey], selfMappingRows(foreignKey))
			return
		}
		nodeRows[childKey] = appendUnique(nodeRows[childKey], foreignKeyMappingRows(foreignKey, parentKey))
		key := parentKey + "\x00" + childKey
		group, exists := groups[key]
		if !exists {
			group = &focusEdgeGroup{from: parentKey, to: childKey, unique: true}
			groups[key] = group
		}
		group.known = group.known || answerable
		group.unique = group.unique && unique
	}

	for _, source := range sourceKeys {
		for _, foreignKey := range normalized[source] {
			addRelation(source, foreignKey)
		}
	}

	graph := m.finishFocusGraph(snapshot, order, hubNode, indexMode, nodeRows, groups)
	graph.Relations = relations
	return graph
}

func (m Model) uncachedFocusGraph(snapshot Snapshot, hub string, indexMode bool) diagram.Graph {
	order := []string{hub}
	byLower := map[string]string{strings.ToLower(hub): hub}
	ensure := func(name string) string {
		if name == "" {
			return ""
		}
		if key, ok := byLower[strings.ToLower(name)]; ok {
			return key
		}
		byLower[strings.ToLower(name)] = name
		order = append(order, name)
		return name
	}
	hubSchema := tableSchema(hub)
	groups := map[string]*focusEdgeGroup{}
	nodeRows := map[string][]string{}
	addGroup := func(parent, child string, unique, known bool) {
		key := parent + "\x00" + child
		group, exists := groups[key]
		if !exists {
			group = &focusEdgeGroup{from: parent, to: child, unique: true}
			groups[key] = group
		}
		group.known = group.known || known
		group.unique = group.unique && unique
	}
	var relations []diagram.Relation
	for _, foreignKey := range m.Structure.ForeignKeyInfo {
		parent := ensure(diagramQualifiedName(foreignKey.ReferenceTable, foreignKey.ReferenceSchema, hubSchema))
		unique, known := fkCardinality(snapshot.IndexesAll, hub, foreignKey.Columns)
		if parent == hub {
			nodeRows[hub] = appendUnique(nodeRows[hub], selfMappingRows(foreignKey))
		} else {
			nodeRows[hub] = appendUnique(nodeRows[hub], foreignKeyMappingRows(foreignKey, parent))
			addGroup(parent, hub, unique, known)
		}
		relations = append(relations, diagram.Relation{
			Parent:        parent,
			Child:         hub,
			Cardinality:   diagram.Cardinality(unique, known),
			ParentColumns: cloneDiagramColumns(foreignKey.ReferenceColumns),
			ChildColumns:  cloneDiagramColumns(foreignKey.Columns),
		})
	}
	for _, referencing := range m.Structure.ReferencingForeignKeyInfo {
		child := ensure(diagramQualifiedName(referencing.Table, "", hubSchema))
		if child == hub {
			continue
		}
		nodeRows[child] = appendUnique(nodeRows[child], foreignKeyMappingRows(referencing.ForeignKeyInfo, hub))
		unique, known := fkCardinality(snapshot.IndexesAll, child, referencing.ForeignKeyInfo.Columns)
		addGroup(hub, child, unique, known)
		relations = append(relations, diagram.Relation{
			Parent:        hub,
			Child:         child,
			Cardinality:   diagram.Cardinality(unique, known),
			ParentColumns: cloneDiagramColumns(referencing.ForeignKeyInfo.ReferenceColumns),
			ChildColumns:  cloneDiagramColumns(referencing.ForeignKeyInfo.Columns),
		})
	}
	graph := m.finishFocusGraph(snapshot, order, hub, indexMode, nodeRows, groups)
	graph.Relations = relations
	return graph
}

func (m Model) finishFocusGraph(snapshot Snapshot, order []string, hub string, indexMode bool, nodeRows map[string][]string, groups map[string]*focusEdgeGroup) diagram.Graph {
	graph := diagram.Graph{Direction: "LR"}
	hubRows := m.hubKeyRows(snapshot, hub)
	for _, name := range order {
		rows := make([]string, 0, 6)
		if indexMode {
			rows = append(rows, indexDiagramRows(m.indexesForKey(snapshot, name))...)
		} else if name == hub {
			rows = append(rows, hubRows...)
		}
		rows = append(rows, nodeRows[name]...)
		graph.Nodes = append(graph.Nodes, diagram.Node{
			Key:   name,
			Title: name,
			Rows:  rows,
			Hub:   name == hub,
		})
	}
	keys := make([]string, 0, len(groups))
	for key := range groups {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		group := groups[key]
		graph.Edges = append(graph.Edges, diagram.Edge{
			From:        group.from,
			To:          group.to,
			Cardinality: diagram.Cardinality(group.unique, group.known),
		})
	}
	return graph
}

// hubKeyRows lists the selected table's primary-key columns. Foreign-key
// mappings appear as explicit "column → table.reference" rows from the graph.
// When the table's own column listing is not loaded (the Tern viewer may be
// inspecting a table other than the TUI target), the cached primary-key index
// supplies the same concise summary.
func (m Model) hubKeyRows(snapshot Snapshot, table string) []string {
	rows := make([]string, 0, len(m.Structure.Columns))
	for _, column := range m.Structure.Columns {
		if column.PrimaryKey > 0 {
			rows = append(rows, "PK "+column.Name)
		}
	}
	if len(rows) == 0 {
		for _, index := range m.indexesForKey(snapshot, table) {
			if !index.PrimaryKey {
				continue
			}
			for _, column := range index.Columns {
				row := "PK " + column
				if !containsFold(rows, row) {
					rows = append(rows, row)
				}
			}
		}
	}
	return rows
}

func containsFold(values []string, want string) bool {
	for _, value := range values {
		if strings.EqualFold(value, want) {
			return true
		}
	}
	return false
}

func (m Model) indexesForKey(snapshot Snapshot, table string) []sharedsql.IndexInfo {
	if len(snapshot.IndexesAll) > 0 {
		if key := diagramIndexKey(snapshot.IndexesAll, table); key != "" {
			return snapshot.IndexesAll[key]
		}
		return nil
	}
	if strings.EqualFold(table, snapshot.SelectedTable) {
		return m.Structure.IndexInfo
	}
	return nil
}

// indexDiagramRows summarizes a table's indexes with short PK/UQ/IDX markers.
// Long index lists are capped; the complete table stays one keypress away.
func indexDiagramRows(indexes []sharedsql.IndexInfo) []string {
	const (
		maxIndexRows = 6
		maxRowWidth  = 28
	)
	rows := make([]string, 0, min(len(indexes), maxIndexRows)+1)
	for _, index := range indexes {
		columns := strings.Join(index.Columns, ", ")
		var row string
		switch {
		case index.PrimaryKey:
			if columns == "" {
				columns = index.Name
			}
			row = "PK " + columns
		case index.Unique:
			if columns == "" {
				columns = index.Name
			}
			row = "UQ " + columns
		default:
			row = "IDX " + index.Name
		}
		row = truncateRunes(row, maxRowWidth)
		if len(rows) < maxIndexRows {
			rows = append(rows, row)
		}
	}
	if len(indexes) > maxIndexRows {
		rows = append(rows, fmt.Sprintf("+%d more", len(indexes)-maxIndexRows))
	}
	return rows
}

func truncateRunes(value string, maxRunes int) string {
	runes := []rune(value)
	if len(runes) <= maxRunes {
		return value
	}
	if maxRunes <= 1 {
		return string(runes[:maxRunes])
	}
	return string(runes[:maxRunes-1]) + "…"
}

func (m Model) relationshipListView(layout uikit.Layout, snapshot Snapshot) string {
	lines := []string{uikit.HeaderStyle.Render(relationshipLine(snapshot.SelectedTable+" relationships", max(layout.ViewportWidth-2, 1)))}
	graph, _ := m.focusDiagramGraph(snapshot, false)
	for _, edge := range graph.Edges {
		lines = append(lines, relationshipLine(nodeTitle(graph, edge.To)+" → "+nodeTitle(graph, edge.From), layout.ViewportWidth))
	}
	for _, node := range graph.Nodes {
		for _, row := range node.Rows {
			if strings.HasPrefix(row, "↺ ") {
				lines = append(lines, relationshipLine(node.Title+": "+row, layout.ViewportWidth))
			}
		}
	}
	return strings.Join(lines[:min(len(lines), max(layout.Height-3, 0))], "\n")
}

func (m Model) indexDiagramList(layout uikit.Layout, snapshot Snapshot) string {
	title := snapshot.SelectedTable + " indexes"
	lines := []string{uikit.HeaderStyle.Render(relationshipLine(title, max(layout.ViewportWidth-2, 1)))}
	graph, _ := m.focusDiagramGraph(snapshot, true)
	for _, node := range graph.Nodes {
		line := node.Title
		if rows := nonSelfRows(node.Rows); len(rows) > 0 {
			line += ": " + strings.Join(rows, "; ")
		}
		lines = append(lines, relationshipLine(line, layout.ViewportWidth))
	}
	return strings.Join(lines[:min(len(lines), max(layout.Height-3, 0))], "\n")
}

func nonSelfRows(rows []string) []string {
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		if !strings.HasPrefix(row, "↺ ") {
			out = append(out, row)
		}
	}
	return out
}

func nodeTitle(graph diagram.Graph, key string) string {
	for _, node := range graph.Nodes {
		if node.Key == key {
			return node.Title
		}
	}
	return key
}

func relationshipLine(value string, width int) string {
	return ansi.Truncate(uikit.SafeText(value), max(width, 1), "…")
}

// foreignKeyMappingRows renders a foreign key as concise
// "column → table.reference" rows on the child node, keeping edge labels as
// short cardinalities so terminal layouts stay narrow and readable.
func foreignKeyMappingRows(foreignKey sharedsql.ForeignKeyInfo, parentTitle string) []string {
	parent := bareTableName(parentTitle)
	rows := make([]string, 0, len(foreignKey.Columns))
	for index, column := range foreignKey.Columns {
		reference := ""
		if index < len(foreignKey.ReferenceColumns) {
			reference = foreignKey.ReferenceColumns[index]
		}
		switch {
		case reference == "":
			rows = append(rows, column)
		case parent == "":
			rows = append(rows, column+" → "+reference)
		default:
			rows = append(rows, column+" → "+parent+"."+reference)
		}
	}
	return rows
}

func selfMappingRows(foreignKey sharedsql.ForeignKeyInfo) []string {
	rows := make([]string, 0, len(foreignKey.Columns))
	for index, column := range foreignKey.Columns {
		reference := ""
		if index < len(foreignKey.ReferenceColumns) {
			reference = foreignKey.ReferenceColumns[index]
		}
		if reference == "" {
			rows = append(rows, "↺ "+column)
		} else {
			rows = append(rows, "↺ "+column+" → "+reference)
		}
	}
	return rows
}

func bareTableName(name string) string {
	if dot := strings.LastIndex(name, "."); dot >= 0 {
		return name[dot+1:]
	}
	return name
}

func tableSchema(name string) string {
	if dot := strings.LastIndex(name, "."); dot >= 0 {
		return name[:dot]
	}
	return ""
}

// diagramQualifiedName adds the referenced schema or the declaring table's
// schema to an unqualified foreign-key target. Already-qualified names keep
// their explicit schema so duplicate bare table names across schemas stay
// distinct.
func diagramQualifiedName(name, referenceSchema, fallbackSchema string) string {
	if name == "" || strings.Contains(name, ".") {
		return name
	}
	schema := referenceSchema
	if schema == "" {
		schema = fallbackSchema
	}
	if schema == "" {
		return name
	}
	return schema + "." + name
}

func cloneDiagramColumns(values []string) []string {
	if values == nil {
		return nil
	}
	out := make([]string, len(values))
	copy(out, values)
	return out
}

func appendUnique(values []string, additions []string) []string {
	for _, addition := range additions {
		duplicate := false
		for _, existing := range values {
			if strings.EqualFold(existing, addition) {
				duplicate = true
				break
			}
		}
		if !duplicate {
			values = append(values, addition)
		}
	}
	return values
}

// fkCardinality reports whether the referencing table's foreign-key columns
// are unique — a unique or primary index over exactly those columns — which
// turns the N:1 edge into 1:1. ok is false when the index cache is not
// loaded or the table name cannot be resolved to one cache entry.
func fkCardinality(indexes map[string][]sharedsql.IndexInfo, table string, columns []string) (unique, ok bool) {
	if len(indexes) == 0 {
		return false, false
	}
	key, found, ambiguous := diagramIndexKeyResolved(indexes, table)
	if ambiguous {
		return false, false
	}
	if !found {
		return false, true
	}
	for _, index := range indexes[key] {
		if (index.Unique || index.PrimaryKey) && sameColumnSet(index.Columns, columns) {
			return true, true
		}
	}
	return false, true
}

// sameColumnSet reports whether two column lists cover the same set,
// case-insensitively and order-insensitively.
func sameColumnSet(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for _, column := range got {
		found := false
		for _, other := range want {
			if strings.EqualFold(column, other) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// ringsFromMap computes the focus rings around hub in the whole-schema
// foreign-key map: top levels hold tables that reference the level below
// them, bottom levels tables referenced by the level above.
func ringsFromMap(foreignKeys map[string][]sharedsql.ForeignKeyInfo, hub string, depth int) (top, bottom [][]string) {
	if depth < 1 {
		depth = 1
	}
	referencing := map[string][]string{}
	referenced := map[string][]string{}
	for table, keys := range foreignKeys {
		for _, key := range keys {
			if strings.EqualFold(table, key.ReferenceTable) {
				continue
			}
			referencing[strings.ToLower(key.ReferenceTable)] = append(referencing[strings.ToLower(key.ReferenceTable)], table)
			referenced[strings.ToLower(table)] = append(referenced[strings.ToLower(table)], key.ReferenceTable)
		}
	}
	seen := map[string]bool{strings.ToLower(hub): true}
	topSet := map[string]string{}
	for _, candidate := range referencing[strings.ToLower(hub)] {
		topSet[strings.ToLower(candidate)] = candidate
	}
	bottomSet := map[string]string{}
	for _, candidate := range referenced[strings.ToLower(hub)] {
		key := strings.ToLower(candidate)
		if _, taken := topSet[key]; !taken {
			bottomSet[key] = candidate
		}
	}
	topLevel := unseenSorted(mapValues(topSet), seen)
	bottomLevel := unseenSorted(mapValues(bottomSet), seen)
	if len(topLevel) > 0 {
		top = append(top, topLevel)
	}
	if len(bottomLevel) > 0 {
		bottom = append(bottom, bottomLevel)
	}
	for hop := 1; hop < depth; hop++ {
		next := []string{}
		for _, table := range topLevel {
			next = append(next, referencing[strings.ToLower(table)]...)
		}
		topLevel = unseenSorted(next, seen)
		if len(topLevel) == 0 {
			break
		}
		top = append(top, topLevel)
	}
	for hop := 1; hop < depth; hop++ {
		next := []string{}
		for _, table := range bottomLevel {
			next = append(next, referenced[strings.ToLower(table)]...)
		}
		bottomLevel = unseenSorted(next, seen)
		if len(bottomLevel) == 0 {
			break
		}
		bottom = append(bottom, bottomLevel)
	}
	return top, bottom
}

func unseenSorted(candidates []string, seen map[string]bool) []string {
	next := []string{}
	for _, candidate := range candidates {
		key := strings.ToLower(candidate)
		if !seen[key] {
			seen[key] = true
			next = append(next, candidate)
		}
	}
	sort.Strings(next)
	return next
}

func mapValues(set map[string]string) []string {
	values := make([]string, 0, len(set))
	for _, value := range set {
		values = append(values, value)
	}
	return values
}

func diagramHubKey(foreignKeys map[string][]sharedsql.ForeignKeyInfo, table string) string {
	if table == "" {
		return table
	}
	if _, ok := foreignKeys[table]; ok {
		return table
	}
	matchFold := make([]string, 0, 1)
	for key := range foreignKeys {
		if strings.EqualFold(key, table) {
			matchFold = append(matchFold, key)
		}
	}
	if len(matchFold) > 0 {
		sort.Strings(matchFold)
		return matchFold[0]
	}
	bare := table
	qualified := false
	if dot := strings.LastIndex(table, "."); dot >= 0 {
		bare = table[dot+1:]
		qualified = true
		if _, ok := foreignKeys[bare]; ok {
			return bare
		}
	}
	matchBare := make([]string, 0, 1)
	for key := range foreignKeys {
		if qualified {
			if strings.EqualFold(key, bare) {
				matchBare = append(matchBare, key)
			}
		} else if strings.EqualFold(bareTableName(key), table) {
			matchBare = append(matchBare, key)
		}
	}
	if len(matchBare) > 0 {
		if qualified || len(matchBare) == 1 {
			sort.Strings(matchBare)
			return matchBare[0]
		}
		// Several schemas hold this bare name; do not attach the hub to an
		// arbitrary one.
		return table
	}
	refFold := map[string]struct{}{}
	refBare := map[string]struct{}{}
	for _, keys := range foreignKeys {
		for _, key := range keys {
			switch {
			case strings.EqualFold(key.ReferenceTable, table):
				refFold[key.ReferenceTable] = struct{}{}
			case qualified && strings.EqualFold(key.ReferenceTable, bare):
				refBare[key.ReferenceTable] = struct{}{}
			case !qualified && strings.EqualFold(bareTableName(key.ReferenceTable), table):
				refBare[key.ReferenceTable] = struct{}{}
			}
		}
	}
	if len(refFold) > 0 {
		refs := make([]string, 0, len(refFold))
		for ref := range refFold {
			refs = append(refs, ref)
		}
		sort.Strings(refs)
		return refs[0]
	}
	if len(refBare) == 1 {
		for ref := range refBare {
			return ref
		}
	}
	return table
}

func diagramIndexKey(indexes map[string][]sharedsql.IndexInfo, table string) string {
	key, found, ambiguous := diagramIndexKeyResolved(indexes, table)
	if !found || ambiguous {
		return ""
	}
	return key
}

func diagramIndexKeyResolved(indexes map[string][]sharedsql.IndexInfo, table string) (key string, found, ambiguous bool) {
	if table == "" {
		return "", false, false
	}
	if _, ok := indexes[table]; ok {
		return table, true, false
	}
	matchFold := make([]string, 0, 1)
	for candidate := range indexes {
		if strings.EqualFold(candidate, table) {
			matchFold = append(matchFold, candidate)
		}
	}
	if len(matchFold) > 0 {
		sort.Strings(matchFold)
		return matchFold[0], true, false
	}
	bare := table
	qualified := false
	if dot := strings.LastIndex(table, "."); dot >= 0 {
		bare = table[dot+1:]
		qualified = true
		if _, ok := indexes[bare]; ok {
			return bare, true, false
		}
	}
	matchBare := make([]string, 0, 1)
	for candidate := range indexes {
		if qualified {
			if strings.EqualFold(candidate, bare) {
				matchBare = append(matchBare, candidate)
			}
		} else if strings.EqualFold(bareTableName(candidate), table) {
			matchBare = append(matchBare, candidate)
		}
	}
	if len(matchBare) > 0 {
		if qualified || len(matchBare) == 1 {
			sort.Strings(matchBare)
			return matchBare[0], true, false
		}
		return "", false, true
	}
	return "", false, false
}
