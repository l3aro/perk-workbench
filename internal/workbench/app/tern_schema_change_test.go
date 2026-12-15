package app

import (
	"context"
	"testing"

	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
	"github.com/l3aro/perk-workbench/internal/workbench/ternview"
)

type ternSchemaService struct {
	sharedsql.Service
	execute func(context.Context, string) (sharedsql.Result, error)
	add     func(context.Context, string, sharedsql.ColumnDef) error
	alter   func(context.Context, string, sharedsql.ColumnChange) error
	drop    func(context.Context, string, string) error
}

func (s *ternSchemaService) Execute(ctx context.Context, statement string) (sharedsql.Result, error) {
	return s.execute(ctx, statement)
}

func (s *ternSchemaService) AddColumn(ctx context.Context, table string, column sharedsql.ColumnDef) error {
	return s.add(ctx, table, column)
}

func (s *ternSchemaService) AlterColumn(ctx context.Context, table string, change sharedsql.ColumnChange) error {
	return s.alter(ctx, table, change)
}

func (s *ternSchemaService) DropColumn(ctx context.Context, table, column string) error {
	return s.drop(ctx, table, column)
}

func schemaChangeModel(t *testing.T, service sharedsql.Service) Model {
	t.Helper()
	model := readyModel(t)
	model.Database = service
	model.databaseInfo = sharedsql.DatabaseInfo{Product: "SQLite", Version: "3"}
	ternTestSession(&model)
	return model
}

func TestTernSchemaChangeAlterColumnRunsTypedMethodAndLogs(t *testing.T) {
	nullable := true
	service := &ternSchemaService{
		alter: func(_ context.Context, table string, change sharedsql.ColumnChange) error {
			if table != "employees" || change.PreviousName != "name" || change.Name != "full_name" || !change.Nullable {
				t.Fatalf("table = %q change = %#v", table, change)
			}
			return nil
		},
	}
	model := schemaChangeModel(t, service)
	result, done := func() (ternview.SchemaChangeResult, ternSchemaChangeDoneMsg) {
		reply := make(chan ternview.SchemaChangeResult, 1)
		updated, cmd := model.Update(ternSchemaChangeMsg{
			session: model.ternActive.id,
			ctx:     context.Background(),
			request: ternview.SchemaChangeRequest{
				Action: "alter-column",
				Item:   ternview.SchemaItem{Name: "employees", Kind: "table"},
				Column: &sharedsql.ColumnChange{PreviousName: "name", Name: "full_name", Type: "TEXT", Nullable: nullable},
			},
			reply: reply,
		})
		model = updated.(Model)
		done := cmd().(ternSchemaChangeDoneMsg)
		return <-reply, done
	}()
	if result.Err != nil || done.err != nil {
		t.Fatalf("result = %#v done = %#v", result, done)
	}
	updated, cmd := model.Update(done)
	model = updated.(Model)
	if cmd != nil {
		// The refresh commands read the sidebar; drain them without the
		// database so the query log assertion stays focused.
		_ = cmd
	}
	if model.Status != "column updated" {
		t.Fatalf("status = %q", model.Status)
	}
	entries := model.queryLog.component.Entries
	if len(entries) != 1 || entries[0].Statement == "" || entries[0].Message != "column updated" {
		t.Fatalf("query log = %#v", entries)
	}
}

func TestTernSchemaChangeStatementExecutesAndLogs(t *testing.T) {
	executed := make(chan string, 1)
	service := &ternSchemaService{
		execute: func(_ context.Context, statement string) (sharedsql.Result, error) {
			executed <- statement
			return sharedsql.Result{}, nil
		},
	}
	model := schemaChangeModel(t, service)
	result, _ := func() (ternview.SchemaChangeResult, ternSchemaChangeDoneMsg) {
		reply := make(chan ternview.SchemaChangeResult, 1)
		updated, cmd := model.Update(ternSchemaChangeMsg{
			session: model.ternActive.id,
			ctx:     context.Background(),
			request: ternview.SchemaChangeRequest{Action: "drop-table", Item: ternview.SchemaItem{Name: "employees", Kind: "table"}, Statement: "DROP TABLE employees"},
			reply:   reply,
		})
		model = updated.(Model)
		done := cmd().(ternSchemaChangeDoneMsg)
		return <-reply, done
	}()
	if result.Err != nil {
		t.Fatalf("result = %#v", result)
	}
	if statement := <-executed; statement != "DROP TABLE employees" {
		t.Fatalf("statement = %q", statement)
	}
}

func TestTernSchemaChangeReadOnlyRejects(t *testing.T) {
	model := schemaChangeModel(t, &ternSchemaService{})
	model.ReadOnly = true
	reply := make(chan ternview.SchemaChangeResult, 1)
	updated, _ := model.Update(ternSchemaChangeMsg{
		session: model.ternActive.id,
		request: ternview.SchemaChangeRequest{Action: "drop-table", Item: ternview.SchemaItem{Name: "employees", Kind: "table"}, Statement: "DROP TABLE employees"},
		reply:   reply,
	})
	_ = updated
	result := <-reply
	if result.Err == nil || result.Err.Error() != "connection is read-only" {
		t.Fatalf("result = %#v", result)
	}
}
