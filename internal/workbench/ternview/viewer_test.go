package ternview

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
	"github.com/stencil-hq/tern-sdk/go/tern"
	"github.com/stencil-hq/tern-sdk/go/tern/el"
	"github.com/stencil-hq/tern-sdk/go/tern/ui"
)

func TestBrowseKeyboardOpenAndReturn(t *testing.T) {
	ctx := context.Background()
	requests := make(chan sharedsql.BrowseOptions, 2)
	v := newViewer(Snapshot{
		Schema: []SchemaItem{{Name: "items", Kind: "table"}},
		Browse: func(_ context.Context, _ SchemaItem, options sharedsql.BrowseOptions) (Snapshot, bool, error) {
			requests <- options
			return Snapshot{Columns: []string{"id"}, Rows: [][]string{{"1"}, {"2"}}}, false, nil
		},
	})
	defer v.stop()
	v.focus = 0
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "b", Text: "b"}); !changed || v.browseOpen {
		t.Fatal("editor typing opened Browse")
	}
	v.focus = 1
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "b"}); !changed || !v.browseView {
		t.Fatal("schema shortcut did not open Browse")
	}
	<-requests
	v.finishBrowse(<-v.browseDone)
	v.browseRow = 1
	v.browseSort = &sharedsql.BrowseSort{Column: "id"}
	v.input(ctx, nil, &tern.Select{ID: "main.tabs", Item: "query"})
	v.focus = 1
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "b"}); !changed || !v.browseView || v.browseRow != 1 || v.browseSort == nil {
		t.Fatal("schema shortcut did not restore existing Browse state")
	}
	v.input(ctx, nil, &tern.Select{ID: "main.tabs", Item: "query"})
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "b", Ctrl: true}); !changed || !v.browseView || v.browseRow != 1 {
		t.Fatal("Ctrl+B did not return to existing Browse")
	}
	select {
	case <-requests:
		t.Fatal("returning to Browse unnecessarily reloaded the page")
	default:
	}
}

func TestWorkspaceTabShortcutsCycle(t *testing.T) {
	ctx := context.Background()
	v := newViewer(Snapshot{
		Schema: []SchemaItem{{Name: "items", Kind: "table"}},
		Browse: func(context.Context, SchemaItem, sharedsql.BrowseOptions) (Snapshot, bool, error) {
			return Snapshot{}, false, nil
		},
	})
	defer v.stop()
	v.inspect = func(context.Context, SchemaItem, SchemaSection) (SchemaInspection, error) {
		return SchemaInspection{}, nil
	}
	v.targetOpen, v.targetItem = true, v.snapshot.Schema[0]
	v.inspectOpen, v.inspectItem, v.inspectSection = true, 0, SchemaColumns
	v.browseOpen, v.browseView, v.focus = true, true, 2
	if active := v.viewTabs().Active; active != "browse" {
		t.Fatalf("active = %q", active)
	}
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "l", Shift: true}); !changed {
		t.Fatal("L did not switch tabs")
	}
	if active := v.viewTabs().Active; active != string(SchemaColumns) || v.focus != 1 || v.browseView {
		t.Fatalf("L ended on %q focus=%d browse=%t", active, v.focus, v.browseView)
	}
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "h", Shift: true}); !changed || v.viewTabs().Active != "browse" || v.focus != 2 {
		t.Fatalf("H ended on %q focus=%d", v.viewTabs().Active, v.focus)
	}
	v.focus = 0
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "l", Shift: true}); changed || v.viewTabs().Active != "browse" {
		t.Fatal("L fired in the editor")
	}
	// Normal mode never types, so H and L still switch tabs there.
	v.vimMode = true
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "l", Shift: true}); !changed || v.viewTabs().Active != string(SchemaColumns) {
		t.Fatalf("L in normal mode ended on %q", v.viewTabs().Active)
	}
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "h", Shift: true}); !changed || v.viewTabs().Active != "browse" || v.focus != 2 {
		t.Fatalf("H in normal mode ended on %q focus=%d", v.viewTabs().Active, v.focus)
	}
	v.focus, v.vimInsert = 0, true
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "l", Shift: true}); changed {
		t.Fatal("L switched tabs while typing")
	}
	v.vimInsert = false
	v.focus = 2
	v.browseWrite = &browseWriteState{Mode: "insert"}
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "l", Shift: true}); changed {
		t.Fatal("L fired with a write form open")
	}
}

func TestGlobalNavigationShortcuts(t *testing.T) {
	ctx := context.Background()
	var requests []ConnectionRequest
	v := newViewer(Snapshot{
		Schema: []SchemaItem{{Name: "items", Kind: "table"}},
		Browse: func(context.Context, SchemaItem, sharedsql.BrowseOptions) (Snapshot, bool, error) {
			return Snapshot{}, false, nil
		},
		ConnectionRequest: func(_ context.Context, request ConnectionRequest) {
			requests = append(requests, request)
		},
	})
	defer v.stop()
	v.inspect = func(context.Context, SchemaItem, SchemaSection) (SchemaInspection, error) {
		return SchemaInspection{}, nil
	}
	v.targetOpen, v.targetItem = true, v.snapshot.Schema[0]
	v.inspectOpen, v.inspectItem, v.inspectSection = true, 0, SchemaColumns
	v.browseOpen, v.browseView = true, true
	v.focus = 0
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "1", Alt: true}); !changed || v.focus != 1 {
		t.Fatalf("Alt+1 focus = %d, changed=%t", v.focus, changed)
	}
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "2", Alt: true}); !changed || v.focus != 2 {
		t.Fatalf("Alt+2 focus = %d, changed=%t", v.focus, changed)
	}
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "3", Alt: true}); !changed || v.focus != 3 {
		t.Fatalf("Alt+3 focus = %d, changed=%t", v.focus, changed)
	}
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "o", Ctrl: true}); !changed {
		t.Fatal("Ctrl+O was ignored")
	}
	if len(requests) != 1 || requests[0].Action != "open" {
		t.Fatalf("Ctrl+O request = %#v", requests)
	}
	v.browseView, v.results, v.logView = true, false, false
	v.inspectOpen, v.inspectItem, v.inspectSection = true, 0, SchemaColumns
	v.focus = 0
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "l", Alt: true}); !changed || v.viewTabs().Active != string(SchemaColumns) {
		t.Fatalf("Alt+L active = %q, changed=%t", v.viewTabs().Active, changed)
	}
	v.focus = 0
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "h", Alt: true}); !changed || v.viewTabs().Active != "browse" {
		t.Fatalf("Alt+H active = %q, changed=%t", v.viewTabs().Active, changed)
	}
	rendered := fmt.Sprintf("%#v", v.helpOverlay())
	if !strings.Contains(rendered, "Alt+H / Alt+L") || !strings.Contains(rendered, "Ctrl+O") {
		t.Fatal("workspace help is missing global shortcuts")
	}
	if strings.Contains(rendered, "edit profile") {
		t.Fatal("workspace help still shows connection-only guidance")
	}
	v.snapshot.Connection = &ConnectionSnapshot{Open: true, Fields: []ConnectionField{{Key: "name", Label: "Name"}}}
	rendered = fmt.Sprintf("%#v", v.helpOverlay())
	if !strings.Contains(rendered, "edit profile") || strings.Contains(rendered, "command palette") {
		t.Fatal("connection help mixed workspace guidance or omitted connection keys")
	}
}

func TestBrowseSupersededPageAndIndependentResults(t *testing.T) {
	ctx := context.Background()
	firstStarted, releaseFirst := make(chan struct{}), make(chan struct{})
	v := newViewer(Snapshot{
		Schema:    []SchemaItem{{Name: "items", Kind: "table"}},
		Statement: "draft",
		Columns:   []string{"query"},
		Rows:      [][]string{{"preserved"}},
		Browse: func(_ context.Context, _ SchemaItem, options sharedsql.BrowseOptions) (Snapshot, bool, error) {
			if options.Limit != browsePageSize {
				return Snapshot{}, false, fmt.Errorf("limit = %d", options.Limit)
			}
			if options.Offset == 0 {
				close(firstStarted)
				<-releaseFirst
				return Snapshot{Rows: [][]string{{"stale"}}}, false, nil
			}
			return Snapshot{Columns: []string{"browse"}, Rows: [][]string{{"new"}}}, true, nil
		},
	})
	if !v.startBrowse(ctx) {
		t.Fatal("browse did not open")
	}
	<-firstStarted
	v.loadBrowse(ctx, browsePageSize)
	v.finishBrowse(<-v.browseDone)
	close(releaseFirst)
	v.stop()
	if v.browseSnapshot.Rows[0][0] != "new" || v.snapshot.Rows[0][0] != "preserved" || string(v.draft) != "draft" {
		t.Fatalf("browse %#v query %#v draft %q", v.browseSnapshot.Rows, v.snapshot.Rows, string(v.draft))
	}
}

func TestBrowseFilterPagingRetryAndReset(t *testing.T) {
	ctx := context.Background()
	requests := make(chan sharedsql.BrowseOptions, 16)
	fail := false
	v := newViewer(Snapshot{
		Schema:    []SchemaItem{{Name: "one", Kind: "table"}, {Name: "two", Kind: "table"}},
		Statement: "draft",
		Browse: func(_ context.Context, _ SchemaItem, options sharedsql.BrowseOptions) (Snapshot, bool, error) {
			requests <- options
			if fail {
				return Snapshot{}, false, errors.New("unsupported operator")
			}
			return Snapshot{Columns: []string{"id", "name"}, Rows: [][]string{{"1", "x"}}}, true, nil
		},
	})
	defer v.stop()
	v.insert("!")
	action := func(id string) {
		t.Helper()
		if changed, _ := v.input(ctx, nil, &tern.Action{ID: "main.browse." + id}); !changed {
			t.Fatalf("action %s ignored", id)
		}
	}
	check := func(offset int, filter *sharedsql.BrowseFilter, sort bool) {
		t.Helper()
		options := <-requests
		if options.Offset != offset || (filter == nil && len(options.Filters) != 0) || (filter != nil && (len(options.Filters) != 1 || options.Filters[0] != *filter)) {
			t.Fatalf("unexpected options: %#v", options)
		}
		if sort && !slices.Equal(options.Sorts, []sharedsql.BrowseSort{{Column: "id"}}) {
			t.Fatalf("sort lost: %#v", options)
		}
		v.finishBrowse(<-v.browseDone)
	}
	v.startBrowse(ctx)
	check(0, nil, false)
	action("sort")
	check(0, nil, true)
	v.browseCol = 1
	v.input(ctx, nil, &tern.Select{ID: "main.browse.filter-operator", Item: "="})
	action("filter-apply")
	filter := &sharedsql.BrowseFilter{Column: "name", Operator: sharedsql.BrowseFilterEqual, Value: ""}
	check(0, filter, true)
	action("next")
	check(browsePageSize, filter, true)
	fail = true
	action("next")
	check(2*browsePageSize, filter, true)
	if v.browseErr == nil || !strings.Contains(v.browseErr.Error(), "unsupported") {
		t.Fatal("browse error not retained")
	}
	fail = false
	action("retry")
	check(2*browsePageSize, filter, true)
	action("filter-clear")
	check(0, nil, true)
	v.schemaRow = 1
	v.startBrowse(ctx)
	check(0, nil, false)
	if string(v.draft) != "draft!" || !v.undoEdit() || string(v.draft) != "draft" {
		t.Fatal("filter disturbed query draft or undo")
	}
}

func TestSnapshotUpdatePreservesInteractionAndRemapsSchema(t *testing.T) {
	first := SchemaItem{Name: "first", Database: "db", Kind: "table"}
	second := SchemaItem{Name: "second", Database: "db", Kind: "table"}
	v := newViewer(Snapshot{Statement: "draft", Schema: []SchemaItem{first, second}, Columns: []string{"a", "b"}, Rows: [][]string{{"a", "b"}, {"c", "d"}}})
	v.schemaRow, v.inspectItem, v.inspectOpen = 1, 1, true
	v.cursor, v.anchor, v.selecting = 2, 1, true
	v.browseView, v.browseOpen, v.browseItem = true, true, second
	v.browseRow, v.browseCol, v.browseOffset = 3, 1, 100
	v.resultRow, v.resultCol, v.logRow = 1, 1, 1
	v.updateSnapshot(Snapshot{Statement: "remote", Schema: []SchemaItem{second, first}, Columns: []string{"a"}, Rows: [][]string{{"updated"}}, Status: "updated"})
	if string(v.draft) != "draft" || v.cursor != 2 || v.anchor != 1 || !v.selecting {
		t.Fatal("snapshot update changed editor state")
	}
	if v.schemaRow != 0 || !v.inspectOpen || v.inspectItem != 0 {
		t.Fatal("schema selection or inspection was not remapped")
	}
	if !v.browseView || !v.browseOpen || v.browseItem != second || v.browseRow != 3 || v.browseCol != 1 || v.browseOffset != 100 {
		t.Fatal("snapshot update changed browse state")
	}
	if v.resultRow != 0 || v.resultCol != 0 || v.logRow != 0 || v.snapshot.Rows[0][0] != "updated" {
		t.Fatal("updated results or selection bounds incorrect")
	}
	v.updateSnapshot(Snapshot{Schema: []SchemaItem{first}})
	if v.inspectOpen {
		t.Fatal("inspection of removed schema item remained open")
	}
}

func TestSnapshotRevisionOrdersUpdatesAndQueryCompletion(t *testing.T) {
	v := newViewer(Snapshot{Revision: 5, Status: "new", Rows: [][]string{{"new"}}, History: []string{"new"}})
	v.updateSnapshot(Snapshot{Revision: 4, Status: "old", Rows: [][]string{{"old"}}})
	if v.snapshot.Status != "new" {
		t.Fatal("older update replaced snapshot")
	}
	v.cancel = func() {}
	v.done = make(chan queryResult, 1)
	v.finish(queryResult{snapshot: Snapshot{Revision: 4, Status: "old", Rows: [][]string{{"old"}}, History: []string{"old"}}})
	if v.snapshot.Status != "new" || v.snapshot.Rows[0][0] != "new" || v.snapshot.History[0] != "new" || !v.results {
		t.Fatal("older successful query replaced newer snapshot")
	}
	v.cancel = func() {}
	v.done = make(chan queryResult, 1)
	v.finish(queryResult{snapshot: Snapshot{Revision: 3}, err: ErrConfirmationRequired, statement: "delete"})
	if v.confirm != "delete" || v.snapshot.Revision != 5 {
		t.Fatal("stale confirmation was not processed independently of snapshot")
	}
	v.cancel = func() {}
	v.done = make(chan queryResult, 1)
	v.finish(queryResult{snapshot: Snapshot{Revision: 3}, err: errors.New("query failed")})
	if v.message != "query failed" || v.snapshot.Revision != 5 {
		t.Fatal("stale query error was not processed independently of snapshot")
	}
	v.updateSnapshot(Snapshot{Revision: 6, Status: "newer"})
	if v.snapshot.Status != "newer" {
		t.Fatal("newer update was ignored")
	}
}

