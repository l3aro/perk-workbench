package schemadiff

import (
	"slices"
	"strings"
	"testing"

	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
)

func TestIdenticalSnapshotsAreEmpty(t *testing.T) {
	objects := []sharedsql.SchemaObject{
		{Database: "shop", Type: "database", Name: "shop"},
		{Database: "shop", Type: "schema", Name: "public"},
		{Database: "shop", Type: "table", Name: "orders"},
		{Database: "shop", Type: "view", Name: "public.v", Definition: "SELECT 1"},
	}
	snapshot := Snapshot{
		Objects: objects,
		Tables: map[string][]sharedsql.ColumnInfo{
			"orders": {{Name: "id", Type: "INTEGER", PrimaryKey: 1}},
		},
		Indexes: map[string][]sharedsql.IndexInfo{
			"orders": {{Name: "idx_id", Columns: []string{"id"}}},
		},
		ForeignKeys: map[string][]sharedsql.ForeignKeyInfo{
			"orders": {{ID: "fk_a", Columns: []string{"user_id"}, ReferenceTable: "users", ReferenceColumns: []string{"id"}}},
		},
	}

	report := Diff(snapshot, snapshot)
	if !report.Empty() {
		t.Fatalf("Diff identical = %#v, want empty", report)
	}
	if report.String() != "No schema differences." {
		t.Fatalf("String() = %q, want %q", report.String(), "No schema differences.")
	}
	if report.Added != 0 || report.Removed != 0 || report.Changed != 0 {
		t.Fatalf("counts = %d/%d/%d, want 0/0/0", report.Added, report.Removed, report.Changed)
	}
}

func TestDatabaseAndSchemaObjectsAreIgnored(t *testing.T) {
	left := Snapshot{Objects: []sharedsql.SchemaObject{
		{Database: "shop", Type: "database", Name: "shop"},
		{Database: "shop", Type: "schema", Name: "public"},
	}}
	right := Snapshot{Objects: []sharedsql.SchemaObject{
		{Database: "other", Type: "database", Name: "other"},
	}}
	report := Diff(left, right)
	if !report.Empty() {
		t.Fatalf("Diff = %#v, want empty", report)
	}
}

func TestAddedAndRemovedTables(t *testing.T) {
	left := Snapshot{Objects: []sharedsql.SchemaObject{
		{Type: "table", Name: "orders"},
		{Type: "table", Name: "legacy"},
		{Type: "view", Name: "public.v", Definition: "SELECT 1"},
	}}
	right := Snapshot{Objects: []sharedsql.SchemaObject{
		{Type: "table", Name: "orders"},
		{Type: "table", Name: "customers"},
		{Type: "view", Name: "public.v", Definition: "SELECT 1"},
	}}

	report := Diff(left, right)
	want := []string{"+ table customers", "- table legacy"}
	if !slices.Equal(report.Lines, want) {
		t.Fatalf("Lines = %#v, want %#v", report.Lines, want)
	}
	if report.Added != 1 || report.Removed != 1 || report.Changed != 0 {
		t.Fatalf("counts = %d/%d/%d, want 1/1/0", report.Added, report.Removed, report.Changed)
	}
	if report.Empty() {
		t.Fatal("Empty() = true, want false")
	}
}

func TestColumnDifferences(t *testing.T) {
	left := Snapshot{
		Objects: []sharedsql.SchemaObject{{Type: "table", Name: "orders"}},
		Tables: map[string][]sharedsql.ColumnInfo{
			"orders": {
				{Name: "name", Type: "VARCHAR(50)", Nullable: true, DefaultValue: new("''")},
				{Name: "id", Type: "INTEGER", Attributes: "generated", PrimaryKey: 1},
				{Name: "old", Type: "INTEGER"},
				{Name: "default_col", Type: "TEXT", Nullable: true},
			},
		},
	}
	right := Snapshot{
		Objects: []sharedsql.SchemaObject{{Type: "table", Name: "orders"}},
		Tables: map[string][]sharedsql.ColumnInfo{
			"orders": {
				{Name: "name", Type: "VARCHAR(100)", Nullable: false, DefaultValue: new("''"), Attributes: "unique", PrimaryKey: 1},
				{Name: "email", Type: "TEXT"},
				{Name: "default_col", Type: "TEXT", Nullable: true, DefaultValue: new("")},
				{Name: "id", Type: "INTEGER", Attributes: "generated", PrimaryKey: 1},
			},
		},
	}

	report := Diff(left, right)
	want := []string{
		"~ table orders",
		`  ~ column default_col: default <none> → ""`,
		"  + column email TEXT",
		"  ~ column name: type VARCHAR(50) → VARCHAR(100), nullable true → false, attributes \"\" → \"unique\", primary key 0 → 1",
		"  - column old INTEGER",
	}
	if !slices.Equal(report.Lines, want) {
		t.Fatalf("Lines =\n%s\nwant\n%s", strings.Join(report.Lines, "\n"), strings.Join(want, "\n"))
	}
	if report.Added != 1 || report.Removed != 1 || report.Changed != 3 {
		t.Fatalf("counts = %d/%d/%d, want 1/1/3", report.Added, report.Removed, report.Changed)
	}
}

