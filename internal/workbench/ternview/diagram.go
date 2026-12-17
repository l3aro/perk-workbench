package ternview

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"

	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
	"github.com/l3aro/perk-workbench/internal/workbench/diagram"
	"github.com/stencil-hq/tern-sdk/go/tern"
	"github.com/stencil-hq/tern-sdk/go/tern/el"
	"github.com/stencil-hq/tern-sdk/go/tern/ui"
)

func (v *viewer) closeScopeDiagram() {
	if v.scopeCancel != nil {
		v.scopeCancel()
	}
	v.scopeCancel, v.scopeDone = nil, nil
	v.scopeOpen = false
	v.scopeData, v.scopeErr = ScopeDiagramData{}, nil
}

func (v *viewer) startScopeDiagram(ctx context.Context) bool {
	i := v.selectedSchema()
	if i < 0 {
		return false
	}
	return v.startScopeDiagramItem(ctx, v.snapshot.Schema[i])
}

// startScopeDiagramItem opens the scope diagram for an explicit object, so
// the Diagram tab keeps its target after the sidebar cursor moves.
func (v *viewer) startScopeDiagramItem(ctx context.Context, item SchemaItem) bool {
	if v.snapshot.ScopeDiagram == nil || (!strings.EqualFold(item.Kind, "database") && !strings.EqualFold(item.Kind, "schema")) {
		return false
	}
	v.closeScopeDiagram()
	v.closeInspect()
	v.closeBrowse()
	v.scopeOpen, v.scopeItem, v.scopeRow, v.focus = true, item, 0, 9
	v.targetItem, v.targetOpen = item, true
	v.loadScopeDiagram(ctx)
	return true
}

func (v *viewer) loadScopeDiagram(ctx context.Context) {
	if v.scopeCancel != nil {
		v.scopeCancel()
	}
	v.scopeData, v.scopeErr = ScopeDiagramData{}, nil
	v.scopeGeneration++
	requestCtx, cancel := context.WithCancel(ctx)
	v.scopeCancel = cancel
	v.scopeDone = make(chan scopeDiagramResult, 1)
	done, load, item := v.scopeDone, v.snapshot.ScopeDiagram, v.scopeItem
	v.scopeWorkers.Add(1)
	go func() {
		defer v.scopeWorkers.Done()
		data, err := load(requestCtx, item)
		done <- scopeDiagramResult{data, err}
	}()
}

func (v *viewer) finishScopeDiagram(result scopeDiagramResult) {
	v.scopeCancel()
	v.scopeCancel, v.scopeDone = nil, nil
	v.scopeData, v.scopeErr = result.data, result.err
	v.scopeRow = min(v.scopeRow, max(0, len(result.data.Items)-1))
}

func (v *viewer) selectScopeObject(row int) bool {
	if row < 0 || row >= len(v.scopeData.Items) {
		return false
	}
	item := v.scopeData.Items[row]
	i := slices.Index(v.snapshot.Schema, item)
	if i < 0 {
		return false
	}
	delete(v.collapsedDatabases, item.Database)
	if namespace, _, ok := strings.Cut(item.Name, "."); ok {
		delete(v.collapsedSchemas, item.Database+"\x00"+namespace)
	}
	v.filter, v.filterCursor = nil, 0
	v.closeScopeDiagram()
	v.schemaRow, v.focus = i, 1
	return true
}

