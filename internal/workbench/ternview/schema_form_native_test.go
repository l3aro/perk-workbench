package ternview

import (
	"context"
	"strings"
	"testing"
)

func schemaTestViewer() *viewer {
	quote := func(name string) string { return `"` + strings.ReplaceAll(name, `"`, `""`) + `"` }
	return newViewer(Snapshot{
		Schema:          []SchemaItem{{Name: "albums", Kind: "table", Database: "main"}},
		Product:         "SQLite",
		Database:        "main",
		QuoteIdentifier: quote,
		QuoteTable:      func(item SchemaItem) string { return quote(item.Name) },
		SchemaChange:    func(context.Context, SchemaChangeRequest) SchemaChangeResult { return SchemaChangeResult{} },
	})
}

func TestSchemaFormPlans(t *testing.T) {
	for _, tc := range []struct {
		kind     string
		values   []string
		previous string
		index    string
		want     string
		destruct bool
	}{
		{kind: "drop-table", want: `DROP TABLE "albums"`, destruct: true},
		{kind: "rename-table", values: []string{"records"}, want: `ALTER TABLE "albums" RENAME TO "records"`},
		{kind: "add-column", values: []string{"title", "TEXT", "'x'"}, want: `ALTER TABLE "albums" ADD COLUMN "title" TEXT`},
		{kind: "drop-column", previous: "title", want: `ALTER TABLE "albums" DROP COLUMN "title"`, destruct: true},
		{kind: "create-index", values: []string{"idx_title", "title, artist_id"}, index: "unique", want: `CREATE UNIQUE INDEX "idx_title" ON "albums" ("title", "artist_id")`},
		{kind: "drop-index", previous: "idx_title", want: `DROP INDEX "idx_title"`, destruct: true},
	} {
		v := schemaTestViewer()
		v.focus, v.schemaRow = 1, 0
		if !v.openSchemaForm(tc.kind) {
			if tc.kind != "drop-column" && tc.kind != "drop-index" {
				t.Fatalf("%s: form did not open", tc.kind)
			}
			v.schemaForm = &schemaForm{kind: tc.kind, table: v.snapshot.Schema[0]}
		}
		if tc.values != nil {
			v.schemaForm.values = append([]string(nil), tc.values...)
		}
		v.schemaForm.previous = tc.previous
		if tc.index != "" {
			v.schemaForm.indexKind = tc.index
		}
		plan, err := v.schemaFormPlan()
		if err != nil || plan.display != tc.want {
			t.Fatalf("%s = %q, %v; want %q", tc.kind, plan.display, err, tc.want)
		}
		if plan.destructive != tc.destruct {
			t.Fatalf("%s destructive = %t", tc.kind, plan.destructive)
		}
	}
}

func TestSchemaPostgresCreateTableTargets(t *testing.T) {
	quote := func(name string) string { return `"` + strings.ReplaceAll(name, `"`, `""`) + `"` }
	v := newViewer(Snapshot{
		Product:         "PostgreSQL",
		Schema:          []SchemaItem{{Name: "employees", Database: "employees", Kind: "database"}, {Name: "public", Database: "employees", Kind: "schema"}},
		QuoteIdentifier: quote,
		SchemaChange:    func(context.Context, SchemaChangeRequest) SchemaChangeResult { return SchemaChangeResult{} },
	})
	v.schemaRow = 0
	if v.openSchemaForm("create-table") {
		t.Fatal("postgres database root opened a table form without a schema")
	}
	v.schemaRow = 1
	if !v.openSchemaForm("create-table") {
		t.Fatal("postgres schema did not open the table form")
	}
	v.schemaForm.values = []string{"extra"}
	plan, err := v.schemaFormPlan()
	if err != nil || plan.display != `CREATE TABLE "public"."extra" (id INTEGER PRIMARY KEY)` {
		t.Fatalf("postgres create table = %q, %v", plan.display, err)
	}
}

func TestSchemaDropRunsConfirmedThroughHost(t *testing.T) {
	v := schemaTestViewer()
	requests := make(chan SchemaChangeRequest, 1)
	v.snapshot.SchemaChange = func(_ context.Context, request SchemaChangeRequest) SchemaChangeResult {
		requests <- request
		return SchemaChangeResult{Status: "table dropped", Statement: request.Statement}
	}
	v.focus, v.schemaRow = 1, 0
	if !v.openSchemaForm("drop-table") {
		t.Fatal("form did not open")
	}
	v.requestSchemaRun(context.Background(), nil)
	if !v.schemaForm.confirming {
		t.Fatal("drop did not require confirmation")
	}
	v.runSchemaStatement(context.Background(), nil)
	request := <-requests
	if request.Statement != `DROP TABLE "albums"` {
		t.Fatalf("statement = %q", request.Statement)
	}
	if v.schemaForm != nil {
		t.Fatal("form stayed open")
	}
	if v.message != "table dropped" {
		t.Fatalf("message = %q", v.message)
	}
}

