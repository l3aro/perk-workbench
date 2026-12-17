package app

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
	"github.com/l3aro/perk-workbench/internal/workbench/ternview"
	tea "github.com/l3aro/perk-workbench/third_party/bubbletea"
	"github.com/stencil-hq/tern-sdk/go/tern"
)

type ternInspectService struct {
	sharedsql.Service
	tableInfo       func(context.Context, string) ([]sharedsql.ColumnInfo, error)
	listIndexes     func(context.Context, string) ([]sharedsql.IndexInfo, error)
	listForeignKeys func(context.Context, string) ([]sharedsql.ForeignKeyInfo, error)
}

func (s *ternInspectService) TableInfo(ctx context.Context, target string) ([]sharedsql.ColumnInfo, error) {
	return s.tableInfo(ctx, target)
}

func (s *ternInspectService) ListIndexes(ctx context.Context, target string) ([]sharedsql.IndexInfo, error) {
	return s.listIndexes(ctx, target)
}

func (s *ternInspectService) ListForeignKeys(ctx context.Context, target string) ([]sharedsql.ForeignKeyInfo, error) {
	return s.listForeignKeys(ctx, target)
}

type ternBrowseService struct {
	sharedsql.Service
	browse func(context.Context, string, sharedsql.BrowseOptions) (sharedsql.Result, error)
}

func (s *ternBrowseService) BrowseTable(ctx context.Context, target string, options sharedsql.BrowseOptions) (sharedsql.Result, error) {
	return s.browse(ctx, target, options)
}

func TestTernBrowseTargetsBoundsAndRawValues(t *testing.T) {
	raw := "raw\n" + strings.Repeat("x", 400)
	display := "\x1b[31m" + strings.Repeat("x", 400)
	for _, tc := range []struct{ product, kind, database, name, target string }{
		{"SQLite", "table", "main", "people", "people"},
		{"MySQL", "view", "archive", "people", "archive.people"},
		{"PostgreSQL", "table", "app", "public.people", "public.people"},
		{"MongoDB", "collection", "app", "people", "people"},
	} {
		t.Run(tc.product, func(t *testing.T) {
			service := &ternBrowseService{browse: func(_ context.Context, target string, options sharedsql.BrowseOptions) (sharedsql.Result, error) {
				if target != tc.target || options.Offset != 100 || options.Limit != 1 {
					t.Fatalf("target %q options %#v", target, options)
				}
				return sharedsql.Result{
					Columns:         []string{"value", "null"},
					Rows:            [][]*string{{&display, nil}, {&display, nil}},
					UntruncatedRows: [][]*string{{&raw, nil}, {&raw, nil}},
				}, nil
			}}
			browse := ternBrowser(service, sharedsql.DatabaseInfo{Product: tc.product}, false, sharedsql.WriteCapabilities{})
			result, more, err := browse(context.Background(), ternview.SchemaItem{Name: tc.name, Database: tc.database, Kind: tc.kind}, sharedsql.BrowseOptions{Offset: 100, Limit: 1})
			if err != nil || !more || len(result.Rows) != 1 || len(result.RawRows) != 1 || *result.RawRows[0][0] != raw || !result.Nulls[0][1] || strings.Contains(result.Rows[0][0], "\x1b") || len([]rune(result.Rows[0][0])) > 300 {
				t.Fatalf("result %#v, more %t, error %v", result, more, err)
			}
		})
	}
}

func TestTernBrowseDisplayLimit(t *testing.T) {
	for _, count := range []int{299, 300, 301} {
		value := strings.Repeat("界", count)
		service := &ternBrowseService{browse: func(context.Context, string, sharedsql.BrowseOptions) (sharedsql.Result, error) {
			return sharedsql.Result{Columns: []string{"value"}, Rows: [][]*string{{&value}}}, nil
		}}
		result, _, err := ternBrowser(service, sharedsql.DatabaseInfo{Product: "SQLite"}, false, sharedsql.WriteCapabilities{})(context.Background(), ternview.SchemaItem{Name: "items", Kind: "table"}, sharedsql.BrowseOptions{Limit: 1})
		if err != nil {
			t.Fatal(err)
		}
		want := value
		if count > 300 {
			want = strings.Repeat("界", 299) + "…"
		}
		if got := result.Rows[0][0]; got != want {
			t.Fatalf("%d runes: got %q, want %q", count, got, want)
		}
	}
}