func TestLiveQueryLogSelectionAndStaleActions(t *testing.T) {
	ctx := context.Background()
	old := QueryLogEntry{Statement: "SELECT old", Replayable: true, DirectReplay: true}
	added := QueryLogEntry{Statement: "DELETE new", Replayable: true, DirectReplay: true}
	v := newViewer(Snapshot{Revision: 1, QueryLog: []QueryLogEntry{old}})
	v.logView, v.focus = true, 3
	staleRun := &tern.Action{ID: "main.query-log." + logActionKey("replay", v.logGeneration, 0)}
	staleSelect := &tern.Select{ID: "main.query-log.list", Item: "main.query-log.list." + logActionKey("item", v.logGeneration, 0)}
	v.updateSnapshot(Snapshot{Revision: 2, QueryLog: []QueryLogEntry{added, old}})
	if v.logRow != 1 {
		t.Fatal("prepended entry changed selected query")
	}
	calls := make(chan string, 1)
	query := func(_ context.Context, statement string, _ bool) (Snapshot, error) {
		calls <- statement
		return Snapshot{Revision: 2, QueryLog: []QueryLogEntry{added, old}}, nil
	}
	if changed, _ := v.input(ctx, query, staleRun); changed {
		t.Fatal("stale replay was accepted")
	}
	if changed, _ := v.input(ctx, query, staleSelect); changed || v.logRow != 1 {
		t.Fatal("stale selection was accepted")
	}
	action := &tern.Action{ID: "main.query-log." + logActionKey("replay", v.logGeneration, v.logRow)}
	if changed, _ := v.input(ctx, query, action); !changed {
		t.Fatal("current replay was rejected")
	}
	if got := <-calls; got != old.Statement {
		t.Fatalf("replayed %q", got)
	}
	v.finish(<-v.done)
	v.logView, v.focus = true, 3
	v.updateSnapshot(Snapshot{Revision: 3, QueryLog: []QueryLogEntry{added}})
	if v.logRow != -1 {
		t.Fatal("removed entry silently selected a different query")
	}
	if changed, _ := v.input(ctx, query, action); changed || v.key(tern.Key{Name: "enter"}) {
		t.Fatal("removed entry could still be replayed or loaded")
	}
	v.key(tern.Key{Name: "down"})
	if v.logRow != 0 {
		t.Fatal("could not select remaining query")
	}
}

func TestQueryLogDirectReplayRequiresKnownMatchingTarget(t *testing.T) {
	v := newViewer(Snapshot{QueryLog: []QueryLogEntry{{Statement: "DELETE FROM items", Replayable: true}}})
	v.logView, v.focus = true, 3
	action := &tern.Action{ID: "main.query-log." + logActionKey("replay", v.logGeneration, 0)}
	if changed, _ := v.input(context.Background(), nil, action); changed || v.cancel != nil {
		t.Fatal("replayed an entry with an unknown execution target")
	}
	for _, child := range nativeLogActions(v) {
		if button, ok := child.(ui.Button); ok && button.Text == "Run" {
			t.Fatal("offered direct replay for an unknown target")
		}
	}
	if !v.loadLogQuery() || string(v.draft) != "DELETE FROM items" {
		t.Fatal("safe manual review of logged statement unavailable")
	}
}

func TestBrowseKeyboardDatabasePaging(t *testing.T) {
	ctx := context.Background()
	requests := make(chan sharedsql.BrowseOptions, 4)
	v := newViewer(Snapshot{
		Schema: []SchemaItem{{Name: "items", Kind: "table"}},
		Browse: func(_ context.Context, _ SchemaItem, options sharedsql.BrowseOptions) (Snapshot, bool, error) {
			requests <- options
			return Snapshot{Columns: []string{"id", "name"}, Rows: [][]string{{"1", "one"}, {"2", "two"}}}, options.Offset == 0, nil
		},
	})
	defer v.stop()
	v.startBrowse(ctx)
	<-requests
	v.finishBrowse(<-v.browseDone)
	v.browseCol = 1
	v.browseSort = &sharedsql.BrowseSort{Column: "id", Descending: true}
	v.browseFilters = []sharedsql.BrowseFilter{{Column: "name", Operator: sharedsql.BrowseFilterEqual, Value: "one"}}
	key := func(name string, ctrl bool) bool {
		t.Helper()
		changed, _ := v.input(ctx, nil, tern.Key{Name: name, Ctrl: ctrl})
		return changed
	}
	if key("page_up", true) {
		t.Fatal("previous page accepted at first page")
	}
	key("page_down", false)
	if v.browseRow != 1 || v.browseOffset != 0 {
		t.Fatal("ordinary Page Down did not stay within database page")
	}
	if !key("page_down", true) || v.browseOffset != browsePageSize || v.browseRow != 0 {
		t.Fatal("Ctrl+Page Down did not request next database page")
	}
	if key("page_up", true) {
		t.Fatal("paging accepted while request is loading")
	}
	opts := <-requests
	if opts.Offset != browsePageSize || !slices.Equal(opts.Sorts, []sharedsql.BrowseSort{*v.browseSort}) || !slices.Equal(opts.Filters, v.browseFilters) {
		t.Fatalf("next page options = %#v", opts)
	}
	v.finishBrowse(<-v.browseDone)
	if v.browseCol != 1 || key("page_down", true) {
		t.Fatal("column lost or next page accepted at last page")
	}
	v.focus = 6
	if key("page_up", true) || v.browseOffset != browsePageSize {
		t.Fatal("paging intercepted while full value has focus")
	}
	v.focus = 2
	if !key("page_up", true) {
		t.Fatal("previous page ignored")
	}
	opts = <-requests
	if opts.Offset != 0 || !slices.Equal(opts.Filters, v.browseFilters) || !slices.Equal(opts.Sorts, []sharedsql.BrowseSort{*v.browseSort}) {
		t.Fatalf("previous page options = %#v", opts)
	}
	v.finishBrowse(<-v.browseDone)
}

func TestBrowseFiltersCombineReplaceAndRemove(t *testing.T) {
	ctx := context.Background()
	requests := make(chan sharedsql.BrowseOptions, 10)
	v := newViewer(Snapshot{
		Schema: []SchemaItem{{Name: "items", Kind: "table"}},
		Browse: func(_ context.Context, _ SchemaItem, options sharedsql.BrowseOptions) (Snapshot, bool, error) {
			requests <- options
			return Snapshot{Columns: []string{"id", "name"}, Rows: [][]string{{"1", "one"}}}, true, nil
		},
	})
	defer v.stop()
	check := func(want []sharedsql.BrowseFilter, offset int) {
		t.Helper()
		got := <-requests
		if got.Offset != offset || !slices.Equal(got.Filters, want) {
			t.Fatalf("request = %#v, want filters %#v offset %d", got, want, offset)
		}
		v.finishBrowse(<-v.browseDone)
	}
	v.startBrowse(ctx)
	check(nil, 0)
	first := sharedsql.BrowseFilter{Column: "id", Operator: sharedsql.BrowseFilterEqual, Value: "1"}
	second := sharedsql.BrowseFilter{Column: "name", Operator: sharedsql.BrowseFilterLike, Value: "one"}
	v.browseFilterOperator, v.browseFilterValue = first.Operator, []rune(first.Value)
	v.applyBrowseFilter(ctx)
	check([]sharedsql.BrowseFilter{first}, 0)
	v.browseCol = 1
	v.browseFilterOperator, v.browseFilterValue = second.Operator, []rune(second.Value)
	v.applyBrowseFilter(ctx)
	check([]sharedsql.BrowseFilter{first, second}, 0)
	v.loadBrowse(ctx, browsePageSize)
	check([]sharedsql.BrowseFilter{first, second}, browsePageSize)
	second.Value = "two"
	v.browseFilterValue = []rune(second.Value)
	v.applyBrowseFilter(ctx)
	check([]sharedsql.BrowseFilter{first, second}, 0)
	v.input(ctx, nil, &tern.Action{ID: "main.browse.filter-clear-column"})
	check([]sharedsql.BrowseFilter{first}, 0)
	v.input(ctx, nil, &tern.Action{ID: "main.browse.filter-clear"})
	check(nil, 0)
}

func TestBrowseRemoveFilterWhenResultHasNoColumns(t *testing.T) {
	ctx := context.Background()
	requests := make(chan sharedsql.BrowseOptions, 3)
	v := newViewer(Snapshot{
		Schema: []SchemaItem{{Name: "items", Kind: "collection"}},
		Browse: func(_ context.Context, _ SchemaItem, options sharedsql.BrowseOptions) (Snapshot, bool, error) {
			requests <- options
			if len(options.Filters) > 0 {
				return Snapshot{}, false, nil
			}
			return Snapshot{Columns: []string{"name", "category"}, Rows: [][]string{{"one", "a"}}}, false, nil
		},
	})
	defer v.stop()
	v.startBrowse(ctx)
	<-requests
	v.finishBrowse(<-v.browseDone)
	v.applyBrowseFilter(ctx)
	<-requests
	v.finishBrowse(<-v.browseDone)
	if !slices.Equal(v.browseColumns, []string{"name", "category"}) {
		t.Fatalf("lost filterable columns after empty result: %v", v.browseColumns)
	}
	v.input(ctx, nil, &tern.Action{ID: "main.browse.results.nextcol"})
	if v.browseCol != 1 {
		t.Fatal("cannot select another known column after empty result")
	}
	v.input(ctx, nil, &tern.Action{ID: "main.browse.results.prevcol"})
	v.browseFilterOperator, v.browseFilterValue = sharedsql.BrowseFilterEqual, []rune("two")
	if !v.applyBrowseFilter(ctx) {
		t.Fatal("cannot replace filter after empty result")
	}
	if got := <-requests; len(got.Filters) != 1 || got.Filters[0].Value != "two" {
		t.Fatalf("filter not replaced: %#v", got.Filters)
	}
	v.finishBrowse(<-v.browseDone)
	if changed, _ := v.input(ctx, nil, &tern.Action{ID: "main.browse.filter-0.remove"}); !changed {
		t.Fatal("cannot remove filter after empty result")
	}
	if got := <-requests; len(got.Filters) != 0 {
		t.Fatalf("filter still applied: %#v", got.Filters)
	}
	v.finishBrowse(<-v.browseDone)
	if len(v.browseSnapshot.Rows) != 1 {
		t.Fatal("rows not restored")
	}
}

func TestBrowseFilterUnicodeNullAndStale(t *testing.T) {
	ctx := context.Background()
	requests := make(chan sharedsql.BrowseOptions, 8)
	started, release := make(chan struct{}), make(chan struct{})
	v := newViewer(Snapshot{
		Schema: []SchemaItem{{Name: "items", Kind: "table"}},
		Browse: func(ctx context.Context, _ SchemaItem, options sharedsql.BrowseOptions) (Snapshot, bool, error) {
			requests <- options
			if len(options.Filters) > 0 && options.Filters[0].Operator == sharedsql.BrowseFilterEqual {
				close(started)
				<-ctx.Done()
				<-release
				return Snapshot{Columns: []string{"stale"}}, false, nil
			}
			return Snapshot{Columns: []string{"name"}}, false, nil
		},
	})
	defer v.stop()
	v.startBrowse(ctx)
	<-requests
	v.finishBrowse(<-v.browseDone)
	v.input(ctx, nil, &tern.Focus{ID: "main.browse.filter-value"})
	edit := &tern.Edit{ID: "main.browse.filter-value", Len: 0, From: 0, To: 0, Text: "😀é", Cursor: 3}
	if changed, _ := v.input(ctx, nil, edit); !changed || string(v.browseFilterValue) != "😀é" || v.browseFilterCursor != 2 {
		t.Fatal("Unicode edit failed")
	}
	if changed, _ := v.input(ctx, nil, &tern.Edit{ID: edit.ID, Len: 3, From: 1, To: 1, Text: "x", Cursor: 2}); changed {
		t.Fatal("accepted edit inside surrogate pair")
	}
	v.input(ctx, nil, &tern.Select{ID: "main.browse.filter-operator", Item: "="})
	v.input(ctx, nil, &tern.Action{ID: "main.browse.filter-apply"})
	first := <-requests
	if first.Filters[0].Value != "😀é" {
		t.Fatalf("filter = %#v", first.Filters)
	}
	<-started
	v.input(ctx, nil, &tern.Select{ID: "main.browse.filter-operator", Item: "IS NULL"})
	v.input(ctx, nil, &tern.Action{ID: "main.browse.filter-apply"})
	second := <-requests
	if second.Filters[0] != (sharedsql.BrowseFilter{Column: "name", Operator: sharedsql.BrowseFilterIsNull}) {
		t.Fatalf("null filter = %#v", second.Filters)
	}
	v.finishBrowse(<-v.browseDone)
	close(release)
	v.browseWorkers.Wait()
	if !slices.Equal(v.browseSnapshot.Columns, []string{"name"}) {
		t.Fatal("stale result replaced current result")
	}
	v.input(ctx, nil, &tern.Select{ID: "main.browse.filter-operator", Item: "IS NOT NULL"})
	v.input(ctx, nil, &tern.Action{ID: "main.browse.filter-apply"})
	third := <-requests
	if third.Filters[0] != (sharedsql.BrowseFilter{Column: "name", Operator: sharedsql.BrowseFilterIsNotNull}) {
		t.Fatalf("not null filter = %#v", third.Filters)
	}
	v.finishBrowse(<-v.browseDone)
}

func TestBrowseFilterClearCancelsAndRetryRetainsFilter(t *testing.T) {
	ctx := context.Background()
	requests := make(chan sharedsql.BrowseOptions, 8)
	cancelled := make(chan struct{}, 1)
	v := newViewer(Snapshot{
		Schema: []SchemaItem{{Name: "items", Kind: "table"}},
		Browse: func(ctx context.Context, _ SchemaItem, options sharedsql.BrowseOptions) (Snapshot, bool, error) {
			requests <- options
			if len(options.Filters) != 0 {
				<-ctx.Done()
				cancelled <- struct{}{}
				return Snapshot{}, false, ctx.Err()
			}
			return Snapshot{Columns: []string{"id"}}, false, nil
		},
	})
	defer v.stop()
	v.startBrowse(ctx)
	<-requests
	v.finishBrowse(<-v.browseDone)
	v.input(ctx, nil, &tern.Action{ID: "main.browse.filter-apply"})
	<-requests
	v.input(ctx, nil, &tern.Action{ID: "main.browse.cancel"})
	<-cancelled
	if !errors.Is(v.browseErr, context.Canceled) || len(v.browseFilters) == 0 {
		t.Fatal("cancel lost filter or error")
	}
	v.input(ctx, nil, &tern.Action{ID: "main.browse.retry"})
	retry := <-requests
	if len(retry.Filters) != 1 || retry.Filters[0].Column != "id" {
		t.Fatalf("retry lost filter: %#v", retry)
	}
	v.input(ctx, nil, &tern.Action{ID: "main.browse.filter-clear"})
	<-cancelled
	clear := <-requests
	if len(clear.Filters) != 0 || clear.Offset != 0 {
		t.Fatalf("clear request: %#v", clear)
	}
	v.finishBrowse(<-v.browseDone)
}

func TestBrowseSortCycleAndPaging(t *testing.T) {
	ctx := context.Background()
	requests := make(chan sharedsql.BrowseOptions, 16)
	v := newViewer(Snapshot{
		Schema: []SchemaItem{{Name: "one", Kind: "table"}, {Name: "two", Kind: "table"}},
		Browse: func(_ context.Context, _ SchemaItem, options sharedsql.BrowseOptions) (Snapshot, bool, error) {
			requests <- options
			return Snapshot{Columns: []string{"id", "name"}, Rows: [][]string{{"1", "a"}}}, true, nil
		},
	})
	defer v.stop()
	check := func(offset int, columns []string, sorts []sharedsql.BrowseSort) {
		t.Helper()
		options := <-requests
		if options.Offset != offset || options.Limit != browsePageSize || !slices.Equal(options.Columns, columns) || !slices.Equal(options.Sorts, sorts) {
			t.Fatalf("options = %#v; want offset %d columns %v sorts %v", options, offset, columns, sorts)
		}
		v.finishBrowse(<-v.browseDone)
	}
	action := func(id string) {
		t.Helper()
		if changed, _ := v.input(ctx, nil, &tern.Action{ID: "main.browse." + id}); !changed {
			t.Fatalf("action %s ignored", id)
		}
	}
	v.startBrowse(ctx)
	check(0, nil, nil)
	action("next")
	check(browsePageSize, []string{"id", "name"}, nil)
	action("sort")
	check(0, []string{"id", "name"}, []sharedsql.BrowseSort{{Column: "id"}})
	action("sort")
	check(0, []string{"id", "name"}, []sharedsql.BrowseSort{{Column: "id", Descending: true}})
	action("next")
	check(browsePageSize, []string{"id", "name"}, []sharedsql.BrowseSort{{Column: "id", Descending: true}})
	action("previous")
	check(0, []string{"id", "name"}, []sharedsql.BrowseSort{{Column: "id", Descending: true}})
	action("sort")
	check(0, []string{"id", "name"}, nil)
	v.browseCol = 1
	action("sort")
	check(0, []string{"id", "name"}, []sharedsql.BrowseSort{{Column: "name"}})
	v.browseCol = 0
	action("sort")
	check(0, []string{"id", "name"}, []sharedsql.BrowseSort{{Column: "id"}})
	v.schemaRow = 1
	v.startBrowse(ctx)
	check(0, nil, nil)
}

