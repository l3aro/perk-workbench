package sqlite

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	plugindriver "github.com/l3aro/perk-workbench/internal/pluginsdk/driver"
)

func newRowWriteService(t *testing.T) *Service {
	t.Helper()
	service := newMemoryService(t)
	if _, err := service.db.ExecContext(context.Background(), "CREATE TABLE items (id INTEGER PRIMARY KEY, name TEXT, note TEXT)"); err != nil {
		t.Fatalf("creating table: %v", err)
	}
	return service
}

func selectItem(t *testing.T, service *Service, id string) (name, note *string) {
	t.Helper()
	result, err := service.Execute(context.Background(), "SELECT name, note FROM items WHERE id = "+id)
	if err != nil {
		t.Fatalf("selecting row: %v", err)
	}
	if len(result.Rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(result.Rows))
	}
	return result.Rows[0][0], result.Rows[0][1]
}

func TestRowWriter_insertAllDefaultsUsesEngineRow(t *testing.T) {
	service := newRowWriteService(t)

	result, err := service.InsertRow(context.Background(), "items", nil)
	if err != nil {
		t.Fatalf("InsertRow: %v", err)
	}
	if result.RowsAffected != 1 {
		t.Fatalf("RowsAffected = %d, want 1", result.RowsAffected)
	}
	name, _ := selectItem(t, service, "1")
	if name != nil {
		t.Fatalf("name = %q, want NULL", *name)
	}
}

func TestRowWriter_insertBindsValues(t *testing.T) {
	service := newRowWriteService(t)

	values := []plugindriver.RowValue{
		{Name: "name", Value: plugindriver.Value{Kind: plugindriver.ValueString, String: ""}},
		{Name: "note", Value: plugindriver.Value{Kind: plugindriver.ValueNull}},
	}
	result, err := service.InsertRow(context.Background(), "items", values)
	if err != nil {
		t.Fatalf("InsertRow: %v", err)
	}
	if result.RowsAffected != 1 {
		t.Fatalf("RowsAffected = %d, want 1", result.RowsAffected)
	}
	name, note := selectItem(t, service, "1")
	if name == nil || *name != "" {
		t.Fatalf("name = %v, want empty string", name)
	}
	if note != nil {
		t.Fatalf("note = %q, want NULL", *note)
	}

	// A quote-containing string must bind, not break the statement.
	values = []plugindriver.RowValue{
		{Name: "name", Value: plugindriver.Value{Kind: plugindriver.ValueString, String: "O'Brien"}},
	}
	if _, err := service.InsertRow(context.Background(), "items", values); err != nil {
		t.Fatalf("InsertRow quoted: %v", err)
	}
	name, _ = selectItem(t, service, "2")
	if name == nil || *name != "O'Brien" {
		t.Fatalf("name = %v, want O'Brien", name)
	}
}

func TestRowWriter_updateAndDeleteByPrimaryKey(t *testing.T) {
	service := newRowWriteService(t)
	key := []plugindriver.RowValue{{Name: "id", Value: plugindriver.Value{Kind: plugindriver.ValueInteger, Integer: 1}}}
	if _, err := service.InsertRow(context.Background(), "items", []plugindriver.RowValue{{Name: "name", Value: plugindriver.Value{Kind: plugindriver.ValueString, String: "first"}}}); err != nil {
		t.Fatalf("InsertRow: %v", err)
	}

	result, err := service.UpdateRow(context.Background(), "items", key, []plugindriver.RowValue{
		{Name: "name", Value: plugindriver.Value{Kind: plugindriver.ValueNull}},
	})
	if err != nil {
		t.Fatalf("UpdateRow: %v", err)
	}
	if result.RowsAffected != 1 {
		t.Fatalf("update RowsAffected = %d, want 1", result.RowsAffected)
	}
	name, _ := selectItem(t, service, "1")
	if name != nil {
		t.Fatalf("name = %q, want NULL after update", *name)
	}

	result, err = service.DeleteRow(context.Background(), "items", key)
	if err != nil {
		t.Fatalf("DeleteRow: %v", err)
	}
	if result.RowsAffected != 1 {
		t.Fatalf("delete RowsAffected = %d, want 1", result.RowsAffected)
	}
	result, err = service.Execute(context.Background(), "SELECT COUNT(*) FROM items")
	if err != nil {
		t.Fatalf("counting rows: %v", err)
	}
	if got := *result.Rows[0][0]; got != "0" {
		t.Fatalf("row count = %q, want 0", got)
	}
}

