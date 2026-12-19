package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
	"github.com/l3aro/perk-workbench/internal/workbench/ternview"
)

func TestTernDataActionExport(t *testing.T) {
	model := readyModel(t)
	ternTestSession(&model)
	model.setResults(sharedsql.Result{
		Columns:         []string{"id", "name"},
		Rows:            [][]*string{{stringPointer("1"), stringPointer("Alice")}},
		UntruncatedRows: [][]*string{{stringPointer("1"), stringPointer("Alice")}},
	})
	path := filepath.Join(t.TempDir(), "out.tsv")
	reply := make(chan ternDataReply, 1)
	updated, cmd := model.Update(ternDataActionMsg{
		session: model.ternActive.id,
		ctx:     context.Background(),
		request: ternview.DataActionRequest{Action: "export", Path: path, Format: "tsv"},
		reply:   reply,
	})
	model = updated.(Model)
	if cmd == nil {
		t.Fatal("export action returned no command")
	}
	done := cmd().(ternDataActionDoneMsg)
	result := <-reply
	if result.err != nil || done.err != nil {
		t.Fatalf("reply=%#v done=%#v", result, done)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(data), "id\tname\n1\tAlice\n"; got != want {
		t.Fatalf("exported TSV = %q, want %q", got, want)
	}
	updated, _ = model.Update(done)
	model = updated.(Model)
	if !strings.Contains(model.Status, "Exported 1 rows") {
		t.Fatalf("status = %q", model.Status)
	}
}

func TestTernDataActionImport(t *testing.T) {
	model := readyModel(t)
	ternTestSession(&model)
	if _, err := model.Database.Execute(model.appContext, "CREATE TABLE items (id INTEGER PRIMARY KEY, name TEXT)"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "rows.csv")
	if err := os.WriteFile(path, []byte("id,name\n1,one\n2,two\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	reply := make(chan ternDataReply, 1)
	updated, cmd := model.Update(ternDataActionMsg{
		session: model.ternActive.id,
		ctx:     context.Background(),
		request: ternview.DataActionRequest{Action: "import", Path: path, Format: "csv", Table: "items", Database: "main", Kind: "table"},
		reply:   reply,
	})
	model = updated.(Model)
	if cmd == nil {
		t.Fatal("import action returned no command")
	}
	done := cmd().(ternDataActionDoneMsg)
	result := <-reply
	if result.err != nil || done.err != nil || !strings.Contains(result.text, "Imported 2 rows") {
		t.Fatalf("reply=%#v done=%#v", result, done)
	}
	updated, _ = model.Update(done)
	model = updated.(Model)
	if !strings.Contains(model.Status, "Imported 2 rows") {
		t.Fatalf("status = %q", model.Status)
	}
	rows, err := model.Database.Execute(model.appContext, "SELECT count(*) FROM items")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows.Rows) != 1 || *rows.Rows[0][0] != "2" {
		t.Fatalf("rows = %#v", rows.Rows)
	}
}

func TestTernDataActionRunSQLFile(t *testing.T) {
	model := readyModel(t)
	ternTestSession(&model)
	path := filepath.Join(t.TempDir(), "script.sql")
	if err := os.WriteFile(path, []byte("CREATE TABLE notes (id INTEGER);\nINSERT INTO notes VALUES (7);\nSELECT id FROM notes;\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	reply := make(chan ternDataReply, 1)
	updated, cmd := model.Update(ternDataActionMsg{
		session: model.ternActive.id,
		ctx:     context.Background(),
		request: ternview.DataActionRequest{Action: "run-sql", Path: path},
		reply:   reply,
	})
	model = updated.(Model)
	if cmd == nil || !model.Running() {
		t.Fatal("run-sql did not start")
	}
	var done ternDataActionDoneMsg
	for _, message := range executeCommandAll(cmd) {
		if actionDone, ok := message.(ternDataActionDoneMsg); ok {
			done = actionDone
		}
	}
	result := <-reply
	if result.err != nil || done.err != nil || !strings.Contains(result.text, "Ran 3 statements") {
		t.Fatalf("reply=%#v done=%#v", result, done)
	}
	updated, _ = model.Update(done)
	model = updated.(Model)
	if model.Running() {
		t.Fatal("run-sql left workflow running")
	}
	if rows := model.queryLog.results.Rows(); len(rows) != 1 || rows[0][0] != "7" {
		t.Fatalf("results = %#v", rows)
	}
	if len(model.queryLog.component.Entries) < 3 {
		t.Fatalf("query log entries = %d", len(model.queryLog.component.Entries))
	}
}