func (v *viewer) scopeDiagramView() el.Div {
	content := el.Div{Common: ui.Common{Key: "scope-diagram"}}
	name := diagramName(v.scopeItem.Name)
	if v.scopeItem.Database != "" && v.scopeItem.Database != v.scopeItem.Name {
		name = diagramName(v.scopeItem.Database) + " / " + name
	}
	content.Children = append(content.Children, ui.Text{Text: "Relationship diagram: " + name + " · read-only"})
	switch {
	case v.scopeDone != nil:
		content.Children = append(content.Children, ui.Text{Text: "Loading relationship diagram…"})
	case v.scopeErr != nil:
		content.Children = append(content.Children, ui.Text{Text: "Relationship diagram error: " + diagramName(v.scopeErr.Error())},
			ui.Button{Common: ui.Common{Key: "retry"}, Text: "Retry (R)"})
	case len(v.scopeData.Items) == 0:
		content.Children = append(content.Children, ui.Text{Text: "No objects in this scope"})
	default:
		source := scopeDiagramGraph(v.scopeData).Mermaid()
		content.Children = append(content.Children,
			ui.Scroll{
				Common: ui.Common{Key: "mermaid", Max: &ui.Bounds{H: ui.Lines(20)}},
				Children: tern.Nodes{ui.Md{
					Common: ui.Common{Key: "diagram"},
					Text:   "```mermaid\n" + source + "\n```",
				}},
			})
		list := ui.List{CommonWithoutMax: ui.CommonWithoutMax{Key: "objects"}, Empty: ui.T("No objects"), Max: ui.MaxFrac(0.8)}
		for i, item := range v.scopeData.Items {
			entry := schemaObjectItem(i, item)
			entry.Key = fmt.Sprintf("item-%d-%d", v.scopeGeneration, i)
			list.Children = append(list.Children, entry)
		}
		list.Selected = fmt.Sprintf("main.scope-diagram.objects.item-%d-%d", v.scopeGeneration, v.scopeRow)
		content.Children = append(content.Children,
			ui.Text{Text: "Objects · Up/Down: select · Enter: show in schema · Tab/Shift+Tab: cycle focus"}, list,
			ui.Button{Common: ui.Common{Key: "open"}, Text: "Show selected object"},
			ui.Text{Text: "Diagram is Mermaid source rendered by Tern: use Source for syntax, Copy, or Open for a larger view."})
	}
	content.Children = append(content.Children, ui.Button{Common: ui.Common{Key: "close"}, Text: "Close diagram (Esc)"})
	return content
}

