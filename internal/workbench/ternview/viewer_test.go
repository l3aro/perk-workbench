package ternview

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/stencil-hq/tern-sdk/go/tern"
	"github.com/stencil-hq/tern-sdk/go/tern/ui"
)

func TestResultTablePreservesDuplicateAndEmptyColumns(t *testing.T) {
	table := resultTable(Snapshot{
		Columns: []string{"name", "", "name"},
		Rows:    [][]string{{"first", "middle", "last"}, {"short"}},
	}, 1)
	if len(table.Cols) != 3 || table.Cols[0].ID == table.Cols[1].ID || table.Cols[0].ID == table.Cols[2].ID || table.Cols[1].ID == table.Cols[2].ID {
		t.Fatalf("column identities are not distinct: %#v", table.Cols)
	}
	for i, name := range []string{"name", "", "name"} {
		if !reflect.DeepEqual(table.Cols[i].Head, ui.T(name)) {
			t.Errorf("column %d header = %#v, want %q", i, table.Cols[i].Head, name)
		}
	}
	for i, want := range []string{"first", "middle", "last"} {
		if got := table.Rows[0].Cells[table.Cols[i].ID]; !reflect.DeepEqual(got, ui.T(want)) {
			t.Errorf("cell %d = %#v, want %q", i, got, want)
		}
	}
	if table.Selected != table.Rows[1].ID {
		t.Errorf("selected = %q, want %q", table.Selected, table.Rows[1].ID)
	}
	if _, ok := table.Rows[1].Cells[table.Cols[2].ID]; ok {
		t.Error("short row has unexpected cell")
	}
}

func TestKeyboardNavigation(t *testing.T) {
	v := viewer{focus: 1, snapshot: Snapshot{Schema: []SchemaItem{{Name: "one"}, {Name: "two"}}, Rows: [][]string{{"a"}, {"b"}}}}
	v.key(tern.Key{Name: "down"})
	v.key(tern.Key{Name: "down"})
	if got := schemaList(v.snapshot.Schema, v.schemaRow).Selected; got != "main.schema.item1" {
		t.Fatalf("schema selection = %q", got)
	}
	v.key(tern.Key{Name: "tab"})
	v.key(tern.Key{Name: "j"})
	if !v.results || v.resultRow != 1 || v.schemaRow != 1 {
		t.Fatalf("navigation lost selection: %#v", v)
	}
	v.key(tern.Key{Name: "tab", Shift: true})
	v.key(tern.Key{Name: "up"})
	if v.results || v.schemaRow != 0 {
		t.Fatalf("schema navigation = %#v", v)
	}
}

func TestNativeEditAndKeyboardPreserveUnicode(t *testing.T) {
	v := newViewer(Snapshot{Statement: "a😀b"})
	if !v.edit(&tern.Edit{ID: "dock.editor", From: 1, To: 3, Text: "界", Cursor: 2, Len: 4}) {
		t.Fatal("native edit rejected")
	}
	v.key(tern.Key{Name: "paste", Text: "!"})
	if got := string(v.draft); got != "a界!b" {
		t.Fatalf("draft = %q", got)
	}
	if v.edit(&tern.Edit{ID: "dock.editor", From: 0, To: 1, Text: "x", Cursor: 1, Len: 3}) {
		t.Fatal("stale edit accepted")
	}
}

func TestQueryConfirmationAndResultRetention(t *testing.T) {
	v := newViewer(Snapshot{Statement: "delete from things", Rows: [][]string{{"old"}}})
	type call struct {
		statement string
		confirmed bool
	}
	calls := make(chan call, 2)
	query := func(_ context.Context, statement string, confirmed bool) (Snapshot, error) {
		calls <- call{statement, confirmed}
		if !confirmed {
			return Snapshot{}, ErrConfirmationRequired
		}
		return Snapshot{Rows: [][]string{{"new"}}}, nil
	}
	v.start(context.Background(), query, false)
	v.finish(<-v.done)
	if got := <-calls; got.confirmed || got.statement != "delete from things" {
		t.Fatalf("first call = %#v", got)
	}
	if v.confirm == "" || v.snapshot.Rows[0][0] != "old" {
		t.Fatal("confirmation did not retain results")
	}
	v.start(context.Background(), query, true)
	v.finish(<-v.done)
	if got := <-calls; !got.confirmed || got.statement != "delete from things" {
		t.Fatalf("confirmed call = %#v", got)
	}
	if v.snapshot.Rows[0][0] != "new" || !v.results {
		t.Fatal("successful result not displayed")
	}
	v.start(context.Background(), func(context.Context, string, bool) (Snapshot, error) {
		return Snapshot{}, errors.New("query failed")
	}, false)
	v.finish(<-v.done)
	if v.snapshot.Rows[0][0] != "new" || v.message != "query failed" {
		t.Fatal("failure replaced results or hid error")
	}
}

func TestCancelWaitsAndPreventsConcurrentQueries(t *testing.T) {
	v := newViewer(Snapshot{Statement: "select 1"})
	started, cancelled, release, stopped := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})
	query := func(ctx context.Context, _ string, _ bool) (Snapshot, error) {
		close(started)
		<-ctx.Done()
		close(cancelled)
		<-release
		return Snapshot{}, ctx.Err()
	}
	v.start(context.Background(), query, false)
	<-started
	v.start(context.Background(), query, false)
	go func() { v.stop(); close(stopped) }()
	<-cancelled
	select {
	case <-stopped:
		t.Fatal("stop returned before callback")
	default:
	}
	close(release)
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("stop did not wait for callback")
	}
}

func TestPointerConfirmationAndCancellation(t *testing.T) {
	v := newViewer(Snapshot{Statement: "delete from things"})
	query := func(context.Context, string, bool) (Snapshot, error) { return Snapshot{}, ErrConfirmationRequired }
	v.input(context.Background(), query, &tern.Action{ID: "dock.run"})
	v.finish(<-v.done)
	v.input(context.Background(), query, &tern.Action{ID: "dock.decline"})
	if v.confirm != "" || v.message != "Cancelled" {
		t.Fatal("pointer decline failed")
	}
}

func TestUnsupportedTern(t *testing.T) {
	t.Setenv("TERN_TSP", "0")
	draft, err := Run(context.Background(), Snapshot{Statement: "select 1"}, nil, bytes.NewReader(nil), &bytes.Buffer{})
	if draft != "select 1" {
		t.Fatalf("draft = %q", draft)
	}
	if !errors.Is(err, tern.ErrUnsupported) {
		t.Fatalf("Run error = %v, want tern.ErrUnsupported", err)
	}
}