func TestIndexDifferences(t *testing.T) {
	left := Snapshot{
		Objects: []sharedsql.SchemaObject{{Type: "table", Name: "orders"}},
		Indexes: map[string][]sharedsql.IndexInfo{
			"orders": {
				{Name: "idx_old", Columns: []string{"x"}},
				{Name: "idx_a", Columns: []string{"a"}},
			},
		},
	}
	right := Snapshot{
		Objects: []sharedsql.SchemaObject{{Type: "table", Name: "orders"}},
		Indexes: map[string][]sharedsql.IndexInfo{
			"orders": {
				{Name: "idx_new", Columns: []string{"b", "c"}},
				{Name: "idx_a", Unique: true, Columns: []string{"a", "b"}},
			},
		},
	}

	report := Diff(left, right)
	want := []string{
		"~ table orders",
		"  ~ index idx_a: unique false → true, columns [a] → [a, b]",
		"  + index idx_new (b, c)",
		"  - index idx_old (x)",
	}
	if !slices.Equal(report.Lines, want) {
		t.Fatalf("Lines =\n%s\nwant\n%s", strings.Join(report.Lines, "\n"), strings.Join(want, "\n"))
	}
	if report.Added != 1 || report.Removed != 1 || report.Changed != 2 {
		t.Fatalf("counts = %d/%d/%d, want 1/1/2", report.Added, report.Removed, report.Changed)
	}
}

func TestForeignKeyDifferencesByID(t *testing.T) {
	left := Snapshot{
		Objects: []sharedsql.SchemaObject{{Type: "table", Name: "orders"}},
		ForeignKeys: map[string][]sharedsql.ForeignKeyInfo{
			"orders": {
				{ID: "fk_old", Columns: []string{"old_id"}, ReferenceTable: "old_items", ReferenceColumns: []string{"id"}},
				{ID: "fk_b", Columns: []string{"tenant_id"}, ReferenceTable: "users", ReferenceColumns: []string{"id"}, OnDelete: "NO ACTION", OnUpdate: "NO ACTION"},
				{ID: "fk_a", Columns: []string{"user_id"}, ReferenceTable: "users", ReferenceColumns: []string{"id"}, OnDelete: "NO ACTION", OnUpdate: "NO ACTION"},
			},
		},
	}
	right := Snapshot{
		Objects: []sharedsql.SchemaObject{{Type: "table", Name: "orders"}},
		ForeignKeys: map[string][]sharedsql.ForeignKeyInfo{
			"orders": {
				{ID: "fk_new", Columns: []string{"item_id"}, ReferenceTable: "items", ReferenceColumns: []string{"id"}},
				{ID: "fk_b", Columns: []string{"tenant_id"}, ReferenceSchema: "auth", ReferenceTable: "accounts", ReferenceColumns: []string{"account_id"}, OnDelete: "NO ACTION", OnUpdate: "CASCADE"},
				{ID: "fk_a", Columns: []string{"user_id"}, ReferenceTable: "users", ReferenceColumns: []string{"id"}, OnDelete: "CASCADE", OnUpdate: "NO ACTION"},
			},
		},
	}

	report := Diff(left, right)
	want := []string{
		"~ table orders",
		"  ~ foreign key fk_a: on delete NO ACTION → CASCADE",
		"  ~ foreign key fk_b: reference schema <none> → auth, reference table users → accounts, reference columns [id] → [account_id], on update NO ACTION → CASCADE",
		"  + foreign key fk_new (item_id) → items (id)",
		"  - foreign key fk_old (old_id) → old_items (id)",
	}
	if !slices.Equal(report.Lines, want) {
		t.Fatalf("Lines =\n%s\nwant\n%s", strings.Join(report.Lines, "\n"), strings.Join(want, "\n"))
	}
	if report.Added != 1 || report.Removed != 1 || report.Changed != 3 {
		t.Fatalf("counts = %d/%d/%d, want 1/1/3", report.Added, report.Removed, report.Changed)
	}
}

