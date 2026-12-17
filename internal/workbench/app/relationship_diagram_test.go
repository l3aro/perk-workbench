package app

import (
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
	tea "github.com/l3aro/perk-workbench/third_party/bubbletea"
)

func TestForeignKeysTab_togglesRelationshipDiagram_withIncomingAndOutgoingKeys(t *testing.T) {
	model := readyModel(t)
	model.SelectedTable, model.Tab, model.Focus = "orders", tabForeignKeys, focusWorkspace
	model.schema.component.Structure.Columns = []sharedsql.ColumnInfo{{Name: "id", PrimaryKey: 1}, {Name: "customer_id"}}
	model.schema.component.Structure.ForeignKeyInfo = []sharedsql.ForeignKeyInfo{{Columns: []string{"customer_id"}, ReferenceTable: "customers", ReferenceColumns: []string{"id"}}}
	model.schema.component.Structure.ReferencingForeignKeyInfo = []sharedsql.ReferencingForeignKeyInfo{{Table: "items", ForeignKeyInfo: sharedsql.ForeignKeyInfo{Columns: []string{"order_id"}, ReferenceTable: "orders", ReferenceColumns: []string{"id"}}}}
	model = resizeModel(model, 100, 36)

	updated, _ := model.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
	model = updated.(Model)
	view := ansi.Strip(model.foreignKeysView())

	for _, text := range []string{
		"orders", "customers", "items",
		"PK id",
		"customer_id",
		"order_id",
	} {
		if !strings.Contains(view, text) {
			t.Fatalf("diagram view = %q, want %q", view, text)
		}
	}
}

func TestForeignKeysTab_rendersSelfReferenceOnce(t *testing.T) {
	model := readyModel(t)
	model.SelectedTable, model.Tab, model.Focus = "tree", tabForeignKeys, focusWorkspace
	model.schema.component.Structure.ForeignKeyInfo = []sharedsql.ForeignKeyInfo{{Columns: []string{"parent_id"}, ReferenceTable: "tree", ReferenceColumns: []string{"id"}}}
	model.schema.component.Structure.ReferencingForeignKeyInfo = []sharedsql.ReferencingForeignKeyInfo{{Table: "tree", ForeignKeyInfo: model.schema.component.Structure.ForeignKeyInfo[0]}}
	model = resizeModel(model, 100, 36)

	updated, _ := model.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
	model = updated.(Model)
	view := ansi.Strip(model.foreignKeysView())

	if got := strings.Count(view, "↺"); got != 1 {
		t.Fatalf("self relationship count = %d, want 1 in %q", got, view)
	}
	if !strings.Contains(view, "↺ parent_id → id") {
		t.Fatalf("self relationship = %q, want column mapping", view)
	}
}

func TestForeignKeysTab_mergesMultipleForeignKeysToTheSameTable(t *testing.T) {
	model := readyModel(t)
	model.SelectedTable, model.Tab, model.Focus = "orders", tabForeignKeys, focusWorkspace
	model.schema.component.Structure.ForeignKeyInfo = []sharedsql.ForeignKeyInfo{
		{Columns: []string{"customer_id"}, ReferenceTable: "customers", ReferenceColumns: []string{"id"}},
		{Columns: []string{"billing_id"}, ReferenceTable: "customers", ReferenceColumns: []string{"id"}},
	}
	model = resizeModel(model, 100, 36)

	updated, _ := model.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
	model = updated.(Model)
	view := ansi.Strip(model.foreignKeysView())

	for _, text := range []string{"customer_id", "billing_id"} {
		if !strings.Contains(view, text) {
			t.Fatalf("diagram view = %q, want %q", view, text)
		}
	}
}

func TestForeignKeysTab_boundsFallbackRowsToTheWorkspace(t *testing.T) {
	model := readyModel(t)
	model.SelectedTable, model.Tab, model.Focus = "orders", tabForeignKeys, focusWorkspace
	model.schema.component.Structure.ForeignKeyInfo = []sharedsql.ForeignKeyInfo{
		{Columns: []string{"a_very_long_foreign_key_column_name"}, ReferenceTable: "a_very_long_reference_table_name", ReferenceColumns: []string{"a_very_long_primary_key_column_name"}},
		{Columns: []string{"another_very_long_foreign_key_column_name"}, ReferenceTable: "another_very_long_reference_table_name", ReferenceColumns: []string{"another_very_long_primary_key_column_name"}},
	}
	model = resizeModel(model, 100, 24)

	updated, _ := model.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
	model = updated.(Model)
	view := ansi.Strip(model.foreignKeysView())

	if !strings.Contains(view, "relationships") {
		t.Fatalf("fallback view = %q, want relationship list", view)
	}
	for _, line := range strings.Split(view, "\n") {
		if ansi.StringWidth(line) > model.layout.tableViewportWidth {
			t.Fatalf("fallback line width = %d, want <= %d: %q", ansi.StringWidth(line), model.layout.tableViewportWidth, line)
		}
	}
	if got := len(strings.Split(view, "\n")); got > max(model.layout.workspaceHeight-2, 1) {
		t.Fatalf("fallback line count = %d, want <= %d", got, max(model.layout.workspaceHeight-2, 1))
	}
}

func TestForeignKeysTab_usesRelationshipList_whenDiagramExceedsWideHeight(t *testing.T) {
	model := readyModel(t)
	model.SelectedTable, model.Tab, model.Focus = "orders", tabForeignKeys, focusWorkspace
	columns := make([]sharedsql.ColumnInfo, 0, 24)
	for index := range 24 {
		columns = append(columns, sharedsql.ColumnInfo{Name: fmt.Sprintf("column_number_%02d", index), PrimaryKey: index + 1})
	}
	model.schema.component.Structure.Columns = columns
	model = resizeModel(model, 100, 24)

	updated, _ := model.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
	model = updated.(Model)
	view := model.foreignKeysView()

	if !strings.Contains(view, "Press f for full-screen diagram") {
		t.Fatalf("tall relationship view = %q, want full-screen affordance", view)
	}
}
