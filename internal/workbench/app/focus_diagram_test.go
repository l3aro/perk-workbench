package app

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
	tea "github.com/l3aro/perk-workbench/third_party/bubbletea"
)

// diagramFixture builds a ready model on the indexes tab with a
// three-table schema graph: orders -> users (outgoing), invoices -> orders
// (incoming), and indexes on every table.
func diagramFixture(t *testing.T) Model {
	t.Helper()
	model := readyModel(t)
	model.SelectedTable, model.Tab, model.Focus = "orders", tabIndexes, focusWorkspace
	model.schema.foreignKeysAll = map[string][]sharedsql.ForeignKeyInfo{
		"orders":   {{ID: "orders_user_id_fkey", Columns: []string{"user_id"}, ReferenceTable: "users", ReferenceColumns: []string{"id"}}},
		"invoices": {{ID: "invoices_order_id_fkey", Columns: []string{"order_id"}, ReferenceTable: "orders", ReferenceColumns: []string{"id"}}},
	}
	model.schema.indexesAll = map[string][]sharedsql.IndexInfo{
		"orders": {
			{Name: "PRIMARY", PrimaryKey: true, Columns: []string{"id"}},
			{Name: "orders_user_id_idx", Unique: true, Columns: []string{"user_id"}},
		},
		"users": {
			{Name: "PRIMARY", PrimaryKey: true, Columns: []string{"id"}},
		},
		"invoices": {
			{Name: "PRIMARY", PrimaryKey: true, Columns: []string{"id"}},
			{Name: "invoices_order_id_idx", Columns: []string{"order_id"}},
		},
	}
	return resizeModel(model, 160, 40)
}

func TestIndexesTab_togglesDiagram_withIndexAnnotations(t *testing.T) {
	model := diagramFixture(t)
	updated, _ := model.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
	model = updated.(Model)
	view := ansi.Strip(model.indexesView())

	if !model.schema.component.Structure.IndexDiagram {
		t.Fatal("g did not enable the indexes diagram")
	}
	if model.schema.component.Structure.RelationshipDiagram {
		t.Fatal("indexes diagram leaked into the foreign-key diagram flag")
	}
	for _, text := range []string{"orders", "users", "invoices", "PK id", "UQ user_id", "IDX invoices_order_id_idx"} {
		if !strings.Contains(view, text) {
			t.Fatalf("indexes diagram view = %q, want %q", view, text)
		}
	}
	updated, _ = model.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
	model = updated.(Model)
	if model.schema.component.Structure.IndexDiagram {
		t.Fatal("g did not disable the indexes diagram")
	}
	view = ansi.Strip(model.indexesView())
	if strings.Contains(view, "PK id") || strings.Contains(view, "UQ user_id") {
		t.Fatalf("table view = %q, want the indexes table", view)
	}
}

func TestIndexesTab_diagramFallsBackToListWhenTooWide(t *testing.T) {
	model := readyModel(t)
	model.SelectedTable, model.Tab, model.Focus = "orders", tabIndexes, focusWorkspace
	model.schema.foreignKeysAll = map[string][]sharedsql.ForeignKeyInfo{
		"orders": {{Columns: []string{"user_id"}, ReferenceTable: "a_table_with_a_really_really_really_very_long_name_that_cannot_fit", ReferenceColumns: []string{"id"}}},
	}
	model.schema.indexesAll = map[string][]sharedsql.IndexInfo{
		"orders": {{Name: "PRIMARY", PrimaryKey: true, Columns: []string{"id"}}},
		"a_table_with_a_really_really_really_very_long_name_that_cannot_fit": {{Name: "PRIMARY", PrimaryKey: true, Columns: []string{"id"}}},
	}
	model = resizeModel(model, 60, 24)
	updated, _ := model.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
	model = updated.(Model)
	view := ansi.Strip(model.indexesView())

	if !strings.Contains(view, "indexes") {
		t.Fatalf("fallback view = %q, want index list", view)
	}
	if !strings.Contains(view, "Press f for full-screen diagram") {
		t.Fatalf("fallback view = %q, want full-screen hint", view)
	}
	for _, line := range strings.Split(view, "\n") {
		if ansi.StringWidth(line) > model.layout.tableViewportWidth {
			t.Fatalf("fallback line width = %d > %d: %q", ansi.StringWidth(line), model.layout.tableViewportWidth, line)
		}
	}
}