// scopeDiagramGraph converts the loaded scope data into the shared flowchart
// model. The same graph source is drawn by Tern's Mermaid renderer, so the
// raw source toggle matches the diagram exactly.
func scopeDiagramGraph(data ScopeDiagramData) diagram.Graph {
	graph := diagram.Graph{Direction: "TD"}
	indexByKey := map[string]int{}
	nameToKey := map[string]string{}
	addNode := func(item SchemaItem) (string, int) {
		key := scopeItemKey(item)
		if index, ok := indexByKey[key]; ok {
			return key, index
		}
		title := scopeItemTitle(item)
		graph.Nodes = append(graph.Nodes, diagram.Node{Key: key, Title: title})
		index := len(graph.Nodes) - 1
		indexByKey[key] = index
		for _, name := range []string{title, item.Name, item.Database + "." + item.Name} {
			if name != "" {
				if _, exists := nameToKey[strings.ToLower(name)]; !exists {
					nameToKey[strings.ToLower(name)] = key
				}
			}
		}
		return key, index
	}
	for _, item := range data.Items {
		addNode(item)
	}
	type relationGroup struct {
		from, to      string
		unique, known bool
	}
	groups := map[string]*relationGroup{}
	addRelation := func(parentKey, childKey string, key SchemaForeignKey, cardinality string) {
		if parentKey == childKey {
			index := indexByKey[childKey]
			graph.Nodes[index].Rows = appendUniqueRows(graph.Nodes[index].Rows, selfRows(key))
			return
		}
		parentIndex := indexByKey[parentKey]
		graph.Nodes[indexByKey[childKey]].Rows = appendUniqueRows(
			graph.Nodes[indexByKey[childKey]].Rows,
			scopeMappingRows(key, graph.Nodes[parentIndex].Title),
		)
		groupKey := parentKey + "\x00" + childKey
		group, exists := groups[groupKey]
		if !exists {
			group = &relationGroup{from: parentKey, to: childKey, unique: true}
			groups[groupKey] = group
		}
		if cardinality != "" {
			group.known = true
			if cardinality != "1 : 1" {
				group.unique = false
			}
		}
	}
	for _, relationship := range data.Relationships {
		childKey, _ := addNode(relationship.Child)
		parentItem := SchemaItem{Name: relationship.Key.ReferenceTable, Kind: "table"}
		parentName := relationship.Key.ReferenceTable
		if parentName == "" {
			parentName = "(unknown referenced table)"
			parentItem.Name = parentName
		}
		if schema := relationship.Key.ReferenceSchema; schema != "" && !strings.HasPrefix(parentName, schema+".") {
			parentName = schema + "." + parentName
			parentItem.Name = parentName
		}
		parentKey, found := nameToKey[strings.ToLower(parentName)]
		if !found {
			parentKey, found = nameToKey[strings.ToLower(relationship.Key.ReferenceTable)]
		}
		if !found {
			parentItem.Database = relationship.Child.Database
			parentItem.Name = parentName
			parentItem.Kind = "table"
			parentKey, _ = addNode(parentItem)
		}
		addRelation(parentKey, childKey, relationship.Key, relationship.Cardinality)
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

func scopeItemKey(item SchemaItem) string {
	return item.Database + "\x00" + item.Name + "\x00" + item.Kind
}

func scopeItemTitle(item SchemaItem) string {
	name := item.Name
	if name == "" {
		name = item.Kind
	}
	if item.Database != "" && item.Database != name && !strings.Contains(name, ".") {
		return item.Database + "." + name
	}
	return name
}

func scopeMappingRows(key SchemaForeignKey, parentTitle string) []string {
	parent := parentTitle
	if dot := strings.LastIndex(parent, "."); dot >= 0 {
		parent = parent[dot+1:]
	}
	rows := make([]string, 0, len(key.Columns))
	for index, column := range key.Columns {
		reference := ""
		if index < len(key.ReferenceColumns) {
			reference = key.ReferenceColumns[index]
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

func selfRows(key SchemaForeignKey) []string {
	rows := make([]string, 0, len(key.Columns))
	for index, column := range key.Columns {
		reference := ""
		if index < len(key.ReferenceColumns) {
			reference = key.ReferenceColumns[index]
		}
		if reference == "" {
			rows = append(rows, "↺ "+column)
		} else {
			rows = append(rows, "↺ "+column+" → "+reference)
		}
	}
	return rows
}

func appendUniqueRows(values, additions []string) []string {
	for _, addition := range additions {
		if !slices.Contains(values, addition) {
			values = append(values, addition)
		}
	}
	return values
}

// activeTableDiagram reports whether the current structure tab is showing a
// focus diagram, and whether it is the index diagram.
func (v *viewer) activeTableDiagram() (active, indexMode bool) {
	if !v.inspectOpen || v.snapshot.TableDiagram == nil {
		return false, false
	}
	switch v.inspectSection {
	case SchemaIndexes:
		return v.indexDiagram, true
	case SchemaForeignKeys:
		return v.relationshipDiagram, false
	}
	return false, false
}

func (v *viewer) tableDiagramActive() bool {
	active, _ := v.activeTableDiagram()
	return active
}

// tableDiagramContent renders the selected table's focus diagram through
// Tern's Mermaid Markdown node, sharing the canonical flowchart source with
// the terminal surface. Source/Copy/Open come from Tern's figure head.
func (v *viewer) tableDiagramContent(indexMode bool) []tern.Element {
	title := "Relationship diagram"
	if indexMode {
		title = "Indexes diagram"
	}
	depth := max(v.diagramDepth, 1)
	header := fmt.Sprintf("%s · depth %d · g table view · { } depth", title, depth)
	item := v.targetItem
	if v.inspectOpen && v.inspectItem >= 0 && v.inspectItem < len(v.snapshot.Schema) {
		item = v.snapshot.Schema[v.inspectItem]
	}
	graph, ok := v.snapshot.TableDiagram(item, depth, indexMode)
	if !ok || len(graph.Nodes) == 0 {
		empty := "No relationships"
		if indexMode {
			empty = "No indexes"
		}
		return []tern.Element{ui.Text{Text: header}, ui.Text{Text: empty}}
	}
	return []tern.Element{
		ui.Text{Text: header},
		ui.Scroll{
			Common: ui.Common{Key: "mermaid", Max: &ui.Bounds{H: ui.Lines(20)}},
			Children: tern.Nodes{ui.Md{
				Common: ui.Common{Key: "diagram"},
				Text:   "```mermaid\n" + graph.Mermaid() + "\n```",
			}},
		},
		ui.Text{Text: "Legend: 1 : N parent → child · PK primary key · FK foreign key · UQ unique index · IDX index"},
	}
}

func diagramName(name string) string {
	return sharedsql.SanitizeDisplay(name)
}