func TestBrowseSortAfterEmptyResultWithoutMetadata(t *testing.T) {
	ctx := context.Background()
	requests := make(chan sharedsql.BrowseOptions, 4)
	v := newViewer(Snapshot{
		Schema: []SchemaItem{{Name: "items", Kind: "collection"}},
		Browse: func(_ context.Context, _ SchemaItem, options sharedsql.BrowseOptions) (Snapshot, bool, error) {
			requests <- options
			if len(options.Filters) != 0 {
				return Snapshot{}, false, nil
			}
			return Snapshot{Columns: []string{"name", "category"}}, false, nil
		},
	})
	defer v.stop()
	v.startBrowse(ctx)
	<-requests
	v.finishBrowse(<-v.browseDone)
	v.applyBrowseFilter(ctx)
	<-requests
	v.finishBrowse(<-v.browseDone)
	v.input(ctx, nil, &tern.Action{ID: "main.browse.results.nextcol"})
	if changed, _ := v.input(ctx, nil, &tern.Action{ID: "main.browse.sort"}); !changed {
		t.Fatal("cannot sort known column after empty result")
	}
	options := <-requests
	if !slices.Equal(options.Sorts, []sharedsql.BrowseSort{{Column: "category"}}) || len(options.Filters) != 1 {
		t.Fatalf("sort lost column or filter: %#v", options)
	}
	v.finishBrowse(<-v.browseDone)
	if changed, _ := v.input(ctx, nil, &tern.Action{ID: "main.browse.filter-clear"}); !changed {
		t.Fatal("cannot clear filter")
	}
	options = <-requests
	if !slices.Equal(options.Sorts, []sharedsql.BrowseSort{{Column: "category"}}) || len(options.Filters) != 0 {
		t.Fatalf("sort not preserved after clearing filter: %#v", options)
	}
	v.finishBrowse(<-v.browseDone)
}

func TestBrowseRetryPreservesColumnsAndSort(t *testing.T) {
	ctx := context.Background()
	requests := make(chan sharedsql.BrowseOptions, 4)
	count := 0
	v := newViewer(Snapshot{
		Schema: []SchemaItem{{Name: "items", Kind: "table"}},
		Browse: func(_ context.Context, _ SchemaItem, options sharedsql.BrowseOptions) (Snapshot, bool, error) {
			requests <- options
			count++
			if count == 3 {
				return Snapshot{}, false, errors.New("page failed")
			}
			return Snapshot{Columns: []string{"id"}}, true, nil
		},
	})
	defer v.stop()
	v.startBrowse(ctx)
	<-requests
	v.finishBrowse(<-v.browseDone)
	v.input(ctx, nil, &tern.Action{ID: "main.browse.sort"})
	<-requests
	v.finishBrowse(<-v.browseDone)
	v.input(ctx, nil, &tern.Action{ID: "main.browse.next"})
	<-requests
	v.finishBrowse(<-v.browseDone)
	v.input(ctx, nil, &tern.Action{ID: "main.browse.retry"})
	options := <-requests
	if options.Offset != browsePageSize || !slices.Equal(options.Columns, []string{"id"}) || !slices.Equal(options.Sorts, []sharedsql.BrowseSort{{Column: "id"}}) {
		t.Fatalf("retry options = %#v", options)
	}
	v.finishBrowse(<-v.browseDone)
}

func TestBrowseSortIgnoredWhileLoadingOrWithoutColumns(t *testing.T) {
	ctx := context.Background()
	release := make(chan struct{})
	v := newViewer(Snapshot{
		Schema: []SchemaItem{{Name: "items", Kind: "table"}},
		Browse: func(_ context.Context, _ SchemaItem, _ sharedsql.BrowseOptions) (Snapshot, bool, error) {
			<-release
			return Snapshot{}, false, nil
		},
	})
	defer v.stop()
	v.startBrowse(ctx)
	if changed, _ := v.input(ctx, nil, &tern.Action{ID: "main.browse.sort"}); changed {
		t.Fatal("sort accepted while loading")
	}
	close(release)
	v.finishBrowse(<-v.browseDone)
	if changed, _ := v.input(ctx, nil, &tern.Action{ID: "main.browse.sort"}); changed {
		t.Fatal("sort accepted without columns")
	}
}

func TestBrowseSelectionChangeCancelsRequest(t *testing.T) {
	started := make(chan struct{})
	v := newViewer(Snapshot{
		Schema: []SchemaItem{{Name: "one", Kind: "table"}, {Name: "two", Kind: "table"}},
		Browse: func(ctx context.Context, _ SchemaItem, _ sharedsql.BrowseOptions) (Snapshot, bool, error) {
			close(started)
			<-ctx.Done()
			return Snapshot{}, false, ctx.Err()
		},
	})
	v.startBrowse(context.Background())
	<-started
	v.input(context.Background(), nil, &tern.Select{ID: "main.tabs", Item: "schema"})
	v.input(context.Background(), nil, &tern.Select{ID: "main.schema", Item: "main.schema.item1"})
	if v.browseOpen || v.browseDone != nil {
		t.Fatal("selection change retained browse request")
	}
	v.stop()
}

func TestExplainLoadsAndRunsWithoutLosingDraft(t *testing.T) {
	ctx := context.Background()
	var gotStatement, gotMode string
	v := newViewer(Snapshot{
		Statement: "draft",
		QueryLog:  []QueryLogEntry{{Statement: "SELECT 1", Replayable: true}, {Statement: "secret", Replayable: false}},
		ExplainOptions: func(statement string) []sharedsql.ExplainMode {
			if statement == "SELECT 1" {
				return []sharedsql.ExplainMode{{ID: "plan", Label: "EXPLAIN"}, {ID: "query-plan", Label: "EXPLAIN QUERY PLAN"}}
			}
			return nil
		},
		Explain: func(_ context.Context, statement, mode string) (Snapshot, error) {
			gotStatement, gotMode = statement, mode
			plan := sharedsql.ExplainPlan{
				Statement: "EXPLAIN QUERY PLAN " + statement, Mode: mode, RawFormat: "text", Raw: "QUERY PLAN\nSCAN t",
				Nodes: []sharedsql.ExplainNode{{
					NodeType: "SCAN t", Category: sharedsql.ExplainCategoryTableScan,
				}},
			}
			return Snapshot{ExplainPlan: &plan}, nil
		},
	})
	defer v.stop()
	v.insert("!")
	if got := string(v.draft); got != "draft!" {
		t.Fatalf("draft = %q", got)
	}
	v.logView, v.logRow = true, 1
	v.input(ctx, nil, &tern.Action{ID: "main.query-log." + logActionKey("explain", v.logGeneration, v.logRow)})
	if len(v.explainChoices) != 0 {
		t.Fatal("non-replayable log entry was explainable")
	}
	v.logRow = 0
	v.input(ctx, nil, &tern.Action{ID: "main.query-log." + logActionKey("explain", v.logGeneration, v.logRow)})
	if len(v.explainChoices) != 2 {
		t.Fatalf("explain choices = %#v", v.explainChoices)
	}
	v.input(ctx, nil, &tern.Action{ID: "layer.explain-picker.option-1"})
	if v.done == nil {
		t.Fatal("explain request did not start")
	}
	v.finish(<-v.done)
	if gotStatement != "SELECT 1" || gotMode != "query-plan" {
		t.Fatalf("explain called with statement=%q mode=%q", gotStatement, gotMode)
	}
	if got := string(v.draft); got != "draft!" {
		t.Fatalf("explain overwrote draft: %q", got)
	}
	if !v.results || v.snapshot.ExplainPlan == nil || !v.planActive() {
		t.Fatalf("plan not displayed: results=%t plan=%t active=%t", v.results, v.snapshot.ExplainPlan != nil, v.planActive())
	}
	if text := tern.Plain(v.view(), 100); !strings.Contains(text, "Plan") || !strings.Contains(text, "SCAN t") {
		t.Fatalf("plan view missing content:\n%s", text)
	}
}

func TestResultGridSelectionAndValues(t *testing.T) {
	rows := make([][]string, 45)
	nulls := make([][]bool, len(rows))
	for i := range rows {
		rows[i] = []string{fmt.Sprint(i), "", "NULL", "last"}
		nulls[i] = []bool{false, i == 22, false, false}
	}
	v := newViewer(Snapshot{Columns: []string{"name", "", "name", "last"}, Rows: rows, Nulls: nulls})
	v.focus, v.results = 2, true
	grid := resultGrid(v.snapshot, v.resultRow, v.resultCol, 0)
	table := grid.Children[0].(el.Table)
	body := table.Children[1].(el.Tbody)
	if want := min(resultPageRows, len(rows)); len(body.Children) != want {
		t.Fatalf("visible row count = %d, want %d", len(body.Children), want)
	}
	first := body.Children[0].(el.Tr).Children
	if first[0].(el.Td).Text != "1" {
		t.Fatalf("row number = %q", first[0].(el.Td).Text)
	}
	if first[1].(el.Td).Attrs["aria-selected"] != true {
		t.Fatalf("selected first cell = %#v", first[1])
	}
	v.input(context.Background(), nil, &tern.Action{ID: "main.results.table.cell-4-1", Act: "select-cell"})
	if v.resultRow != 4 || v.resultCol != 1 || v.focus != 2 {
		t.Fatalf("cell click selected (%d,%d) focus %d", v.resultRow, v.resultCol, v.focus)
	}
	grid = resultGrid(v.snapshot, v.resultRow, v.resultCol, 0)
	body = grid.Children[0].(el.Table).Children[1].(el.Tbody)
	selected := body.Children[4].(el.Tr).Children[1+1].(el.Td)
	if selected.Attrs["aria-selected"] != true {
		t.Fatalf("clicked cell is not selected: %#v", selected)
	}
	v.key(tern.Key{Name: "right"})
	if v.resultCol != 2 {
		t.Fatalf("keyboard column = %d", v.resultCol)
	}
	if got := resultCell(v.snapshot, v.resultRow, v.resultCol); got != "NULL" {
		t.Fatalf("literal value = %q", got)
	}
	v.key(tern.Key{Name: "left"})
	v.key(tern.Key{Name: "up"})
	if v.resultRow != 3 || v.resultCol != 1 {
		t.Fatalf("keyboard moved to (%d,%d)", v.resultRow, v.resultCol)
	}
	if changed, _ := v.input(context.Background(), nil, &tern.Action{ID: "main.results.table.cell-30-0", Act: "select-cell"}); changed {
		t.Fatal("accepted a cell outside the visible page")
	}
	if got := resultCell(Snapshot{Rows: [][]string{{"NULL"}}}, 0, 0); got != "NULL" {
		t.Fatalf("literal value without null metadata = %q", got)
	}
}

func TestResultDetailFocusKeepsGridSelection(t *testing.T) {
	for _, browse := range []bool{false, true} {
		v := newViewer(Snapshot{Columns: []string{"a", "b"}, Rows: [][]string{{"one", "two"}}})
		v.focus, v.results = 2, !browse
		if browse {
			v.browseView = true
			v.browseSnapshot = v.snapshot
			v.browseColumns = v.snapshot.Columns
		}
		id := "main.results.detail"
		if browse {
			id = "main.browse.results.detail"
		}
		for _, event := range []tern.Input{&tern.Action{ID: id, Act: "focus-detail"}, &tern.Focus{ID: id}} {
			v.focus = 2
			v.input(context.Background(), nil, event)
			v.input(context.Background(), nil, tern.Key{Name: "right"})
			if v.focus != 6 || v.resultCol != 0 || v.browseCol != 0 {
				t.Fatalf("browse=%t event=%T: moving in detail changed focus or grid selection", browse, event)
			}
		}
		v.input(context.Background(), nil, tern.Key{Name: "escape"})
		v.input(context.Background(), nil, tern.Key{Name: "right"})
		if !browse && v.resultCol != 1 || browse && v.browseCol != 1 {
			t.Fatalf("browse=%t: grid navigation did not resume", browse)
		}
	}
}

func TestDetailFocusEndsWhenContentChanges(t *testing.T) {
	ctx := context.Background()
	v := newViewer(Snapshot{
		Schema: []SchemaItem{{Name: "items", Kind: "table"}},
		Browse: func(context.Context, SchemaItem, sharedsql.BrowseOptions) (Snapshot, bool, error) {
			return Snapshot{Columns: []string{"name"}}, false, nil
		},
	})
	defer v.stop()
	v.startBrowse(ctx)
	v.finishBrowse(<-v.browseDone)
	v.focus = 6
	v.loadBrowse(ctx, 0)
	if v.focus != 2 {
		t.Fatal("browse reload left focus on removed detail")
	}
	v.finishBrowse(<-v.browseDone)
}

func TestQueryCompletionFocusFollowsVisibleResults(t *testing.T) {
	for _, focus := range []int{0, 1, 2, 3, 4, 5, 6} {
		v := newViewer(Snapshot{})
		v.focus = focus
		v.cancel = func() {}
		v.finish(queryResult{snapshot: Snapshot{
			Columns: []string{"a", "b"}, Rows: [][]string{{"one", "two"}},
		}})
		want := 2
		if focus == 0 {
			want = 0
		}
		if v.focus != want || !v.results {
			t.Fatalf("focus %d: got focus %d, results %t", focus, v.focus, v.results)
		}
		if focus != 0 {
			v.input(context.Background(), nil, tern.Key{Name: "right"})
			if v.resultCol != 1 {
				t.Fatalf("focus %d: result navigation did not resume", focus)
			}
		}
	}
}

func TestEditorUndoUnicodeAndSelection(t *testing.T) {
	ctx := context.Background()
	v := newViewer(Snapshot{Statement: "a😀b", History: []string{"select 1"}})
	v.cursor = 2
	v.input(ctx, nil, &tern.Edit{ID: "dock.editor", From: 1, To: 3, Text: "界x", Len: 4, Cursor: 3})
	if string(v.draft) != "a界xb" {
		t.Fatalf("edit = %q", string(v.draft))
	}
	v.input(ctx, nil, &tern.Undo{ID: "dock.editor"})
	if string(v.draft) != "a😀b" || v.cursor != 2 {
		t.Fatalf("undo = %q at %d", string(v.draft), v.cursor)
	}
	v.input(ctx, nil, tern.Key{Name: "backspace"})
	v.input(ctx, nil, tern.Key{Name: "z", Ctrl: true})
	if string(v.draft) != "a😀b" || v.cursor != 2 {
		t.Fatalf("keyboard undo = %q at %d", string(v.draft), v.cursor)
	}
	v.input(ctx, nil, tern.Key{Text: "!"})
	v.input(ctx, nil, &tern.Action{ID: "dock.actions.undo"})
	if string(v.draft) != "a😀b" {
		t.Fatalf("button undo = %q", string(v.draft))
	}
	v.input(ctx, nil, tern.Key{Text: "!"})
	v.historyMove(true)
	if v.undoEdit() {
		t.Fatal("undo crossed a history change")
	}
}

