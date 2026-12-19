package app

import (
	"context"
	"strings"
	"testing"

	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
	tea "github.com/l3aro/perk-workbench/third_party/bubbletea"
)

func TestQueryTextareaShiftSelectionAndDelete(t *testing.T) {
	text := newQueryTextarea(40, 4, sharedsql.SQLQueryLanguage)
	text.Focus()
	text.SetValue("SELECT 1;\nSELECT 2;")
	text.input.SetCursorPosition(0, 0)

	// Shift+End selects the first line; typing replaces it in place.
	text.Update(tea.KeyPressMsg{Code: tea.KeyEnd, Mod: tea.ModShift})
	selected, ok := text.SelectedText()
	if !ok || selected != "SELECT 1;" {
		t.Fatalf("selected = %q ok=%v, want first line", selected, ok)
	}
	text.Update(tea.KeyPressMsg{Code: 'x', Text: "x"})
	if got := text.Value(); got != "x\nSELECT 2;" {
		t.Fatalf("value after replace = %q, want %q", got, "x\nSELECT 2;")
	}
	if _, ok := text.SelectedText(); ok {
		t.Fatal("selection survived replacement")
	}

	// Shift+Down extends a selection across lines (column preserved).
	text.input.SetCursorPosition(0, 0)
	text.Update(tea.KeyPressMsg{Code: tea.KeyEnd, Mod: tea.ModShift})
	text.Update(tea.KeyPressMsg{Code: tea.KeyDown, Mod: tea.ModShift})
	selected, ok = text.SelectedText()
	if !ok || selected != "x\nS" {
		t.Fatalf("cross-line selection = %q ok=%v", selected, ok)
	}
	if text.input.Line() != 1 || text.input.Column() != 1 {
		t.Fatalf("cursor = (%d,%d), want (1,1)", text.input.Line(), text.input.Column())
	}

	// Ctrl+A selects everything; Backspace removes it.
	text.Update(tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl})
	selected, ok = text.SelectedText()
	if !ok || selected != "x\nSELECT 2;" {
		t.Fatalf("select all = %q ok=%v", selected, ok)
	}
	text.Update(tea.KeyPressMsg{Code: tea.KeyBackspace})
	if got := text.Value(); got != "" {
		t.Fatalf("value after delete = %q, want empty", got)
	}
}

func TestEditorSelectedOrValuePrefersNonBlankSelection(t *testing.T) {
	editor := newEditor()
	editor.setValue("SELECT 1;\nSELECT 2;")
	editor.text.Focus()
	editor.text.input.SetCursorPosition(0, 0)
	editor.text.Update(tea.KeyPressMsg{Code: tea.KeyEnd, Mod: tea.ModShift})
	selected, ok := editor.SelectedText()
	if !ok || selected != "SELECT 1;" {
		t.Fatalf("selected = %q ok=%v", selected, ok)
	}
	if got := editor.selectedOrValue(); got != "SELECT 1;" {
		t.Fatalf("selectedOrValue = %q, want selection", got)
	}
	// A whitespace-only selection falls back to the full buffer.
	editor.setValue("  SELECT 9;")
	editor.text.input.SetCursorPosition(0, 0)
	editor.text.Update(tea.KeyPressMsg{Code: tea.KeyRight, Mod: tea.ModShift})
	editor.text.Update(tea.KeyPressMsg{Code: tea.KeyRight, Mod: tea.ModShift})
	if got := editor.selectedOrValue(); got != "  SELECT 9;" {
		t.Fatalf("selectedOrValue for blank selection = %q", got)
	}
}

