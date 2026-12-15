package app

import (
	"context"
	"errors"
	"testing"

	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
	"github.com/l3aro/perk-workbench/internal/workbench/ternview"
)

type ternScopeService struct {
	sharedsql.Service
	load    func(context.Context) (map[string][]sharedsql.ForeignKeyInfo, error)
	indexes func(context.Context) (map[string][]sharedsql.IndexInfo, error)
}

func (s *ternScopeService) ListForeignKeysAll(ctx context.Context) (map[string][]sharedsql.ForeignKeyInfo, error) {
	return s.load(ctx)
}

func (s *ternScopeService) ListIndexesAll(ctx context.Context) (map[string][]sharedsql.IndexInfo, error) {
	if s.indexes == nil {
		return map[string][]sharedsql.IndexInfo{}, nil
	}
	return s.indexes(ctx)
}

func TestTernScopeDiagramDistinctNamesAndCrossSchema(t *testing.T) {
	objects := []ternview.SchemaItem{
		{Name: "public.users", Database: "app", Kind: "table"},
		{Name: "public.orders", Database: "app", Kind: "table"},
		{Name: "archive.users", Database: "app", Kind: "table"},
		{Name: "archive.orders", Database: "app", Kind: "table"},
	}
	service := &ternScopeService{load: func(context.Context) (map[string][]sharedsql.ForeignKeyInfo, error) {
		return map[string][]sharedsql.ForeignKeyInfo{
			"public.orders":  {{ID: "out", ReferenceTable: "archive.users"}, {ID: "other", ReferenceTable: "public.users"}},
			"archive.orders": {{ID: "in", ReferenceTable: "public.users"}},
		}, nil
	}}
	load := ternScopeDiagram(service, sharedsql.DatabaseInfo{Product: "PostgreSQL"}, objects, "app")
	data, err := load(context.Background(), ternview.SchemaItem{Name: "public", Database: "app", Kind: "schema"})
	if err != nil || len(data.Items) != 2 || len(data.Relationships) != 3 {
		t.Fatalf("data = %#v, error = %v", data, err)
	}
	if data.Relationships[0].Child.Name != "public.orders" || data.Relationships[0].Key.ID != "out" || data.Relationships[2].Child.Name != "archive.orders" || data.Relationships[2].Key.ID != "in" {
		t.Fatalf("relationships = %#v", data.Relationships)
	}
}

func TestTernScopeDiagramInfersCardinalityFromChildIndexes(t *testing.T) {
	objects := []ternview.SchemaItem{
		{Name: "users", Database: "main", Kind: "table"},
		{Name: "profiles", Database: "main", Kind: "table"},
		{Name: "orders", Database: "main", Kind: "table"},
	}
	service := &ternScopeService{
		load: func(context.Context) (map[string][]sharedsql.ForeignKeyInfo, error) {
			return map[string][]sharedsql.ForeignKeyInfo{
				"profiles": {{ID: "profile_user", Columns: []string{"user_id"}, ReferenceTable: "users"}},
				"orders":   {{ID: "order_user", Columns: []string{"user_id"}, ReferenceTable: "users"}},
			}, nil
		},
		indexes: func(context.Context) (map[string][]sharedsql.IndexInfo, error) {
			return map[string][]sharedsql.IndexInfo{
				"profiles": {{Name: "PRIMARY", PrimaryKey: true, Columns: []string{"user_id"}}},
				"orders": {
					{Name: "idx_orders_user", Columns: []string{"user_id"}},
					{Name: "uniq_orders_user_code", Unique: true, Columns: []string{"user_id", "code"}},
				},
			}, nil
		},
	}
	data, err := ternScopeDiagram(service, sharedsql.DatabaseInfo{Product: "SQLite"}, objects, "")(context.Background(), ternview.SchemaItem{Name: "main", Kind: "database"})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, relationship := range data.Relationships {
		got[relationship.Key.ID] = relationship.Cardinality
	}
	if got["profile_user"] != "1 : 1" || got["order_user"] != "1 : N" {
		t.Fatalf("cardinalities = %#v, want profile_user 1 : 1 and order_user 1 : N", got)
	}
}