func TestTernBrowsePropagatesOptions(t *testing.T) {
	options := sharedsql.BrowseOptions{
		Columns: []string{"id", "display name"},
		Filters: []sharedsql.BrowseFilter{
			{Column: "display name", Operator: sharedsql.BrowseFilterLike, Value: "O'Reilly%"},
			{Column: "deleted", Operator: sharedsql.BrowseFilterIsNull},
		},
		Sorts:  []sharedsql.BrowseSort{{Column: "display name", Descending: true}, {Column: "id"}},
		Offset: 25,
		Limit:  25,
	}
	want := sharedsql.BrowseOptions{
		Columns: []string{"id", "display name"},
		Filters: []sharedsql.BrowseFilter{
			{Column: "display name", Operator: sharedsql.BrowseFilterLike, Value: "O'Reilly%"},
			{Column: "deleted", Operator: sharedsql.BrowseFilterIsNull},
		},
		Sorts:  []sharedsql.BrowseSort{{Column: "display name", Descending: true}, {Column: "id"}},
		Offset: 25,
		Limit:  25,
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	service := &ternBrowseService{browse: func(gotCtx context.Context, target string, got sharedsql.BrowseOptions) (sharedsql.Result, error) {
		if gotCtx != ctx || target != "items" || !reflect.DeepEqual(got, want) {
			t.Fatalf("context = %v, target = %q, options = %#v; want original context, items, %#v", gotCtx, target, got, want)
		}
		return sharedsql.Result{HasMore: true}, nil
	}}
	_, more, err := ternBrowser(service, sharedsql.DatabaseInfo{}, false, sharedsql.WriteCapabilities{})(ctx, ternview.SchemaItem{Name: "items", Kind: "table"}, options)
	if err != nil || !more || !reflect.DeepEqual(options, want) {
		t.Fatalf("more = %t, error = %v, options = %#v; want more, no error, and unchanged options %#v", more, err, options, want)
	}
}

func TestTernBrowseRejectsInvalidBounds(t *testing.T) {
	service := &ternBrowseService{browse: func(context.Context, string, sharedsql.BrowseOptions) (sharedsql.Result, error) {
		t.Fatal("invalid request reached service")
		return sharedsql.Result{}, nil
	}}
	browse := ternBrowser(service, sharedsql.DatabaseInfo{}, false, sharedsql.WriteCapabilities{})
	item := ternview.SchemaItem{Name: "items", Kind: "table"}
	for _, tc := range []struct {
		name    string
		options sharedsql.BrowseOptions
	}{
		{"negative offset", sharedsql.BrowseOptions{Offset: -1, Limit: 1}},
		{"zero limit", sharedsql.BrowseOptions{Limit: 0}},
		{"negative limit", sharedsql.BrowseOptions{Limit: -1}},
		{"limit above maximum", sharedsql.BrowseOptions{Limit: sharedsql.MaxRows + 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := browse(context.Background(), item, tc.options)
			if err == nil {
				t.Fatal("expected invalid browse request error")
			}
		})
	}
}

func TestTernBrowseErrorsAndCancellation(t *testing.T) {
	item := ternview.SchemaItem{Name: "items", Kind: "table"}
	options := sharedsql.BrowseOptions{Limit: 1}
	serviceErr := errors.New("browse failed")
	calls := 0
	service := &ternBrowseService{browse: func(ctx context.Context, _ string, _ sharedsql.BrowseOptions) (sharedsql.Result, error) {
		calls++
		if err := ctx.Err(); err != nil {
			return sharedsql.Result{}, err
		}
		return sharedsql.Result{}, serviceErr
	}}
	browse := ternBrowser(service, sharedsql.DatabaseInfo{}, false, sharedsql.WriteCapabilities{})

	if _, more, err := browse(context.Background(), item, options); !errors.Is(err, serviceErr) || more || calls != 1 {
		t.Fatalf("service error = %v, more = %t, calls = %d", err, more, calls)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, more, err := browse(ctx, item, options); !errors.Is(err, context.Canceled) || more || calls != 1 {
		t.Fatalf("canceled error = %v, more = %t, calls = %d", err, more, calls)
	}
	service.browse = func(ctx context.Context, _ string, _ sharedsql.BrowseOptions) (sharedsql.Result, error) {
		cancel()
		<-ctx.Done()
		return sharedsql.Result{}, ctx.Err()
	}
	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	if _, more, err := browse(ctx, item, options); !errors.Is(err, context.Canceled) || more {
		t.Fatalf("in-flight cancellation error = %v, more = %t", err, more)
	}
}

func TestTernBrowseCancellationAfterServiceReturn(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	service := &ternBrowseService{browse: func(context.Context, string, sharedsql.BrowseOptions) (sharedsql.Result, error) {
		cancel()
		return sharedsql.Result{}, nil
	}}
	_, _, err := ternBrowser(service, sharedsql.DatabaseInfo{}, false, sharedsql.WriteCapabilities{})(ctx, ternview.SchemaItem{Name: "items", Kind: "table"}, sharedsql.BrowseOptions{Limit: 100})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want cancellation", err)
	}
}

func TestTernSchemaInspectorTargetsAndMetadata(t *testing.T) {
	defaultValue := "42"
	for _, tc := range []struct {
		product, kind, database, name, target string
	}{
		{"SQLite", "table", "main", "people", "people"},
		{"MySQL", "view", "archive", "people", "archive.people"},
		{"PostgreSQL", "table", "app", "public.people", "public.people"},
		{"MongoDB", "collection", "app", "people", "people"},
	} {
		t.Run(tc.product, func(t *testing.T) {
			var target string
			service := &ternInspectService{
				tableInfo: func(_ context.Context, got string) ([]sharedsql.ColumnInfo, error) {
					target = got
					return []sharedsql.ColumnInfo{
						{Name: "id", Type: "INTEGER", Attributes: "unsigned", DefaultValue: &defaultValue, PrimaryKey: 2},
						{Name: "note", Type: "TEXT", Nullable: true},
					}, nil
				},
				listIndexes: func(_ context.Context, got string) ([]sharedsql.IndexInfo, error) {
					target = got
					return []sharedsql.IndexInfo{{Name: "idx", Unique: true, PrimaryKey: true, Columns: []string{"id", "note"}}}, nil
				},
				listForeignKeys: func(_ context.Context, got string) ([]sharedsql.ForeignKeyInfo, error) {
					target = got
					return []sharedsql.ForeignKeyInfo{{
						ID: "fk", Columns: []string{"id", "note"}, ReferenceTable: "parent", ReferenceSchema: "other",
						ReferenceColumns: []string{"a", "b"}, OnDelete: "CASCADE", OnUpdate: "RESTRICT",
					}}, nil
				},
			}
			inspect := ternSchemaInspector(service, sharedsql.DatabaseInfo{Product: tc.product})
			item := ternview.SchemaItem{Name: tc.name, Database: tc.database, Kind: tc.kind}
			for _, section := range []struct {
				name ternview.SchemaSection
				want ternview.SchemaInspection
			}{
				{ternview.SchemaColumns, ternview.SchemaInspection{Columns: []ternview.SchemaColumn{
					{Name: "id", Type: "INTEGER", Attributes: "unsigned", Default: &defaultValue, PrimaryKey: 2},
					{Name: "note", Type: "TEXT", Nullable: true},
				}}},
				{ternview.SchemaIndexes, ternview.SchemaInspection{Indexes: []ternview.SchemaIndex{
					{Name: "idx", Unique: true, PrimaryKey: true, Columns: []string{"id", "note"}},
				}}},
				{ternview.SchemaForeignKeys, ternview.SchemaInspection{ForeignKeys: []ternview.SchemaForeignKey{{
					ID: "fk", Columns: []string{"id", "note"}, ReferenceTable: "parent", ReferenceSchema: "other",
					ReferenceColumns: []string{"a", "b"}, OnDelete: "CASCADE", OnUpdate: "RESTRICT",
				}}}},
			} {
				t.Run(string(section.name), func(t *testing.T) {
					target = ""
					got, err := inspect(context.Background(), item, section.name)
					if err != nil || target != tc.target || !reflect.DeepEqual(got, section.want) {
						t.Fatalf("target = %q, inspection = %#v, err = %v; want %q, %#v", target, got, err, tc.target, section.want)
					}
				})
			}
		})
	}
}

func TestTernSchemaInspectorRejectsInvalidRequests(t *testing.T) {
	inspect := ternSchemaInspector(&ternInspectService{}, sharedsql.DatabaseInfo{})
	for _, tc := range []struct {
		item    ternview.SchemaItem
		section ternview.SchemaSection
	}{
		{ternview.SchemaItem{Name: "db", Kind: "database"}, ternview.SchemaColumns},
		{ternview.SchemaItem{Name: "schema", Kind: "schema"}, ternview.SchemaIndexes},
		{ternview.SchemaItem{Name: " ", Kind: "table"}, ternview.SchemaForeignKeys},
		{ternview.SchemaItem{Name: "people", Kind: "table"}, ternview.SchemaSection("invalid")},
	} {
		if _, err := inspect(context.Background(), tc.item, tc.section); err == nil {
			t.Errorf("inspect %#v section %q succeeded", tc.item, tc.section)
		}
	}
}

func TestTernSchemaInspectorErrorsAndCancellation(t *testing.T) {
	item := ternview.SchemaItem{Name: "people", Kind: "table"}
	serviceErr := errors.New("metadata unavailable")
	for _, section := range []ternview.SchemaSection{ternview.SchemaColumns, ternview.SchemaIndexes, ternview.SchemaForeignKeys} {
		t.Run(string(section), func(t *testing.T) {
			calls := 0
			var run func(context.Context) error
			service := &ternInspectService{
				tableInfo: func(ctx context.Context, _ string) ([]sharedsql.ColumnInfo, error) {
					calls++
					return nil, run(ctx)
				},
				listIndexes: func(ctx context.Context, _ string) ([]sharedsql.IndexInfo, error) {
					calls++
					return nil, run(ctx)
				},
				listForeignKeys: func(ctx context.Context, _ string) ([]sharedsql.ForeignKeyInfo, error) {
					calls++
					return nil, run(ctx)
				},
			}
			inspect := ternSchemaInspector(service, sharedsql.DatabaseInfo{})
			run = func(context.Context) error { return serviceErr }
			if _, err := inspect(context.Background(), item, section); !errors.Is(err, serviceErr) || calls != 1 {
				t.Fatalf("service error = %v, calls = %d", err, calls)
			}
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			if _, err := inspect(ctx, item, section); !errors.Is(err, context.Canceled) || calls != 1 {
				t.Fatalf("pre-canceled error = %v, calls = %d", err, calls)
			}
			ctx, cancel = context.WithCancel(context.Background())
			run = func(context.Context) error {
				cancel()
				return nil
			}
			if _, err := inspect(ctx, item, section); !errors.Is(err, context.Canceled) || calls != 2 {
				t.Fatalf("canceled during call error = %v, calls = %d", err, calls)
			}
		})
	}
}

func ternTestAttach(model *Model) {
	runtime := NewTernRuntime()
	runtime.Attach(tea.NewProgram(*model))
	model.SetTernRuntime(runtime)
}

func TestTernViewerAutomaticProbeOnceAndFallback(t *testing.T) {
	model := readyModel(t)
	ternTestAttach(&model)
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
	updated, _ := model.Update(ternSessionFinishedMsg{session: model.ternSession, draft: "SELECT 1", automatic: true, err: tern.ErrUnsupported})
	model = updated.(Model)
	if got := model.Status; got != "ready" {
		t.Fatalf("unsupported probe changed status: %q", got)
	}
	ternTestSession(&model)
	updated, _ = model.Update(ternSessionFinishedMsg{session: model.ternSession, draft: "SELECT 1", err: tern.ErrUnsupported})
	model = updated.(Model)
	if got := model.Status; !strings.Contains(got, "Tern viewer") {
		t.Fatalf("manual viewer did not report failure: %q", got)
	}
	ternTestSession(&model)
	updated, _ = model.Update(ternSessionFinishedMsg{session: model.ternSession, draft: "SELECT 1", automatic: true, err: errors.New("write failed")})
	if got := updated.(Model).Status; !strings.Contains(got, "write failed") {
		t.Fatalf("automatic viewer hid a real failure: %q", got)
	}
}

func TestTernViewerAutoOpenWaitsForHistory(t *testing.T) {
	model := readyModel(t)
	ternTestAttach(&model)
	model.openTag, model.connectionID = 3, "connection"
	model.SetAutoTernViewer(true)
	updated, cmd := model.updateHistoryLoaded(historyLoadedMsg{
		openTag: 2, connectionID: "connection",
		queryEntries: []queryLogEntry{{Statement: "stale"}},
	})
	model = updated.(Model)
	if cmd != nil || !model.autoTernViewer || len(model.queryLog.component.Entries) != 0 {
		t.Fatal("stale history triggered the viewer or changed entries")
	}
	updated, cmd = model.updateHistoryLoaded(historyLoadedMsg{
		openTag: 3, connectionID: "connection",
		queryEntries: []queryLogEntry{{Statement: "persisted"}},
	})
	model = updated.(Model)
	if cmd == nil || model.autoTernViewer || model.ternSession == 0 ||
		len(model.queryLog.component.Entries) != 1 || model.queryLog.component.Entries[0].Statement != "persisted" {
		t.Fatal("viewer was not scheduled after applying persisted history")
	}
	updated, cmd = model.updateHistoryLoaded(historyLoadedMsg{openTag: 3, connectionID: "connection"})
	if cmd != nil || updated.(Model).ternSession != model.ternSession {
		t.Fatal("history scheduled the viewer twice")
	}

	failed := readyModel(t)
	ternTestAttach(&failed)
	failed.SetAutoTernViewer(true)
	_, cmd = failed.updateHistoryLoaded(historyLoadedMsg{queryErr: errors.New("load failed"), notificationErr: errors.New("load failed")})
	if cmd == nil {
		t.Fatal("history failure prevented the viewer probe")
	}

	manual := readyModel(t)
	ternTestAttach(&manual)
	manual.SetAutoTernViewer(true)
	manual.openTernViewer()
	_, cmd = manual.updateHistoryLoaded(historyLoadedMsg{})
	if cmd != nil {
		t.Fatal("history reopened the viewer after a manual launch")
	}

	running := readyModel(t)
	running.SetAutoTernViewer(true)
	startQuery(t, &running)
	_, cmd = running.updateHistoryLoaded(historyLoadedMsg{})
	if cmd != nil {
		t.Fatal("automatic viewer interrupted a running query")
	}
	running.cancelQuery()
}

func TestTernViewerSnapshotAndPalette(t *testing.T) {
	model := readyModel(t)
	ternTestAttach(&model)
	model.schema.component.Objects = []sharedsql.SchemaObject{{Name: "people", Type: "table"}, {Name: "active", Type: "view"}}
	model.setResults(sharedsql.Result{
		Columns:         []string{"name", "note"},
		Rows:            [][]*string{{stringPointer("NULL"), nil}},
		UntruncatedRows: [][]*string{{stringPointer("NULL"), nil}},
	})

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
		!reflect.DeepEqual(snapshot.Rows, [][]string{{"NULL", "NULL"}}) ||
		!reflect.DeepEqual(snapshot.Nulls, [][]bool{{false, true}}) || snapshot.ResultsStatus != model.queryLog.resultsStatus {
		t.Fatalf("unexpected snapshot: %#v", snapshot)
	}
	model.queryLog.results.SetRows(nil)
	if snapshot.Rows[0][0] != "NULL" {
		t.Fatal("snapshot changed with the TUI result")
	}
	model.overlay.commandPalette = newCommandPalette(model)
	updated, command := model.handlePaletteCommand("viewer.tern")
	if command == nil || updated.(Model).overlay.commandPalette.visible {
		t.Fatal("viewer launch did not close the palette and schedule an exec")
	}
}

func TestTernViewerSnapshotSchemaDatabases(t *testing.T) {
	model := readyModel(t)
	model.schema.component.Objects = []sharedsql.SchemaObject{
		{Name: "people", Database: "primary", Type: "table"},
		{Name: "people", Database: "archive", Type: "view"},
		{Name: "local", Type: "table"},
	}

	want := []ternview.SchemaItem{
		{Name: "people", Database: "primary", Kind: "table"},
		{Name: "people", Database: "archive", Kind: "view"},
		{Name: "local", Kind: "table"},
	}
	if got := model.ternViewerSnapshot().Schema; !reflect.DeepEqual(got, want) {
		t.Fatalf("schema = %#v, want %#v", got, want)
	}
}

func TestTernViewerQuoteTablePerProduct(t *testing.T) {
	model := readyModel(t)
	model.databaseInfo.Product = "PostgreSQL"
	if got := model.ternViewerSnapshot().QuoteTable(ternview.SchemaItem{Name: "employees.department", Database: "employees", Kind: "table"}); got != `"employees"."department"` {
		t.Fatalf("postgres quote table = %q", got)
	}
	model.databaseInfo.Product = "MySQL"
	if got := model.ternViewerSnapshot().QuoteTable(ternview.SchemaItem{Name: "users", Database: "app", Kind: "table"}); got != "`app`.`users`" {
		t.Fatalf("mysql quote table = %q", got)
	}
}

func TestTernViewerSnapshotHistory(t *testing.T) {
	model := readyModel(t)
	model.queryLog.history = []string{"SELECT 2", "SELECT 1"}
	snapshot := model.ternViewerSnapshot()
	if !reflect.DeepEqual(snapshot.History, []string{"SELECT 2", "SELECT 1"}) {
		t.Fatalf("history = %#v", snapshot.History)
	}
	model.queryLog.history[0] = "changed model"
	if snapshot.History[0] != "SELECT 2" {
		t.Fatal("snapshot history changed with model")
	}
	snapshot.History[1] = "changed snapshot"
	if model.queryLog.history[1] != "SELECT 1" {
		t.Fatal("snapshot history changed model")
	}

	ternTestSession(&model)
	result, err := ternTestQuery(t, &model, context.Background(), "SELECT 3", false)
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if !reflect.DeepEqual(result.History, []string{"SELECT 3", "changed model", "SELECT 1"}) {
		t.Fatalf("query history = %#v", result.History)
	}
	if snapshot.History[0] != "SELECT 2" {
		t.Fatal("query changed prior snapshot history")
	}
}

func TestTernViewerSnapshotQueryLogRedactionAndOrder(t *testing.T) {
	model := readyModel(t)
	started := time.Date(2024, 1, 2, 3, 4, 5, 0, time.Local)
	model.appendQueryLog(queryLogEntry{StartedAt: started, Statement: "SELECT 1", Duration: 1234567 * time.Nanosecond, Status: "failed", Message: "bad query", Hint: "check syntax", SuggestedStatement: "SELECT 2", Replayable: true})
	model.appendQueryLog(queryLogEntry{StartedAt: started.Add(time.Second), Statement: "secret password", Sensitive: true, Replayable: true, Status: "failed", Message: "secret password rejected", Hint: "secret hint", SuggestedStatement: "secret suggestion"})
	model.appendQueryLog(queryLogEntry{StartedAt: started.Add(2 * time.Second), Statement: "non-replayable", Status: "success"})
	model.appendQueryLog(queryLogEntry{StartedAt: started.Add(3 * time.Second), Statement: redactedStatement, Replayable: true, Status: "success"})
	// Guard against inconsistent metadata even if an entry bypasses append's policy.
	model.queryLog.component.Entries[2].Replayable = true

	snapshot := model.ternViewerSnapshot()
	want := []ternview.QueryLogEntry{
		{Statement: redactedStatement, Status: "success", Message: "completed", Time: "03:04:08", DateTime: "2024-01-02 03:04:08", Duration: "0s"},
		{Statement: "non-replayable", Status: "success", Message: "completed", Time: "03:04:07", DateTime: "2024-01-02 03:04:07", Duration: "0s"},
		{Statement: redactedStatement, Status: "failed", Message: "failed", Time: "03:04:06", DateTime: "2024-01-02 03:04:06", Duration: "0s"},
		{Statement: "SELECT 1", Status: "failed", Message: "bad query", Hint: "check syntax", SuggestedStatement: "SELECT 2", Time: "03:04:05", DateTime: "2024-01-02 03:04:05", Duration: "1.235ms", Replayable: true},
	}
	if !reflect.DeepEqual(snapshot.QueryLog, want) {
		t.Fatalf("query log = %#v, want %#v", snapshot.QueryLog, want)
	}
	model.queryLog.component.Entries[2].Statement = "changed"
	if snapshot.QueryLog[2].Statement != redactedStatement {
		t.Fatal("snapshot query log changed with model")
	}
}

func TestTernViewerSnapshotPreservesFullCell(t *testing.T) {
	model := readyModel(t)
	full := strings.Repeat("界", 350)
	model.setResults(sharedsql.Result{
		Columns:         []string{"long", "null", "literal"},
		Rows:            [][]*string{{stringPointer(full), nil, stringPointer("NULL")}},
		UntruncatedRows: [][]*string{{stringPointer(full), nil, stringPointer("NULL")}},
	})
	snapshot := model.ternViewerSnapshot()
	if len([]rune(snapshot.Rows[0][0])) > 300 {
		t.Fatal("grid cell exceeded display limit")
	}
	if *snapshot.RawRows[0][0] != full || snapshot.RawRows[0][1] != nil || *snapshot.RawRows[0][2] != "NULL" {
		t.Fatal("snapshot did not preserve raw values and SQL NULL")
	}
}

func TestTernViewerSnapshotNullsWithoutRawRows(t *testing.T) {
	model := readyModel(t)
	model.setResults(sharedsql.Result{
		Columns: []string{"literal", "null"},
		Rows:    [][]*string{{stringPointer("NULL"), nil}},
	})
	snapshot := model.ternViewerSnapshot()
	if !reflect.DeepEqual(snapshot.Nulls, [][]bool{{false, true}}) {
		t.Fatalf("NULL cells = %#v", snapshot.Nulls)
	}
	if len(snapshot.RawRows) != 0 {
		t.Fatalf("fabricated raw rows = %#v", snapshot.RawRows)
	}
}

func TestTernViewerSnapshotNullsWithShortRawRows(t *testing.T) {
	model := readyModel(t)
	model.setResults(sharedsql.Result{
		Columns: []string{"literal", "null"},
		Rows: [][]*string{
			{stringPointer("NULL"), nil},
			{nil, stringPointer("NULL")},
		},
		UntruncatedRows: [][]*string{{stringPointer("NULL")}},
	})
	snapshot := model.ternViewerSnapshot()
	if !reflect.DeepEqual(snapshot.Nulls, [][]bool{{false, true}, {true, false}}) {
		t.Fatalf("NULL cells = %#v", snapshot.Nulls)
	}
	if len(snapshot.RawRows) != 1 || len(snapshot.RawRows[0]) != 1 || *snapshot.RawRows[0][0] != "NULL" {
		t.Fatalf("partial raw rows = %#v", snapshot.RawRows)
	}
}

func ternTestSession(model *Model) {
	model.ternRuntime = NewTernRuntime()
	model.ternSession++
	model.ternActive = &ternSessionState{
		id: model.ternSession, openTag: model.openTag, connectionID: model.connectionID,
		ctx: context.Background(), cancel: func() {}, updates: make(chan ternview.Snapshot, 1),
	}
}

// nativeTestSession stands in for the connected Tern host that renders the
// native view as the whole app.
type nativeTestSession struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (s *nativeTestSession) Run(ctx context.Context, snapshot ternview.Snapshot, _ func(context.Context, string, bool) (ternview.Snapshot, error), _ ternview.SchemaInspectFunc, _ <-chan ternview.Snapshot) (string, error) {
	s.once.Do(func() { close(s.started) })
	select {
	case <-ctx.Done():
		return snapshot.Statement, ctx.Err()
	case <-s.release:
		return snapshot.Statement, nil
	}
}

func isQuitMsg(message tea.Msg) bool {
	_, ok := message.(tea.QuitMsg)
	return ok
}

func ternTestAttachNative(model *Model, session NativeSession) *TernRuntime {
	runtime := NewTernRuntime()
	runtime.AttachNative(tea.NewProgram(*model), session)
	model.SetTernRuntime(runtime)
	return runtime
}

func TestTernViewerSnapshotCarriesVimMode(t *testing.T) {
	model := readyModel(t)
	model.vimMode = true
	if !model.ternViewerSnapshot().VimMode {
		t.Fatal("snapshot lost the vim mode setting")
	}
	model.vimMode = false
	if model.ternViewerSnapshot().VimMode {
		t.Fatal("snapshot kept vim mode after it was disabled")
	}
}

func TestNativeSessionRunsSurfaceWithoutTerminal(t *testing.T) {
	model := readyModel(t)
	native := &nativeTestSession{started: make(chan struct{}), release: make(chan struct{})}
	ternTestAttachNative(&model, native)
	model.SetAutoTernViewer(true)
	cmd := model.autoOpenTernViewer()
	if cmd == nil {
		t.Fatal("native viewer was not scheduled")
	}
	done := make(chan tea.Msg, 1)
	go func() { done <- ternTestExecuteQuery(cmd) }()
	select {
	case <-native.started:
	case <-time.After(time.Second):
		t.Fatal("native session did not receive the surface")
	}
	close(native.release)
	select {
	case message := <-done:
		finished, ok := message.(ternSessionFinishedMsg)
		if !ok || finished.err != nil || finished.session != model.ternSession {
			t.Fatalf("native surface finished with %#v", message)
		}
	case <-time.After(time.Second):
		t.Fatal("native surface did not finish")
	}
}

func TestTernQuitRequestHonorsLockAndSession(t *testing.T) {
	model := readyModel(t)
	ternTestSession(&model)
	if _, cmd := model.Update(ternQuitRequestMsg{session: model.ternSession + 1}); cmd != nil {
		t.Fatal("stale quit request ran a command")
	}
	model.noQuit = true
	if _, cmd := model.Update(ternQuitRequestMsg{session: model.ternSession}); cmd != nil {
		t.Fatal("locked session quit")
	}
	model.noQuit = false
	if _, cmd := model.Update(ternQuitRequestMsg{session: model.ternSession}); cmd == nil {
		t.Fatal("quit request did not quit")
	}
}

func TestTernDisconnectRequestDefersDisconnect(t *testing.T) {
	model := readyModel(t)
	ternTestSession(&model)
	canceled := false
	model.ternActive.cancel = func() { canceled = true }
	updated, _ := model.Update(ternDisconnectRequestMsg{session: model.ternSession})
	model = updated.(Model)
	if !canceled {
		t.Fatal("disconnect request did not cancel the session")
	}
	if len(model.ternActive.deferred) != 1 {
		t.Fatalf("deferred = %#v", model.ternActive.deferred)
	}
	if _, ok := model.ternActive.deferred[0].(ternDisconnectMsg); !ok {
		t.Fatalf("deferred = %#v, want a disconnect", model.ternActive.deferred)
	}
	if _, cmd := model.Update(ternDisconnectRequestMsg{session: model.ternSession + 1}); cmd != nil {
		t.Fatal("stale disconnect request ran a command")
	}
	if len(model.ternActive.deferred) != 1 {
		t.Fatal("stale disconnect request was deferred")
	}
}

func TestTernPublishCarriesSessionCallbacks(t *testing.T) {
	model := readyModel(t)
	runtime := ternTestAttachNative(&model, &nativeTestSession{started: make(chan struct{}), release: make(chan struct{})})
	model.ternSession++
	model.ternActive = &ternSessionState{
		id: model.ternSession, ctx: context.Background(), cancel: func() {}, updates: make(chan ternview.Snapshot, 1),
	}
	runtime.active = model.ternActive
	snapshot := model.ternPublish()
	if snapshot.Quit == nil || snapshot.Disconnect == nil {
		t.Fatal("published snapshot has no quit or disconnect request")
	}
	if !snapshot.Native {
		t.Fatal("published snapshot does not mark the native host")
	}
}

func TestNativeSessionShowsConnectionScreenAfterOpenFailure(t *testing.T) {
	model := New(t.TempDir()+"/missing.db", context.Background(), testOpen, false)
	ternTestAttachNative(&model, &nativeTestSession{started: make(chan struct{}), release: make(chan struct{})})
	updated, cmd := model.Update(model.Init()())
	model = updated.(Model)
	if model.State != stateConnection {
		t.Fatalf("state = %v, want the native connection screen", model.State)
	}
	if cmd == nil || model.ternActive == nil {
		t.Fatal("open failure did not open the native connection screen")
	}
	if !strings.Contains(model.Status, "database unavailable") {
		t.Fatalf("status = %q", model.Status)
	}
	model.ternActive.cancel()
}

func TestNativeSessionQuitsWhenViewerCloses(t *testing.T) {
	model := readyModel(t)
	ternTestAttachNative(&model, &nativeTestSession{started: make(chan struct{}), release: make(chan struct{})})
	model.ternSession++
	model.ternActive = &ternSessionState{
		id: model.ternSession, openTag: model.openTag, connectionID: model.connectionID,
		ctx: context.Background(), cancel: func() {}, updates: make(chan ternview.Snapshot, 1),
	}
	model.ternRuntime.active = model.ternActive
	_, cmd := model.Update(ternSessionFinishedMsg{session: model.ternSession, draft: "SELECT 1", initialDraft: "SELECT 1"})
	if cmd == nil {
		t.Fatal("closed native surface did not end the program")
	}
	if message := cmd(); !isQuitMsg(message) {
		t.Fatalf("closed native surface returned %#v", message)
	}
}

// Update batches the query command before notification commands. Run only the
// query branch so notification timers do not delay these lifecycle tests.
func ternTestExecuteQuery(cmd tea.Cmd) tea.Msg {
	message := cmd()
	for {
		batch, ok := message.(tea.BatchMsg)
		if !ok {
			return message
		}
		message = batch[0]()
	}
}

func ternTestQuery(t *testing.T, model *Model, ctx context.Context, statement string, confirmed bool) (ternview.Snapshot, error) {
	t.Helper()
	reply := make(chan ternQueryReply, 1)
	updated, cmd := model.Update(ternQueryRequestMsg{
		session: model.ternActive.id, ctx: ctx, statement: statement, confirmed: confirmed, reply: reply,
	})
	*model = updated.(Model)
	if cmd != nil {
		updated, _ = model.Update(ternTestExecuteQuery(cmd))
		*model = updated.(Model)
	}
	select {
	case result := <-reply:
		return result.snapshot, result.err
	default:
		t.Fatal("query did not reply after its completion")
		return ternview.Snapshot{}, nil
	}
}

func TestTernViewerQueriesPreserveLifecycleAndDraft(t *testing.T) {
	model := readyModel(t)
	model.queryLog.editor.setValue("original draft")
	ternTestSession(&model)

	if _, err := ternTestQuery(t, &model, context.Background(), "CREATE TABLE items (id INTEGER)", false); !errors.Is(err, ternview.ErrConfirmationRequired) {
		t.Fatalf("unconfirmed write: %v", err)
	}
	if len(model.queryLog.component.Entries) != 0 {
		t.Fatal("unconfirmed write was logged")
	}
	if _, err := ternTestQuery(t, &model, context.Background(), "CREATE TABLE items (id INTEGER)", true); err != nil {
		t.Fatalf("confirmed write: %v", err)
	}
	snapshot, err := ternTestQuery(t, &model, context.Background(), "SELECT 42 AS answer", false)
	if err != nil || len(snapshot.Rows) != 1 || snapshot.Rows[0][0] != "42" {
		t.Fatalf("query result = %#v, %v", snapshot, err)
	}
	if len(snapshot.QueryLog) != 2 || snapshot.QueryLog[0].Statement != "SELECT 42 AS answer" || snapshot.QueryLog[0].Status != "success" {
		t.Fatalf("successful query log = %#v", snapshot.QueryLog)
	}
	failed, err := ternTestQuery(t, &model, context.Background(), "SELECT * FROM missing_table", false)
	if err == nil {
		t.Fatal("invalid query succeeded")
	}
	if len(failed.QueryLog) != 3 || failed.QueryLog[0].Statement != "SELECT * FROM missing_table" || failed.QueryLog[0].Status != "failed" || failed.QueryLog[0].Message == "" ||
		len(failed.Rows) != 1 || failed.Rows[0][0] != "42" || failed.Statement != "original draft" {
		t.Fatalf("failed query snapshot = %#v", failed)
	}
	if got := model.queryLog.results.Rows()[0][0]; got != "42" {
		t.Fatalf("failed query replaced results: %q", got)
	}
	if got := len(model.queryLog.component.Entries); got != 3 {
		t.Fatalf("query log entries = %d, want 3", got)
	}
	model.Status = "newer async state"
	model.schema.foreignKeysRev = 7
	updated, _ := model.Update(ternSessionFinishedMsg{session: model.ternSession, draft: "unsubmitted edit"})
	restored := updated.(Model)
	if restored.queryLog.editor.value != "unsubmitted edit" || restored.queryLog.results.Rows()[0][0] != "42" || len(restored.queryLog.component.Entries) != 3 ||
		restored.Status != "newer async state" || restored.schema.foreignKeysRev != 7 {
		t.Fatal("viewer completion lost draft, results, or query log")
	}
}

type ternMetadataService struct {
	sharedsql.Service
	result sharedsql.Result
}

func (s *ternMetadataService) Execute(context.Context, string) (sharedsql.Result, error) {
	return s.result, nil
}

func TestTernViewerQueryStatementMetadata(t *testing.T) {
	for _, tc := range []struct {
		name          string
		metadata      sharedsql.StatementMetadata
		wantStatement string
		wantHistory   []string
	}{
		{"sensitive", sharedsql.StatementMetadata{Sensitive: true, Replayable: true}, redactedStatement, []string{"previous"}},
		{"not replayable", sharedsql.StatementMetadata{Replayable: false}, "SELECT 42", []string{"SELECT 42", "previous"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model := readyModel(t)
			model.queryLog.history = []string{"previous"}
			model.Database = &ternMetadataService{Service: model.Database, result: sharedsql.Result{
				Statement: "SELECT 42", StatementMetadata: &tc.metadata,
				Columns: []string{"value"}, Rows: [][]*string{{stringPointer("42")}},
			}}
			ternTestSession(&model)
			snapshot, err := ternTestQuery(t, &model, context.Background(), "SELECT 42", false)
			if err != nil || len(snapshot.QueryLog) != 1 {
				t.Fatalf("query = %#v, %v", snapshot, err)
			}
			entry := snapshot.QueryLog[0]
			if entry.Statement != tc.wantStatement || entry.Replayable || entry.DirectReplay ||
				!reflect.DeepEqual(snapshot.History, tc.wantHistory) || !reflect.DeepEqual(model.queryLog.history, tc.wantHistory) {
				t.Fatalf("metadata query log = %#v, history = %#v", entry, snapshot.History)
			}
		})
	}
}

type ternCanceledSensitiveService struct {
	sharedsql.Service
	started chan struct{}
}

func (s *ternCanceledSensitiveService) Execute(ctx context.Context, _ string) (sharedsql.Result, error) {
	close(s.started)
	<-ctx.Done()
	return sharedsql.Result{
		Statement:         "SELECT secret",
		StatementMetadata: &sharedsql.StatementMetadata{Sensitive: true, Replayable: true},
	}, nil
}

func TestTernViewerCanceledConfirmedSuccessRedactsSensitiveStatement(t *testing.T) {
	model := readyModel(t)
	model.queryLog.history = []string{"previous"}
	service := &ternCanceledSensitiveService{Service: model.Database, started: make(chan struct{})}
	model.Database = service
	ternTestSession(&model)
	ctx, cancel := context.WithCancel(context.Background())
	reply := make(chan ternQueryReply, 1)
	updated, cmd := model.Update(ternQueryRequestMsg{
		session: model.ternSession, ctx: ctx, statement: "SELECT secret", reply: reply,
	})
	model = updated.(Model)
	if cmd == nil {
		t.Fatal("query was not started")
	}
	<-service.started
	cancel()
	updated, _ = model.Update(ternTestExecuteQuery(cmd))
	model = updated.(Model)
	select {
	case result := <-reply:
		if result.err != nil || len(result.snapshot.QueryLog) != 1 ||
			result.snapshot.QueryLog[0].Statement != redactedStatement || result.snapshot.QueryLog[0].Status != "success" ||
			result.snapshot.QueryLog[0].Replayable || result.snapshot.QueryLog[0].DirectReplay ||
			!reflect.DeepEqual(result.snapshot.History, []string{"previous"}) ||
			!reflect.DeepEqual(model.queryLog.history, []string{"previous"}) {
			t.Fatalf("confirmed sensitive query = %#v, %v", result.snapshot, result.err)
		}
	default:
		t.Fatal("canceled query did not reply")
	}
}

func TestTernViewerDirectReplayRequiresCurrentServiceGeneration(t *testing.T) {
	model := readyModel(t)
	model.serviceGeneration = 1
	model.connectionID = "same-postgres-profile"
	model.databaseInfo.Product = "PostgreSQL"
	ternTestSession(&model)
	snapshot, err := ternTestQuery(t, &model, context.Background(), "SELECT 42", false)
	if err != nil || len(snapshot.QueryLog) != 1 || !snapshot.QueryLog[0].Replayable || !snapshot.QueryLog[0].DirectReplay {
		t.Fatalf("current query = %#v, %v", snapshot.QueryLog, err)
	}
	current := model.queryLog.component.Entries[0]
	persisted := current
	persisted.ExecutionGeneration = 0
	model.queryLog.component.Entries = []queryLogEntry{current, persisted}
	snapshot = model.ternViewerSnapshot()
	if len(snapshot.QueryLog) != 2 || !snapshot.QueryLog[0].DirectReplay || snapshot.QueryLog[1].DirectReplay {
		t.Fatalf("current and persisted entries = %#v", snapshot.QueryLog)
	}

	model.ternActive = nil
	replacement := readyModel(t)
	updated, _ := model.updateOpen(databaseOpenedMsg{
		openTag: model.openTag, reconnect: true, service: replacement.Database,
		info: sharedsql.DatabaseInfo{Product: "PostgreSQL"},
	})
	model = updated.(Model)
	if model.connectionID != "same-postgres-profile" || model.serviceGeneration == 1 {
		t.Fatal("successful reconnect did not advance the service generation")
	}
	// A delayed in-memory entry can arrive after reconnect, even when the
	// PostgreSQL profile identifier has not changed.
	model.queryLog.component.Entries = []queryLogEntry{current}
	snapshot = model.ternViewerSnapshot()
	if len(snapshot.QueryLog) != 1 || !snapshot.QueryLog[0].Replayable || snapshot.QueryLog[0].DirectReplay {
		t.Fatalf("old service entry after reconnect = %#v", snapshot.QueryLog)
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
	ternTestSession(&model)
	result, err := ternTestQuery(t, &model, context.Background(), "SELECT 1", false)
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
	ternTestSession(&model)
	ctx, cancel := context.WithCancel(context.Background())
	reply := make(chan ternQueryReply, 1)
	updated, cmd := model.Update(ternQueryRequestMsg{session: model.ternSession, ctx: ctx, statement: "SELECT 1", reply: reply})
	model = updated.(Model)
	if cmd == nil {
		t.Fatal("query was not started")
	}
	done := make(chan tea.Msg, 1)
	go func() { done <- ternTestExecuteQuery(cmd) }()
	<-service.started
	cancel()
	updated, _ = model.Update(<-done)
	model = updated.(Model)
	select {
	case result := <-reply:
		if !errors.Is(result.err, context.Canceled) {
			t.Fatalf("cancellation: %v", result.err)
		}
		if len(result.snapshot.QueryLog) != 1 || result.snapshot.QueryLog[0].Statement != "SELECT 1" || result.snapshot.QueryLog[0].Status != "canceled" ||
			result.snapshot.QueryLog[0].Message != "canceled" || len(result.snapshot.Rows) != 1 || result.snapshot.Rows[0][0] != "kept" {
			t.Fatalf("canceled query snapshot = %#v", result.snapshot)
		}
	default:
		t.Fatal("canceled query did not reply")
	}
	if model.Running() || model.queryLog.results.Rows()[0][0] != "kept" || model.queryLog.component.Entries[0].Status != "canceled" {
		t.Fatal("cancellation lost results or query lifecycle")
	}
}

type ternLateSuccessService struct {
	sharedsql.Service
	started chan struct{}
}

func (s *ternLateSuccessService) Execute(ctx context.Context, _ string) (sharedsql.Result, error) {
	close(s.started)
	<-ctx.Done()
	return sharedsql.Result{Columns: []string{"value"}, Rows: [][]*string{{stringPointer("stale")}}}, nil
}

func TestTernViewerCancellationPreservesConfirmedSuccess(t *testing.T) {
	model := readyModel(t)
	model.setResults(sharedsql.Result{Columns: []string{"value"}, Rows: [][]*string{{stringPointer("kept")}}})
	service := &ternLateSuccessService{Service: model.Database, started: make(chan struct{})}
	model.Database = service
	ternTestSession(&model)
	ctx, cancel := context.WithCancel(context.Background())
	reply := make(chan ternQueryReply, 1)
	updated, cmd := model.Update(ternQueryRequestMsg{session: model.ternSession, ctx: ctx, statement: "SELECT 1", reply: reply})
	model = updated.(Model)
	if cmd == nil {
		t.Fatal("query was not started")
	}
	done := make(chan tea.Msg, 1)
	go func() { done <- ternTestExecuteQuery(cmd) }()
	<-service.started
	cancel()
	updated, _ = model.Update(<-done)
	model = updated.(Model)
	select {
	case result := <-reply:
		if result.err != nil || len(result.snapshot.Rows) != 1 || result.snapshot.Rows[0][0] != "stale" ||
			len(result.snapshot.QueryLog) != 1 || result.snapshot.QueryLog[0].Status != "success" {
			t.Fatalf("confirmed success = %#v, %v", result.snapshot, result.err)
		}
	default:
		t.Fatal("query did not reply")
	}
	if model.Running() || model.queryLog.results.Rows()[0][0] != "stale" {
		t.Fatal("confirmed success was not applied")
	}
}

func TestTernViewerQueryPreservesConcurrentState(t *testing.T) {
	model := readyModel(t)
	model.queryLog.editor.setValue("original draft")
	ternTestSession(&model)
	reply := make(chan ternQueryReply, 1)
	updated, cmd := model.Update(ternQueryRequestMsg{
		session: model.ternSession, ctx: context.Background(), statement: "SELECT 42 AS answer", reply: reply,
	})
	model = updated.(Model)
	if cmd == nil {
		t.Fatal("query was not started")
	}
	model.queryLog.editor.setValue("newer draft")
	model.schema.foreignKeysRev = 7
	updated, _ = model.Update(ternTestExecuteQuery(cmd))
	model = updated.(Model)
	select {
	case result := <-reply:
		if result.err != nil || len(result.snapshot.Rows) != 1 || result.snapshot.Rows[0][0] != "42" ||
			result.snapshot.Statement != "newer draft" {
			t.Fatalf("query reply = %#v, %v", result.snapshot, result.err)
		}
	default:
		t.Fatal("query did not reply")
	}
	if model.queryLog.editor.value != "newer draft" || model.schema.foreignKeysRev != 7 {
		t.Fatal("query completion restored stale model state")
	}
}

func TestTernViewerSuccessSurvivesCancellationBeforeDelivery(t *testing.T) {
	model := readyModel(t)
	ternTestSession(&model)
	ctx, cancel := context.WithCancel(context.Background())
	reply := make(chan ternQueryReply, 1)
	updated, cmd := model.Update(ternQueryRequestMsg{
		session: model.ternSession, ctx: ctx, statement: "SELECT 42 AS answer", reply: reply,
	})
	model = updated.(Model)
	if cmd == nil {
		t.Fatal("query was not started")
	}
	completion := ternTestExecuteQuery(cmd)
	cancel()
	updated, _ = model.Update(completion)
	model = updated.(Model)
	select {
	case result := <-reply:
		if result.err != nil || len(result.snapshot.Rows) != 1 || result.snapshot.Rows[0][0] != "42" ||
			len(result.snapshot.QueryLog) != 1 || result.snapshot.QueryLog[0].Status != "success" {
			t.Fatalf("completed query = %#v, %v", result.snapshot, result.err)
		}
	default:
		t.Fatal("completed query did not reply")
	}
	if model.Running() || model.queryLog.results.Rows()[0][0] != "42" || model.queryLog.component.Entries[0].Status != "success" {
		t.Fatal("late cancellation discarded a completed query")
	}
}

func TestTernViewerAppliedSuccessSurvivesLateCancellation(t *testing.T) {
	model := readyModel(t)
	ternTestSession(&model)
	ctx, cancel := context.WithCancel(context.Background())
	reply := make(chan ternQueryReply, 1)
	model.ternActive.pending = &ternQueryRequestMsg{ctx: ctx, reply: reply}
	model.setResults(sharedsql.Result{Columns: []string{"value"}, Rows: [][]*string{{stringPointer("committed")}}})

	// Cancellation after the success has been applied must not turn a
	// committed write into a reported cancellation.
	cancel()
	model.ternFinishQuery(querySucceededMsg{})
	select {
	case result := <-reply:
		if result.err != nil || len(result.snapshot.Rows) != 1 || result.snapshot.Rows[0][0] != "committed" {
			t.Fatalf("applied success = %#v, %v", result.snapshot, result.err)
		}
	default:
		t.Fatal("applied success did not reply")
	}
}

type ternGatedService struct {
	sharedsql.Service
	started chan struct{}
	release chan struct{}
}

func (s *ternGatedService) Execute(ctx context.Context, _ string) (sharedsql.Result, error) {
	s.started <- struct{}{}
	select {
	case <-ctx.Done():
		return sharedsql.Result{}, ctx.Err()
	case <-s.release:
		return sharedsql.Result{Columns: []string{"value"}, Rows: [][]*string{{stringPointer("ok")}}}, nil
	}
}

func TestTernViewerFailedReconnectKeepsPendingQuery(t *testing.T) {
	model := readyModel(t)
	model.openTag, model.connectionID = 1, "connection"
	service := &ternGatedService{Service: model.Database, started: make(chan struct{}, 1), release: make(chan struct{}, 2)}
	model.Database = service
	ternTestSession(&model)
	canceled := false
	model.ternActive.cancel = func() { canceled = true }
	reply := make(chan ternQueryReply, 1)
	updated, cmd := model.Update(ternQueryRequestMsg{
		session: model.ternSession, ctx: context.Background(), statement: "SELECT 1", reply: reply,
	})
	model = updated.(Model)
	if cmd == nil {
		t.Fatal("query was not started")
	}
	<-service.started
	model.openTag++
	model.reconnectPending = true
	updated, _ = model.Update(databaseOpenedMsg{openTag: model.openTag, reconnect: true, err: errors.New("connection failed")})
	model = updated.(Model)
	if canceled || model.ternActive == nil || model.ternActive.openTag != model.openTag ||
		model.Database != service || !model.Running() {
		t.Fatal("failed reconnect interrupted the viewer or its query")
	}
	service.release <- struct{}{}
	updated, _ = model.Update(ternTestExecuteQuery(cmd))
	model = updated.(Model)
	select {
	case result := <-reply:
		if result.err != nil || len(result.snapshot.Rows) != 1 || result.snapshot.Rows[0][0] != "ok" {
			t.Fatalf("pending query = %#v, %v", result.snapshot, result.err)
		}
	default:
		t.Fatal("pending query did not reply")
	}
	service.release <- struct{}{}
	snapshot, err := ternTestQuery(t, &model, context.Background(), "SELECT 2", false)
	if err != nil || len(snapshot.Rows) != 1 || snapshot.Rows[0][0] != "ok" {
		t.Fatalf("next query = %#v, %v", snapshot, err)
	}
}

func TestTernViewerRequestCanceledBeforeDispatch(t *testing.T) {
	model := readyModel(t)
	model.setResults(sharedsql.Result{Columns: []string{"value"}, Rows: [][]*string{{stringPointer("kept")}}})
	ternTestSession(&model)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	snapshot, err := ternTestQuery(t, &model, ctx, "SELECT 1", false)
	if !errors.Is(err, context.Canceled) || model.Running() || len(model.queryLog.component.Entries) != 0 ||
		len(snapshot.Rows) != 1 || snapshot.Rows[0][0] != "kept" {
		t.Fatalf("canceled request = %#v, %v", snapshot, err)
	}
}

func TestTernViewerDoesNotStartOverActiveQuery(t *testing.T) {
	model := readyModel(t)
	ternTestAttach(&model)
	startQuery(t, &model)
	ternTestSession(&model)
	if _, err := ternTestQuery(t, &model, context.Background(), "SELECT 1", false); err == nil {
		t.Fatal("query started while another was active")
	}
	if _, cmd := model.handlePaletteCommand("viewer.tern"); cmd != nil {
		t.Fatal("viewer opened while a query was active")
	}
	model.cancelQuery()
}

func TestTernViewerCompletionWithoutQueryPreservesCurrentState(t *testing.T) {
	opened := readyModel(t)
	opened.Status = "old status"
	current := opened
	current.Status = "async update"
	current.schema.foreignKeysRev = 7

	ternTestSession(&current)
	updated, _ := current.Update(ternSessionFinishedMsg{
		session: current.ternSession,
		draft:   "new draft",
	})
	got := updated.(Model)
	if got.Status != "async update" || got.schema.foreignKeysRev != 7 {
		t.Fatal("viewer completion overwrote newer state")
	}
	if got.queryLog.editor.value != "new draft" {
		t.Fatal("viewer completion lost the draft")
	}
}

func TestTernViewerCompletionDoesNotRestoreUnchangedDraft(t *testing.T) {
	model := readyModel(t)
	model.queryLog.editor.setValue("initial draft")
	ternTestSession(&model)
	model.queryLog.editor.setValue("newer draft")
	updated, _ := model.Update(ternSessionFinishedMsg{
		session: model.ternSession, initialDraft: "initial draft", draft: "initial draft",
	})
	if got := updated.(Model).queryLog.editor.value; got != "newer draft" {
		t.Fatalf("viewer restored stale draft: %q", got)
	}
}

func TestTernViewerCompletionValidatesChangedDraft(t *testing.T) {
	model := readyModel(t)
	model.queryLog.editor.setValue("SELECT 1")
	model.queryLog.editorValidity = sqlValidityInvalid
	oldTag := model.queryLog.validationTag
	ternTestSession(&model)
	updated, cmd := model.Update(ternSessionFinishedMsg{session: model.ternSession, draft: "SELECT 2"})
	got := updated.(Model)
	if got.queryLog.editor.value != "SELECT 2" || got.queryLog.editorValidity != sqlValidityPending ||
		got.queryLog.validationTag != oldTag+1 || cmd == nil {
		t.Fatal("changed draft was not scheduled for validation")
	}
	_, stale := got.updateSQLValidationTick(sqlValidationTickMsg{tag: oldTag})
	if stale != nil {
		t.Fatal("old validation tick was not superseded")
	}
}

func TestTernViewerRequestRejectsStaleSessionAndConnection(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*Model)
	}{
		{"session", func(m *Model) { m.ternActive.id++ }},
		{"generation", func(m *Model) { m.openTag++ }},
		{"connection", func(m *Model) { m.connectionID = "another connection" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model := readyModel(t)
			model.setResults(sharedsql.Result{Columns: []string{"value"}, Rows: [][]*string{{stringPointer("kept")}}})
			ternTestSession(&model)
			session := model.ternSession
			tc.change(&model)
			reply := make(chan ternQueryReply, 1)
			updated, cmd := model.Update(ternQueryRequestMsg{session: session, ctx: context.Background(), statement: "SELECT 1", reply: reply})
			model = updated.(Model)
			select {
			case result := <-reply:
				if !errors.Is(result.err, context.Canceled) {
					t.Fatalf("stale request error = %v", result.err)
				}
			default:
				t.Fatal("stale request did not reply")
			}
			if cmd != nil || model.Running() || len(model.queryLog.component.Entries) != 0 || model.queryLog.results.Rows()[0][0] != "kept" {
				t.Fatal("stale request changed the current query state")
			}
		})
	}
}