func TestExecuteQueryRunsOnlySelection(t *testing.T) {
	model := readyModel(t)
	model.Focus, model.Tab = focusWorkspace, tabQuery
	model.queryLog.editor.setValue("SELECT 1 AS a; SELECT 2 AS b;")
	model.queryLog.editor.text.Focus()
	model.queryLog.editor.text.input.SetCursorPosition(0, 0)
	for range len("SELECT 1 AS a;") {
		model.queryLog.editor.text.Update(tea.KeyPressMsg{Code: tea.KeyRight, Mod: tea.ModShift})
	}

	updated, command := model.executeQuery()
	model = updated.(Model)
	if command == nil {
		t.Fatal("selected query did not start")
	}
	message := command()
	success, ok := message.(querySucceededMsg)
	if !ok {
		t.Fatalf("query message = %T, want querySucceededMsg", message)
	}
	if success.statement != "SELECT 1 AS a;" {
		t.Fatalf("executed statement = %q, want selection", success.statement)
	}
	updated, _ = model.Update(success)
	model = updated.(Model)
	rows := model.queryLog.results.Rows()
	if len(rows) != 1 || len(rows[0]) != 1 || rows[0][0] != "1" {
		t.Fatalf("result rows = %#v, want selected query output", rows)
	}
}

func TestSQLFileRunsStatementsInOrderAndStopsOnError(t *testing.T) {
	model := readyModel(t)
	statements := []string{"CREATE TABLE notes (id INTEGER);", "INSERT INTO notes VALUES (1);", "SELECT id FROM notes;"}
	updated, command := model.startSQLScript("/tmp/notes.sql", statements)
	model = updated.(Model)
	if command == nil || !model.Running() {
		t.Fatalf("script did not start: command=%v running=%v", command != nil, model.Running())
	}
	message, ok := command().(sqlScriptDoneMsg)
	if !ok {
		t.Fatalf("script message type = %T", message)
	}
	updated, _ = model.Update(message)
	model = updated.(Model)
	if model.Running() {
		t.Fatal("script remained running after completion")
	}
	if !strings.Contains(model.Status, "ran 3 statements") {
		t.Fatalf("status = %q, want ran 3 statements", model.Status)
	}
	if got := len(model.queryLog.component.Entries); got < 3 {
		t.Fatalf("query log entries = %d, want at least 3", got)
	}
	rows := model.queryLog.results.Rows()
	if len(rows) != 1 || rows[0][0] != "1" {
		t.Fatalf("results = %#v, want script select output", rows)
	}

	// A failing statement stops the script; later statements do not run.
	model2 := readyModel(t)
	updated, command = model2.startSQLScript("/tmp/bad.sql", []string{"SELECT 1;", "SELECT * FROM missing_table;", "SELECT 3;"})
	model2 = updated.(Model)
	message = command().(sqlScriptDoneMsg)
	if len(message.outcomes) != 2 {
		t.Fatalf("outcomes = %d, want stop after failure", len(message.outcomes))
	}
	updated, _ = model2.Update(message)
	model2 = updated.(Model)
	if !strings.Contains(model2.Status, "SQL file failed") {
		t.Fatalf("status = %q, want failure summary", model2.Status)
	}
}

func TestSQLFileSplitterIntegration(t *testing.T) {
	input := "-- setup\nCREATE TABLE t (id INTEGER);\nINSERT INTO t VALUES (1);\nSELECT 'a;b';\n"
	statements, err := sharedsql.SplitStatements(input)
	if err != nil {
		t.Fatal(err)
	}
	if len(statements) != 3 {
		t.Fatalf("statements = %#v, want 3", statements)
	}
	model := readyModel(t)
	updated, command := model.startSQLScript("script.sql", statements)
	model = updated.(Model)
	updated, _ = model.Update(command())
	model = updated.(Model)
	if rows := model.queryLog.results.Rows(); len(rows) != 1 || rows[0][0] != "a;b" {
		t.Fatalf("result = %#v", rows)
	}
}

func TestOpenSQLFilePicker(t *testing.T) {
	model := readyModel(t)
	if cmd := model.openSQLFilePicker(); cmd == nil || model.overlay.sqlFile == nil {
		t.Fatal("SQL file picker did not open")
	}
	updated, _ := model.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	model = updated.(Model)
	if model.overlay.sqlFile != nil {
		t.Fatal("Escape did not close the SQL file picker")
	}
}

var _ = context.Background
