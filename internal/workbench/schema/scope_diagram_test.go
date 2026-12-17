package schema

import (
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/l3aro/perk-workbench/internal/core"
	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
	"github.com/l3aro/perk-workbench/internal/workbench/diagram"
	"github.com/l3aro/perk-workbench/internal/workbench/uikit"
)

func TestStyleDiagramArrowheadsAddNoCells(t *testing.T) {
	if got := diagramAccentStyle.GetPaddingTop() + diagramAccentStyle.GetPaddingRight() +
		diagramAccentStyle.GetPaddingBottom() + diagramAccentStyle.GetPaddingLeft(); got != 0 {
		t.Fatalf("diagramAccentStyle adds %d padding cells per arrow", got)
	}
	if _, noColor := diagramAccentStyle.GetBackground().(lipgloss.NoColor); !noColor {
		t.Fatal("diagramAccentStyle has a background; arrowheads must be glyph-only")
	}
	art, err := diagram.RenderTerminal("flowchart LR\n    n0[\"a\"]\n    n1[\"b\"]\n    n0 -->|1 : N| n1", 80)
	if err != nil {
		t.Fatal(err)
	}
	styled := strings.Split(styleDiagram(art), "\n")
	plain := strings.Split(art, "\n")
	if len(styled) != len(plain) {
		t.Fatalf("styled line count = %d, want %d", len(styled), len(plain))
	}
	for i := range plain {
		if got, want := ansi.StringWidth(styled[i]), ansi.StringWidth(plain[i]); got != want {
			t.Fatalf("line %d width = %d, want %d\nplain:  %q\nstyled: %q", i, got, want, plain[i], styled[i])
		}
	}
}

var scopeDiagramLayout = uikit.Layout{ViewportWidth: 140, Height: 60}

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

func scopeDiagramPostgresObjects() []sharedsql.SchemaObject {
	return []sharedsql.SchemaObject{
		{Database: "main", Type: "database", Name: "main"},
		{Database: "main", Type: "schema", Name: "public"},
		{Database: "main", Type: "table", Name: "public.accounts"},
		{Database: "main", Type: "table", Name: "public.orders"},
		{Database: "main", Type: "schema", Name: "archive"},
		{Database: "main", Type: "table", Name: "archive.audit"},
		{Database: "other", Type: "database", Name: "other"},
		{Database: "other", Type: "schema", Name: "public"},
		{Database: "other", Type: "table", Name: "public.leaked"},
	}
}

func scopeDiagramPostgresCaches() (map[string][]sharedsql.ForeignKeyInfo, map[string][]sharedsql.IndexInfo) {
	foreignKeys := map[string][]sharedsql.ForeignKeyInfo{
		"public.orders": {
			{ID: "orders_account_id_fkey", Columns: []string{"account_id"}, ReferenceTable: "public.accounts", ReferenceColumns: []string{"id"}},
		},
		"public.accounts": {
			{ID: "accounts_audit_id_fkey", Columns: []string{"audit_id"}, ReferenceTable: "archive.audit", ReferenceColumns: []string{"id"}},
		},
	}
	indexes := map[string][]sharedsql.IndexInfo{
		"public.accounts": {{Name: "accounts_pkey", PrimaryKey: true, Columns: []string{"id"}}},
		"public.orders": {
			{Name: "orders_pkey", PrimaryKey: true, Columns: []string{"id"}},
			{Name: "orders_account_id_idx", Columns: []string{"account_id"}},
		},
		"archive.audit": {{Name: "audit_pkey", PrimaryKey: true, Columns: []string{"id"}}},
	}
	return foreignKeys, indexes
}

func scopeDiagramModel(objects []sharedsql.SchemaObject) Model {
	model := New()
	model.Objects = objects
	return model
}