func TestSchemaEditColumnCarriesTypedChange(t *testing.T) {
	v := schemaTestViewer()
	v.focus, v.schemaRow = 1, 0
	v.inspectOpen, v.inspectItem, v.inspectSection = true, 0, SchemaColumns
	v.inspection = SchemaInspection{Columns: []SchemaColumn{{Name: "title", Type: "TEXT", Nullable: false, Default: stringPtr("'x'")}}}
	if !v.openSchemaChoice(context.Background(), choiceEditColumn) {
		t.Fatal("column picker did not open")
	}
	if !v.chooseSchemaEntity(v.schemaChoice, 0) {
		t.Fatal("column choice did not open the form")
	}
	v.schemaForm.values[1] = "VARCHAR(40)"
	v.schemaForm.nullable = true
	requests := make(chan SchemaChangeRequest, 1)
	v.snapshot.SchemaChange = func(_ context.Context, request SchemaChangeRequest) SchemaChangeResult {
		requests <- request
		return SchemaChangeResult{Status: "column updated"}
	}
	v.runSchemaStatement(context.Background(), nil)
	request := <-requests
	if request.Action != "alter-column" || request.Column == nil {
		t.Fatalf("request = %#v", request)
	}
	change := *request.Column
	if change.PreviousName != "title" || change.Name != "title" || change.Type != "VARCHAR(40)" || !change.Nullable || change.DefaultValue == nil || *change.DefaultValue != "'x'" {
		t.Fatalf("change = %#v", change)
	}
}

func TestSchemaCreateForeignKeyCarriesTypedChange(t *testing.T) {
	v := schemaTestViewer()
	v.focus, v.schemaRow = 1, 0
	if !v.openSchemaForm("create-fk") {
		t.Fatal("form did not open")
	}
	v.schemaForm.values = []string{"artist_id", "artists", "id", "CASCADE", "NO ACTION"}
	requests := make(chan SchemaChangeRequest, 1)
	v.snapshot.SchemaChange = func(_ context.Context, request SchemaChangeRequest) SchemaChangeResult {
		requests <- request
		return SchemaChangeResult{Status: "foreign key created"}
	}
	v.runSchemaStatement(context.Background(), nil)
	request := <-requests
	if request.Action != "create-fk" || request.ForeignKey == nil {
		t.Fatalf("request = %#v", request)
	}
	change := *request.ForeignKey
	if change.ReferenceTable != "artists" || change.OnDelete != "CASCADE" || change.OnUpdate != "NO ACTION" || len(change.Columns) != 1 || change.Columns[0] != "artist_id" {
		t.Fatalf("change = %#v", change)
	}
}

func TestSchemaIndexKindMapsToUnique(t *testing.T) {
	v := schemaTestViewer()
	v.focus, v.schemaRow = 1, 0
	if !v.openSchemaForm("create-index") {
		t.Fatal("form did not open")
	}
	v.schemaForm.values = []string{"idx_name", "name"}
	v.schemaForm.indexKind = "unique"
	plan, err := v.schemaFormPlan()
	if err != nil || !strings.Contains(plan.display, "CREATE UNIQUE INDEX") {
		t.Fatalf("plan = %#v err = %v", plan, err)
	}
	if plan.request.Index == nil || !plan.request.Index.Unique {
		t.Fatalf("index = %#v", plan.request.Index)
	}
}

func stringPtr(value string) *string { return &value }

func TestSchemaRefreshReloadsStructureInsteadOfError(t *testing.T) {
	v := schemaTestViewer()
	v.inspectOpen, v.inspectItem, v.inspectSection = true, 0, SchemaIndexes
	v.inspectReload = SchemaIndexes
	v.snapshot.SchemaIndexesRevision, v.snapshot.Revision = 1, 1
	next := v.snapshot
	next.Revision, next.SchemaIndexesRevision = 2, 2
	v.updateSnapshot(next)
	if v.inspectReloadPending != SchemaIndexes || v.inspectErr != nil {
		t.Fatalf("pending = %q err = %v", v.inspectReloadPending, v.inspectErr)
	}
}

func TestSchemaRefreshWithoutLocalChangeRequiresRetry(t *testing.T) {
	v := schemaTestViewer()
	v.inspectOpen, v.inspectItem, v.inspectSection = true, 0, SchemaIndexes
	v.snapshot.SchemaIndexesRevision, v.snapshot.Revision = 1, 1
	next := v.snapshot
	next.Revision, next.SchemaIndexesRevision = 2, 2
	v.updateSnapshot(next)
	if v.inspectReloadPending != "" || v.inspectErr == nil {
		t.Fatalf("pending = %q err = %v", v.inspectReloadPending, v.inspectErr)
	}
}
