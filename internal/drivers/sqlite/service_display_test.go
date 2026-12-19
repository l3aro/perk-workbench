package sqlite

import (
	"context"
	"strings"
	"testing"
)

func TestServiceExecuteDisplayCells(t *testing.T) {
	// Given
	service := newMemoryService(t)

	// When
	result, err := service.Execute(context.Background(), "SELECT char(27) || '[31mred' || char(27) || '[0m' || char(13) || char(10) || 'blue' AS label")

	// Then
	if err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if got := *result.Rows[0][0]; got != "red blue" {
		t.Fatalf("display cell = %q, want %q", got, "red blue")
	}

	result, err = service.Execute(context.Background(), "SELECT printf('%.*c', 301, 'x') || char(10) || 'tail'")
	if err != nil {
		t.Fatalf("executing long cell: %v", err)
	}
	if got, want := len([]rune(*result.Rows[0][0])), maxRunes+1; got != want {
		t.Fatalf("display cell rune count = %d, want %d (capped at maxRunes at driver level)", got, want)
	}
	if got, want := len(result.UntruncatedRows), 1; got != want {
		t.Fatalf("UntruncatedRows count = %d, want 1", got)
	}
	full := *result.UntruncatedRows[0][0]
	if len([]rune(full)) != 306 {
		t.Fatalf("UntruncatedRows full value rune count = %d, want 306", len([]rune(full)))
	}
	if !strings.Contains(full, "\ntail") {
		t.Fatalf("UntruncatedRows missing newline and tail: %q", full)
	}
	// Rows is sanitized and capped at maxRunes: newline replaced with space,
	// truncated to maxRunes with an ellipsis. The full value lives in
	// UntruncatedRows for the cell viewer.
	display := *result.Rows[0][0]
	if strings.Contains(display, "\n") {
		t.Fatal("Rows display value contains newline (should be space)")
	}
	if got, want := len([]rune(display)), maxRunes+1; got != want {
		t.Fatalf("Rows display value rune count = %d, want %d (capped at maxRunes)", got, want)
	}
	if !strings.HasSuffix(display, "…") {
		t.Fatalf("Rows display value %q, want ellipsis suffix", display)
	}
}

func TestSanitizeDisplay(t *testing.T) {
	// Given
	input := "\x1b]8;;https://example.test\aopen\x1b]8;;\a\x00\r\ntext"

	// When
	got := sanitizeDisplay(input)

	// Then
	if got != "open text" {
		t.Fatalf("sanitizeDisplay() = %q, want %q", got, "open text")
	}
}

func TestDisplayRowBytes(t *testing.T) {
	row := displayRow([]any{[]byte("Mur"), nil})
	if got := *row[0]; got != "Mur" {
		t.Fatalf("display row byte cell = %q, want %q", got, "Mur")
	}
	if row[1] != nil {
		t.Fatalf("display row NULL cell = %q, want nil", *row[1])
	}
}

func TestListSchema(t *testing.T) {
	// Given
	service := newMemoryService(t)
	for _, statement := range []string{
		"CREATE TABLE zebra (id INTEGER)",
		"CREATE TABLE alpha (id INTEGER)",
		"CREATE VIEW visible AS SELECT id FROM alpha",
	} {
		if _, err := service.Execute(context.Background(), statement); err != nil {
			t.Fatalf("setup Execute(%q) error = %v", statement, err)
		}
	}

	// When
	objects, err := service.ListSchema(context.Background())

	// Then
	if err != nil {
		t.Fatalf("ListSchema() error = %v", err)
	}
	want := []SchemaObject{
		{Database: "main", Type: "database", Name: "main"},
		{Database: "main", Type: "table", Name: "alpha"},
		{Database: "main", Type: "table", Name: "zebra"},
		{Database: "main", Type: "view", Name: "visible", Definition: "CREATE VIEW visible AS SELECT id FROM alpha"},
	}
	if !schemaEqual(objects, want) {
		t.Fatalf("ListSchema() = %#v, want %#v", objects, want)
	}
}

func TestListSchemaIncludesTriggersAndViewDefinitions(t *testing.T) {
	service := newMemoryService(t)
	for _, statement := range []string{
		"CREATE TABLE items (id INTEGER PRIMARY KEY, name TEXT)",
		"CREATE VIEW named_items AS SELECT name FROM items",
	} {
		if _, err := service.Execute(context.Background(), statement); err != nil {
			t.Fatalf("setup Execute(%q) error = %v", statement, err)
		}
	}
	// The shared statement validator rejects triggers; seed one directly so
	// the schema listing path can be verified against real SQLite metadata.
	if _, err := service.db.ExecContext(context.Background(), "CREATE TRIGGER items_audit AFTER INSERT ON items BEGIN SELECT 1; END"); err != nil {
		t.Fatalf("setup trigger error = %v", err)
	}
	objects, err := service.ListSchema(context.Background())
	if err != nil {
		t.Fatalf("ListSchema() error = %v", err)
	}
	var view, trigger *SchemaObject
	for i := range objects {
		switch objects[i].Name {
		case "named_items":
			view = &objects[i]
		case "items_audit":
			trigger = &objects[i]
		}
	}
	if view == nil || view.Type != "view" || view.Definition != "CREATE VIEW named_items AS SELECT name FROM items" {
		t.Fatalf("view = %+v, want definition", view)
	}
	if trigger == nil || trigger.Type != "trigger" || trigger.Definition != "CREATE TRIGGER items_audit AFTER INSERT ON items BEGIN SELECT 1; END" {
		t.Fatalf("trigger = %+v, want definition", trigger)
	}
}