func mysqlScopeSnapshot() Snapshot {
	foreignKeys, indexes := scopeDiagramMySQLCaches()
	return Snapshot{
		Database:        sharedsql.DatabaseInfo{Product: "MySQL"},
		WorkspaceTarget: core.WorkspaceTarget{Kind: core.WorkspaceDatabase, Database: "office"},
		ForeignKeysAll:  foreignKeys,
		IndexesAll:      indexes,
	}
}

func TestScopeDiagram_mysqlDatabaseScopeGraphAndView(t *testing.T) {
	model := scopeDiagramModel(scopeDiagramMySQLObjects())
	snapshot := mysqlScopeSnapshot()
	graph, ok := model.scopeDiagramGraph(snapshot)
	if !ok {
		t.Fatal("scope graph not built")
	}
	source := graph.Mermaid()
	for _, present := range []string{"flowchart TD", "office.customers", "office.orders", "office.passports", "office.vip_customers"} {
		if !strings.Contains(source, present) {
			t.Fatalf("mermaid = %q, want %q", source, present)
		}
	}
	for _, absent := range []string{"analytics", "events"} {
		if strings.Contains(source, absent) {
			t.Fatalf("mermaid leaks outside-table %q: %q", absent, source)
		}
	}
	if !strings.Contains(source, "customer_id → customers.id<br/>billing_id → customers.id") {
		t.Fatalf("mermaid misses orders FK mappings: %q", source)
	}
	if !strings.Contains(source, "1 : N") || !strings.Contains(source, "1 : 1") {
		t.Fatalf("mermaid misses cardinality edges: %q", source)
	}

	view := ansiStrip(model.ScopeDiagramView(scopeDiagramLayout, snapshot))
	for _, present := range []string{"office.customers", "office.orders", "office.passports", "office.vip_customers", "1 : N", "1 : 1", "customer_id → customers.id"} {
		if !strings.Contains(view, present) {
			t.Fatalf("scope view misses %q: %q", present, view)
		}
	}
	if strings.Contains(view, "analytics") || strings.Contains(view, "events") {
		t.Fatalf("scope view leaks outside tables: %q", view)
	}
}

func TestScopeDiagram_externalEdgesDrawNoEdges(t *testing.T) {
	foreignKeys, indexes := scopeDiagramMySQLCaches()
	delete(foreignKeys, "office.orders")
	delete(foreignKeys, "office.passports")
	model := scopeDiagramModel(scopeDiagramMySQLObjects())
	snapshot := mysqlScopeSnapshot()
	snapshot.ForeignKeysAll = foreignKeys
	snapshot.IndexesAll = indexes
	graph, ok := model.scopeDiagramGraph(snapshot)
	if !ok || len(graph.Edges) != 0 {
		t.Fatalf("graph edges = %v, want none", graph.Edges)
	}
	view := ansiStrip(model.ScopeDiagramView(scopeDiagramLayout, snapshot))
	if len(graph.Nodes) != 4 || strings.Count(view, "office.") < 4 {
		t.Fatalf("scope view = %q, want four in-scope tables", view)
	}
	if strings.Contains(view, "1 : ") || strings.Contains(view, "→") {
		t.Fatalf("outside reference rendered an edge: %q", view)
	}
}