func TestForeignKeyCompositeMatchingWithoutIDs(t *testing.T) {
	left := Snapshot{
		Objects: []sharedsql.SchemaObject{{Type: "table", Name: "orders"}},
		ForeignKeys: map[string][]sharedsql.ForeignKeyInfo{
			"orders": {{Columns: []string{"a"}, ReferenceTable: "users", ReferenceColumns: []string{"id"}, OnDelete: "NO ACTION", OnUpdate: "NO ACTION"}},
		},
	}
	right := Snapshot{
		Objects: []sharedsql.SchemaObject{{Type: "table", Name: "orders"}},
		ForeignKeys: map[string][]sharedsql.ForeignKeyInfo{
			"orders": {{Columns: []string{"a"}, ReferenceTable: "users", ReferenceColumns: []string{"id"}, OnDelete: "CASCADE", OnUpdate: "NO ACTION"}},
		},
	}

	report := Diff(left, right)
	want := []string{
		"~ table orders",
		"  ~ foreign key (a) → users: on delete NO ACTION → CASCADE",
	}
	if !slices.Equal(report.Lines, want) {
		t.Fatalf("Lines = %#v, want %#v", report.Lines, want)
	}
}

func TestForeignKeyCompositeFallbackWhenOneIDMissing(t *testing.T) {
	left := Snapshot{
		Objects: []sharedsql.SchemaObject{{Type: "table", Name: "orders"}},
		ForeignKeys: map[string][]sharedsql.ForeignKeyInfo{
			"orders": {{ID: "fk_x", Columns: []string{"a"}, ReferenceTable: "users", ReferenceColumns: []string{"id"}, OnDelete: "NO ACTION", OnUpdate: "NO ACTION"}},
		},
	}
	right := Snapshot{
		Objects: []sharedsql.SchemaObject{{Type: "table", Name: "orders"}},
		ForeignKeys: map[string][]sharedsql.ForeignKeyInfo{
			"orders": {{Columns: []string{"a"}, ReferenceTable: "users", ReferenceColumns: []string{"id"}, OnDelete: "CASCADE", OnUpdate: "NO ACTION"}},
		},
	}

	report := Diff(left, right)
	want := []string{
		"~ table orders",
		"  ~ foreign key fk_x: on delete NO ACTION → CASCADE",
	}
	if !slices.Equal(report.Lines, want) {
		t.Fatalf("Lines = %#v, want %#v", report.Lines, want)
	}
}

func TestDefinitionObjectAddsRemovesAndChanges(t *testing.T) {
	left := Snapshot{Objects: []sharedsql.SchemaObject{
		{Type: "view", Name: "public.v", Definition: "SELECT 1"},
		{Type: "routine", Name: "public.r", Definition: "CALL p()"},
		{Type: "sequence", Name: "public.seq", Definition: "START 1"},
		{Type: "trigger", Name: "public.t.audit", Definition: "CREATE TRIGGER audit"},
	}}
	right := Snapshot{Objects: []sharedsql.SchemaObject{
		{Type: "view", Name: "public.v", Definition: "SELECT 2"},
		{Type: "routine", Name: "public.r", Definition: "CALL p()"},
		{Type: "function", Name: "public.fn", Definition: "RETURN 1"},
	}}

	report := Diff(left, right)
	want := []string{
		"+ function public.fn",
		"- sequence public.seq",
		"- trigger public.t.audit",
		"~ view public.v definition differs",
	}
	if !slices.Equal(report.Lines, want) {
		t.Fatalf("Lines =\n%s\nwant\n%s", strings.Join(report.Lines, "\n"), strings.Join(want, "\n"))
	}
	if report.Added != 1 || report.Removed != 2 || report.Changed != 1 {
		t.Fatalf("counts = %d/%d/%d, want 1/2/1", report.Added, report.Removed, report.Changed)
	}
}

func TestDefinitionChangeFromEmptyAndToEmpty(t *testing.T) {
	left := Snapshot{Objects: []sharedsql.SchemaObject{{Type: "view", Name: "public.v"}}}
	right := Snapshot{Objects: []sharedsql.SchemaObject{{Type: "view", Name: "public.v", Definition: "SELECT 1"}}}
	report := Diff(left, right)
	want := []string{"~ view public.v definition differs"}
	if !slices.Equal(report.Lines, want) {
		t.Fatalf("Lines = %#v, want %#v", report.Lines, want)
	}
	if report.Changed != 1 {
		t.Fatalf("Changed = %d, want 1", report.Changed)
	}
}

