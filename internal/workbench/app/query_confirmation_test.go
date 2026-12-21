package app

import (
	"context"
	"errors"
	"testing"

	"github.com/l3aro/perk-workbench/internal/workbench/ternview"
)

type confirmationProviderService struct {
	stubService
	requires func(string) bool
}

func (s *confirmationProviderService) RequiresQueryConfirmation(statement string) (bool, bool) {
	if s.requires == nil {
		return false, false
	}
	return s.requires(statement), true
}

func TestModelQueryConfirmationPrefersDriverProvider(t *testing.T) {
	var model Model
	provider := &confirmationProviderService{requires: func(string) bool { return true }}
	model.Database = provider
	if !model.queryRequiresConfirmation("db.restaurants.deleteMany({})") {
		t.Fatal("driver provider decision was not used")
	}
	provider.requires = func(string) bool { return false }
	if model.queryRequiresConfirmation("DELETE FROM items") {
		t.Fatal("driver provider fell back to SQL keywords")
	}
	provider.requires = nil
	if !model.queryRequiresConfirmation("DELETE FROM items") {
		t.Fatal("undecided provider did not fall back to SQL keywords")
	}
	model.Database = &stubService{}
	if !model.queryRequiresConfirmation("DELETE FROM items") {
		t.Fatal("SQL fallback did not run")
	}
	if model.queryRequiresConfirmation("SELECT 1") {
		t.Fatal("read statement required confirmation")
	}
}

func TestMongoQueryConfirmationUsesDriverProvider(t *testing.T) {
	model := readyModel(t)
	model.Database = &confirmationProviderService{requires: func(statement string) bool {
		return statement == `db.restaurants.deleteMany({})`
	}}
	model.queryLog.editor.setValue(`db.restaurants.deleteMany({})`)
	updated, cmd := model.executeQuery()
	model = updated.(Model)
	if cmd != nil || model.overlay.queryConfirmation == nil {
		t.Fatalf("mongosh write = command:%t confirmation:%t, want confirmation before execution", cmd != nil, model.overlay.queryConfirmation != nil)
	}

	ternModel := readyModel(t)
	ternModel.Database = model.Database
	ternTestSession(&ternModel)
	if _, err := ternTestQuery(t, &ternModel, context.Background(), `db.restaurants.deleteMany({})`, false); !errors.Is(err, ternview.ErrConfirmationRequired) {
		t.Fatalf("unconfirmed mongosh write: %v", err)
	}
}

func TestRequiresQueryConfirmation_statement_classes(t *testing.T) {
	tests := []struct {
		statement string
		want      bool
	}{
		{statement: "SELECT 1"},
		{statement: "-- inspect\nSELECT 1"},
		{statement: "UPDATE projects SET name = 'next'", want: true},
		{statement: "DELETE FROM projects", want: true},
		{statement: "CREATE TABLE projects (id INTEGER)", want: true},
		{statement: "ALTER TABLE projects ADD COLUMN name TEXT", want: true},
		{statement: "DROP TABLE projects", want: true},
		{statement: "BEGIN", want: true},
		{statement: "COMMIT", want: true},
		{statement: "ROLLBACK", want: true},
	}
	for _, test := range tests {
		t.Run(test.statement, func(t *testing.T) {
			if got := requiresQueryConfirmation(test.statement); got != test.want {
				t.Fatalf("requiresQueryConfirmation(%q) = %t, want %t", test.statement, got, test.want)
			}
		})
	}
}
