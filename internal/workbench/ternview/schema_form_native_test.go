package ternview

import (
	"context"
	"strings"
	"testing"
)

func schemaTestViewer() *viewer {
	quote := func(name string) string { return `"` + strings.ReplaceAll(name, `"`, `""`) + `"` }
	return newViewer(Snapshot{
		Schema:          []SchemaItem{{Name: "albums", Kind: "table", Database: "main"}},
		Product:         "SQLite",
		QuoteIdentifier: quote,
		QuoteTable:      func(item SchemaItem) string { return quote(item.Name) },
	})
}

func TestSchemaStatementFormats(t *testing.T) {
	ctx := context.Background()
	query := func(context.Context, string, bool) (Snapshot, error) { return Snapshot{}, nil }
	for _, tc := range []struct {
		kind   string
		values []string
		unique bool
		want   string
	}{
		{"drop-table", nil, false, `DROP TABLE "albums"`},
		{"rename-table", []string{"records"}, false, `ALTER TABLE "albums" RENAME TO "records"`},
		{"add-column", []string{"title", "TEXT", "'x'"}, false, `ALTER TABLE "albums" ADD COLUMN "title" TEXT DEFAULT 'x'`},
		{"drop-column", []string{"title"}, false, `ALTER TABLE "albums" DROP COLUMN "title"`},
		{"create-index", []string{"idx_title", "title, artist_id"}, true, `CREATE UNIQUE INDEX "idx_title" ON "albums" ("title", "artist_id")`},
		{"drop-index", []string{"idx_title"}, false, `DROP INDEX "idx_title"`},
	} {
		v := schemaTestViewer()
		v.focus, v.schemaRow = 1, 0
		if !v.openSchemaForm(tc.kind) {
			t.Fatalf("%s: form did not open", tc.kind)
		}
		v.schemaForm.values = append([]string(nil), tc.values...)
		v.schemaForm.unique = tc.unique
		statement, destructive, err := v.schemaStatement()
		if err != nil || statement != tc.want {
			t.Fatalf("%s = %q, %v; want %q", tc.kind, statement, err, tc.want)
		}
		if destructive != (tc.kind == "drop-table" || tc.kind == "drop-column" || tc.kind == "drop-index") {
			t.Fatalf("%s destructive = %t", tc.kind, destructive)
		}
		if tc.kind == "drop-table" {
			v.requestSchemaRun(ctx, query)
			if !v.schemaForm.confirming {
				t.Fatal("drop table did not ask for confirmation")
			}
		}
	}
}

func TestSchemaDropRunsConfirmedStatement(t *testing.T) {
	v := schemaTestViewer()
	v.focus, v.schemaRow = 1, 0
	v.openSchemaForm("drop-table")
	ran := make(chan string, 1)
	query := func(_ context.Context, statement string, confirmed bool) (Snapshot, error) {
		if !confirmed {
			t.Fatal("drop reached the query callback unconfirmed")
		}
		ran <- statement
		return Snapshot{}, nil
	}
	v.requestSchemaRun(context.Background(), query)
	if !v.schemaForm.confirming {
		t.Fatal("drop did not require confirmation")
	}
	v.runSchemaStatement(context.Background(), query)
	if got := <-ran; got != `DROP TABLE "albums"` {
		t.Fatalf("statement = %q", got)
	}
	if v.schemaForm != nil || string(v.draft) != `DROP TABLE "albums"` {
		t.Fatalf("form=%v draft=%q", v.schemaForm, v.draft)
	}
	<-v.done
}