func TestDiagramDepth_keysWidenTheFocusRing(t *testing.T) {
	model := diagramFixture(t)
	model.schema.foreignKeysAll["users"] = []sharedsql.ForeignKeyInfo{{Columns: []string{"team_id"}, ReferenceTable: "teams", ReferenceColumns: []string{"id"}}}
	model.schema.foreignKeysAll["payments"] = []sharedsql.ForeignKeyInfo{{Columns: []string{"invoice_id"}, ReferenceTable: "invoices", ReferenceColumns: []string{"id"}}}
	model = resizeModel(model, 120, 40)
	model.Tab, model.Focus = tabForeignKeys, focusWorkspace
	updated, _ := model.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
	model = updated.(Model)

	view := ansi.Strip(model.foreignKeysView())
	for _, text := range []string{"users", "invoices"} {
		if !strings.Contains(view, text) {
			t.Fatalf("depth-1 diagram = %q, want %q", view, text)
		}
	}
	for _, text := range []string{"teams", "payments"} {
		if strings.Contains(view, text) {
			t.Fatalf("depth-1 diagram = %q, must not contain %q", view, text)
		}
	}

	updated, _ = model.Update(tea.KeyPressMsg{Code: '}', Text: "}"})
	model = updated.(Model)
	if model.schema.component.Structure.DiagramDepth != 2 {
		t.Fatalf("depth = %d, want 2", model.schema.component.Structure.DiagramDepth)
	}
	view = ansi.Strip(model.foreignKeysView())
	for _, text := range []string{"teams", "payments"} {
		if !strings.Contains(view, text) {
			t.Fatalf("depth-2 diagram = %q, want %q", view, text)
		}
	}

	updated, _ = model.Update(tea.KeyPressMsg{Code: '{', Text: "{"})
	model = updated.(Model)
	if model.schema.component.Structure.DiagramDepth != 1 {
		t.Fatalf("depth = %d, want 1", model.schema.component.Structure.DiagramDepth)
	}
	if view = ansi.Strip(model.foreignKeysView()); strings.Contains(view, "teams") {
		t.Fatalf("depth-1 diagram = %q, must not contain teams", view)
	}
}

func TestDiagramToggles_areMutuallyExclusive(t *testing.T) {
	model := diagramFixture(t)
	model.Tab, model.Focus = tabForeignKeys, focusWorkspace
	updated, _ := model.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
	model = updated.(Model)
	if !model.schema.component.Structure.RelationshipDiagram {
		t.Fatal("FK diagram did not enable")
	}
	model.Tab = tabIndexes
	updated, _ = model.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
	model = updated.(Model)
	if !model.schema.component.Structure.IndexDiagram {
		t.Fatal("indexes diagram did not enable")
	}
	if model.schema.component.Structure.RelationshipDiagram {
		t.Fatal("FK diagram stayed on with the indexes diagram")
	}
}

func TestForeignKeysDiagram_showsCardinalityAndMappings(t *testing.T) {
	model := readyModel(t)
	model.SelectedTable, model.Tab, model.Focus = "orders", tabForeignKeys, focusWorkspace
	model.schema.foreignKeysAll = map[string][]sharedsql.ForeignKeyInfo{
		"orders": {
			{Columns: []string{"customer_id"}, ReferenceTable: "customers", ReferenceColumns: []string{"id"}},
			{Columns: []string{"billing_id"}, ReferenceTable: "customers", ReferenceColumns: []string{"id"}},
		},
		"invoices": {{Columns: []string{"order_id"}, ReferenceTable: "orders", ReferenceColumns: []string{"id"}}},
	}
	model.schema.indexesAll = map[string][]sharedsql.IndexInfo{
		"orders": {
			{Name: "PRIMARY", PrimaryKey: true, Columns: []string{"id"}},
			{Name: "orders_billing_key", Unique: true, Columns: []string{"billing_id"}},
		},
		"customers": {{Name: "PRIMARY", PrimaryKey: true, Columns: []string{"id"}}},
		"invoices":  {{Name: "PRIMARY", PrimaryKey: true, Columns: []string{"id"}}},
	}
	model = resizeModel(model, 160, 40)
	updated, _ := model.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
	model = updated.(Model)
	view := ansi.Strip(model.foreignKeysView())

	for _, text := range []string{
		"1 : N",
		"►",
		"customer_id",
		"billing_id",
		"order_id",
	} {
		if !strings.Contains(view, text) {
			t.Fatalf("diagram view = %q, want %q", view, text)
		}
	}
}