func TestEditorKeyboardSelectionUnicode(t *testing.T) {
	v := newViewer(Snapshot{Statement: "a😀bc"})
	v.cursor = 3
	v.key(tern.Key{Name: "left", Shift: true})
	v.key(tern.Key{Name: "left", Shift: true})
	editor := nativeEditor(v)
	if editor.Anchor == nil || *editor.Anchor != 4 || *editor.Cursor != 1 {
		t.Fatalf("UTF-16 selection anchor/cursor = %v/%v", editor.Anchor, editor.Cursor)
	}
	v.key(tern.Key{Text: "界"})
	if string(v.draft) != "a界c" || v.cursor != 2 || v.selecting {
		t.Fatalf("replacement = %q at %d", string(v.draft), v.cursor)
	}
	v.undoEdit()
	if string(v.draft) != "a😀bc" || v.cursor != 1 {
		t.Fatalf("undo replacement = %q at %d", string(v.draft), v.cursor)
	}
	v.redoEdit()
	if string(v.draft) != "a界c" {
		t.Fatalf("redo replacement = %q", string(v.draft))
	}
	v.key(tern.Key{Name: "left", Shift: true})
	v.key(tern.Key{Name: "backspace"})
	if string(v.draft) != "ac" {
		t.Fatalf("delete selection = %q", string(v.draft))
	}
	v.undoEdit()
	v.cursor = 2
	v.key(tern.Key{Name: "left", Shift: true})
	v.key(tern.Key{Name: "right"})
	if v.cursor != 2 || v.selecting {
		t.Fatal("right did not collapse selection to its end")
	}
}

func TestEditorWordAndDraftBoundarySelection(t *testing.T) {
	v := newViewer(Snapshot{Statement: "αe\u0301_2, 😀\n終"})
	for _, tc := range []struct {
		key tern.Key
		pos int
	}{
		{tern.Key{Name: "left", Ctrl: true}, 9},
		{tern.Key{Name: "left", Ctrl: true}, 7},
		{tern.Key{Name: "left", Ctrl: true}, 5},
		{tern.Key{Name: "left", Ctrl: true}, 0},
		{tern.Key{Name: "left", Ctrl: true}, 0},
		{tern.Key{Name: "right", Ctrl: true}, 5},
		{tern.Key{Name: "right", Ctrl: true}, 6},
		{tern.Key{Name: "right", Ctrl: true, Shift: true}, 8},
		{tern.Key{Name: "end", Ctrl: true, Shift: true}, 10},
	} {
		if !v.key(tc.key) || v.cursor != tc.pos {
			t.Fatalf("%#v: cursor = %d, want %d", tc.key, v.cursor, tc.pos)
		}
	}
	editor := nativeEditor(v)
	if editor.Anchor == nil || *editor.Anchor != 6 || *editor.Cursor != 11 {
		t.Fatalf("UTF-16 anchor/cursor = %v/%v", editor.Anchor, editor.Cursor)
	}
	v.key(tern.Key{Name: "home", Ctrl: true, Shift: true})
	if from, to := v.selection(); from != 0 || to != 6 {
		t.Fatalf("reverse selection = %d:%d", from, to)
	}
	v.key(tern.Key{Name: "end", Ctrl: true})
	if v.cursor != len(v.draft) || v.selecting {
		t.Fatal("draft end did not clear selection")
	}
	if string(v.draft) != "αe\u0301_2, 😀\n終" || len(v.undo) != 0 {
		t.Fatal("navigation changed draft or undo history")
	}
}

func TestEditorWordNavigationEmptyAndPunctuation(t *testing.T) {
	v := newViewer(Snapshot{})
	for _, name := range []string{"left", "right", "home", "end"} {
		if !v.key(tern.Key{Name: name, Ctrl: true, Shift: true}) || v.cursor != 0 {
			t.Fatalf("empty draft %s: cursor %d", name, v.cursor)
		}
	}
	v = newViewer(Snapshot{Statement: "  !? \n"})
	v.cursor = 0
	v.key(tern.Key{Name: "right", Ctrl: true})
	if v.cursor != 4 {
		t.Fatalf("punctuation run ends at %d", v.cursor)
	}
	v.key(tern.Key{Name: "right", Ctrl: true})
	if v.cursor != 6 {
		t.Fatalf("trailing whitespace ends at %d", v.cursor)
	}
}

func TestEditorVerticalMovementKeepsColumn(t *testing.T) {
	v := newViewer(Snapshot{Statement: "a😀cde\nx\n\nab界de"})
	v.cursor = 4
	for _, tc := range []struct {
		key    tern.Key
		cursor int
	}{
		{tern.Key{Name: "down"}, 7},
		{tern.Key{Name: "down"}, 8},
		{tern.Key{Name: "down"}, 13},
		{tern.Key{Name: "up", Shift: true}, 8},
		{tern.Key{Name: "up", Shift: true}, 7},
		{tern.Key{Name: "up", Shift: true}, 4},
	} {
		v.key(tc.key)
		if v.cursor != tc.cursor {
			t.Fatalf("%#v: cursor = %d, want %d", tc.key, v.cursor, tc.cursor)
		}
	}
	if from, to := v.selection(); from != 4 || to != 13 {
		t.Fatalf("selection = %d:%d, want 4:13", from, to)
	}

	v.key(tern.Key{Name: "down"})
	v.key(tern.Key{Name: "left"})
	v.key(tern.Key{Name: "down"})
	if v.cursor != 8 {
		t.Fatalf("horizontal move did not reset desired column: %d", v.cursor)
	}
	v.key(tern.Key{Name: "down"})
	if v.cursor != 9 {
		t.Fatalf("reset column not retained on next line: %d", v.cursor)
	}
}

func TestEditorVerticalMovementResetsAfterNativeCursorChange(t *testing.T) {
	v := newViewer(Snapshot{Statement: "abcd\nx\nabcd"})
	v.cursor = 4
	v.key(tern.Key{Name: "down"})
	v.edit(&tern.Edit{ID: "dock.editor", From: 5, To: 5, Len: 11, Cursor: 5})
	v.key(tern.Key{Name: "down"})
	if v.cursor != 7 {
		t.Fatalf("native cursor change retained old column: %d", v.cursor)
	}
}

func TestEditorRedoAndBranching(t *testing.T) {
	ctx := context.Background()
	v := newViewer(Snapshot{Statement: "a😀b"})
	v.cursor = 2
	v.input(ctx, nil, &tern.Edit{ID: "dock.editor", From: 1, To: 3, Text: "界x", Len: 4, Cursor: 3})
	v.input(ctx, nil, &tern.Action{ID: "dock.actions.undo"})
	v.input(ctx, nil, &tern.Action{ID: "dock.actions.redo"})
	if string(v.draft) != "a界xb" || v.cursor != 3 {
		t.Fatalf("redo = %q at %d", string(v.draft), v.cursor)
	}
	v.input(ctx, nil, tern.Key{Name: "z", Ctrl: true})
	v.input(ctx, nil, tern.Key{Name: "y", Ctrl: true})
	if string(v.draft) != "a界xb" {
		t.Fatalf("keyboard redo = %q", string(v.draft))
	}
	v.input(ctx, nil, &tern.Undo{ID: "dock.editor"})
	v.input(ctx, nil, tern.Key{Text: "!"})
	if v.redoEdit() || string(v.draft) != "a😀!b" {
		t.Fatalf("redo survived a new edit: %q", string(v.draft))
	}
}

func TestEditorHistoryRestoresUndoRedo(t *testing.T) {
	v := newViewer(Snapshot{
		Statement: "draft", History: []string{"select 1"},
		QueryLog: []QueryLogEntry{{Statement: "select 2", Replayable: true}},
	})
	v.insert("😀")
	v.undoEdit()
	v.historyMove(true)
	v.historyMove(false)
	if !v.redoEdit() || string(v.draft) != "draft😀" {
		t.Fatalf("history lost redo: %q", string(v.draft))
	}
	v.logView = true
	if !v.loadLogQuery() {
		t.Fatal("query log did not load")
	}
	v.historyMove(false)
	if !v.undoEdit() || string(v.draft) != "draft" {
		t.Fatalf("query log lost undo: %q", string(v.draft))
	}
}

func TestResultGridKeyboardPaging(t *testing.T) {
	v := newViewer(Snapshot{Columns: []string{"value"}, Rows: make([][]string, 18)})
	v.focus, v.results = 2, true
	for _, tc := range []struct {
		key  string
		want int
	}{
		{"page_up", 0}, {"page_down", 17}, {"page_down", 17}, {"page_up", 0},
	} {
		if !v.key(tern.Key{Name: tc.key}) || v.resultRow != tc.want {
			t.Fatalf("%s: row = %d, want %d", tc.key, v.resultRow, tc.want)
		}
	}
	v.snapshot.Rows = nil
	v.resultRow = 0
	v.key(tern.Key{Name: "page_down"})
	if v.resultRow != 0 {
		t.Fatalf("empty result: row = %d", v.resultRow)
	}
}

func TestResultGridKeyboardBoundaries(t *testing.T) {
	v := newViewer(Snapshot{Columns: make([]string, 7), Rows: make([][]string, 19)})
	v.focus, v.results, v.resultRow, v.resultCol = 2, true, 9, 3
	for _, tc := range []struct {
		key      tern.Key
		row, col int
	}{
		{tern.Key{Name: "home"}, 9, 0},
		{tern.Key{Name: "end"}, 9, 6},
		{tern.Key{Name: "home", Ctrl: true}, 0, 0},
		{tern.Key{Name: "end", Ctrl: true}, 18, 6},
	} {
		if !v.key(tc.key) || v.resultRow != tc.row || v.resultCol != tc.col {
			t.Fatalf("key %#v selected (%d,%d), want (%d,%d)", tc.key, v.resultRow, v.resultCol, tc.row, tc.col)
		}
	}
	v.snapshot.Columns, v.snapshot.Rows = nil, nil
	v.key(tern.Key{Name: "end", Ctrl: true})
	if v.resultRow != 0 || v.resultCol != 0 {
		t.Fatalf("empty grid selected (%d,%d)", v.resultRow, v.resultCol)
	}
}

func TestBrowseGridPointerAndAccessiblePageCoordinates(t *testing.T) {
	v := newViewer(Snapshot{})
	v.browseView, v.focus, v.browseOffset = true, 2, 100
	v.browseColumns = []string{"duplicate", "duplicate"}
	v.browseSnapshot = Snapshot{
		Rows:  [][]string{{"first", "display"}, {"NULL", "other"}},
		Nulls: [][]bool{{true, false}, {true, true}},
	}
	grid := func() el.Div {
		content := v.browseContent()
		for _, child := range content.Children {
			if node, ok := child.(el.Div); ok && node.Key == "results" {
				return node
			}
		}
		t.Fatal("browse grid is missing")
		return el.Div{}
	}
	layout := grid()
	body := layout.Children[0].(el.Table).Children[1].(el.Tbody)
	if len(body.Children) != 2 {
		t.Fatalf("browse rows = %d", len(body.Children))
	}
	first := body.Children[0].(el.Tr).Children
	if row := first[0].(el.Td).Text; row != "101" {
		t.Fatalf("browse row header = %q", row)
	}
	if value := first[2].(el.Td).Text; value != "display" {
		t.Fatalf("browse cell value = %q", value)
	}
	if first[1].(el.Td).Attrs["aria-selected"] != true {
		t.Fatal("selected cell is not marked")
	}
	if changed, _ := v.input(context.Background(), nil, &tern.Action{ID: "main.browse.results.table.cell-1-0", Act: "select-cell"}); !changed || v.browseRow != 1 || v.browseCol != 0 {
		t.Fatalf("cell not selected: changed=%v row=%d col=%d", changed, v.browseRow, v.browseCol)
	}
	layout = grid()
	if cells := layout.Children[0].(el.Table).Children[1].(el.Tbody).Children[1].(el.Tr).Children; len(cells) != 3 {
		t.Fatalf("browse cells = %d", len(cells))
	}
}

func TestRawCellDetails(t *testing.T) {
	long := strings.Repeat("界", 301) + "\nfull"
	empty, literal := "", "NULL"
	s := Snapshot{
		Columns: []string{"long", "empty", "null", "literal", "missing"},
		Rows:    [][]string{{long, empty, "NULL", literal, "missing"}},
		Nulls:   [][]bool{{false, false, true, false, false}},
		RawRows: [][]*string{{&long, &empty, nil, &literal}},
	}
	if got := resultCell(s, 0, 0); got != strings.Repeat("界", 299)+"…" {
		t.Fatalf("grid value was not marked as truncated: %q", got)
	}
	for _, n := range []int{299, 300} {
		value := strings.Repeat("界", n)
		if got := resultCell(Snapshot{Rows: [][]string{{value}}, Nulls: [][]bool{{false}}}, 0, 0); got != value {
			t.Fatalf("%d-rune value changed: %q", n, got)
		}
	}

}

func TestSchemaDatabaseCollapseAndFilter(t *testing.T) {
	ctx := context.Background()
	v := newViewer(Snapshot{Schema: []SchemaItem{
		{Name: "first", Kind: "database"},
		{Name: "users", Database: "first", Kind: "table"},
		{Name: "second", Kind: "database"},
		{Name: "users", Database: "second", Kind: "table"},
	}})
	v.focus = 1
	v.input(ctx, nil, tern.Key{Name: "enter"})
	if got := v.schemaMatches(); len(got) != 3 || got[0] != 0 || got[1] != 2 || got[2] != 3 {
		t.Fatalf("collapsed database matches = %v", got)
	}
	v.input(ctx, nil, tern.Key{Name: "down"})
	v.input(ctx, nil, &tern.Action{ID: "main.toggle-schema-group"})
	if got := v.schemaMatches(); len(got) != 2 {
		t.Fatalf("collapsed databases = %v", got)
	}
	v.filter = []rune("users")
	if got := v.schemaMatches(); len(got) != 2 || got[0] != 1 || got[1] != 3 {
		t.Fatalf("filter must search collapsed databases: %v", got)
	}
	v.filter = nil
	v.schemaRow = 0
	v.input(ctx, nil, &tern.Action{ID: "main.toggle-schema-group"})
	if got := v.schemaMatches(); len(got) != 3 || got[1] != 1 {
		t.Fatalf("expanded database = %v", got)
	}
}

