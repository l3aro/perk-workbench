package postgres

import (
	"context"
	"database/sql"
	"os"
	"reflect"
	"testing"
)

// Set PERK_TEST_POSTGRES_DSN to exercise PostgreSQL catalog behavior. All
// fixtures are temporary tables confined to this test's database session.
func TestListForeignKeysAllRepeatedConstraintNames(t *testing.T) {
	dsn := os.Getenv("PERK_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("PERK_TEST_POSTGRES_DSN is not set")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	ctx := context.Background()
	for _, statement := range []string{
		`CREATE TEMP TABLE perk_fk_parent_a (id integer PRIMARY KEY)`,
		`CREATE TEMP TABLE perk_fk_parent_b (id integer PRIMARY KEY)`,
		`CREATE TEMP TABLE perk_fk_child_a (a integer, CONSTRAINT repeated_fk FOREIGN KEY (a) REFERENCES perk_fk_parent_a(id))`,
		`CREATE TEMP TABLE perk_fk_child_b (b integer, CONSTRAINT repeated_fk FOREIGN KEY (b) REFERENCES perk_fk_parent_b(id))`,
		`CREATE TEMP TABLE perk_fk_parent_c (p integer, q integer, UNIQUE (q, p))`,
		`CREATE TEMP TABLE perk_fk_child_c (x integer, y integer, CONSTRAINT repeated_fk FOREIGN KEY (x, y) REFERENCES perk_fk_parent_c(q, p))`,
	} {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	var namespace string
	if err := db.QueryRowContext(ctx, `SELECT nspname FROM pg_namespace WHERE oid = pg_my_temp_schema()`).Scan(&namespace); err != nil {
		t.Fatal(err)
	}
	keys, err := (&Service{db: db}).ListForeignKeysAll(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ child, column, parent string }{
		{"perk_fk_child_a", "a", "perk_fk_parent_a"},
		{"perk_fk_child_b", "b", "perk_fk_parent_b"},
	} {
		got := keys[namespace+"."+tc.child]
		if len(got) != 1 || got[0].ID != "repeated_fk" || !reflect.DeepEqual(got[0].Columns, []string{tc.column}) || got[0].ReferenceTable != namespace+"."+tc.parent || !reflect.DeepEqual(got[0].ReferenceColumns, []string{"id"}) {
			t.Errorf("%s foreign keys = %#v", tc.child, got)
		}
		service := &Service{db: db}
		outgoing, err := service.ListForeignKeys(ctx, namespace+"."+tc.child)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(outgoing, got) {
			t.Errorf("%s outgoing = %#v, bulk = %#v", tc.child, outgoing, got)
		}
		incoming, err := service.ListReferencingForeignKeys(ctx, namespace+"."+tc.parent)
		if err != nil {
			t.Fatal(err)
		}
		if len(incoming) != 1 || incoming[0].Table != namespace+"."+tc.child || incoming[0].ID != "repeated_fk" || !reflect.DeepEqual(incoming[0].Columns, []string{tc.column}) || !reflect.DeepEqual(incoming[0].ReferenceColumns, []string{"id"}) {
			t.Errorf("%s incoming = %#v", tc.parent, incoming)
		}
	}
	service := &Service{db: db}
	composite, err := service.ListForeignKeys(ctx, namespace+".perk_fk_child_c")
	if err != nil {
		t.Fatal(err)
	}
	if len(composite) != 1 || !reflect.DeepEqual(composite[0].Columns, []string{"x", "y"}) || !reflect.DeepEqual(composite[0].ReferenceColumns, []string{"q", "p"}) {
		t.Errorf("composite outgoing = %#v", composite)
	}
	incoming, err := service.ListReferencingForeignKeys(ctx, namespace+".perk_fk_parent_c")
	if err != nil {
		t.Fatal(err)
	}
	if len(incoming) != 1 || !reflect.DeepEqual(incoming[0].Columns, []string{"x", "y"}) || !reflect.DeepEqual(incoming[0].ReferenceColumns, []string{"q", "p"}) {
		t.Errorf("composite incoming = %#v", incoming)
	}
}
