package app

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/l3aro/perk-workbench/internal/core"
	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
	tea "github.com/l3aro/perk-workbench/third_party/bubbletea"
)

func scopeDiagramMySQLObjects() []sharedsql.SchemaObject {
	return []sharedsql.SchemaObject{
		{Database: "office", Type: "database", Name: "office"},
		{Database: "office", Type: "table", Name: "customers"},
		{Database: "office", Type: "table", Name: "orders"},
		{Database: "office", Type: "table", Name: "passports"},
		{Database: "office", Type: "view", Name: "vip_customers"},
		{Database: "analytics", Type: "database", Name: "analytics"},
		{Database: "analytics", Type: "table", Name: "events"},
	}
}

func scopeDiagramMySQLCaches() (map[string][]sharedsql.ForeignKeyInfo, map[string][]sharedsql.IndexInfo) {
	foreignKeys := map[string][]sharedsql.ForeignKeyInfo{
		"office.orders": {
			{ID: "orders_customer_id_fkey", Columns: []string{"customer_id"}, ReferenceTable: "office.customers", ReferenceColumns: []string{"id"}},
			{ID: "orders_billing_id_fkey", Columns: []string{"billing_id"}, ReferenceTable: "office.customers", ReferenceColumns: []string{"id"}},
		},
		"office.passports": {
			{ID: "passports_customer_id_fkey", Columns: []string{"customer_id"}, ReferenceTable: "office.customers", ReferenceColumns: []string{"id"}},
		},
		"analytics.events": {
			{ID: "events_customer_id_fkey", Columns: []string{"customer_id"}, ReferenceTable: "office.customers", ReferenceColumns: []string{"id"}},
		},
	}
	indexes := map[string][]sharedsql.IndexInfo{
		"office.customers": {{Name: "PRIMARY", PrimaryKey: true, Columns: []string{"id"}}},
		"office.orders": {
			{Name: "PRIMARY", PrimaryKey: true, Columns: []string{"id"}},
			{Name: "orders_customer_id_idx", Columns: []string{"customer_id"}},
			{Name: "orders_billing_id_key", Unique: true, Columns: []string{"billing_id"}},
		},
		"office.passports": {
			{Name: "PRIMARY", PrimaryKey: true, Columns: []string{"id"}},
			{Name: "passports_customer_id_key", Unique: true, Columns: []string{"customer_id"}},
		},
		"analytics.events": {{Name: "PRIMARY", PrimaryKey: true, Columns: []string{"id"}}},
	}
	return foreignKeys, indexes
}

func scopeDiagramModelWithOffice(t *testing.T) Model {
	t.Helper()
	model := serverProductModel(t, "MySQL", &createDatabaseStub{})
	_ = model.setSchemaObjects(scopeDiagramMySQLObjects())
	model.selectDatabaseTarget("office")
	model.schema.foreignKeysAll, model.schema.indexesAll = scopeDiagramMySQLCaches()
	return resizeModel(model, 120, 40)
}

func TestScopeDiagram_tabRendersMermaidScope(t *testing.T) {
	model := scopeDiagramModelWithOffice(t)
	model.Tab = tabDiagram
	view := ansi.Strip(model.workspaceView())
	for _, present := range []string{"office.customers", "office.orders", "office.passports", "office.vip_customers", "1 : N", "1 : 1"} {
		if !strings.Contains(view, present) {
			t.Fatalf("diagram tab view misses %q: %q", present, view)
		}
	}
	for _, absent := range []string{"analytics", "events"} {
		if strings.Contains(view, absent) {
			t.Fatalf("diagram tab view leaks %q: %q", absent, view)
		}
	}
}

func TestScopeDiagram_postgresDatabaseScopeRendersAllTables(t *testing.T) {
	model := serverProductModel(t, "PostgreSQL", &createDatabaseStub{})
	_ = model.setSchemaObjects(postgresScopeObjects())
	model.selectDatabaseTarget("main")
	model.schema.foreignKeysAll = map[string][]sharedsql.ForeignKeyInfo{
		"public.orders":   {{ID: "orders_account_id_fkey", Columns: []string{"account_id"}, ReferenceTable: "public.accounts", ReferenceColumns: []string{"id"}}},
		"public.accounts": {{ID: "accounts_audit_id_fkey", Columns: []string{"audit_id"}, ReferenceTable: "archive.audit", ReferenceColumns: []string{"id"}}},
	}
	model.schema.indexesAll = map[string][]sharedsql.IndexInfo{
		"public.accounts": {{Name: "accounts_pkey", PrimaryKey: true, Columns: []string{"id"}}},
		"public.orders":   {{Name: "orders_pkey", PrimaryKey: true, Columns: []string{"id"}}},
		"archive.audit":   {{Name: "audit_pkey", PrimaryKey: true, Columns: []string{"id"}}},
	}
	model.Tab = tabDiagram
	model = resizeModel(model, 120, 40)
	view := ansi.Strip(model.workspaceView())
	for _, present := range []string{"public.accounts", "public.orders", "archive.audit", "1 : N"} {
		if !strings.Contains(view, present) {
			t.Fatalf("database scope diagram view misses %q: %q", present, view)
		}
	}
}