func TestSchemaPostgresThreeLevelTree(t *testing.T) {
	ctx := context.Background()
	v := newViewer(Snapshot{Product: "PostgreSQL", Schema: []SchemaItem{
		{Name: "employees", Database: "employees", Kind: "database"},
		{Name: "employees", Database: "employees", Kind: "schema"},
		{Name: "employees.department", Database: "employees", Kind: "table"},
		{Name: "employees.employee", Database: "employees", Kind: "table"},
		{Name: "public", Database: "employees", Kind: "schema"},
		{Name: "public.audit", Database: "employees", Kind: "view"},
		{Name: "empty", Database: "employees", Kind: "schema"},
		{Name: "postgres", Database: "postgres", Kind: "database"},
	}})
	list := v.schemaList()
	if len(list.Children) != len(v.snapshot.Schema) {
		t.Fatalf("tree rows = %d", len(list.Children))
	}
	row := func(index int) ui.Item { return list.Children[index].(ui.Item) }
	for _, tc := range []struct {
		index int
		role  string
		icon  ui.IconName
		label string
		value string
	}{
		{0, "schema-database", ui.IconDatabase, "▾ employees", "(3)"},
		{1, "schema-schema", ui.IconFolder, "▾ employees", "(2)"},
		{2, "schema-nested", ui.IconGrid, "department", ""},
		{3, "schema-nested", ui.IconGrid, "employee", ""},
		{4, "schema-schema", ui.IconFolder, "▾ public", "(1)"},
		{5, "schema-nested", ui.IconEye, "audit", ""},
		{6, "schema-schema", ui.IconFolder, "empty", "(0)"},
		{7, "schema-database", ui.IconDatabase, "postgres", "(0)"},
	} {
		item := row(tc.index)
		if item.Role != tc.role || item.Icon != tc.icon || item.Label.String() != tc.label || item.Value.String() != tc.value {
			t.Fatalf("row %d = role %q icon %q label %q value %q; want %q %q %q %q",
				tc.index, item.Role, item.Icon, item.Label, item.Value, tc.role, tc.icon, tc.label, tc.value)
		}
	}
	v.focus, v.schemaRow = 1, 1
	v.input(ctx, nil, tern.Key{Name: "enter"})
	if got := v.schemaMatches(); !reflect.DeepEqual(got, []int{0, 1, 4, 5, 6, 7}) {
		t.Fatalf("collapsed schema matches = %v", got)
	}
	if label := v.schemaList().Children[1].(ui.Item).Label.String(); label != "▸ employees" {
		t.Fatalf("collapsed schema label = %q", label)
	}
	v.input(ctx, nil, tern.Key{Name: "enter"})
	if changed, _ := v.input(ctx, nil, &tern.Activate{ID: "main.schema", Item: nativeSchemaListID + ".item1"}); !changed || !v.collapsedSchemas["employees\x00employees"] {
		t.Fatal("double click did not collapse the schema")
	}
	if label := v.schemaList().Children[1].(ui.Item).Label.String(); label != "▸ employees" {
		t.Fatalf("double-click collapsed schema label = %q", label)
	}
	if changed, _ := v.input(ctx, nil, &tern.Activate{ID: "main.schema", Item: nativeSchemaListID + ".item1"}); !changed || v.collapsedSchemas["employees\x00employees"] {
		t.Fatal("double click did not expand the schema")
	}
	v.schemaRow = 0
	v.input(ctx, nil, tern.Key{Name: "enter"})
	if got := v.schemaMatches(); !reflect.DeepEqual(got, []int{0, 7}) {
		t.Fatalf("collapsed database matches = %v", got)
	}
	if label := v.schemaList().Children[0].(ui.Item).Label.String(); label != "▸ employees" {
		t.Fatalf("collapsed database label = %q", label)
	}
	v.input(ctx, nil, tern.Key{Name: "enter"})
	v.filter = []rune("audit")
	filtered := v.schemaList()
	if len(filtered.Children) != 1 {
		t.Fatalf("filtered rows = %d", len(filtered.Children))
	}
	matched := filtered.Children[0].(ui.Item)
	if matched.Label.String() != "audit" || matched.Detail.String() != "employees · public · view" {
		t.Fatalf("filtered row = %q / %q", matched.Label, matched.Detail)
	}
}

func TestSchemaGroupCollapseKeepsDatabaseIdentity(t *testing.T) {
	ctx := context.Background()
	v := newViewer(Snapshot{Schema: []SchemaItem{
		{Name: "first", Kind: "database"},
		{Name: "public", Database: "first", Kind: "schema"},
		{Name: "public.users", Database: "first", Kind: "table"},
		{Name: "second", Kind: "database"},
		{Name: "public", Database: "second", Kind: "schema"},
		{Name: "public.users", Database: "second", Kind: "table"},
	}})
	v.focus, v.schemaRow = 1, 1
	v.input(ctx, nil, tern.Key{Name: "enter"})
	if got := v.schemaMatches(); len(got) != 5 || got[2] != 3 || got[4] != 5 {
		t.Fatalf("schema collapse affected wrong database: %v", got)
	}
	v.filter = []rune("users")
	if got := v.schemaMatches(); len(got) != 2 {
		t.Fatalf("filter did not search collapsed schema: %v", got)
	}
	v.filter = []rune("public")
	v.schemaRow = 1
	if changed, _ := v.input(ctx, nil, &tern.Action{ID: "main.toggle-schema-group"}); changed || !v.collapsedSchemas["first\x00public"] {
		t.Fatal("filter allowed an invisible expansion-state change")
	}
	v.filter = nil
	v.schemaRow = 1
	v.input(ctx, nil, &tern.Action{ID: "main.toggle-schema-group"})
	if got := v.schemaMatches(); len(got) != 6 {
		t.Fatalf("schema did not expand: %v", got)
	}
}

func TestSchemaExpandCollapseAll(t *testing.T) {
	ctx := context.Background()
	v := newViewer(Snapshot{Schema: []SchemaItem{
		{Name: "first", Kind: "database"},
		{Name: "public", Database: "first", Kind: "schema"},
		{Name: "public.users", Database: "first", Kind: "table"},
		{Name: "second", Kind: "database"},
		{Name: "public", Database: "second", Kind: "schema"},
		{Name: "public.users", Database: "second", Kind: "table"},
	}})
	v.focus, v.schemaRow = 1, 5
	v.input(ctx, nil, &tern.Action{ID: "main.collapse-schema-groups"})
	if got := v.schemaMatches(); len(got) != 2 || got[0] != 0 || got[1] != 3 || v.selectedSchema() != 0 {
		t.Fatalf("collapse all: matches %v, selected %d", got, v.selectedSchema())
	}
	// Opening a database after collapsing all must leave its schema collapsed.
	v.schemaRow = 3
	v.input(ctx, nil, &tern.Action{ID: "main.toggle-schema-group"})
	if got := v.schemaMatches(); len(got) != 3 || got[2] != 4 {
		t.Fatalf("nested schema was not collapsed: %v", got)
	}
	v.filter = []rune("users")
	if changed, _ := v.input(ctx, nil, &tern.Action{ID: "main.expand-schema-groups"}); changed {
		t.Fatal("expand all changed groups while filtering")
	}
	if got := v.schemaMatches(); len(got) != 2 {
		t.Fatalf("filter did not search all groups: %v", got)
	}
	v.filter = nil
	v.input(ctx, nil, &tern.Action{ID: "main.expand-schema-groups"})
	if got := v.schemaMatches(); len(got) != 6 || v.selectedSchema() != 3 {
		t.Fatalf("expand all: matches %v, selected %d", got, v.selectedSchema())
	}
}

func TestSchemaFilterFuzzyAndGlob(t *testing.T) {
	v := newViewer(Snapshot{Schema: []SchemaItem{
		{Name: "db", Database: "db", Kind: "database"},
		{Name: "public", Database: "db", Kind: "schema"},
		{Name: "public.users", Database: "db", Kind: "table"},
		{Name: "public.orders", Database: "db", Kind: "table"},
	}})
	for _, tc := range []struct {
		filter string
		index  int
	}{{"u*rs", 2}, {"ord", 3}, {"pub*", 1}} {
		v.filter = []rune(tc.filter)
		matches := v.schemaMatches()
		found := false
		for _, index := range matches {
			found = found || index == tc.index
		}
		if !found {
			t.Fatalf("filter %q did not match item %d: %v", tc.filter, tc.index, matches)
		}
	}
	v.filter = []rune("d*")
	if matches := v.schemaMatches(); len(matches) != 1 || matches[0] != 0 {
		t.Fatalf("glob matched containing database on children: %v", matches)
	}
}

func TestSchemaFilterKeyboardAndSelection(t *testing.T) {
	ctx := context.Background()
	v := newViewer(Snapshot{Statement: "select 😀", Schema: []SchemaItem{
		{Name: "users", Database: "First", Kind: "table"},
		{Name: "users", Database: "Second", Kind: "view"},
		{Name: "表😀", Database: "Second", Kind: "table"},
	}})
	v.cursor = 3
	v.focus, v.schemaRow = 1, 1
	v.input(ctx, nil, tern.Key{Name: "/"})
	if v.focus != 4 {
		t.Fatal("slash did not focus filter")
	}
	v.input(ctx, nil, tern.Key{Text: "sEcOnD"})
	list := v.schemaList()
	if len(list.Children) != 2 || list.Selected != nativeSchemaListID+".item1" {
		t.Fatalf("database filter selection: %#v", list)
	}
	v.input(ctx, nil, tern.Key{Name: "backspace"})
	if string(v.filter) != "sEcOn" {
		t.Fatalf("backspace = %q", string(v.filter))
	}
	v.input(ctx, nil, tern.Key{Text: "x"})
	if list := v.schemaList(); len(list.Children) != 0 || list.Selected != "" {
		t.Fatalf("no matches: %#v", list)
	}
	v.input(ctx, nil, &tern.Action{ID: "main.schema-filter", Act: "clear"})
	if list := v.schemaList(); len(list.Children) != 3 || list.Selected != nativeSchemaListID+".item1" {
		t.Fatalf("clear lost selection: %#v", list)
	}
	if string(v.draft) != "select 😀" || v.cursor != 3 {
		t.Fatal("filter changed editor draft or cursor")
	}
	changed, stop := v.input(ctx, nil, tern.Key{Name: "escape"})
	if !changed || stop || v.focus != 1 {
		t.Fatal("escape should leave filter without closing viewer")
	}
	v.input(ctx, nil, tern.Key{Name: "down"})
	if v.schemaRow != 2 {
		t.Fatal("schema navigation did not retain underlying identity")
	}
}

func TestQuitDialogAnswersAndActions(t *testing.T) {
	ctx := context.Background()
	quits, disconnects := 0, 0
	v := newViewer(Snapshot{Native: true, Quit: func() { quits++ }, Disconnect: func() { disconnects++ }})
	v.input(ctx, nil, tern.Key{Name: "q", Text: "q"})
	if v.quitDialog {
		t.Fatal("a plain q opened the quit dialog")
	}
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "q", Ctrl: true}); !changed || !v.quitDialog {
		t.Fatal("ctrl+q did not open the quit dialog")
	}
	if v.workspaceLayer() == nil {
		t.Fatal("open quit dialog has no layer")
	}
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "escape"}); !changed || v.quitDialog || quits+disconnects != 0 {
		t.Fatal("escape did not cancel the quit dialog")
	}
	v.input(ctx, nil, tern.Key{Name: "q", Ctrl: true})
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "d", Text: "d"}); !changed || v.quitDialog || disconnects != 1 || quits != 0 {
		t.Fatalf("d: dialog=%t quits=%d disconnects=%d", v.quitDialog, quits, disconnects)
	}
	v.input(ctx, nil, tern.Key{Name: "q", Ctrl: true})
	if changed, _ := v.input(ctx, nil, &tern.Action{ID: "layer.quit-dialog.foot.quit"}); !changed || v.quitDialog || quits != 1 {
		t.Fatalf("quit action: dialog=%t quits=%d", v.quitDialog, quits)
	}
	v.input(ctx, nil, tern.Key{Name: "q", Ctrl: true})
	if changed, _ := v.input(ctx, nil, &tern.Action{ID: "layer.quit-dialog.foot.cancel"}); !changed || v.quitDialog || quits != 1 || disconnects != 1 {
		t.Fatalf("cancel action: dialog=%t quits=%d disconnects=%d", v.quitDialog, quits, disconnects)
	}
}

func TestEscapeClosesHandoffSurfaceButNotNative(t *testing.T) {
	ctx := context.Background()
	handoff := newViewer(Snapshot{})
	if _, stop := handoff.input(ctx, nil, tern.Key{Name: "escape"}); !stop {
		t.Fatal("escape did not close a temporary surface")
	}
	native := newViewer(Snapshot{Native: true})
	if changed, stop := native.input(ctx, nil, tern.Key{Name: "escape"}); changed || stop {
		t.Fatalf("escape on a native surface: changed=%t stop=%t", changed, stop)
	}
}

func TestSchemaInspectFilteredSelectionAndMetadata(t *testing.T) {
	ctx := context.Background()
	v := newViewer(Snapshot{Statement: "draft", Columns: []string{"result"}, Rows: [][]string{{"value"}}, Schema: []SchemaItem{
		{Name: "users", Database: "first", Kind: "table"},
		{Name: "users", Database: "second", Kind: "view"},
	}})
	called := make(chan SchemaItem, 1)
	empty := ""
	v.inspect = func(_ context.Context, item SchemaItem, section SchemaSection) (SchemaInspection, error) {
		called <- item
		if section != SchemaColumns {
			return SchemaInspection{}, errors.New("unexpected section")
		}
		return SchemaInspection{Columns: []SchemaColumn{
			{Name: "id", Type: "integer", PrimaryKey: 1, Attributes: "generated"},
			{Name: "note", Type: "text", Nullable: true, Default: &empty},
		}}, nil
	}
	v.focus = 1
	v.input(ctx, nil, tern.Key{Name: "/"})
	v.input(ctx, nil, tern.Key{Text: "second"})
	v.input(ctx, nil, tern.Key{Name: "enter"})
	v.input(ctx, nil, tern.Key{Name: "enter"})
	if item := <-called; item.Database != "second" || item.Kind != "view" {
		t.Fatalf("inspected wrong filtered item: %#v", item)
	}
	if text := v.structureView().Children[1].(ui.Text).Text; !strings.Contains(text, "Loading") {
		t.Fatalf("loading indicator: %q", text)
	}
	v.finishInspect(<-v.inspectDone)
	content := v.structureView()
	table, ok := content.Children[1].(ui.Table)
	if !ok {
		t.Fatalf("columns are not rendered as a table")
	}
	encoded, err := json.Marshal(table)
	if err != nil {
		t.Fatalf("encode columns: %v", err)
	}
	text := string(encoded)
	if !strings.Contains(text, "NOT NULL") || !strings.Contains(text, "generated") ||
		!strings.Contains(text, "PK 1") || !strings.Contains(text, `\"\"`) {
		t.Fatalf("metadata missing: %s", text)
	}
	if string(v.draft) != "draft" || v.snapshot.Rows[0][0] != "value" || string(v.filter) != "second" {
		t.Fatal("inspection changed editor, results, or filter")
	}
}

func TestSchemaInspectErrorEmptyAndRejectedTargets(t *testing.T) {
	ctx := context.Background()
	v := newViewer(Snapshot{Schema: []SchemaItem{{Name: "db", Kind: "database"}, {Name: "t", Kind: "table"}}})
	v.focus = 1
	v.inspect = func(context.Context, SchemaItem, SchemaSection) (SchemaInspection, error) {
		return SchemaInspection{}, errors.New("permission denied")
	}
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "enter"}); !changed || v.inspectOpen || !v.collapsedDatabases["db"] {
		t.Fatal("database should collapse instead of opening inspection")
	}
	v.input(ctx, nil, tern.Key{Name: "down"})
	v.input(ctx, nil, &tern.Action{ID: "main.inspect-schema"})
	v.finishInspect(<-v.inspectDone)
	if text := v.structureView().Children[1].(ui.Text).Text; !strings.Contains(text, "permission denied") {
		t.Fatalf("error not displayed: %q", text)
	}
	v.inspect = func(context.Context, SchemaItem, SchemaSection) (SchemaInspection, error) {
		return SchemaInspection{}, nil
	}
	v.input(ctx, nil, &tern.Action{ID: "main.inspect-schema"})
	v.finishInspect(<-v.inspectDone)
	if text := v.structureView().Children[1].(ui.Text).Text; !strings.Contains(text, "No columns or fields") {
		t.Fatalf("empty state: %q", text)
	}
	v.input(ctx, nil, &tern.Action{ID: "main.structure.close"})
	if v.inspectOpen {
		t.Fatal("close did not dismiss structure")
	}
}

