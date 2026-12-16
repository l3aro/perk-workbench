package app

import (
	"context"
	"testing"

	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
	"github.com/l3aro/perk-workbench/internal/workbench/ternview"
)

type ternWriteService struct {
	sharedsql.Service
	browse    func(context.Context, string, sharedsql.BrowseOptions) (sharedsql.Result, error)
	tableInfo func(context.Context, string) ([]sharedsql.ColumnInfo, error)
	insert    func(context.Context, string, []sharedsql.RowValue) (sharedsql.Result, error)
	update    func(context.Context, string, []sharedsql.RowValue, []sharedsql.RowValue) (sharedsql.Result, error)
	delete    func(context.Context, string, []sharedsql.RowValue) (sharedsql.Result, error)
}

func (s *ternWriteService) BrowseTable(ctx context.Context, target string, options sharedsql.BrowseOptions) (sharedsql.Result, error) {
	return s.browse(ctx, target, options)
}

func (s *ternWriteService) TableInfo(ctx context.Context, target string) ([]sharedsql.ColumnInfo, error) {
	return s.tableInfo(ctx, target)
}

func (s *ternWriteService) InsertRow(ctx context.Context, table string, values []sharedsql.RowValue) (sharedsql.Result, error) {
	return s.insert(ctx, table, values)
}

func (s *ternWriteService) UpdateRow(ctx context.Context, table string, key, values []sharedsql.RowValue) (sharedsql.Result, error) {
	return s.update(ctx, table, key, values)
}

func (s *ternWriteService) DeleteRow(ctx context.Context, table string, key []sharedsql.RowValue) (sharedsql.Result, error) {
	return s.delete(ctx, table, key)
}

func writeTestService() *ternWriteService {
	first, second := "1", "2"
	name := "one"
	return &ternWriteService{
		browse: func(context.Context, string, sharedsql.BrowseOptions) (sharedsql.Result, error) {
			return sharedsql.Result{
				Columns:         []string{"id", "name"},
				Rows:            [][]*string{{&first, &name}, {&second, nil}},
				UntruncatedRows: [][]*string{{&first, &name}, {&second, nil}},
				TypedRows: [][]sharedsql.Value{
					{{Kind: sharedsql.ValueIntegerText, String: "1"}, {Kind: sharedsql.ValueString, String: "one"}},
					{{Kind: sharedsql.ValueIntegerText, String: "2"}, {Kind: sharedsql.ValueNull}},
				},
			}, nil
		},
		tableInfo: func(context.Context, string) ([]sharedsql.ColumnInfo, error) {
			return []sharedsql.ColumnInfo{
				{Name: "id", Type: "INTEGER", PrimaryKey: 1},
				{Name: "name", Type: "TEXT", Nullable: true},
			}, nil
		},
	}
}

