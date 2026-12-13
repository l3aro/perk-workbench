package ternview

import (
	"context"
	"fmt"
	"slices"
	"strings"

	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
	"github.com/stencil-hq/tern-sdk/go/tern/el"
	"github.com/stencil-hq/tern-sdk/go/tern/ui"
)

// schemaRelationshipDiagram shows each known outgoing foreign key separately.
// Inspection only supplies the selected object's keys, so neither incoming
// relationships nor cardinalities can be inferred from this data.
func schemaRelationshipDiagram(item SchemaItem, keys []SchemaForeignKey) el.Div {
	view := el.Div{Common: ui.Common{Key: "relationship-diagram"}}
	view.Children = append(view.Children,
		ui.Text{Text: "Relationship diagram · read-only"},
		ui.Text{Text: "Outgoing foreign keys only; incoming relationships and cardinality are not shown."})
	if len(keys) == 0 {
		view.Children = append(view.Children, ui.Text{Text: "No outgoing foreign keys"})
		return view
	}
	child := diagramName(item.Name)
	if item.Database != "" {
		child = diagramName(item.Database) + " / " + child
	}
	for _, key := range keys {
		parent := diagramName(key.ReferenceTable)
		if parent == "" {
			parent = "(unknown referenced table)"
		}
		if key.ReferenceSchema != "" {
			parent = diagramName(key.ReferenceSchema) + " / " + parent
		}
		namespace := ""
		if key.ReferenceSchema == "" {
			namespace = "\n  Reference namespace not supplied separately"
		}
		label := "Foreign key"
		if key.ID != "" {
			label += ": " + diagramName(key.ID)
		}
		// Parent above child matches the scope diagram's direction. Separate
		// connectors preserve multiple and self-referencing foreign keys.
		view.Children = append(view.Children, ui.Text{Text: fmt.Sprintf("%s\n[%s]%s\n  %s\n  │\n  ▼\n[%s]\n  %s",
			label, parent, namespace, diagramColumns(key.ReferenceColumns), child, diagramColumns(key.Columns))})
	}
	return view
}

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
	if i < 0 || v.snapshot.ScopeDiagram == nil {
		return false
	}
	item := v.snapshot.Schema[i]
	if !strings.EqualFold(item.Kind, "database") && !strings.EqualFold(item.Kind, "schema") {
		return false
	}
	v.closeScopeDiagram()
	v.closeInspect()
	v.scopeOpen, v.scopeItem, v.scopeRow, v.focus = true, item, 0, 9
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
		list := ui.List{CommonWithoutMax: ui.CommonWithoutMax{Key: "objects"}, Empty: ui.T("No objects"), Max: ui.MaxFrac(0.8)}
		for i, item := range v.scopeData.Items {
			entry := schemaObjectItem(i, item)
			entry.Key = fmt.Sprintf("item-%d-%d", v.scopeGeneration, i)
			list.Children = append(list.Children, entry)
		}
		list.Selected = fmt.Sprintf("main.scope-diagram.objects.item-%d-%d", v.scopeGeneration, v.scopeRow)
		content.Children = append(content.Children, ui.Text{Text: "Objects · Up/Down: select · Enter: show in schema · Tab/Shift+Tab: cycle focus"}, list,
			ui.Button{Common: ui.Common{Key: "open"}, Text: "Show selected object"})
		if len(v.scopeData.Relationships) == 0 {
			content.Children = append(content.Children, ui.Text{Text: "No foreign key relationships"})
		}
		for _, relationship := range v.scopeData.Relationships {
			child, key := relationship.Child, relationship.Key
			parent := diagramName(key.ReferenceTable)
			if parent == "" {
				parent = "(unknown referenced table)"
			}
			if key.ReferenceSchema != "" {
				parent = diagramName(key.ReferenceSchema) + " / " + parent
			}
			childName := diagramName(child.Name)
			if child.Database != "" {
				childName = diagramName(child.Database) + " / " + childName
			}
			label := "Foreign key"
			if key.ID != "" {
				label += ": " + diagramName(key.ID)
			}
			content.Children = append(content.Children, ui.Text{Text: fmt.Sprintf("%s\n[%s]\n  %s\n  │\n  ▼\n[%s]\n  %s", label, parent, diagramColumns(key.ReferenceColumns), childName, diagramColumns(key.Columns))})
		}
	}
	content.Children = append(content.Children, ui.Button{Common: ui.Common{Key: "close"}, Text: "Close diagram (Esc)"})
	return content
}

func diagramName(name string) string {
	return sharedsql.SanitizeDisplay(name)
}

func diagramColumns(columns []string) string {
	if len(columns) == 0 {
		return "Columns: unspecified"
	}
	names := make([]string, len(columns))
	for i, column := range columns {
		names[i] = diagramName(column)
	}
	return "Columns: " + strings.Join(names, ", ")
}