func TestScopeDiagram_postgresSchemaAndDatabaseScopes(t *testing.T) {
	foreignKeys, indexes := scopeDiagramPostgresCaches()
	model := scopeDiagramModel(scopeDiagramPostgresObjects())

	t.Run("schema scope", func(t *testing.T) {
		snapshot := Snapshot{
			Database:        sharedsql.DatabaseInfo{Product: "PostgreSQL"},
			WorkspaceTarget: core.WorkspaceTarget{Kind: core.WorkspaceSchema, Database: "main", Schema: "public"},
			ForeignKeysAll:  foreignKeys,
			IndexesAll:      indexes,
		}
		graph, ok := model.scopeDiagramGraph(snapshot)
		if !ok || len(graph.Nodes) != 2 || len(graph.Edges) != 1 {
			t.Fatalf("schema scope graph = %#v", graph)
		}
		source := graph.Mermaid()
		if !strings.Contains(source, "public.orders") || !strings.Contains(source, "public.accounts") || strings.Contains(source, "archive.audit") {
			t.Fatalf("schema scope mermaid = %q", source)
		}
		if len(graph.Edges) != 1 || graph.Edges[0].From != "public.accounts" || graph.Edges[0].To != "public.orders" || graph.Edges[0].Cardinality != "1 : N" {
			t.Fatalf("schema scope edges = %#v", graph.Edges)
		}
		if !strings.Contains(source, "account_id → accounts.id") || !strings.Contains(source, "1 : N") {
			t.Fatalf("schema scope mermaid misses mapping/cardinality = %q", source)
		}
	})

	t.Run("database scope", func(t *testing.T) {
		snapshot := Snapshot{
			Database:        sharedsql.DatabaseInfo{Product: "PostgreSQL"},
			WorkspaceTarget: core.WorkspaceTarget{Kind: core.WorkspaceDatabase, Database: "main"},
			ForeignKeysAll:  foreignKeys,
			IndexesAll:      indexes,
		}
		graph, ok := model.scopeDiagramGraph(snapshot)
		if !ok || len(graph.Nodes) != 3 || len(graph.Edges) != 2 {
			t.Fatalf("database scope graph = %#v", graph)
		}
		source := graph.Mermaid()
		for _, present := range []string{"public.accounts", "public.orders", "archive.audit"} {
			if !strings.Contains(source, present) {
				t.Fatalf("database scope misses %q: %q", present, source)
			}
		}
		if strings.Contains(source, "public.leaked") {
			t.Fatalf("database scope leaks another database: %q", source)
		}
	})
}

func TestScopeDiagram_cardinalityOmittedWithoutIndexCache(t *testing.T) {
	foreignKeys, _ := scopeDiagramMySQLCaches()
	model := scopeDiagramModel(scopeDiagramMySQLObjects())
	snapshot := mysqlScopeSnapshot()
	snapshot.ForeignKeysAll = foreignKeys
	snapshot.IndexesAll = map[string][]sharedsql.IndexInfo{}
	graph, ok := model.scopeDiagramGraph(snapshot)
	if !ok {
		t.Fatal("scope graph not built")
	}
	source := graph.Mermaid()
	if strings.Contains(source, "1 : ") {
		t.Fatalf("unknown cardinality was guessed: %q", source)
	}
	if !strings.Contains(source, "customer_id → customers.id") {
		t.Fatalf("mapping missing without index cache: %q", source)
	}
}

func TestScopeDiagram_selfReferenceStaysOnNode(t *testing.T) {
	model := scopeDiagramModel([]sharedsql.SchemaObject{
		{Database: "office", Type: "table", Name: "tree"},
	})
	snapshot := Snapshot{
		Database:        sharedsql.DatabaseInfo{Product: "MySQL"},
		WorkspaceTarget: core.WorkspaceTarget{Kind: core.WorkspaceDatabase, Database: "office"},
		ForeignKeysAll: map[string][]sharedsql.ForeignKeyInfo{
			"office.tree": {{Columns: []string{"parent_id"}, ReferenceTable: "office.tree", ReferenceColumns: []string{"id"}}},
		},
		IndexesAll: map[string][]sharedsql.IndexInfo{
			"office.tree": {{Name: "PRIMARY", PrimaryKey: true, Columns: []string{"id"}}},
		},
	}
	graph, ok := model.scopeDiagramGraph(snapshot)
	if !ok {
		t.Fatal("scope graph not built")
	}
	source := graph.Mermaid()
	if len(graph.Edges) != 0 {
		t.Fatalf("self reference became an edge: %q", source)
	}
	if !strings.Contains(source, "↺ parent_id → id") {
		t.Fatalf("self reference row missing: %q", source)
	}
}