func TestDataObjectDefinitionDifferenceIsReported(t *testing.T) {
	left := Snapshot{Objects: []sharedsql.SchemaObject{{Type: "view", Name: "public.v", Definition: "SELECT 1"}}}
	right := Snapshot{Objects: []sharedsql.SchemaObject{{Type: "view", Name: "public.v", Definition: "SELECT 2"}}}
	report := Diff(left, right)
	want := []string{"~ view public.v definition differs"}
	if !slices.Equal(report.Lines, want) {
		t.Fatalf("Lines = %#v, want %#v", report.Lines, want)
	}
}

func TestCollectionIsDataBearing(t *testing.T) {
	left := Snapshot{
		Objects: []sharedsql.SchemaObject{{Type: "collection", Name: "widgets"}},
		Tables:  map[string][]sharedsql.ColumnInfo{"widgets": {{Name: "id", Type: "string"}}},
	}
	right := Snapshot{
		Objects: []sharedsql.SchemaObject{{Type: "collection", Name: "widgets"}},
		Tables:  map[string][]sharedsql.ColumnInfo{"widgets": {{Name: "id", Type: "number"}}},
	}
	report := Diff(left, right)
	want := []string{"~ collection widgets", "  ~ column id: type string → number"}
	if !slices.Equal(report.Lines, want) {
		t.Fatalf("Lines = %#v, want %#v", report.Lines, want)
	}
}

func TestCustomKeyFunction(t *testing.T) {
	key := func(object sharedsql.SchemaObject) string {
		parts := strings.Split(object.Name, ".")
		return strings.ToLower(parts[len(parts)-1])
	}
	left := Snapshot{
		Objects: []sharedsql.SchemaObject{{Type: "table", Name: "public.Orders"}},
		Tables:  map[string][]sharedsql.ColumnInfo{"orders": {{Name: "id", Type: "INTEGER"}}},
		Key:     key,
	}
	right := Snapshot{
		Objects: []sharedsql.SchemaObject{{Type: "table", Name: "sales.orders"}},
		Tables:  map[string][]sharedsql.ColumnInfo{"orders": {{Name: "id", Type: "BIGINT"}}},
		Key:     key,
	}

	report := Diff(left, right)
	want := []string{
		"~ table orders",
		"  ~ column id: type INTEGER → BIGINT",
	}
	if !slices.Equal(report.Lines, want) {
		t.Fatalf("Lines = %#v, want %#v", report.Lines, want)
	}
	if report.Changed != 2 {
		t.Fatalf("Changed = %d, want 2", report.Changed)
	}
}

func TestDeterministicOutput(t *testing.T) {
	table := func(name string) sharedsql.SchemaObject {
		return sharedsql.SchemaObject{Type: "table", Name: name}
	}
	leftTables := map[string][]sharedsql.ColumnInfo{
		"orders": {
			{Name: "z", Type: "INTEGER"},
			{Name: "a", Type: "INTEGER"},
		},
		"customers": {
			{Name: "name", Type: "TEXT"},
		},
	}
	rightTables := map[string][]sharedsql.ColumnInfo{
		"orders": {
			{Name: "b", Type: "TEXT"},
			{Name: "a", Type: "BIGINT"},
		},
	}
	leftIndexes := map[string][]sharedsql.IndexInfo{
		"orders": {
			{Name: "idx_b", Columns: []string{"b"}},
			{Name: "idx_a", Columns: []string{"a"}},
		},
	}
	rightIndexes := map[string][]sharedsql.IndexInfo{
		"orders": {
			{Name: "idx_a", Columns: []string{"a", "b"}},
		},
	}

	left := Snapshot{
		Objects: []sharedsql.SchemaObject{table("orders"), table("customers")},
		Tables:  leftTables,
		Indexes: leftIndexes,
	}
	right := Snapshot{
		Objects: []sharedsql.SchemaObject{table("orders")},
		Tables:  rightTables,
		Indexes: rightIndexes,
	}
	shuffledLeft := Snapshot{
		Objects: []sharedsql.SchemaObject{table("customers"), table("orders")},
		Tables:  leftTables,
		Indexes: leftIndexes,
	}

	first := Diff(left, right)
	second := Diff(shuffledLeft, right)
	if !slices.Equal(first.Lines, second.Lines) {
		t.Fatalf("order-dependent output:\n%s\nvs\n%s", first.String(), second.String())
	}
	want := []string{
		"- table customers",
		"~ table orders",
		"  ~ column a: type INTEGER → BIGINT",
		"  + column b TEXT",
		"  - column z INTEGER",
		"  ~ index idx_a: columns [a] → [a, b]",
		"  - index idx_b (b)",
	}
	if !slices.Equal(first.Lines, want) {
		t.Fatalf("Lines =\n%s\nwant\n%s", strings.Join(first.Lines, "\n"), strings.Join(want, "\n"))
	}
}