func TestTernViewerCompletionRejectsOlderSession(t *testing.T) {
	model := readyModel(t)
	model.Status = "current session"
	ternTestSession(&model)
	oldSession := model.ternSession
	ternTestSession(&model)
	updated, command := model.Update(ternSessionFinishedMsg{
		session: oldSession, draft: "stale draft", err: errors.New("stale failure"),
	})
	got := updated.(Model)
	if got.ternSession != model.ternSession || got.Status != "current session" ||
		got.queryLog.editor.value != model.queryLog.editor.value || command != nil {
		t.Fatal("older viewer completion changed the newer session")
	}
}

func TestTernViewerCompletionRejectsStaleConnection(t *testing.T) {
	for _, tc := range []struct {
		name         string
		openTag      uint64
		connectionID string
	}{
		{name: "reconnect started", openTag: 2, connectionID: "old"},
		{name: "connection changed", openTag: 1, connectionID: "new"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			current := readyModel(t)
			current.openTag, current.connectionID = 1, "old"
			current.queryLog.editor.setValue("old draft")
			ternTestSession(&current)
			current.openTag, current.connectionID = tc.openTag, tc.connectionID
			current.Status = "current connection"
			current.queryLog.editor.setValue("current draft")
			updated, cmd := current.Update(ternSessionFinishedMsg{
				session: current.ternSession, draft: "stale draft", err: errors.New("stale failure"),
			})
			got := updated.(Model)
			if got.openTag != tc.openTag || got.connectionID != tc.connectionID ||
				got.Status != "current connection" || got.queryLog.editor.value != "current draft" {
				t.Fatal("stale viewer completion changed the current connection")
			}
			if cmd != nil {
				t.Fatal("stale viewer completion scheduled commands")
			}
		})
	}
}