func TestRowWriterRejectsStringifiedIdentityCollision(t *testing.T) {
	service := newMemoryService(t)
	ctx := context.Background()
	for _, statement := range []string{
		"CREATE TABLE identities (id BLOB PRIMARY KEY, name TEXT)",
		"INSERT INTO identities VALUES (X'61', 'blob'), ('a', 'text')",
	} {
		if _, err := service.db.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	key := []plugindriver.RowValue{{Name: "id", Value: plugindriver.Value{Kind: plugindriver.ValueString, String: "a"}}}
	values := []plugindriver.RowValue{{Name: "name", Value: plugindriver.Value{Kind: plugindriver.ValueString, String: "changed"}}}
	if _, err := service.UpdateRow(ctx, "identities", key, values); err == nil || !strings.Contains(err.Error(), "storage class") {
		t.Fatalf("update error = %v", err)
	}
	if _, err := service.DeleteRow(ctx, "identities", key); err == nil || !strings.Contains(err.Error(), "storage class") {
		t.Fatalf("delete error = %v", err)
	}
	session := &sessionService{service: service}
	for _, operation := range []plugindriver.RowWriteOperation{plugindriver.RowWriteUpdate, plugindriver.RowWriteDelete} {
		_, err := session.RowWrite(ctx, plugindriver.RowWriteRequest{Operation: operation, Table: "identities", Key: key, Values: values})
		if err == nil || !strings.Contains(err.Error(), "storage class") {
			t.Fatalf("plugin %s error = %v", operation, err)
		}
	}
	result, err := service.Execute(ctx, "SELECT typeof(id), name FROM identities ORDER BY typeof(id)")
	if err != nil || len(result.Rows) != 2 || *result.Rows[0][0] != "blob" || *result.Rows[0][1] != "blob" || *result.Rows[1][0] != "text" || *result.Rows[1][1] != "text" {
		t.Fatalf("rows after refused writes = %#v, error = %v", result.Rows, err)
	}
	blobKey := []plugindriver.RowValue{{Name: "id", Value: plugindriver.Value{Kind: plugindriver.ValueBytes, Bytes: []byte("a")}}}
	if _, err := service.DeleteRow(ctx, "identities", blobKey); err != nil {
		t.Fatalf("typed blob delete: %v", err)
	}
	result, err = service.Execute(ctx, "SELECT typeof(id), name FROM identities")
	if err != nil || len(result.Rows) != 1 || *result.Rows[0][0] != "text" || *result.Rows[0][1] != "text" {
		t.Fatalf("rows after typed delete = %#v, error = %v", result.Rows, err)
	}
}

func TestBrowseTypedIdentityDistinguishesSQLiteStorage(t *testing.T) {
	service := newMemoryService(t)
	ctx := context.Background()
	for _, statement := range []string{
		"CREATE TABLE identities (id BLOB PRIMARY KEY, name TEXT)",
		"INSERT INTO identities VALUES (X'61', 'blob'), ('a', 'text'), (CAST(X'80' AS TEXT), 'invalid'), ('', 'empty')",
	} {
		if _, err := service.db.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	result, err := service.BrowseTable(ctx, "identities", plugindriver.BrowseOptions{Columns: []string{"id", "name"}, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	wire, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(wire, &result); err != nil {
		t.Fatal(err)
	}
	for i, row := range result.Rows {
		if row[1] == nil {
			t.Fatal("missing name")
		}
		value := result.TypedRows[i][0]
		switch *row[1] {
		case "blob":
			if value.Kind != plugindriver.ValueBytes || string(value.Bytes) != "a" {
				t.Fatalf("blob identity = %#v", value)
			}
		case "text":
			if value.Kind != plugindriver.ValueSQLiteText || string(value.Bytes) != "a" {
				t.Fatalf("text identity = %#v", value)
			}
		case "invalid":
			if value.Kind != plugindriver.ValueSQLiteText || len(value.Bytes) != 1 || value.Bytes[0] != 0x80 {
				t.Fatalf("invalid UTF-8 identity = %#v", value)
			}
		case "empty":
			if value.Kind != plugindriver.ValueSQLiteText || len(value.Bytes) != 0 {
				t.Fatalf("empty identity = %#v", value)
			}
		}
		key := []plugindriver.RowValue{{Name: "id", Value: value}}
		write, err := service.UpdateRow(ctx, "identities", key, []plugindriver.RowValue{{Name: "name", Value: plugindriver.Value{Kind: plugindriver.ValueString, String: "updated"}}})
		if err != nil || write.RowsAffected != 1 {
			t.Fatalf("updating %q: result %#v, error %v", *row[1], write, err)
		}
	}
}

func TestBrowseIntegerIdentitySurvivesJSON(t *testing.T) {
	service := newMemoryService(t)
	ctx := context.Background()
	for _, statement := range []string{
		"CREATE TABLE items (id INTEGER PRIMARY KEY)",
		"INSERT INTO items VALUES (9007199254740992), (9007199254740993), (9223372036854775807)",
	} {
		if _, err := service.db.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	result, err := service.BrowseTable(ctx, "items", plugindriver.BrowseOptions{Columns: []string{"id"}, Sorts: []plugindriver.BrowseSort{{Column: "id"}}, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	wire, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	var decoded plugindriver.Result
	if err := json.Unmarshal(wire, &decoded); err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"9007199254740992", "9007199254740993", "9223372036854775807"} {
		value := decoded.TypedRows[i][0]
		if value.Kind != plugindriver.ValueIntegerText || value.String != want {
			t.Fatalf("identity %d = %#v, want %s", i, value, want)
		}
	}
	key := []plugindriver.RowValue{{Name: "id", Value: decoded.TypedRows[1][0]}}
	write, err := service.DeleteRow(ctx, "items", key)
	if err != nil || write.RowsAffected != 1 {
		t.Fatalf("delete = %#v, %v", write, err)
	}
	rows, err := service.Execute(ctx, "SELECT id FROM items ORDER BY id")
	if err != nil || len(rows.Rows) != 2 || *rows.Rows[0][0] != "9007199254740992" || *rows.Rows[1][0] != "9223372036854775807" {
		t.Fatalf("remaining rows = %#v, %v", rows.Rows, err)
	}
}

func TestRowWriterRejectsAmbiguousNullIdentity(t *testing.T) {
	service := newMemoryService(t)
	ctx := context.Background()
	for _, statement := range []string{"CREATE TABLE items (id TEXT PRIMARY KEY)", "INSERT INTO items VALUES (NULL), (NULL)"} {
		if _, err := service.db.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	key := []plugindriver.RowValue{{Name: "id", Value: plugindriver.Value{Kind: plugindriver.ValueNull}}}
	if _, err := service.DeleteRow(ctx, "items", key); err == nil {
		t.Fatal("ambiguous NULL identity was accepted")
	}
	if _, err := service.db.ExecContext(ctx, "DELETE FROM items WHERE rowid = (SELECT min(rowid) FROM items)"); err != nil {
		t.Fatal(err)
	}
	if _, err := service.DeleteRow(ctx, "items", key); err == nil {
		t.Fatal("stale NULL identity was accepted after another row was deleted")
	}
	rows, err := service.Execute(ctx, "SELECT count(*) FROM items")
	if err != nil || *rows.Rows[0][0] != "1" {
		t.Fatalf("remaining rows = %#v, %v", rows.Rows, err)
	}
}

func TestRowWriterUsesBinaryTextIdentity(t *testing.T) {
	service := newMemoryService(t)
	ctx := context.Background()
	for _, statement := range []string{"CREATE TABLE items (id TEXT COLLATE NOCASE)", "INSERT INTO items VALUES ('a'), ('A')"} {
		if _, err := service.db.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	key := []plugindriver.RowValue{{Name: "id", Value: plugindriver.Value{Kind: plugindriver.ValueSQLiteText, Bytes: []byte("a")}}}
	result, err := service.DeleteRow(ctx, "items", key)
	if err != nil || result.RowsAffected != 1 {
		t.Fatalf("binary delete = %#v, %v", result, err)
	}
	rows, err := service.Execute(ctx, "SELECT id FROM items")
	if err != nil || len(rows.Rows) != 1 || *rows.Rows[0][0] != "A" {
		t.Fatalf("remaining rows = %#v, %v", rows.Rows, err)
	}
}

func TestRowWriter_updateRejectsDefaultAndTypedKinds(t *testing.T) {
	service := newRowWriteService(t)
	key := []plugindriver.RowValue{{Name: "id", Value: plugindriver.Value{Kind: plugindriver.ValueString, String: "1"}}}

	_, err := service.UpdateRow(context.Background(), "items", key, []plugindriver.RowValue{
		{Name: "name", Value: plugindriver.Value{Kind: plugindriver.ValueDefault}},
	})
	if err == nil || !strings.Contains(err.Error(), "cannot update name to DEFAULT") {
		t.Fatalf("error = %v, want DEFAULT update rejection", err)
	}

	_, err = service.UpdateRow(context.Background(), "items", key, []plugindriver.RowValue{
		{Name: "name", Value: plugindriver.Value{Kind: plugindriver.ValueBool, Bool: true}},
	})
	if err == nil || !strings.Contains(err.Error(), "unsupported row value kind bool") {
		t.Fatalf("error = %v, want unsupported kind rejection", err)
	}

	_, err = service.InsertRow(context.Background(), "items", []plugindriver.RowValue{
		{Name: "name", Value: plugindriver.Value{Kind: plugindriver.ValueInteger, Integer: 7}},
	})
	if err == nil || !strings.Contains(err.Error(), "unsupported row value kind integer") {
		t.Fatalf("error = %v, want unsupported kind rejection", err)
	}
}
