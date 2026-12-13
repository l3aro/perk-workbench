package ternview

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stencil-hq/tern-sdk/go/tern"
	"github.com/stencil-hq/tern-sdk/go/tern/el"
	"github.com/stencil-hq/tern-sdk/go/tern/ui"
)

func TestNativeStructurePrecedesSchemaAndKeepsNavigation(t *testing.T) {
	items := []SchemaItem{{Name: "albums", Kind: "table"}, {Name: "artists", Kind: "table"}}
	v := newViewer(Snapshot{Schema: items})
	v.focus, v.inspectOpen, v.inspectSection = 1, true, SchemaForeignKeys
	v.inspection.ForeignKeys = []SchemaForeignKey{{ReferenceTable: "artists", Columns: []string{"artist_id"}, ReferenceColumns: []string{"id"}}}
	view := v.view()
	main, ok := view.Main.(tern.Nodes)
	if !ok || len(main) < 2 {
		t.Fatal("main view does not contain the expected nodes")
	}
	if _, ok := main[1].(ui.Split); !ok {
		t.Fatal("workbench panes are not laid out as a split")
	}
	var structure el.Div
	workspace, ok := v.workspacePane(v.viewTabs()).(ui.Col)
	if !ok {
		t.Fatal("workspace pane is missing")
	}
	for _, child := range workspace.Children {
		if div, ok := child.(el.Div); ok && div.Key == "structure" {
			structure = div
		}
	}
	if structure.Key != "structure" {
		t.Fatal("structure is not rendered in the workspace")
	}
	diagram, ok := structure.Children[1].(el.Div)
	if !ok || diagram.Key != "relationship-diagram" {
		t.Fatal("diagram is not ahead of the foreign-key table")
	}
	if table, ok := structure.Children[2].(ui.Table); !ok || table.Key != "structure-foreign-keys" {
		t.Fatal("foreign keys are not rendered as a table")
	}
	foundList := false
	sidebar, ok := v.sidebarPane().(ui.Col)
	if !ok {
		t.Fatal("sidebar pane is missing")
	}
	for _, child := range sidebar.Children {
		if list, ok := child.(ui.List); ok && list.Key == "schema" {
			foundList = true
		}
	}
	if !foundList {
		t.Fatal("schema navigation disappeared while inspecting")
	}
	v.input(context.Background(), nil, tern.Key{Name: "down"})
	if v.schemaRow != 1 || v.inspectOpen {
		t.Fatal("schema navigation did not move and close the previous inspection")
	}
}

func TestNativeForeignKeyDetailsShowReferenceNamespace(t *testing.T) {
	v := newViewer(Snapshot{Schema: []SchemaItem{{Name: "orders", Kind: "table"}}})
	v.inspectOpen, v.inspectSection = true, SchemaForeignKeys
	v.inspection.ForeignKeys = []SchemaForeignKey{
		{ReferenceSchema: "archive", ReferenceTable: "customers"},
		{ReferenceTable: "public.users"},
	}
	content := v.structureView()
	table, ok := content.Children[2].(ui.Table)
	if !ok {
		t.Fatal("foreign keys are not rendered as a table")
	}
	encoded, err := json.Marshal(table)
	if err != nil {
		t.Fatalf("encode table: %v", err)
	}
	text := string(encoded)
	if !strings.Contains(text, "archive / customers") || !strings.Contains(text, "public.users") {
		t.Fatalf("reference details: %s", text)
	}
}

func TestNativeStructureInvalidatedOnlyBySchemaRefresh(t *testing.T) {
	item := SchemaItem{Name: "albums", Kind: "table"}
	v := newViewer(Snapshot{Revision: 1, Schema: []SchemaItem{item}, SchemaForeignKeysRevision: 3, SchemaIndexesRevision: 4})
	v.inspectOpen, v.inspectSection = true, SchemaForeignKeys
	v.inspection.ForeignKeys = []SchemaForeignKey{{ReferenceTable: "old"}}
	v.updateSnapshot(Snapshot{Revision: 2, Schema: []SchemaItem{item}, SchemaForeignKeysRevision: 3, SchemaIndexesRevision: 4})
	if v.inspectErr != nil || len(v.inspection.ForeignKeys) != 1 {
		t.Fatal("unrelated update invalidated inspection")
	}
	v.updateSnapshot(Snapshot{Revision: 3, Schema: []SchemaItem{item}, SchemaForeignKeysRevision: 4, SchemaIndexesRevision: 4})
	if !v.inspectOpen || v.inspectErr == nil || len(v.inspection.ForeignKeys) != 0 {
		t.Fatal("schema refresh left stale foreign keys visible")
	}
}
