package app

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
	"github.com/l3aro/perk-workbench/internal/workbench/ternview"
	"github.com/stencil-hq/tern-sdk/go/tern"
)

func TestTernViewerAutomaticProbeOnceAndFallback(t *testing.T) {
	model := readyModel(t)
	model.Status = "ready"
	model.queryLog.editor.setValue("SELECT 1")
	if cmd := model.autoOpenTernViewer(); cmd != nil {
		t.Fatal("automatic viewer enabled by default")
	}
	model.SetAutoTernViewer(true)
	if cmd := model.autoOpenTernViewer(); cmd == nil {
		t.Fatal("automatic viewer was not scheduled")
	}
	if cmd := model.autoOpenTernViewer(); cmd != nil {
		t.Fatal("automatic viewer scheduled more than once")
	}
	updated, _ := model.updateCore(ternViewerFinishedMsg{automatic: true, err: tern.ErrUnsupported})
	if got := updated.(Model).Status; got != "ready" {
		t.Fatalf("unsupported probe changed status: %q", got)
	}
	updated, _ = model.updateCore(ternViewerFinishedMsg{err: tern.ErrUnsupported})
	if got := updated.(Model).Status; !strings.Contains(got, "Tern viewer") {
		t.Fatalf("manual viewer did not report failure: %q", got)
	}
	updated, _ = model.updateCore(ternViewerFinishedMsg{automatic: true, err: errors.New("write failed")})
	if got := updated.(Model).Status; !strings.Contains(got, "write failed") {
		t.Fatalf("automatic viewer hid a real failure: %q", got)
	}
}

func TestTernViewerSnapshotAndPalette(t *testing.T) {
	model := readyModel(t)
	model.schema.component.Objects = []sharedsql.SchemaObject{{Name: "people", Type: "table"}, {Name: "active", Type: "view"}}
	model.setResults(sharedsql.Result{Columns: []string{"name", "note"}, Rows: [][]*string{{stringPointer("Ada"), nil}}})

	found := false
	for _, item := range newCommandPalette(model).items {
		if item.id == "viewer.tern" {
			found = true
		}
	}
	if !found {
		t.Fatal("native viewer missing from palette")
	}
	snapshot := model.ternViewerSnapshot()
	if !reflect.DeepEqual(snapshot.Schema, []ternview.SchemaItem{{Name: "people", Kind: "table"}, {Name: "active", Kind: "view"}}) ||
		!reflect.DeepEqual(snapshot.Columns, []string{"name", "note"}) ||
		!reflect.DeepEqual(snapshot.Rows, [][]string{{"Ada", "NULL"}}) || snapshot.Status != model.queryLog.resultsStatus {
		t.Fatalf("unexpected snapshot: %#v", snapshot)
	}
	model.queryLog.results.SetRows(nil)
	if snapshot.Rows[0][0] != "Ada" {
		t.Fatal("snapshot changed with the TUI result")
	}
	model.overlay.commandPalette = newCommandPalette(model)
	updated, command := model.handlePaletteCommand("viewer.tern")
	if command == nil || updated.(Model).overlay.commandPalette.visible {
		t.Fatal("viewer launch did not close the palette and schedule an exec")
	}
}

func TestTernViewerQueriesPreserveLifecycleAndDraft(t *testing.T) {
	model := readyModel(t)
	model.queryLog.editor.setValue("original draft")
	command := &ternViewerCommand{model: model}

	if _, err := command.query(context.Background(), "CREATE TABLE items (id INTEGER)", false); !errors.Is(err, ternview.ErrConfirmationRequired) {
		t.Fatalf("unconfirmed write: %v", err)
	}
	if len(command.model.queryLog.component.Entries) != 0 {
		t.Fatal("unconfirmed write was logged")
	}
	if _, err := command.query(context.Background(), "CREATE TABLE items (id INTEGER)", true); err != nil {
		t.Fatalf("confirmed write: %v", err)
	}
	snapshot, err := command.query(context.Background(), "SELECT 42 AS answer", false)
	if err != nil || len(snapshot.Rows) != 1 || snapshot.Rows[0][0] != "42" {
		t.Fatalf("query result = %#v, %v", snapshot, err)
	}
	if _, err := command.query(context.Background(), "SELECT * FROM missing_table", false); err == nil {
		t.Fatal("invalid query succeeded")
	}
	if got := command.model.queryLog.results.Rows()[0][0]; got != "42" {
		t.Fatalf("failed query replaced results: %q", got)
	}
	if got := len(command.model.queryLog.component.Entries); got != 3 {
		t.Fatalf("query log entries = %d, want 3", got)
	}
	updated, _ := model.updateCore(ternViewerFinishedMsg{model: &command.model, draft: "unsubmitted edit", commands: command.commands})
	restored := updated.(Model)
	if restored.queryLog.editor.value != "unsubmitted edit" || restored.queryLog.results.Rows()[0][0] != "42" || len(restored.queryLog.component.Entries) != 3 {
		t.Fatal("viewer completion lost draft, results, or query log")
	}
}