type ternCloseTrackingService struct {
	sharedsql.Service
	closed bool
}

func (s *ternCloseTrackingService) Close() error {
	s.closed = true
	return s.Service.Close()
}

func TestTernViewerDisconnectWaitsForQueuedSession(t *testing.T) {
	model := readyModel(t)
	service := &ternCloseTrackingService{Service: model.Database}
	model.Database = service
	ternTestAttach(&model)
	if cmd := model.openTernViewer(); cmd == nil {
		t.Fatal("viewer was not scheduled")
	}
	// The terminal command has not run yet; disconnect must still wait for it.
	session := model.ternSession
	cancel := model.ternActive.cancel
	canceled := false
	model.ternActive.cancel = func() {
		canceled = true
		cancel()
	}
	model = model.openQuitDialog()
	model.overlay.quitDialog.Selected = 1
	updated, _ := model.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	model = updated.(Model)
	if !canceled || service.closed || model.Database != service || model.State != stateReady {
		t.Fatal("disconnect did not cancel and wait for the queued viewer")
	}
	updated, _ = model.Update(ternSessionFinishedMsg{session: session, err: context.Canceled})
	model = updated.(Model)
	if !service.closed || model.Database != nil || model.State != stateConnection || model.ternActive == nil || model.ternActive.id == session {
		t.Fatal("disconnect did not open a new connection session after the viewer exited")
	}
	model.ternActive.cancel()
}