func TestScopeDiagram_absentCachesShowLoading(t *testing.T) {
	model := serverProductModel(t, "MySQL", &createDatabaseStub{})
	_ = model.setSchemaObjects(scopeDiagramMySQLObjects())
	model.selectDatabaseTarget("office")
	model.Tab = tabDiagram
	model = resizeModel(model, 120, 40)
	view := ansi.Strip(model.workspaceView())
	if !strings.Contains(view, "loading schema") {
		t.Fatalf("diagram tab with absent caches = %q, want loading state", view)
	}
	if strings.Contains(view, "office.orders") {
		t.Fatalf("diagram tab with absent caches rendered objects: %q", view)
	}
}

func TestScopeDiagram_tabSwitchLoadsCaches(t *testing.T) {
	model := serverProductModel(t, "MySQL", &createDatabaseStub{})
	_ = model.setSchemaObjects(scopeDiagramMySQLObjects())
	model.selectDatabaseTarget("office")
	model = resizeModel(model, 160, 40)
	if model.Tab != tabBrowse {
		t.Fatalf("setup: Tab = %v, want Browse", model.Tab)
	}
	updated, command := model.Update(tea.KeyPressMsg{Code: 'L', Text: "L"})
	model = updated.(Model)
	if model.Tab != tabDiagram {
		t.Fatalf("Tab = %v, want Diagram after L", model.Tab)
	}
	if command == nil {
		t.Fatal("switching to the Diagram tab returned no cache-load command")
	}
	model = runTableCommand(model, command)
	if model.schema.foreignKeysAll == nil || model.schema.indexesAll == nil {
		t.Fatal("cache loads did not land")
	}
	view := ansi.Strip(model.workspaceView())
	if strings.Contains(view, "loading schema") {
		t.Fatalf("loaded diagram tab still shows loading state: %q", view)
	}
	for _, present := range []string{"office.customers", "office.orders", "office.passports", "office.vip_customers"} {
		if !strings.Contains(view, present) {
			t.Fatalf("loaded diagram tab misses %q: %q", present, view)
		}
	}
}

func TestScopeDiagram_clickSelectsDiagramAndLoads(t *testing.T) {
	model := serverProductModel(t, "MySQL", &createDatabaseStub{})
	_ = model.setSchemaObjects(scopeDiagramMySQLObjects())
	model.selectDatabaseTarget("office")
	model = resizeModel(model, 120, 40)

	tabs := model.workspaceTabs()
	_, widths := model.workspaceTabMeta(tabs)
	cx := 2
	for i, tab := range tabs {
		if tab.standard == tabDiagram {
			break
		}
		cx += widths[i]
	}
	updated, command := model.Update(tea.MouseClickMsg{X: model.layout.schemaWidth + cx, Y: 2, Button: tea.MouseLeft})
	model = updated.(Model)
	if model.Tab != tabDiagram {
		t.Fatalf("Tab = %v, want Diagram after tab-row click", model.Tab)
	}
	if command == nil {
		t.Fatal("tab-row click on Diagram returned no cache-load command")
	}
	model = runTableCommand(model, command)
	if model.schema.foreignKeysAll == nil || model.schema.indexesAll == nil {
		t.Fatal("tab-row click did not load the caches")
	}
}

func TestScopeDiagram_loadPendingDiagram_guards(t *testing.T) {
	model := serverProductModel(t, "MySQL", &createDatabaseStub{})
	_ = model.setSchemaObjects(scopeDiagramMySQLObjects())
	model.selectDatabaseTarget("office")
	model.Tab = tabDiagram

	if cmd := model.loadPendingDiagram(); cmd == nil {
		t.Fatal("loadPendingDiagram with absent caches returned no command")
	}
	model.schema.foreignKeysAll, model.schema.indexesAll = scopeDiagramMySQLCaches()
	if cmd := model.loadPendingDiagram(); cmd != nil {
		t.Fatal("loadPendingDiagram with loaded caches returned a command")
	}
	model.Tab = tabBrowse
	if cmd := model.loadPendingDiagram(); cmd != nil {
		t.Fatal("loadPendingDiagram off the Diagram tab returned a command")
	}
	model.Tab = tabDiagram
	model.WorkspaceTarget = core.WorkspaceTarget{Kind: core.WorkspaceTable, Table: "office.customers"}
	if cmd := model.loadPendingDiagram(); cmd != nil {
		t.Fatal("loadPendingDiagram on a table target returned a command")
	}
}