func TestTernBrowseWriteInfoAndTypedKeys(t *testing.T) {
	service := writeTestService()
	page, _, err := ternBrowser(service, sharedsql.DatabaseInfo{Product: "SQLite"}, false, sharedsql.WriteCapabilities{RowWriter: true})(context.Background(), ternview.SchemaItem{Name: "items", Kind: "table"}, sharedsql.BrowseOptions{Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if page.BrowseWriteInfo == nil || !page.BrowseWriteInfo.Enabled || page.BrowseWriteInfo.ReadOnly {
		t.Fatalf("write info = %#v", page.BrowseWriteInfo)
	}
	if len(page.BrowseWriteInfo.Columns) != 2 || page.BrowseWriteInfo.Columns[0].PrimaryKey != 1 || !page.BrowseWriteInfo.Columns[1].Nullable {
		t.Fatalf("columns = %#v", page.BrowseWriteInfo.Columns)
	}
	if len(page.BrowseKeys) != 2 || page.BrowseKeys[0][0].Name != "id" || page.BrowseKeys[0][0].Value.Kind != sharedsql.ValueIntegerText || page.BrowseKeys[0][0].Value.String != "1" {
		t.Fatalf("keys = %#v", page.BrowseKeys)
	}
	if len(page.BrowseKeys[1]) != 1 || page.BrowseKeys[1][0].Value.String != "2" {
		t.Fatalf("second key = %#v", page.BrowseKeys[1])
	}
}

func TestTernBrowseWriteInfoReadOnly(t *testing.T) {
	service := writeTestService()
	page, _, err := ternBrowser(service, sharedsql.DatabaseInfo{Product: "SQLite"}, true, sharedsql.WriteCapabilities{RowWriter: true})(context.Background(), ternview.SchemaItem{Name: "items", Kind: "table"}, sharedsql.BrowseOptions{Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if page.BrowseWriteInfo == nil || page.BrowseWriteInfo.Enabled || !page.BrowseWriteInfo.ReadOnly || len(page.BrowseKeys) != 0 {
		t.Fatalf("write info = %#v, keys = %#v", page.BrowseWriteInfo, page.BrowseKeys)
	}
}

func TestTernBrowseWriteRunsUpdateAndLogs(t *testing.T) {
	service := writeTestService()
	var gotKey, gotValues []sharedsql.RowValue
	service.update = func(_ context.Context, table string, key, values []sharedsql.RowValue) (sharedsql.Result, error) {
		if table != "items" {
			t.Fatalf("table = %q", table)
		}
		gotKey, gotValues = key, values
		return sharedsql.Result{RowsAffected: 1}, nil
	}
	model := readyModel(t)
	model.Database = service
	ternTestSession(&model)
	reply := make(chan ternview.BrowseWriteResult, 1)
	updated, cmd := model.Update(ternBrowseWriteMsg{
		session: model.ternActive.id,
		ctx:     context.Background(),
		request: ternview.BrowseWriteRequest{
			Action: "update",
			Item:   ternview.SchemaItem{Name: "items", Kind: "table"},
			Key:    ternview.BrowseRowKey{{Name: "id", Value: sharedsql.Value{Kind: sharedsql.ValueIntegerText, String: "1"}}},
			Values: []sharedsql.RowValue{{Name: "name", Value: sharedsql.Value{Kind: sharedsql.ValueNull}}},
		},
		reply: reply,
	})
	model = updated.(Model)
	if cmd == nil {
		t.Fatal("write was not started")
	}
	done, ok := cmd().(ternBrowseWriteDoneMsg)
	if !ok || done.err != nil {
		t.Fatalf("done = %#v", done)
	}
	if len(gotKey) != 1 || gotKey[0].Name != "id" || len(gotValues) != 1 || gotValues[0].Value.Kind != sharedsql.ValueNull {
		t.Fatalf("key = %#v values = %#v", gotKey, gotValues)
	}
	if result := <-reply; result.Err != nil || result.Changed != 1 {
		t.Fatalf("reply = %#v", result)
	}
	updated, _ = model.Update(done)
	model = updated.(Model)
	if entries := model.queryLog.component.Entries; len(entries) != 1 || entries[0].Message != "updated 1 row" {
		t.Fatalf("query log = %#v", entries)
	}
	if model.Status != "updated 1 row" {
		t.Fatalf("status = %q", model.Status)
	}
}

func TestTernDocumentWriteRunsAndLogs(t *testing.T) {
	service := &fakeDocumentService{
		capabilities: sharedsql.WriteCapabilities{
			Document: &sharedsql.DocumentWriteCapability{Format: sharedsql.DocumentFormatMongoExtendedJSON, Text: true},
		},
		statement: "db.things.insertOne({name: 'widget'})",
	}
	model := readyModel(t)
	model.Database = service
	ternTestSession(&model)
	document := sharedsql.DocumentPayload{Format: sharedsql.DocumentFormatMongoExtendedJSON, Data: []byte(`{"name":"widget"}`)}
	reply := make(chan ternDocumentWriteReply, 1)
	updated, cmd := model.Update(ternDocumentWriteMsg{
		session: model.ternActive.id,
		ctx:     context.Background(),
		request: sharedsql.DocumentWriteRequest{Operation: sharedsql.DocumentWriteInsert, Collection: "things", Document: &document},
		reply:   reply,
	})
	model = updated.(Model)
	if cmd == nil {
		t.Fatal("document write was not started")
	}
	done, ok := cmd().(ternDocumentWriteDoneMsg)
	if !ok || done.err != nil {
		t.Fatalf("done = %#v", done)
	}
	if result := <-reply; result.err != nil || result.result.RowsAffected != 1 {
		t.Fatalf("reply = %#v", result)
	}
	if len(service.inserted) != 1 || string(service.inserted[0].Data) != `{"name":"widget"}` {
		t.Fatalf("inserted = %#v", service.inserted)
	}
	updated, _ = model.Update(done)
	model = updated.(Model)
	entries := model.queryLog.component.Entries
	if len(entries) != 1 || entries[0].Message != "inserted 1 row" || entries[0].Statement != service.statement {
		t.Fatalf("query log = %#v", entries)
	}
	if model.Status != "document inserted" {
		t.Fatalf("status = %q", model.Status)
	}
}

func TestTernBrowseWriteRejectsReadOnlyBeforeExecution(t *testing.T) {
	service := writeTestService()
	service.update = func(context.Context, string, []sharedsql.RowValue, []sharedsql.RowValue) (sharedsql.Result, error) {
		t.Fatal("read-only model executed a write")
		return sharedsql.Result{}, nil
	}
	model := readyModel(t)
	model.Database = service
	model.ReadOnly = true
	ternTestSession(&model)
	reply := make(chan ternview.BrowseWriteResult, 1)
	_, cmd := model.Update(ternBrowseWriteMsg{
		session: model.ternActive.id,
		ctx:     context.Background(),
		request: ternview.BrowseWriteRequest{Action: "delete", Item: ternview.SchemaItem{Name: "items", Kind: "table"}, Key: ternview.BrowseRowKey{{Name: "id"}}},
		reply:   reply,
	})
	if cmd != nil {
		t.Fatal("read-only write was scheduled")
	}
	if result := <-reply; result.Err == nil || result.Err.Error() != "connection is read-only" {
		t.Fatalf("reply = %#v", result)
	}
}