func TestTernViewerCompletionPreservesEditedDraftDuringReconnect(t *testing.T) {
	model := readyModel(t)
	model.openTag, model.connectionID = 1, "connection"
	model.queryLog.editor.setValue("original draft")
	ternTestSession(&model)
	model.openTag++
	model.reconnectPending = true

	updated, cmd := model.Update(ternSessionFinishedMsg{
		session: model.ternSession, initialDraft: "original draft", draft: "edited draft",
	})
	got := updated.(Model)
	if got.queryLog.editor.value != "edited draft" || got.queryLog.editorValidity != sqlValidityPending || cmd == nil {
		t.Fatal("viewer lost the edited draft while reconnecting")
	}
}

func TestTernViewerCompletionPreservesStateAndReportsErrors(t *testing.T) {
	model := readyModel(t)
	model.setResults(sharedsql.Result{Columns: []string{"value"}, Rows: [][]*string{{stringPointer("kept")}}})
	model.Status = "existing status"
	ternTestSession(&model)
	updated, _ := model.Update(ternSessionFinishedMsg{session: model.ternSession, draft: model.queryLog.editor.value})
	model = updated.(Model)
	if model.Status != "existing status" || model.queryLog.results.Rows()[0][0] != "kept" {
		t.Fatal("successful viewer changed the TUI state")
	}
	ternTestSession(&model)
	updated, _ = model.Update(ternSessionFinishedMsg{session: model.ternSession, draft: model.queryLog.editor.value, err: errors.New("terminal unavailable")})
	model = updated.(Model)
	if !strings.Contains(model.Status, "terminal unavailable") || model.queryLog.results.Rows()[0][0] != "kept" {
		t.Fatal("viewer failure was not reported or changed the results")
	}
}