func TestScopeDiagram_absentCachesShowLoading(t *testing.T) {
	model := scopeDiagramModel(scopeDiagramMySQLObjects())
	snapshot := mysqlScopeSnapshot()
	snapshot.ForeignKeysAll = nil
	snapshot.IndexesAll = nil
	view := ansiStrip(model.ScopeDiagramView(scopeDiagramLayout, snapshot))
	if !strings.Contains(view, "loading schema") {
		t.Fatalf("absent caches view = %q, want loading state", view)
	}
	snapshot.ForeignKeysAll, _ = scopeDiagramMySQLCaches()
	view = ansiStrip(model.ScopeDiagramView(scopeDiagramLayout, snapshot))
	if !strings.Contains(view, "loading schema") {
		t.Fatalf("half-loaded caches view = %q, want loading state", view)
	}
}

func TestScopeDiagram_emptyScopeAndUnsupportedTargets(t *testing.T) {
	foreignKeys, indexes := scopeDiagramMySQLCaches()
	model := scopeDiagramModel(scopeDiagramPostgresObjects())
	empty := Snapshot{
		Database:        sharedsql.DatabaseInfo{Product: "PostgreSQL"},
		WorkspaceTarget: core.WorkspaceTarget{Kind: core.WorkspaceSchema, Database: "main", Schema: "staging"},
		ForeignKeysAll:  foreignKeys,
		IndexesAll:      indexes,
	}
	if view := ansiStrip(model.ScopeDiagramView(scopeDiagramLayout, empty)); !strings.Contains(view, "no tables in scope") {
		t.Fatalf("empty scope view = %q", view)
	}
	tableTarget := Snapshot{
		Database:        sharedsql.DatabaseInfo{Product: "MySQL"},
		WorkspaceTarget: core.WorkspaceTarget{Kind: core.WorkspaceTable, Table: "office.customers"},
		ForeignKeysAll:  foreignKeys,
		IndexesAll:      indexes,
	}
	if view := ansiStrip(model.ScopeDiagramView(scopeDiagramLayout, tableTarget)); !strings.Contains(view, "no tables in scope") {
		t.Fatalf("table target view = %q", view)
	}
	mongoTarget := Snapshot{
		Database:        sharedsql.DatabaseInfo{Product: "MongoDB"},
		WorkspaceTarget: core.WorkspaceTarget{Kind: core.WorkspaceDatabase, Database: "mydb"},
		ForeignKeysAll:  foreignKeys,
		IndexesAll:      indexes,
	}
	if view := ansiStrip(model.ScopeDiagramView(scopeDiagramLayout, mongoTarget)); !strings.Contains(view, "no tables in scope") {
		t.Fatalf("mongo target view = %q", view)
	}
}

func TestScopeDiagram_fallsBackToListWhenTooWide(t *testing.T) {
	model := scopeDiagramModel(scopeDiagramMySQLObjects())
	layout := uikit.Layout{ViewportWidth: 40, Height: 24}
	view := ansiStrip(model.ScopeDiagramView(layout, mysqlScopeSnapshot()))
	if !strings.Contains(view, "relationships") {
		t.Fatalf("fallback view = %q, want relationship list", view)
	}
	if !strings.Contains(view, "office.orders → office.customers") {
		t.Fatalf("fallback view = %q, want relationship line", view)
	}
	if !strings.Contains(view, "Press f for full-screen diagram") {
		t.Fatalf("fallback view = %q, want full-screen hint", view)
	}
	for _, line := range strings.Split(view, "\n") {
		if ansi.StringWidth(line) > layout.ViewportWidth {
			t.Fatalf("fallback line width = %d > %d: %q", ansi.StringWidth(line), layout.ViewportWidth, line)
		}
	}
}

func ansiStrip(value string) string {
	return strings.TrimRight(ansi.Strip(value), " ")
}