func TestSchemaInspectRetryKeepsItemAndSection(t *testing.T) {
	ctx := context.Background()
	v := newViewer(Snapshot{Schema: []SchemaItem{{Name: "users", Database: "other", Kind: "table"}}})
	defer v.stop()
	type request struct {
		item    SchemaItem
		section SchemaSection
	}
	requests := make(chan request, 3)
	indexAttempts := 0
	v.inspect = func(_ context.Context, item SchemaItem, section SchemaSection) (SchemaInspection, error) {
		requests <- request{item, section}
		if section == SchemaIndexes {
			indexAttempts++
			if indexAttempts == 1 {
				return SchemaInspection{}, errors.New("temporary error")
			}
		}
		return SchemaInspection{Indexes: []SchemaIndex{{Name: "idx"}}}, nil
	}
	v.startInspect(ctx)
	<-requests
	v.finishInspect(<-v.inspectDone)
	v.input(ctx, nil, &tern.Select{ID: "main.tabs", Item: string(SchemaIndexes)})
	v.finishInspect(<-v.inspectDone)
	<-requests
	if v.inspectErr == nil {
		t.Fatal("expected a failed inspection")
	}
	if changed, _ := v.input(ctx, nil, &tern.Action{ID: "main.structure.retry"}); !changed {
		t.Fatal("retry ignored")
	}
	req := <-requests
	if req.item != v.snapshot.Schema[0] || req.section != SchemaIndexes {
		t.Fatalf("retry changed target: %#v", req)
	}
	v.finishInspect(<-v.inspectDone)
	if v.inspectErr != nil || len(v.inspection.Indexes) != 1 || v.inspection.Indexes[0].Name != "idx" {
		t.Fatalf("retry did not load indexes: %#v, %v", v.inspection, v.inspectErr)
	}
	if changed, _ := v.input(ctx, nil, &tern.Action{ID: "main.structure.retry"}); changed {
		t.Fatal("retry accepted without an error")
	}
}

func TestSchemaInspectSelectionCancelsAndDiscardsStale(t *testing.T) {
	ctx := context.Background()
	v := newViewer(Snapshot{Schema: []SchemaItem{{Name: "a", Kind: "table"}, {Name: "b", Kind: "collection"}}})
	v.focus = 1
	started := make(chan context.Context, 2)
	release := make(chan struct{})
	v.inspect = func(ctx context.Context, item SchemaItem, _ SchemaSection) (SchemaInspection, error) {
		started <- ctx
		if item.Name == "a" {
			<-release // Simulate an inspector that completes after cancellation.
		}
		return SchemaInspection{Columns: []SchemaColumn{{Name: item.Name}}}, nil
	}
	v.input(ctx, nil, tern.Key{Name: "enter"})
	firstCtx := <-started
	oldDone := v.inspectDone
	v.input(ctx, nil, tern.Key{Name: "down"})
	if firstCtx.Err() != context.Canceled || !v.inspectOpen || v.inspectDone == nil {
		t.Fatal("selection change did not cancel and reopen inspection")
	}
	// The new selection starts its own structure load immediately.
	secondDone := v.inspectDone
	<-started
	close(release)
	<-oldDone
	v.finishInspect(<-secondDone)
	if v.inspection.Columns[0].Name != "b" {
		t.Fatalf("stale result replaced current structure: %#v", v.inspection.Columns)
	}
	v.input(ctx, nil, tern.Key{Name: "enter"})
	lastCtx := <-started
	v.stop()
	if lastCtx.Err() != context.Canceled {
		t.Fatal("viewer close did not cancel inspection")
	}
}

func TestSchemaInspectSectionsAndCancellation(t *testing.T) {
	ctx := context.Background()
	v := newViewer(Snapshot{Schema: []SchemaItem{{Name: "orders", Kind: "table"}}})
	type request struct {
		ctx     context.Context
		section SchemaSection
	}
	started := make(chan request, 4)
	release := make(chan struct{})
	v.inspect = func(ctx context.Context, _ SchemaItem, section SchemaSection) (SchemaInspection, error) {
		started <- request{ctx, section}
		switch section {
		case SchemaColumns:
			<-release
			return SchemaInspection{Columns: []SchemaColumn{{Name: "stale"}}}, nil
		case SchemaIndexes:
			return SchemaInspection{Indexes: []SchemaIndex{{Name: "idx", Unique: true, PrimaryKey: true, Columns: []string{"a", "b"}}}}, nil
		case SchemaForeignKeys:
			return SchemaInspection{ForeignKeys: []SchemaForeignKey{{ID: "fk", Columns: []string{"a", "b"}, ReferenceTable: "parent", ReferenceColumns: []string{"x", "y"}, OnDelete: "CASCADE", OnUpdate: "RESTRICT"}}}, nil
		}
		return SchemaInspection{}, nil
	}
	v.focus = 1
	v.startInspect(ctx)
	first := <-started
	oldDone := v.inspectDone
	v.input(ctx, nil, tern.Key{Name: "right"})
	if first.section != SchemaColumns || first.ctx.Err() != context.Canceled {
		t.Fatal("section change did not cancel columns request")
	}
	if req := <-started; req.section != SchemaIndexes {
		t.Fatalf("requested %q", req.section)
	}
	close(release)
	<-oldDone
	v.finishInspect(<-v.inspectDone)
	indexTable, ok := v.structureView().Children[1].(ui.Table)
	if !ok {
		t.Fatal("indexes are not rendered as a table")
	}
	text := tableJSON(t, indexTable)
	for _, part := range []string{"idx", "yes", "a, b"} {
		if !strings.Contains(text, part) {
			t.Fatalf("index metadata missing %q: %s", part, text)
		}
	}
	v.input(ctx, nil, tern.Key{Name: "right"})
	if req := <-started; req.section != SchemaForeignKeys {
		t.Fatalf("requested %q", req.section)
	}
	v.finishInspect(<-v.inspectDone)
	v.input(ctx, nil, tern.Key{Name: "right"})
	if v.inspectDone != nil || v.inspectSection != SchemaForeignKeys {
		t.Fatal("right at last section started another request")
	}
	fkTable, ok := v.structureView().Children[1].(ui.Table)
	if !ok {
		t.Fatal("foreign keys are not rendered as a table")
	}
	text = tableJSON(t, fkTable)
	for _, part := range []string{"fk", "a, b", "parent", "x, y", "CASCADE", "RESTRICT"} {
		if !strings.Contains(text, part) {
			t.Fatalf("foreign key metadata missing %q: %s", part, text)
		}
	}
	v.inspect = func(context.Context, SchemaItem, SchemaSection) (SchemaInspection, error) {
		return SchemaInspection{}, nil
	}
	for _, tc := range []struct {
		section SchemaSection
		empty   string
	}{
		{SchemaIndexes, "No indexes"},
		{SchemaForeignKeys, "No foreign keys"},
	} {
		v.input(ctx, nil, &tern.Select{ID: "main.tabs", Item: string(tc.section)})
		v.finishInspect(<-v.inspectDone)
		content := v.structureView()
		if text := content.Children[1].(ui.Text).Text; text != tc.empty {
			t.Fatalf("empty %s: %q", tc.section, text)
		}
	}
}

func TestSchemaFilterEmptySchema(t *testing.T) {
	v := newViewer(Snapshot{})
	v.focus = 1
	v.key(tern.Key{Name: "down"})
	if list := v.schemaList(); len(list.Children) != 0 || list.Selected != "" {
		t.Fatalf("empty schema: %#v", list)
	}
	v.input(context.Background(), nil, tern.Key{Name: "/"})
	v.input(context.Background(), nil, tern.Key{Text: "missing"})
	if list := v.schemaList(); len(list.Children) != 0 || list.Selected != "" {
		t.Fatalf("filtered empty schema: %#v", list)
	}
}

func TestSchemaFilterNativeEditAndPointer(t *testing.T) {
	ctx := context.Background()
	v := newViewer(Snapshot{Statement: "draft", Schema: []SchemaItem{
		{Name: "same", Database: "one", Kind: "table"},
		{Name: "same", Database: "two", Kind: "view"},
		{Name: "表😀", Database: "two", Kind: "table"},
	}})
	v.input(ctx, nil, &tern.Focus{ID: "main.schema-filter"})
	if v.focus != 4 {
		t.Fatal("native focus did not focus filter")
	}
	changed, _ := v.input(ctx, nil, &tern.Edit{ID: "main.schema-filter", Text: "表😀", Cursor: 3})
	if !changed || string(v.filter) != "表😀" || v.filterCursor != 2 {
		t.Fatalf("native Unicode edit: %#v", v)
	}
	if list := v.schemaList(); len(list.Children) != 1 || list.Selected != nativeSchemaListID+".item2" {
		t.Fatalf("Unicode match: %#v", list)
	}
	changed, _ = v.input(ctx, nil, &tern.Edit{ID: "main.schema-filter", Len: 3, From: 1, To: 3, Cursor: 1})
	if !changed || string(v.filter) != "表" {
		t.Fatal("native UTF-16 replacement failed")
	}
	v.input(ctx, nil, &tern.Action{ID: "main.schema-filter", Act: "clear"})
	v.input(ctx, nil, &tern.Edit{ID: "main.schema-filter", Text: "VIEW", Cursor: 4})
	v.input(ctx, nil, &tern.Select{ID: "main.schema", Item: "main.schema.item1"})
	if v.schemaRow != 1 || v.focus != 1 {
		t.Fatal("pointer selection lost duplicate identity")
	}
	changed, _ = v.input(ctx, nil, &tern.Select{ID: "main.schema", Item: "main.schema.item0"})
	if changed || v.schemaRow != 1 {
		t.Fatal("accepted selection of filtered-out item")
	}
	v.input(ctx, nil, &tern.Action{ID: "main.filter-schema"})
	if v.focus != 4 || string(v.draft) != "draft" {
		t.Fatal("filter button did not preserve editor")
	}
}

func TestTabMovesThroughNumberedPanes(t *testing.T) {
	v := newViewer(Snapshot{Rows: [][]string{{"a"}}, Columns: []string{"n"}})
	ctx := context.Background()
	v.focus = 1
	var forward []int
	for range 3 {
		v.input(ctx, nil, tern.Key{Name: "tab"})
		forward = append(forward, v.focus)
	}
	if !slices.Equal(forward, []int{2, 3, 1}) {
		t.Fatalf("Tab order = %v, want 2,3,1", forward)
	}
	v.focus = 1
	var backward []int
	for range 3 {
		v.input(ctx, nil, tern.Key{Name: "tab", Shift: true})
		backward = append(backward, v.focus)
	}
	if !slices.Equal(backward, []int{3, 2, 1}) {
		t.Fatalf("Shift+Tab order = %v, want 3,2,1", backward)
	}
	v.focus = 0
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "tab"}); !changed || v.focus != 3 {
		t.Fatalf("Tab from the editor = %d, want the query log", v.focus)
	}
	v.focus = 0
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "tab", Shift: true}); !changed || v.focus != 1 {
		t.Fatalf("Shift+Tab from the editor = %d, want the sidebar", v.focus)
	}
}

func TestKeyboardNavigation(t *testing.T) {
	v := viewer{focus: 1, snapshot: Snapshot{Schema: []SchemaItem{{Name: "one"}, {Name: "two"}}, Rows: [][]string{{"a"}, {"b"}}}}
	v.key(tern.Key{Name: "down"})
	v.key(tern.Key{Name: "down"})
	if got := v.schemaList().Selected; got != nativeSchemaListID+".item1" {
		t.Fatalf("schema selection = %q", got)
	}
	v.key(tern.Key{Name: "tab"})
	v.key(tern.Key{Name: "j"})
	if !v.results || v.resultRow != 1 || v.schemaRow != 1 {
		t.Fatalf("navigation lost selection: results=%v row=%d schemaRow=%d", v.results, v.resultRow, v.schemaRow)
	}
	v.key(tern.Key{Name: "tab", Shift: true})
	v.key(tern.Key{Name: "up"})
	if v.results || v.schemaRow != 0 {
		t.Fatalf("schema navigation: results=%v schemaRow=%d", v.results, v.schemaRow)
	}
}

func TestQueryLogNavigationAndDetail(t *testing.T) {
	entries := []QueryLogEntry{
		{Statement: "select 1", Status: "success", Message: "one row", Time: "10:00"},
		{Statement: "select 2", Status: "failed", Message: "bad query", Time: "10:01"},
	}
	v := newViewer(Snapshot{Statement: "draft", QueryLog: entries, Rows: [][]string{{"result"}}})
	v.key(tern.Key{Name: "tab"})
	if v.focus != 3 || !v.logView {
		t.Fatalf("query log focus = %d, active = %v", v.focus, v.logView)
	}
	v.key(tern.Key{Name: "down"})
	for _, tab := range v.viewTabs().Items {
		if tab.ID == "query-log" {
			t.Fatal("query log must not be a workspace tab")
		}
	}
	body := v.view().Main.(tern.Nodes)[1].(ui.Split)
	right := body.Children[1].(ui.Split)
	if right.Dir != ui.SplitCol || len(right.Children) != 2 {
		t.Fatalf("right pane = %#v, want workspace over query log", right)
	}
	if logPane, ok := right.Children[1].(ui.Col); !ok || logPane.Key != "query-log" {
		t.Fatalf("query log is not pinned under the workspace: %#v", right.Children[1])
	}
	table := nativeLogTable(v)
	if len(table.Rows) != 2 {
		t.Fatalf("log rows = %d, want the two-entry page", len(table.Rows))
	}
	selected := nativeQueryLogListID + "." + logActionKey("item", v.logGeneration, 1)
	if table.Selected != selected {
		t.Fatalf("selected log entry = %q, want %q", table.Selected, selected)
	}
	row := table.Rows[1]
	for _, want := range []struct {
		col  string
		text string
	}{{"time", "10:01"}, {"status", "failed"}, {"statement", "select 2"}, {"message", "bad query"}} {
		if got := row.Cells[want.col].(ui.TextCell).Text.String(); got != want.text {
			t.Fatalf("%s cell = %q, want %q", want.col, got, want.text)
		}
	}
	v.input(context.Background(), nil, &tern.Select{ID: "main.query-log.list", Item: nativeQueryLogListID + "." + logActionKey("item", v.logGeneration, 0)})
	if v.logRow != 0 || v.focus != 3 {
		t.Fatalf("pointer selection = %d, focus %d", v.logRow, v.focus)
	}
	changed, _ := v.input(context.Background(), nil, &tern.Select{ID: "main.query-log.list", Item: "item1"})
	if changed || v.logRow != 0 {
		t.Fatal("accepted invalid log selection")
	}
	v.input(context.Background(), nil, &tern.Select{ID: "main.tabs", Item: "query"})
	if v.focus != 0 || v.logView || string(v.draft) != "draft" || v.snapshot.Rows[0][0] != "result" {
		t.Fatalf("query tab: focus=%d log=%v draft=%q rows=%v", v.focus, v.logView, string(v.draft), v.snapshot.Rows)
	}
}

func TestQueryLogTableMetadata(t *testing.T) {
	table := queryLogTable([]QueryLogEntry{{Statement: "GET key", Time: "10:00", DateTime: "2024-01-02 10:00:00", Duration: "1.235ms", Hint: "wrong type", SuggestedStatement: "HGETALL key"}}, 0, 10, 0)
	row := table.Rows[0]
	timeCell := row.Cells["time"].(ui.TextCell)
	if timeCell.Text.String() != "10:00" || !strings.Contains(timeCell.Title, "2024-01-02 10:00:00") {
		t.Fatalf("time cell = %#v", timeCell)
	}
	statusCell := row.Cells["status"].(ui.TextCell)
	if statusCell.Text.String() != "success" || statusCell.Dot != ui.ToneSuccess {
		t.Fatalf("status cell = %#v, want success text and tone", statusCell)
	}
	if duration := row.Cells["duration"].(ui.TextCell).Text.String(); duration != "1.235ms" {
		t.Fatalf("duration = %q", duration)
	}
	message := row.Cells["message"].(ui.TextCell)
	if !strings.Contains(message.Title, "wrong type") || !strings.Contains(message.Title, "HGETALL key") {
		t.Fatalf("message advisories missing: %#v", message)
	}
}

