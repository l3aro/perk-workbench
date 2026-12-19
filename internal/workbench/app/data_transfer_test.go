package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/l3aro/perk-workbench/internal/datamove"
	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
	tea "github.com/l3aro/perk-workbench/third_party/bubbletea"
)

func TestCopyCurrentResultSetCopiesTSV(t *testing.T) {
	model := readyModel(t)
	model.Focus, model.Tab = focusWorkspace, tabQuery
	model.setResults(sharedsql.Result{
		Columns:         []string{"id", "name"},
		Rows:            [][]*string{{stringPointer("1"), stringPointer("Alice")}, {stringPointer("2"), nil}},
		UntruncatedRows: [][]*string{{stringPointer("1"), stringPointer("Alice")}, {stringPointer("2"), nil}},
	})
	command := model.copyCurrentResultSet()
	if command == nil {
		t.Fatal("copy result set returned no command")
	}
	if !strings.Contains(model.Status, "copied 2 rows") {
		t.Fatalf("status = %q, want copied row count", model.Status)
	}
	if got, want := copiedText(command), "id\tname\n1\tAlice\n2\t\n"; got != want {
		t.Fatalf("clipboard = %q, want %q", got, want)
	}
}

func TestExportFormWritesJSONAndConfirmsOverwrite(t *testing.T) {
	model := readyModel(t)
	model.Focus, model.Tab = focusWorkspace, tabQuery
	model.setResults(sharedsql.Result{
		Columns:         []string{"id", "name"},
		Rows:            [][]*string{{stringPointer("1"), nil}},
		UntruncatedRows: [][]*string{{stringPointer("1"), nil}},
	})
	if cmd := model.openExportForm(); cmd == nil || model.overlay.dataTransfer == nil {
		t.Fatal("export form did not open")
	}
	path := filepath.Join(t.TempDir(), "out.json")
	transfer := model.overlay.dataTransfer
	transfer.format = "json"
	transfer.path = path
	updated, cmd := model.submitExportTransfer(transfer)
	model = updated.(Model)
	if model.overlay.dataTransfer != nil || cmd == nil {
		t.Fatal("export did not submit")
	}
	message, ok := cmd().(transferDoneMsg)
	if !ok || message.err != nil {
		t.Fatalf("export result = %#v", message)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"id":"1"`) || !strings.Contains(string(data), `"name":null`) {
		t.Fatalf("exported JSON = %s", data)
	}

	// Exporting to the same path asks for overwrite confirmation first.
	if cmd := model.openExportForm(); cmd == nil {
		t.Fatal("export form did not reopen")
	}
	transfer = model.overlay.dataTransfer
	transfer.format = "csv"
	transfer.path = path
	updated, cmd = model.submitExportTransfer(transfer)
	model = updated.(Model)
	if cmd != nil || model.overlay.dataTransfer == nil || model.overlay.dataTransfer.confirm == nil {
		t.Fatal("existing file did not require overwrite confirmation")
	}
	updated, cmd = model.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	model = updated.(Model)
	if cmd == nil {
		t.Fatal("confirmed overwrite did not start export")
	}
	if message := cmd().(transferDoneMsg); message.err != nil {
		t.Fatalf("overwrite export failed: %v", message.err)
	}
	data, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(data)); got != "id,name\n1," {
		t.Fatalf("overwritten CSV = %q", got)
	}
}

func TestImportFormImportsCSVIntoSqliteTable(t *testing.T) {
	model := readyBrowseModel(t)
	model.Focus, model.Tab = focusWorkspace, tabBrowse
	if cmd := model.openImportForm(); cmd == nil || model.overlay.dataTransfer == nil {
		t.Fatal("import form did not open")
	}
	path := filepath.Join(t.TempDir(), "rows.csv")
	if err := os.WriteFile(path, []byte("id,name\n3,third\n4,\"four,th\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	transfer := model.overlay.dataTransfer
	transfer.path = path
	transfer.format = "csv"
	updated, cmd := model.submitImportTransfer(transfer)
	model = updated.(Model)
	if cmd == nil || model.overlay.dataTransfer != nil {
		t.Fatal("import did not submit")
	}
	message := cmd()
	updated, _ = model.Update(message)
	model = updated.(Model)
	if !strings.Contains(model.Status, "imported 2 rows") {
		t.Fatalf("status = %q, want imported rows", model.Status)
	}
	result, err := model.Database.Execute(model.appContext, "SELECT id, name FROM items ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Rows) != 4 {
		t.Fatalf("rows after import = %d, want 4", len(result.Rows))
	}
	if *result.Rows[3][1] != "four,th" {
		t.Fatalf("last row name = %q", *result.Rows[3][1])
	}
	entries := model.queryLog.component.Entries
	if len(entries) == 0 || !strings.HasPrefix(entries[0].Statement, "IMPORT ") || entries[0].Replayable {
		t.Fatalf("query log entry = %#v, want non-replayable import summary", entries[0])
	}
}

func TestImportRejectsReadOnlyAndUnknownColumns(t *testing.T) {
	model := readyBrowseModel(t)
	model.ReadOnly = true
	if cmd := model.openImportForm(); cmd != nil || model.overlay.dataTransfer != nil {
		t.Fatal("read-only connection opened import form")
	}
	model.ReadOnly = false
	if _, err := importColumnMapping([]string{"id", "missing"}, model.schema.component.Structure.Columns, "items"); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("importColumnMapping error = %v, want unknown column", err)
	}
	mapped, err := importColumnMapping([]string{"ID", "Name"}, model.schema.component.Structure.Columns, "items")
	if err != nil || len(mapped) != 2 || mapped[0] != "id" || mapped[1] != "name" {
		t.Fatalf("importColumnMapping = %#v, %v", mapped, err)
	}
}

type recordingDocumentWriter struct {
	documents []sharedsql.DocumentPayload
}

func (w *recordingDocumentWriter) InsertDocument(_ context.Context, _ string, payload sharedsql.DocumentPayload) (sharedsql.Result, error) {
	w.documents = append(w.documents, payload)
	return sharedsql.Result{RowsAffected: 1}, nil
}

func (w *recordingDocumentWriter) ReplaceDocument(context.Context, string, sharedsql.DocumentPayload, sharedsql.DocumentPayload) (sharedsql.Result, error) {
	return sharedsql.Result{}, nil
}

func (w *recordingDocumentWriter) DeleteDocument(context.Context, string, sharedsql.DocumentPayload) (sharedsql.Result, error) {
	return sharedsql.Result{}, nil
}

func TestImportDocumentsConvertsCSVRowsToDocuments(t *testing.T) {
	writer := &recordingDocumentWriter{}
	capability := sharedsql.DocumentWriteCapability{Format: sharedsql.DocumentFormatMongoExtendedJSON, Text: true}
	count, err := importDocuments(context.Background(), writer, capability, "widgets", datamove.FormatCSV, []byte("name,active\nAda,true\nGrace,false\n"))
	if err != nil {
		t.Fatal(err)
	}
	if count != 2 || len(writer.documents) != 2 {
		t.Fatalf("documents = %d count = %d, want 2", len(writer.documents), count)
	}
	if got := string(writer.documents[0].Data); got != `{"name":"Ada","active":"true"}` {
		t.Fatalf("first document = %s", got)
	}
	if writer.documents[0].Format != capability.Format {
		t.Fatalf("document format = %q", writer.documents[0].Format)
	}
}