func TestForeignKeysDiagram_marksUniqueRelationOneToOne(t *testing.T) {
	model := readyModel(t)
	model.SelectedTable, model.Tab, model.Focus = "users", tabForeignKeys, focusWorkspace
	model.schema.foreignKeysAll = map[string][]sharedsql.ForeignKeyInfo{
		"passports": {{Columns: []string{"user_id"}, ReferenceTable: "users", ReferenceColumns: []string{"id"}}},
	}
	model.schema.indexesAll = map[string][]sharedsql.IndexInfo{
		"passports": {
			{Name: "PRIMARY", PrimaryKey: true, Columns: []string{"id"}},
			{Name: "passports_user_key", Unique: true, Columns: []string{"user_id"}},
		},
		"users": {{Name: "PRIMARY", PrimaryKey: true, Columns: []string{"id"}}},
	}
	model = resizeModel(model, 100, 36)
	updated, _ := model.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
	model = updated.(Model)
	view := ansi.Strip(model.foreignKeysView())

	if !strings.Contains(view, "1 : 1") {
		t.Fatalf("diagram view = %q, want 1:1 label", view)
	}
	if strings.Contains(view, "1 : N") {
		t.Fatalf("diagram view = %q, must not claim an N relation", view)
	}
	if !strings.Contains(view, "user_id") {
		t.Fatalf("diagram view = %q, want mapping", view)
	}
}

func TestForeignKeysDiagram_mixedOutgoingCardinality(t *testing.T) {
	model := readyModel(t)
	model.SelectedTable, model.Tab, model.Focus = "orders", tabForeignKeys, focusWorkspace
	model.schema.foreignKeysAll = map[string][]sharedsql.ForeignKeyInfo{
		"orders": {
			{Columns: []string{"customer_id"}, ReferenceTable: "customers", ReferenceColumns: []string{"id"}},
			{Columns: []string{"passport_id"}, ReferenceTable: "passports", ReferenceColumns: []string{"id"}},
		},
	}
	model.schema.indexesAll = map[string][]sharedsql.IndexInfo{
		"orders": {
			{Name: "PRIMARY", PrimaryKey: true, Columns: []string{"id"}},
			{Name: "orders_passport_key", Unique: true, Columns: []string{"passport_id"}},
		},
		"customers": {{Name: "PRIMARY", PrimaryKey: true, Columns: []string{"id"}}},
		"passports": {{Name: "PRIMARY", PrimaryKey: true, Columns: []string{"id"}}},
	}
	model = resizeModel(model, 100, 36)
	updated, _ := model.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
	model = updated.(Model)
	view := ansi.Strip(model.foreignKeysView())

	for _, text := range []string{"1 : N", "1 : 1", "customer_id", "passport_id"} {
		if !strings.Contains(view, text) {
			t.Fatalf("diagram view = %q, want %q", view, text)
		}
	}
}

func TestForeignKeysDiagram_omitsCardinalityWithoutIndexCache(t *testing.T) {
	model := readyModel(t)
	model.SelectedTable, model.Tab, model.Focus = "orders", tabForeignKeys, focusWorkspace
	model.schema.foreignKeysAll = map[string][]sharedsql.ForeignKeyInfo{
		"orders": {{Columns: []string{"customer_id"}, ReferenceTable: "customers", ReferenceColumns: []string{"id"}}},
	}
	model = resizeModel(model, 100, 36)
	updated, _ := model.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
	model = updated.(Model)
	view := ansi.Strip(model.foreignKeysView())

	if strings.Contains(view, "1 : ") {
		t.Fatalf("diagram view = %q, must not guess cardinality", view)
	}
	if !strings.Contains(view, "customer_id") {
		t.Fatalf("diagram view = %q, want column mapping", view)
	}
}

func TestCommandPalette_diagramCommandsScopedToActiveDiagram(t *testing.T) {
	model := diagramFixture(t)
	found := map[CommandID]bool{}
	for _, item := range newCommandPalette(model).items {
		found[item.id] = true
	}
	if !found["indexes.toggle_diagram"] {
		t.Fatal("palette lacks indexes.toggle_diagram on the indexes tab")
	}
	if found["diagram.depth_up"] {
		t.Fatal("palette offers diagram.depth_up without an active diagram")
	}
	updated, _ := model.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
	model = updated.(Model)
	found = map[CommandID]bool{}
	for _, item := range newCommandPalette(model).items {
		found[item.id] = true
	}
	if !found["diagram.depth_up"] || !found["diagram.depth_down"] {
		t.Fatal("palette lacks depth commands with an active diagram")
	}
}