func TestQueryLogActionsWorkFromPinnedTable(t *testing.T) {
	v := newViewer(Snapshot{Statement: "draft", QueryLog: []QueryLogEntry{{Statement: "select 1", Replayable: true}}})
	if changed, _ := v.input(context.Background(), nil, &tern.Action{ID: "main.query-log." + logActionKey("load", v.logGeneration, 0)}); !changed {
		t.Fatal("pinned query log Load button was ignored")
	}
	if string(v.draft) != "select 1" || v.focus != 0 {
		t.Fatalf("loaded draft = %q, focus %d", v.draft, v.focus)
	}
}

func TestQueryLogLoad(t *testing.T) {
	entries := []QueryLogEntry{
		{Statement: "redacted", Replayable: false},
		{Statement: "select '😀'", Replayable: true},
		{Statement: "select 3", Replayable: true},
	}
	v := newViewer(Snapshot{Statement: "draft😀", History: []string{"old"}, QueryLog: entries, QueryLogPageSize: 1, Rows: [][]string{{"result"}}})
	v.cursor, v.focus, v.logView = 2, 3, true
	hasLoad := func() bool {
		for _, child := range nativeLogActions(v) {
			if button, ok := child.(ui.Button); ok && button.Key == logActionKey("load", v.logGeneration, v.logRow) && button.Text == "Load" {
				return true
			}
		}
		return false
	}
	if hasLoad() {
		t.Fatal("non-replayable entry has a load button")
	}
	if changed, _ := v.input(context.Background(), nil, tern.Key{Name: "enter"}); !changed || v.logDetail == nil {
		t.Fatal("Enter did not open the query-log detail")
	}
	if changed, _ := v.input(context.Background(), nil, tern.Key{Name: "escape"}); !changed || v.logDetail != nil || v.focus != 3 {
		t.Fatal("Escape did not close the query-log detail")
	}
	if changed, stop := v.input(context.Background(), nil, &tern.Action{ID: "main.query-log." + logActionKey("load", v.logGeneration, v.logRow)}); changed || stop || string(v.draft) != "draft😀" || v.cursor != 2 || v.focus != 3 || v.logRow != 0 || v.snapshot.Rows[0][0] != "result" {
		t.Fatal("non-replayable entry changed viewer state")
	}
	v.key(tern.Key{Name: "n"})
	if !hasLoad() {
		t.Fatal("replayable entry has no load button")
	}
	changed, stop := v.input(context.Background(), nil, &tern.Action{ID: "main.query-log." + logActionKey("load", v.logGeneration, v.logRow)})
	if !changed || stop || string(v.draft) != entries[1].Statement || v.cursor != len([]rune(entries[1].Statement)) || v.focus != 0 || v.logRow != 1 || v.snapshot.Rows[0][0] != "result" {
		t.Fatal("button did not load selected query without changing results")
	}
	v.focus, v.logView = 3, true
	v.key(tern.Key{Name: "n"})
	if !v.key(tern.Key{Name: "l"}) || string(v.draft) != entries[2].Statement || v.focus != 0 {
		t.Fatal("l did not load selected query")
	}
	v.key(tern.Key{Name: "n", Ctrl: true})
	if string(v.draft) != entries[1].Statement {
		t.Fatal("Next query did not restore the previously loaded query")
	}
	v.input(context.Background(), nil, &tern.Action{ID: "dock.actions.next-query"})
	if string(v.draft) != "draft😀" || v.cursor != 2 {
		t.Fatal("Next query did not restore the displaced draft and cursor")
	}

	empty := newViewer(Snapshot{Statement: "keep"})
	empty.focus, empty.logView = 3, true
	if changed, _ := empty.input(context.Background(), nil, &tern.Action{ID: "main.query-log." + logActionKey("load", empty.logGeneration, empty.logRow)}); changed || empty.key(tern.Key{Name: "enter"}) || string(empty.draft) != "keep" {
		t.Fatal("empty log loaded a query")
	}
}

func TestQueryLogLoadRestoresHistoryDraft(t *testing.T) {
	v := newViewer(Snapshot{Statement: "unsent", History: []string{"old"}, QueryLog: []QueryLogEntry{{Statement: "logged", Replayable: true}}})
	v.cursor = 3
	v.historyMove(true)
	v.focus, v.logView = 3, true
	v.key(tern.Key{Name: "l"})
	v.historyMove(false)
	if string(v.draft) != "old" {
		t.Fatal("displaced history entry not restored")
	}
	v.historyMove(false)
	if string(v.draft) != "unsent" || v.cursor != 3 {
		t.Fatal("original history draft not restored")
	}
}

func TestQueryLogPagination(t *testing.T) {
	entries := []QueryLogEntry{
		{Statement: "one"}, {Statement: "two"}, {Statement: "three"},
		{Statement: "four"}, {Statement: "five"},
	}
	v := newViewer(Snapshot{QueryLog: entries, QueryLogPageSize: 2})
	v.focus, v.logView = 3, true
	v.key(tern.Key{Name: "n"})
	if v.logRow != 2 {
		t.Fatalf("next page selected row %d", v.logRow)
	}
	table := nativeLogTable(v)
	if len(table.Rows) != 2 || table.Selected != nativeQueryLogListID+"."+logActionKey("item", v.logGeneration, 2) {
		t.Fatalf("page table = %#v", table)
	}
	v.input(context.Background(), nil, &tern.Action{ID: "main.query-log.nextpage"})
	v.input(context.Background(), nil, &tern.Action{ID: "main.query-log.nextpage"})
	if v.logRow != 4 {
		t.Fatalf("last page selected row %d", v.logRow)
	}
	v.key(tern.Key{Name: "p"})
	if v.logRow != 2 {
		t.Fatalf("previous page selected row %d", v.logRow)
	}
	v.input(context.Background(), nil, &tern.Action{ID: "main.query-log.prevpage"})
	v.input(context.Background(), nil, &tern.Action{ID: "main.query-log.prevpage"})
	if v.logRow != 0 {
		t.Fatalf("first page selected row %d", v.logRow)
	}
	for _, step := range []struct {
		key  string
		want int
	}{
		{"page_down", 2}, {"page_down", 4}, {"page_down", 4},
		{"page_up", 2}, {"home", 0}, {"end", 4}, {"home", 0},
	} {
		v.key(tern.Key{Name: step.key})
		if v.logRow != step.want {
			t.Fatalf("%s selected row %d, want %d", step.key, v.logRow, step.want)
		}
	}
	empty := newViewer(Snapshot{})
	empty.focus, empty.logView = 3, true
	for _, key := range []string{"n", "page_up", "page_down", "home", "end"} {
		empty.key(tern.Key{Name: key})
		if empty.logRow != 0 {
			t.Fatalf("%s moved empty log", key)
		}
	}
}

func TestQueryLogRefreshPreservesResultsOnError(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"failure", errors.New("failed")},
		{"cancellation", context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := newViewer(Snapshot{Statement: "draft", Columns: []string{"old"}, Rows: [][]string{{"result"}}, QueryLog: []QueryLogEntry{{Statement: "old"}}})
			v.logRow = 2
			v.start(context.Background(), func(context.Context, string, bool) (Snapshot, error) {
				return Snapshot{QueryLog: []QueryLogEntry{{Statement: "draft", Status: tc.name}}}, tc.err
			}, false)
			v.finish(<-v.done)
			if v.snapshot.Rows[0][0] != "result" || v.snapshot.Columns[0] != "old" || string(v.draft) != "draft" {
				t.Fatal("error replaced prior results or draft")
			}
			if len(v.snapshot.QueryLog) != 1 || v.snapshot.QueryLog[0].Status != tc.name || v.logRow != 0 {
				t.Fatalf("query log not refreshed: %#v, selection %d", v.snapshot.QueryLog, v.logRow)
			}
		})
	}
	v := newViewer(Snapshot{Statement: "draft"})
	v.start(context.Background(), func(context.Context, string, bool) (Snapshot, error) {
		return Snapshot{QueryLog: []QueryLogEntry{{Statement: "draft", Status: "success"}}, Rows: [][]string{{"new"}}}, nil
	}, false)
	v.finish(<-v.done)
	if v.snapshot.QueryLog[0].Status != "success" || v.snapshot.Rows[0][0] != "new" || string(v.draft) != "draft" {
		t.Fatal("success did not update query log and results while retaining draft")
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

func TestEditorTypesLetterM(t *testing.T) {
	ctx := context.Background()
	v := newViewer(Snapshot{Schema: []SchemaItem{{Name: "orders", Kind: "table"}}})
	v.schemaRow, v.focus = 0, 0
	for _, r := range "from movies" {
		if changed, _ := v.input(ctx, nil, tern.Key{Name: string(r), Text: string(r)}); !changed {
			t.Fatalf("typing %q was not handled", r)
		}
	}
	if got := string(v.draft); got != "from movies" {
		t.Fatalf("draft = %q, want %q", got, "from movies")
	}
	if v.schemaForm != nil {
		t.Fatal("typing m opened a schema form")
	}
}

func TestEditorCtrlHomeEnd(t *testing.T) {
	v := newViewer(Snapshot{Statement: "one\ntwo"})
	v.cursor = 4
	v.key(tern.Key{Name: "home", Ctrl: true})
	if v.cursor != 0 {
		t.Fatalf("ctrl+home cursor = %d, want 0", v.cursor)
	}
	v.key(tern.Key{Name: "end", Ctrl: true})
	if v.cursor != len(v.draft) {
		t.Fatalf("ctrl+end cursor = %d, want %d", v.cursor, len(v.draft))
	}
	v.focus = 4
	v.filter, v.filterCursor = []rune("albums"), 2
	v.key(tern.Key{Name: "home", Ctrl: true})
	if v.filterCursor != 0 {
		t.Fatalf("filter ctrl+home cursor = %d, want 0", v.filterCursor)
	}
	v.key(tern.Key{Name: "end", Ctrl: true})
	if v.filterCursor != len(v.filter) {
		t.Fatalf("filter ctrl+end cursor = %d, want %d", v.filterCursor, len(v.filter))
	}
}

func TestEditorHistoryRestoresDraftAndBounds(t *testing.T) {
	v := newViewer(Snapshot{Statement: "draft😀", History: []string{"new", "old"}})
	v.cursor = 2
	for _, tc := range []struct {
		key, draft string
		cursor     int
	}{
		{"ctrl+n", "draft😀", 2},
		{"ctrl+p", "new", 3},
		{"ctrl+p", "old", 3},
		{"ctrl+p", "old", 3},
		{"ctrl+n", "new", 3},
		{"ctrl+n", "draft😀", 2},
		{"ctrl+n", "draft😀", 2},
	} {
		v.key(tern.Key{Name: strings.TrimPrefix(tc.key, "ctrl+"), Ctrl: true})
		if string(v.draft) != tc.draft || v.cursor != tc.cursor {
			t.Fatalf("%s: draft = %q, cursor = %d", tc.key, string(v.draft), v.cursor)
		}
	}
	v.key(tern.Key{Name: "p", Ctrl: true})
	if !v.edit(&tern.Edit{ID: "dock.editor", From: 3, To: 3, Text: "!", Cursor: 4, Len: 3}) {
		t.Fatal("native edit after recall rejected")
	}
	v.key(tern.Key{Name: "n", Ctrl: true})
	if string(v.draft) != "draft😀" || v.cursor != 2 {
		t.Fatalf("draft not restored after edit: %q, %d", string(v.draft), v.cursor)
	}
}

func TestHistoryButtonsRecallAndRestoreEditorFocus(t *testing.T) {
	v := newViewer(Snapshot{Statement: "draft", History: []string{"new", "old"}})
	v.cursor = 2
	v.focus = 2
	for _, tc := range []struct {
		id, label, draft string
		cursor           int
	}{
		{"previous-query", "Previous query", "new", 3},
		{"previous-query", "Previous query", "old", 3},
		{"previous-query", "Previous query", "old", 3},
		{"next-query", "Next query", "new", 3},
		{"next-query", "Next query", "draft", 2},
	} {
		found := false
		pane, _ := v.workspacePane(v.viewTabs()).(ui.Col)
		for _, node := range pane.Children {
			if row, ok := node.(ui.Row); ok {
				for _, child := range row.Children {
					if button, ok := child.(ui.Button); ok && button.Key == tc.id && button.Text == tc.label {
						found = true
					}
				}
			}
		}
		if !found {
			t.Fatalf("missing %s button", tc.label)
		}
		changed, stop := v.input(context.Background(), nil, &tern.Action{ID: "dock.actions." + tc.id})
		if !changed || stop || v.focus != 0 || string(v.draft) != tc.draft || v.cursor != tc.cursor {
			t.Fatalf("%s: draft = %q, cursor = %d, focus = %d", tc.id, string(v.draft), v.cursor, v.focus)
		}
	}
}

func TestHistoryUpdatedFromQuerySnapshots(t *testing.T) {
	v := newViewer(Snapshot{Statement: "select", History: []string{"before"}})
	query := func(context.Context, string, bool) (Snapshot, error) {
		return Snapshot{History: []string{"failed", "before"}}, errors.New("failed")
	}
	v.start(context.Background(), query, false)
	v.finish(<-v.done)
	v.key(tern.Key{Name: "p", Ctrl: true})
	if string(v.draft) != "failed" {
		t.Fatalf("history after failure = %q", string(v.draft))
	}
	query = func(context.Context, string, bool) (Snapshot, error) {
		return Snapshot{History: []string{"success", "failed"}}, nil
	}
	v.start(context.Background(), query, false)
	v.finish(<-v.done)
	v.key(tern.Key{Name: "p", Ctrl: true})
	if string(v.draft) != "success" {
		t.Fatalf("history after success = %q", string(v.draft))
	}
	v.key(tern.Key{Name: "n", Ctrl: true})
	if string(v.draft) != "select" {
		t.Fatalf("draft after query = %q", string(v.draft))
	}
}

func TestCanceledQueryRetainsResultsAndHistoryDraft(t *testing.T) {
	v := newViewer(Snapshot{Statement: "unsent", History: []string{"older"}, Rows: [][]string{{"result"}}})
	v.key(tern.Key{Name: "p", Ctrl: true})
	v.start(context.Background(), func(context.Context, string, bool) (Snapshot, error) {
		return Snapshot{History: []string{"canceled", "older"}}, context.Canceled
	}, false)
	v.finish(<-v.done)
	if v.snapshot.Rows[0][0] != "result" || v.message != context.Canceled.Error() {
		t.Fatal("cancellation did not preserve results and report the error")
	}
	v.key(tern.Key{Name: "p", Ctrl: true})
	if string(v.draft) != "canceled" {
		t.Fatalf("history after cancellation = %q", string(v.draft))
	}
	v.key(tern.Key{Name: "n", Ctrl: true})
	if string(v.draft) != "unsent" {
		t.Fatalf("draft after cancellation = %q", string(v.draft))
	}
}

func TestEditorLineBoundariesAndSelection(t *testing.T) {
	v := newViewer(Snapshot{Statement: "first\n😀middle\nlast"})
	v.cursor = 9
	v.key(tern.Key{Name: "home"})
	if v.cursor != 6 {
		t.Fatalf("home = %d, want start of second line", v.cursor)
	}
	v.key(tern.Key{Name: "end", Shift: true})
	from, to := v.selection()
	if from != 6 || to != 13 {
		t.Fatalf("shift-end selection = %d:%d", from, to)
	}
	v.key(tern.Key{Text: "replacement"})
	if string(v.draft) != "first\nreplacement\nlast" {
		t.Fatalf("replacement = %q", string(v.draft))
	}
	v.key(tern.Key{Name: "z", Ctrl: true})
	if string(v.draft) != "first\n😀middle\nlast" {
		t.Fatalf("undo = %q", string(v.draft))
	}
	v.key(tern.Key{Name: "home", Ctrl: true})
	if v.cursor != 0 {
		t.Fatalf("ctrl-home = %d", v.cursor)
	}
	v.key(tern.Key{Name: "end", Ctrl: true})
	if v.cursor != len(v.draft) {
		t.Fatalf("ctrl-end = %d", v.cursor)
	}
	v.key(tern.Key{Name: "home"})
	v.key(tern.Key{Name: "home", Shift: true})
	from, to = v.selection()
	if from != to || from != 14 {
		t.Fatalf("empty selection at line start = %d:%d", from, to)
	}
}

func TestQueryLogReplayPreservesDraftAndConfirmation(t *testing.T) {
	ctx := context.Background()
	v := newViewer(Snapshot{Statement: "unsent draft", QueryLog: []QueryLogEntry{
		{Statement: "DELETE FROM items", Replayable: true, DirectReplay: true},
		{Statement: "redacted", Replayable: false},
	}})
	v.logView = true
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
		return Snapshot{Rows: [][]string{{"done"}}}, nil
	}
	v.logRow = 1
	v.input(ctx, query, &tern.Action{ID: "main.query-log." + logActionKey("replay", v.logGeneration, v.logRow)})
	if v.cancel != nil {
		t.Fatal("non-replayable entry started")
	}
	v.logRow = 0
	v.input(ctx, query, &tern.Action{ID: "main.query-log." + logActionKey("replay", v.logGeneration, v.logRow)})
	v.finish(<-v.done)
	if got := <-calls; got.statement != "DELETE FROM items" || got.confirmed {
		t.Fatalf("initial replay = %#v", got)
	}
	if v.confirm != "DELETE FROM items" || string(v.draft) != "unsent draft" {
		t.Fatal("replay lost confirmation or draft")
	}
	v.input(ctx, query, &tern.Action{ID: "layer.query-confirm.foot.accept"})
	v.finish(<-v.done)
	if got := <-calls; got.statement != "DELETE FROM items" || !got.confirmed {
		t.Fatalf("confirmed replay = %#v", got)
	}
	if string(v.draft) != "unsent draft" || v.snapshot.Rows[0][0] != "done" || !v.results || v.logView {
		t.Fatal("replay lost draft or did not display the result")
	}
}