func TestScopeRelationshipCardinality(t *testing.T) {
	for _, tc := range []struct {
		name    string
		columns []string
		indexes []sharedsql.IndexInfo
		want    string
	}{
		{name: "missing columns", want: "1 : N"},
		{name: "non-unique index", columns: []string{"user_id"}, indexes: []sharedsql.IndexInfo{{Name: "idx", Columns: []string{"user_id"}}}, want: "1 : N"},
		{name: "unique superset", columns: []string{"user_id"}, indexes: []sharedsql.IndexInfo{{Name: "uniq", Unique: true, Columns: []string{"user_id", "code"}}}, want: "1 : N"},
		{name: "unique subset", columns: []string{"user_id", "tenant_id"}, indexes: []sharedsql.IndexInfo{{Name: "uniq", Unique: true, Columns: []string{"USER_ID"}}}, want: "1 : 1"},
		{name: "primary key", columns: []string{"user_id"}, indexes: []sharedsql.IndexInfo{{Name: "PRIMARY", PrimaryKey: true, Columns: []string{"user_id"}}}, want: "1 : 1"},
	} {
		if got := scopeRelationshipCardinality(tc.columns, tc.indexes); got != tc.want {
			t.Errorf("%s: cardinality = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestTernScopeDiagramDuplicateDatabaseTableNames(t *testing.T) {
	objects := []ternview.SchemaItem{
		{Name: "users", Database: "office", Kind: "table"},
		{Name: "users", Database: "archive", Kind: "table"},
		{Name: "orders", Database: "archive", Kind: "table"},
	}
	service := &ternScopeService{load: func(context.Context) (map[string][]sharedsql.ForeignKeyInfo, error) {
		return map[string][]sharedsql.ForeignKeyInfo{
			"archive.orders": {{ID: "fk", ReferenceTable: "office.users"}},
		}, nil
	}}
	data, err := ternScopeDiagram(service, sharedsql.DatabaseInfo{Product: "MySQL"}, objects, "")(context.Background(), ternview.SchemaItem{Name: "office", Kind: "database"})
	if err != nil || len(data.Items) != 1 || data.Items[0].Database != "office" || len(data.Relationships) != 1 || data.Relationships[0].Child.Database != "archive" {
		t.Fatalf("data = %#v, error = %v", data, err)
	}
}

func TestTernScopeDiagramAmbiguousNamesAreErrors(t *testing.T) {
	objects := []ternview.SchemaItem{
		{Name: "public.users", Database: "first", Kind: "table"},
		{Name: "public.users", Database: "second", Kind: "table"},
	}
	service := &ternScopeService{load: func(context.Context) (map[string][]sharedsql.ForeignKeyInfo, error) {
		t.Fatal("ambiguous target reached service")
		return nil, nil
	}}
	_, err := ternScopeDiagram(service, sharedsql.DatabaseInfo{Product: "PostgreSQL"}, objects, "first")(context.Background(), ternview.SchemaItem{Name: "public", Database: "first", Kind: "schema"})
	if err == nil {
		t.Fatal("expected ambiguous identity error")
	}
}

func TestTernScopeDiagramDottedSchemaAndUnrelatedCollision(t *testing.T) {
	objects := []ternview.SchemaItem{
		{Name: "a.b", Database: "app", Kind: "schema"},
		{Name: "a.b.orders", Database: "app", Kind: "table"},
		{Name: "other.duplicate", Database: "one", Kind: "table"},
		{Name: "other.duplicate", Database: "two", Kind: "table"},
	}
	service := &ternScopeService{load: func(context.Context) (map[string][]sharedsql.ForeignKeyInfo, error) {
		return map[string][]sharedsql.ForeignKeyInfo{
			"other.duplicate": {{ID: "unrelated", ReferenceTable: "other.table"}},
		}, nil
	}}
	data, err := ternScopeDiagram(service, sharedsql.DatabaseInfo{Product: "PostgreSQL"}, objects, "app")(context.Background(), ternview.SchemaItem{Name: "a.b", Database: "app", Kind: "schema"})
	if err != nil || len(data.Items) != 1 || data.Items[0].Name != "a.b.orders" || len(data.Relationships) != 0 {
		t.Fatalf("data = %#v, error = %v", data, err)
	}
}

func TestTernScopeDiagramUnavailableScopes(t *testing.T) {
	service := &ternScopeService{load: func(context.Context) (map[string][]sharedsql.ForeignKeyInfo, error) {
		t.Fatal("unavailable scope reached service")
		return nil, nil
	}}
	for _, tc := range []struct {
		product, database, connected string
	}{
		{"PostgreSQL", "other", "app"},
		{"MongoDB", "app", ""},
	} {
		load := ternScopeDiagram(service, sharedsql.DatabaseInfo{Product: tc.product}, nil, tc.connected)
		if _, err := load(context.Background(), ternview.SchemaItem{Name: tc.database, Kind: "database"}); err == nil {
			t.Errorf("%s unavailable scope returned no error", tc.product)
		}
	}
}

func TestTernScopeDiagramErrorsAndCancellation(t *testing.T) {
	item := ternview.SchemaItem{Name: "items", Database: "main", Kind: "table"}
	scope := ternview.SchemaItem{Name: "main", Kind: "database"}
	failure := errors.New("metadata failed")
	calls := 0
	service := &ternScopeService{load: func(context.Context) (map[string][]sharedsql.ForeignKeyInfo, error) {
		calls++
		return nil, failure
	}}
	load := ternScopeDiagram(service, sharedsql.DatabaseInfo{Product: "SQLite"}, []ternview.SchemaItem{item}, "")
	if _, err := load(context.Background(), scope); !errors.Is(err, failure) {
		t.Fatalf("error = %v, want metadata error", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := load(ctx, scope); !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatalf("error = %v, calls = %d", err, calls)
	}
	ctx, cancel = context.WithCancel(context.Background())
	service.load = func(context.Context) (map[string][]sharedsql.ForeignKeyInfo, error) {
		cancel()
		return map[string][]sharedsql.ForeignKeyInfo{}, nil
	}
	if _, err := load(ctx, scope); !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want cancellation after service return", err)
	}
}