type ternReadOnlyService struct {
	sharedsql.Service
	readOnlyCalled bool
}

func (s *ternReadOnlyService) ExecuteReadOnly(context.Context, string) (sharedsql.Result, error) {
	s.readOnlyCalled = true
	return sharedsql.Result{Columns: []string{"value"}, Rows: [][]*string{{stringPointer("safe")}}}, nil
}

func TestTernViewerUsesReadOnlyExecution(t *testing.T) {
	model := readyModel(t)
	service := &ternReadOnlyService{Service: model.Database}
	model.Database = service
	model.ReadOnly = true
	command := &ternViewerCommand{model: model}
	result, err := command.query(context.Background(), "SELECT 1", false)
	if err != nil || !service.readOnlyCalled || len(result.Rows) != 1 || result.Rows[0][0] != "safe" {
		t.Fatalf("read-only query = %#v, called = %t, err = %v", result, service.readOnlyCalled, err)
	}
}

type ternBlockingService struct {
	sharedsql.Service
	started chan struct{}
}

func (s *ternBlockingService) Execute(ctx context.Context, _ string) (sharedsql.Result, error) {
	close(s.started)
	<-ctx.Done()
	return sharedsql.Result{}, ctx.Err()
}

func TestTernViewerQueryCancellation(t *testing.T) {
	model := readyModel(t)
	model.setResults(sharedsql.Result{Columns: []string{"value"}, Rows: [][]*string{{stringPointer("kept")}}})
	service := &ternBlockingService{Service: model.Database, started: make(chan struct{})}
	model.Database = service
	command := &ternViewerCommand{model: model}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := command.query(ctx, "SELECT 1", false)
		done <- err
	}()
	<-service.started
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation: %v", err)
	}
	if command.model.Running() || command.model.queryLog.results.Rows()[0][0] != "kept" || command.model.queryLog.component.Entries[0].Status != "canceled" {
		t.Fatal("cancellation lost results or query lifecycle")
	}
}

func TestTernViewerDoesNotStartOverActiveQuery(t *testing.T) {
	model := readyModel(t)
	startQuery(t, &model)
	command := &ternViewerCommand{model: model}
	if _, err := command.query(context.Background(), "SELECT 1", false); err == nil {
		t.Fatal("query started while another was active")
	}
	if _, cmd := model.handlePaletteCommand("viewer.tern"); cmd != nil {
		t.Fatal("viewer opened while a query was active")
	}
	model.cancelQuery()
}

func TestTernViewerCompletionPreservesStateAndReportsErrors(t *testing.T) {
	model := readyModel(t)
	model.setResults(sharedsql.Result{Columns: []string{"value"}, Rows: [][]*string{{stringPointer("kept")}}})
	model.Status = "existing status"
	updated, _ := model.updateCore(ternViewerFinishedMsg{})
	model = updated.(Model)
	if model.Status != "existing status" || model.queryLog.results.Rows()[0][0] != "kept" {
		t.Fatal("successful viewer changed the TUI state")
	}
	updated, _ = model.updateCore(ternViewerFinishedMsg{err: errors.New("terminal unavailable")})
	model = updated.(Model)
	if !strings.Contains(model.Status, "terminal unavailable") || model.queryLog.results.Rows()[0][0] != "kept" {
		t.Fatal("viewer failure was not reported or changed the results")
	}
}