func TestStopWaitsForSupersededSchemaInspections(t *testing.T) {
	v := newViewer(Snapshot{Schema: []SchemaItem{{Name: "items", Kind: "table"}}})
	started := make(chan SchemaSection, 2)
	canceled := make(chan SchemaSection, 2)
	release := make(chan struct{})
	v.inspect = func(ctx context.Context, _ SchemaItem, section SchemaSection) (SchemaInspection, error) {
		started <- section
		<-ctx.Done()
		canceled <- section
		<-release
		return SchemaInspection{}, ctx.Err()
	}
	if !v.startInspect(context.Background()) {
		t.Fatal("inspection did not start")
	}
	<-started
	v.loadInspectSection(context.Background(), SchemaIndexes)
	<-started
	<-canceled // switching sections cancels the first inspection
	stopped := make(chan struct{})
	go func() {
		v.stop()
		close(stopped)
	}()
	<-canceled // stopping cancels the current inspection
	select {
	case <-stopped:
		t.Fatal("stop returned while canceled inspections still used the service")
	default:
	}
	close(release)
	<-stopped
}

func TestEditorVerticalMovement(t *testing.T) {
	v := newViewer(Snapshot{Statement: "a😀b\n界\nxyz"})
	v.cursor = 3
	for _, tc := range []struct {
		key    string
		cursor int
	}{
		{"up", 3},
		{"down", 5},
		{"down", 9},
		{"down", 9},
		{"up", 5},
		{"up", 3},
	} {
		v.key(tern.Key{Name: tc.key})
		if v.cursor != tc.cursor {
			t.Fatalf("%s: cursor = %d, want %d", tc.key, v.cursor, tc.cursor)
		}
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
	v.input(context.Background(), query, &tern.Action{ID: "dock.actions.run"})
	v.finish(<-v.done)
	v.input(context.Background(), query, &tern.Action{ID: "layer.query-confirm.foot.cancel"})
	if v.confirm != "" || v.message != "Cancelled" {
		t.Fatal("pointer decline failed")
	}
}

func TestUnsupportedTern(t *testing.T) {
	t.Setenv("TERN_TSP", "0")
	draft, err := Run(context.Background(), Snapshot{Statement: "select 1"}, nil, nil, bytes.NewReader(nil), &bytes.Buffer{})
	if draft != "select 1" {
		t.Fatalf("draft = %q", draft)
	}
	if !errors.Is(err, tern.ErrUnsupported) {
		t.Fatalf("Run error = %v, want tern.ErrUnsupported", err)
	}
}

// nativeLogTable returns the query log table from the pinned pane.
func nativeLogTable(v *viewer) ui.Table {
	pane, ok := v.queryLogPane().(ui.Col)
	if !ok || len(pane.Children) < 2 {
		return ui.Table{}
	}
	table, _ := pane.Children[1].(ui.Table)
	return table
}

// nativeLogActions returns the selected entry's action buttons in the
// query log header.
func nativeLogActions(v *viewer) []tern.Element {
	pane, ok := v.queryLogPane().(ui.Col)
	if !ok || len(pane.Children) == 0 {
		return nil
	}
	header, ok := pane.Children[0].(ui.Row)
	if !ok || len(header.Children) < 2 {
		return nil
	}
	end, ok := header.Children[1].(ui.Row)
	if !ok {
		return nil
	}
	return end.Children
}

// nativeEditor returns the workspace editor node.
func nativeEditor(v *viewer) ui.Editor {
	pane, ok := v.workspacePane(v.viewTabs()).(ui.Col)
	if !ok {
		return ui.Editor{}
	}
	for _, child := range pane.Children {
		if editor, ok := child.(ui.Editor); ok {
			return editor
		}
	}
	return ui.Editor{}
}

func TestSchemaPointerSelectionOpensColumns(t *testing.T) {
	ctx := context.Background()
	v := newViewer(Snapshot{Schema: []SchemaItem{{Name: "items", Kind: "table"}}})
	v.focus = 1
	v.inspect = func(context.Context, SchemaItem, SchemaSection) (SchemaInspection, error) {
		return SchemaInspection{Columns: []SchemaColumn{{Name: "id", Type: "INTEGER", PrimaryKey: 1}}}, nil
	}
	if changed, _ := v.input(ctx, nil, &tern.Select{ID: "main.schema", Item: nativeSchemaListID + ".item0"}); !changed {
		t.Fatal("pointer selection was ignored")
	}
	if !v.inspectOpen || v.inspectSection != SchemaColumns {
		t.Fatalf("selection did not open columns: open=%v section=%q", v.inspectOpen, v.inspectSection)
	}
	v.finishInspect(<-v.inspectDone)
	if len(v.inspection.Columns) != 1 || v.inspection.Columns[0].Name != "id" {
		t.Fatalf("columns not loaded: %#v", v.inspection.Columns)
	}
}

func tableJSON(t *testing.T, table ui.Table) string {
	t.Helper()
	encoded, err := json.Marshal(table)
	if err != nil {
		t.Fatalf("encode table: %v", err)
	}
	return string(encoded)
}

func TestBrowseFilterPanelToggleAndHeaderSort(t *testing.T) {
	ctx := context.Background()
	requests := make(chan sharedsql.BrowseOptions, 8)
	v := newViewer(Snapshot{
		Schema: []SchemaItem{{Name: "items", Kind: "table"}},
		Browse: func(_ context.Context, _ SchemaItem, options sharedsql.BrowseOptions) (Snapshot, bool, error) {
			requests <- options
			return Snapshot{Columns: []string{"id", "name"}, Rows: [][]string{{"1", "a"}}}, false, nil
		},
	})
	defer v.stop()
	v.startBrowse(ctx)
	<-requests
	v.finishBrowse(<-v.browseDone)
	if changed, _ := v.input(ctx, nil, &tern.Action{ID: "main.browse.filter-toggle"}); !changed || !v.browseFilterOpen || v.focus != 5 {
		t.Fatalf("filter panel did not open: changed=%v open=%v focus=%d", changed, v.browseFilterOpen, v.focus)
	}
	if changed, _ := v.input(ctx, nil, &tern.Action{ID: "main.browse.filter-toggle"}); !changed || v.browseFilterOpen || v.focus != 2 {
		t.Fatalf("filter panel did not close: changed=%v open=%v focus=%d", changed, v.browseFilterOpen, v.focus)
	}
	sortHeader := func() {
		t.Helper()
		changed, _ := v.input(ctx, nil, &tern.Action{ID: "main.browse.results.table", Act: "sort", Value: map[string]any{"col": "c1", "dir": "asc"}})
		if !changed {
			t.Fatal("header sort ignored")
		}
	}
	sortHeader()
	if options := <-requests; !slices.Equal(options.Sorts, []sharedsql.BrowseSort{{Column: "name"}}) {
		t.Fatalf("ascending sort = %#v", options.Sorts)
	}
	v.finishBrowse(<-v.browseDone)
	sortHeader()
	if options := <-requests; !slices.Equal(options.Sorts, []sharedsql.BrowseSort{{Column: "name", Descending: true}}) {
		t.Fatalf("descending sort = %#v", options.Sorts)
	}
	v.finishBrowse(<-v.browseDone)
	sortHeader()
	if options := <-requests; len(options.Sorts) != 0 {
		t.Fatalf("sort cycle did not clear: %#v", options.Sorts)
	}
	v.finishBrowse(<-v.browseDone)
	if v.browseCol != 1 {
		t.Fatalf("header sort did not select its column: %d", v.browseCol)
	}
}

func TestBrowseTableMenuSwitchesTable(t *testing.T) {
	ctx := context.Background()
	requests := make(chan struct {
		item    SchemaItem
		options sharedsql.BrowseOptions
	}, 4)
	v := newViewer(Snapshot{
		Schema: []SchemaItem{
			{Name: "first", Kind: "table"},
			{Name: "second", Kind: "table"},
			{Name: "third", Kind: "view"},
		},
		Browse: func(_ context.Context, item SchemaItem, options sharedsql.BrowseOptions) (Snapshot, bool, error) {
			requests <- struct {
				item    SchemaItem
				options sharedsql.BrowseOptions
			}{item, options}
			return Snapshot{Columns: []string{"id"}, Rows: [][]string{{"1"}}}, false, nil
		},
	})
	defer v.stop()
	v.startBrowse(ctx)
	first := <-requests
	if first.item.Name != "first" {
		t.Fatalf("opened %q", first.item.Name)
	}
	v.finishBrowse(<-v.browseDone)
	if changed, _ := v.input(ctx, nil, &tern.Action{ID: "main.browse.table-menu", Act: "table-2"}); !changed {
		t.Fatal("table menu selection ignored")
	}
	next := <-requests
	if next.item.Name != "third" || v.browseItem.Name != "third" || v.schemaRow != 2 {
		t.Fatalf("switched to %q (schema row %d)", next.item.Name, v.schemaRow)
	}
	v.finishBrowse(<-v.browseDone)
	if changed, _ := v.input(ctx, nil, &tern.Action{ID: "main.browse.table-menu", Act: "table-9"}); changed {
		t.Fatal("accepted an out-of-range table")
	}
	if changed, _ := v.input(ctx, nil, &tern.Action{ID: "main.browse.table-menu", Act: "table-0"}); !changed {
		t.Fatal("did not return to the first table")
	}
	back := <-requests
	if back.item.Name != "first" || len(back.options.Filters) != 0 {
		t.Fatalf("returning to the first table = %#v", back)
	}
	v.finishBrowse(<-v.browseDone)
}

func TestRunQueryUsesEditorSelection(t *testing.T) {
	ctx := context.Background()
	statements := make(chan string, 1)
	v := newViewer(Snapshot{})
	defer v.stop()
	v.draft = []rune("SELECT 1; SELECT 2;")
	v.selecting = true
	v.anchor = 0
	v.cursor = len("SELECT 1;")
	v.start(ctx, func(_ context.Context, statement string, _ bool) (Snapshot, error) {
		statements <- statement
		return Snapshot{}, nil
	}, false)
	if got := <-statements; got != "SELECT 1;" {
		t.Fatalf("executed statement = %q, want editor selection", got)
	}
}

func TestSchemaDefinitionAndLineageDetails(t *testing.T) {
	v := newViewer(Snapshot{
		Schema: []SchemaItem{
			{Name: "orders", Kind: "table"},
			{Name: "order_totals", Kind: "view", Definition: "CREATE VIEW order_totals AS SELECT id FROM orders"},
			{Name: "audit_trigger", Kind: "trigger", Definition: "CREATE TRIGGER audit_trigger AFTER INSERT ON orders FOR EACH ROW SELECT 1"},
		},
		Lineage: func(item SchemaItem) (string, error) {
			return "view order_totals ← columns: id", nil
		},
	})
	defer v.stop()
	// v on a view shows its definition; Enter on a non-inspectable trigger
	// opens the same overlay.
	v.focus, v.schemaRow = 1, 1
	v.input(context.Background(), nil, tern.Key{Name: "v"})
	if v.cellDetail == nil || v.cellDetail.heading != "Definition" || !strings.Contains(v.cellDetail.value, "CREATE VIEW") {
		t.Fatalf("definition overlay = %#v", v.cellDetail)
	}
	v.cellDetail = nil
	v.input(context.Background(), nil, tern.Key{Name: "escape"})
	v.focus, v.schemaRow = 1, 2
	v.input(context.Background(), nil, tern.Key{Name: "enter"})
	if v.cellDetail == nil || !strings.Contains(v.cellDetail.value, "CREATE TRIGGER") {
		t.Fatalf("trigger definition overlay = %#v", v.cellDetail)
	}
	v.cellDetail = nil
	v.input(context.Background(), nil, tern.Key{Name: "escape"})
	v.schemaRow = 0
	// Lineage palette action shows the local report for the selected table.
	ok, stop := v.runPaletteAction(context.Background(), nil, "schema-lineage")
	if !ok || stop || v.cellDetail == nil || v.cellDetail.heading != "Lineage" || !strings.Contains(v.cellDetail.value, "order_totals") {
		t.Fatalf("lineage action ok=%v stop=%v detail=%#v", ok, stop, v.cellDetail)
	}
}

func TestResultSetCopyDetail(t *testing.T) {
	one, two := "1", "Alice"
	v := newViewer(Snapshot{Columns: []string{"id", "name"}, Rows: [][]string{{"1", "Alice"}}, RawRows: [][]*string{{&one, &two}}})
	defer v.stop()
	if ok, _ := v.runPaletteAction(context.Background(), nil, "copy-resultset"); !ok {
		t.Fatal("copy-resultset action did not run")
	}
	if v.cellDetail == nil || v.cellDetail.heading != "Result set (TSV)" || !strings.HasPrefix(v.cellDetail.value, "id\tname\n1\tAlice") {
		t.Fatalf("result set detail = %#v", v.cellDetail)
	}
}

func TestDataFormSubmitsRequest(t *testing.T) {
	var got DataActionRequest
	v := newViewer(Snapshot{
		Columns: []string{"id"}, Rows: [][]string{{"1"}},
		DataAction: func(_ context.Context, request DataActionRequest) (string, error) {
			got = request
			return "Exported 1 rows", nil
		},
	})
	defer v.stop()
	v.openDataForm("export")
	if v.dataForm == nil {
		t.Fatal("data form did not open")
	}
	v.dataForm.value = "/tmp/out.json"
	if changed := v.dataFormInput(context.Background(), tern.Key{Name: "enter"}); !changed {
		t.Fatal("enter did not submit")
	}
	if v.dataForm != nil || v.message != "Exported 1 rows" {
		t.Fatalf("form=%#v message=%q", v.dataForm, v.message)
	}
	if got.Action != "export" || got.Path != "/tmp/out.json" || got.Format != "json" {
		t.Fatalf("request = %#v", got)
	}
}
