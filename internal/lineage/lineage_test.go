package lineage

import (
	"slices"
	"strings"
	"testing"

	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
)

func TestDirectViewReferenceWithColumns(t *testing.T) {
	view := sharedsql.SchemaObject{
		Type:       "view",
		Name:       "public.active_users",
		Definition: "CREATE VIEW public.active_users AS SELECT id, email FROM public.users WHERE active = true",
	}
	objects := []sharedsql.SchemaObject{
		{Type: "table", Name: "public.users"},
		view,
	}

	report := Analyze(objects, "public.users", []string{"id", "email"}, "")
	if report.Target != "public.users" {
		t.Fatalf("Target = %q, want public.users", report.Target)
	}
	if len(report.References) != 1 {
		t.Fatalf("References = %#v, want 1", report.References)
	}
	reference := report.References[0]
	if reference.Object != view {
		t.Fatalf("Object = %#v, want view", reference.Object)
	}
	if !slices.Equal(reference.Columns, []string{"id", "email"}) {
		t.Fatalf("Columns = %#v, want [id email]", reference.Columns)
	}
	if len(reference.Via) != 0 {
		t.Fatalf("Via = %#v, want empty", reference.Via)
	}
	wantLine := "view public.active_users ← columns: id, email"
	if !slices.Equal(report.Lines, []string{wantLine}) {
		t.Fatalf("Lines = %#v, want %#v", report.Lines, []string{wantLine})
	}
}

func TestWildcardReferences(t *testing.T) {
	objects := []sharedsql.SchemaObject{
		{
			Type:       "view",
			Name:       "public.all_users",
			Definition: "SELECT * FROM public.users",
		},
		{
			Type:       "view",
			Name:       "public.some_users",
			Definition: "SELECT u.id, u.* FROM public.users u",
		},
		{
			Type:       "view",
			Name:       "public.counted",
			Definition: "SELECT COUNT(*) AS total FROM public.users",
		},
	}

	report := Analyze(objects, "public.users", []string{"id", "email"}, "")
	if len(report.References) != 3 {
		t.Fatalf("References = %#v, want 3", report.References)
	}
	wantColumns := map[string][]string{
		"public.all_users":  {"*"},
		"public.some_users": {"id", "*"},
		"public.counted":    nil,
	}
	for _, reference := range report.References {
		want := wantColumns[reference.Object.Name]
		if !slices.Equal(reference.Columns, want) {
			t.Errorf("%s Columns = %#v, want %#v", reference.Object.Name, reference.Columns, want)
		}
	}
}

func TestQuotedIdentifiersCommentsAndStringsIgnored(t *testing.T) {
	objects := []sharedsql.SchemaObject{
		{Type: "view", Name: "public.quoted", Definition: `SELECT "id", email FROM "public"."users"`},
		{Type: "view", Name: "public.backticked", Definition: "SELECT `id`, `email` FROM `public`.`users`"},
		{Type: "view", Name: "public.bracketed", Definition: "SELECT [id], [email] FROM [public].[users]"},
		{Type: "view", Name: "public.commented", Definition: "-- FROM public.users SELECT id\n/* SELECT email FROM public.users */\nSELECT 1"},
		{Type: "view", Name: "public.hash_comment", Definition: "# SELECT id FROM users\nSELECT 1"},
		{Type: "view", Name: "public.string_literal", Definition: "SELECT 'users', 'id' AS id FROM other_table"},
		{Type: "view", Name: "public.string_embedded", Definition: "SELECT '-- not a comment FROM public.users', '/* users */' FROM other_table"},
		{Type: "view", Name: "public.escaped_string", Definition: "SELECT 'it''s users' FROM other_table"},
		{Type: "view", Name: "public.comment_with_quote", Definition: "-- it's FROM public.users\nSELECT 1"},
	}

	report := Analyze(objects, "public.users", []string{"id", "email"}, "")
	if len(report.References) != 3 {
		t.Fatalf("References = %#v, want 3", report.References)
	}
	var names []string
	for _, reference := range report.References {
		names = append(names, reference.Object.Name)
		if !slices.Equal(reference.Columns, []string{"id", "email"}) {
			t.Errorf("%s Columns = %#v, want [id email]", reference.Object.Name, reference.Columns)
		}
	}
	wantNames := []string{"public.backticked", "public.bracketed", "public.quoted"}
	if !slices.Equal(names, wantNames) {
		t.Fatalf("Names = %#v, want %#v", names, wantNames)
	}
}

func TestTriggerAndRoutineDefinitions(t *testing.T) {
	objects := []sharedsql.SchemaObject{
		{Type: "table", Name: "public.users", Definition: "SELECT * FROM public.users"},
		{
			Type:       "trigger",
			Name:       "public.t.audit",
			Definition: "CREATE TRIGGER audit AFTER INSERT ON public.users FOR EACH ROW INSERT INTO public.audit_log (user_id) VALUES (NEW.id)",
		},
		{
			Type:       "function",
			Name:       "public.fn",
			Definition: "CREATE FUNCTION public.fn() RETURNS void AS $$ SELECT email, id FROM public.users $$ LANGUAGE sql",
		},
		{
			Type:       "procedure",
			Name:       "public.proc",
			Definition: "CREATE PROCEDURE public.proc() BEGIN SELECT id FROM users; END",
		},
		{
			Type:       "routine",
			Name:       "public.r",
			Definition: "BEGIN UPDATE public.users SET email = 'x'; END",
		},
		{Type: "sequence", Name: "public.users_seq", Definition: "SELECT * FROM public.users"},
	}

	report := Analyze(objects, "public.users", []string{"id", "email"}, "")
	want := []string{
		"function public.fn ← columns: id, email",
		"procedure public.proc ← columns: id",
		"routine public.r ← columns: email",
		"trigger public.t.audit ← columns: id",
	}
	if !slices.Equal(report.Lines, want) {
		t.Fatalf("Lines =\n%s\nwant\n%s", strings.Join(report.Lines, "\n"), strings.Join(want, "\n"))
	}
}

func TestTransitiveChainAndDepthLimit(t *testing.T) {
	objects := []sharedsql.SchemaObject{
		{Type: "view", Name: "public.v1", Definition: "SELECT id FROM public.users"},
		{Type: "view", Name: "public.v2", Definition: "SELECT id FROM public.v1"},
		{Type: "view", Name: "public.v3", Definition: "SELECT email FROM public.v2"},
		{Type: "view", Name: "public.v4", Definition: "SELECT id, email FROM public.v3"},
		{Type: "view", Name: "public.v5", Definition: "SELECT * FROM public.v4"},
		{Type: "view", Name: "public.v6", Definition: "SELECT id FROM public.v5"},
	}

	report := Analyze(objects, "public.users", []string{"id", "email"}, "")
	if len(report.References) != 5 {
		t.Fatalf("References = %#v, want 5 (depth limit 5)", report.References)
	}
	wantVia := map[string][]string{
		"public.v1": nil,
		"public.v2": {"public.v1"},
		"public.v3": {"public.v1", "public.v2"},
		"public.v4": {"public.v1", "public.v2", "public.v3"},
		"public.v5": {"public.v1", "public.v2", "public.v3", "public.v4"},
	}
	wantColumns := map[string][]string{
		"public.v1": {"id"},
		"public.v2": {"id"},
		"public.v3": {"email"},
		"public.v4": {"id", "email"},
		"public.v5": {"*"},
	}
	for _, reference := range report.References {
		if want := wantVia[reference.Object.Name]; !slices.Equal(reference.Via, want) {
			t.Errorf("%s Via = %#v, want %#v", reference.Object.Name, reference.Via, want)
		}
		if want := wantColumns[reference.Object.Name]; !slices.Equal(reference.Columns, want) {
			t.Errorf("%s Columns = %#v, want %#v", reference.Object.Name, reference.Columns, want)
		}
	}
	wantLines := []string{
		"view public.v1 ← columns: id",
		"view public.v2 ← via public.v1",
		"view public.v3 ← via public.v1 → public.v2",
		"view public.v4 ← via public.v1 → public.v2 → public.v3",
		"view public.v5 ← via public.v1 → public.v2 → public.v3 → public.v4",
	}
	if !slices.Equal(report.Lines, wantLines) {
		t.Fatalf("Lines =\n%s\nwant\n%s", strings.Join(report.Lines, "\n"), strings.Join(wantLines, "\n"))
	}
}

func TestCycleSafety(t *testing.T) {
	objects := []sharedsql.SchemaObject{
		{Type: "view", Name: "public.a", Definition: "SELECT * FROM public.users UNION ALL SELECT * FROM public.b"},
		{Type: "view", Name: "public.b", Definition: "SELECT * FROM public.a"},
		{Type: "view", Name: "public.c", Definition: "SELECT * FROM public.b"},
	}

	report := Analyze(objects, "public.users", nil, "")
	want := []string{
		"view public.a ← columns: *",
		"view public.b ← via public.a",
		"view public.c ← via public.a → public.b",
	}
	if !slices.Equal(report.Lines, want) {
		t.Fatalf("Lines =\n%s\nwant\n%s", strings.Join(report.Lines, "\n"), strings.Join(want, "\n"))
	}
}

func TestColumnFilter(t *testing.T) {
	objects := []sharedsql.SchemaObject{
		{Type: "view", Name: "public.both", Definition: "SELECT id, email FROM public.users"},
		{Type: "view", Name: "public.email_view", Definition: "SELECT email FROM public.users"},
		{Type: "view", Name: "public.id_only", Definition: "SELECT id FROM public.users"},
		{Type: "view", Name: "public.other", Definition: "SELECT name FROM public.users"},
		{Type: "view", Name: "public.wildcard", Definition: "SELECT * FROM public.users"},
	}

	report := Analyze(objects, "public.users", []string{"id", "email"}, "email")
	if report.Column != "email" {
		t.Fatalf("Column = %q, want email", report.Column)
	}
	want := []string{
		"view public.both ← columns: id, email",
		"view public.email_view ← columns: email",
		"view public.wildcard ← columns: *",
	}
	if !slices.Equal(report.Lines, want) {
		t.Fatalf("Lines =\n%s\nwant\n%s", strings.Join(report.Lines, "\n"), strings.Join(want, "\n"))
	}
}

func TestEmptyResult(t *testing.T) {
	objects := []sharedsql.SchemaObject{
		{Type: "view", Name: "public.unrelated", Definition: "SELECT * FROM public.other"},
		{Type: "trigger", Name: "public.t", Definition: "-- public.users\nSELECT 1"},
	}

	report := Analyze(objects, "public.users", nil, "")
	if len(report.References) != 0 {
		t.Fatalf("References = %#v, want empty", report.References)
	}
	want := []string{"No definitions reference public.users."}
	if !slices.Equal(report.Lines, want) {
		t.Fatalf("Lines = %#v, want %#v", report.Lines, want)
	}

	report = Analyze(objects, "public.users", []string{"id"}, "email")
	if len(report.References) != 0 {
		t.Fatalf("References = %#v, want empty", report.References)
	}
	want = []string{"No definitions reference public.users.email."}
	if !slices.Equal(report.Lines, want) {
		t.Fatalf("Lines = %#v, want %#v", report.Lines, want)
	}
}

func TestSchemaQualifiedPostgresNames(t *testing.T) {
	objects := []sharedsql.SchemaObject{
		{Type: "view", Name: "public.bare", Definition: "SELECT id FROM users"},
		{Type: "view", Name: "public.qualified", Definition: "SELECT id FROM public.users"},
		{Type: "view", Name: "public.other_schema", Definition: "SELECT id FROM other.users"},
		{Type: "view", Name: "public.mentioned", Definition: "SELECT id FROM public.user_settings"},
	}

	report := Analyze(objects, "public.users", []string{"id"}, "")
	want := []string{
		"view public.bare ← columns: id",
		"view public.other_schema ← columns: id",
		"view public.qualified ← columns: id",
	}
	if !slices.Equal(report.Lines, want) {
		t.Fatalf("Lines =\n%s\nwant\n%s", strings.Join(report.Lines, "\n"), strings.Join(want, "\n"))
	}

	report = Analyze(objects, "users", []string{"id"}, "")
	if !slices.Equal(report.Lines, want) {
		t.Fatalf("unqualified target Lines =\n%s\nwant\n%s", strings.Join(report.Lines, "\n"), strings.Join(want, "\n"))
	}
}

func TestMySQLBacktickIdentifiers(t *testing.T) {
	objects := []sharedsql.SchemaObject{
		{
			Type:       "view",
			Name:       "shop.bare_view",
			Definition: "SELECT `order_id` FROM `orders`",
		},
		{
			Type:       "view",
			Name:       "shop.ignored",
			Definition: "SELECT `order_id` FROM `shop`.`order_items`",
		},
		{
			Type:       "view",
			Name:       "shop.order_view",
			Definition: "CREATE VIEW `shop`.`order_view` AS SELECT `order_id`, `customer_id` FROM `shop`.`orders`",
		},
	}

	report := Analyze(objects, "shop.orders", []string{"order_id", "customer_id"}, "")
	want := []string{
		"view shop.bare_view ← columns: order_id",
		"view shop.order_view ← columns: order_id, customer_id",
	}
	if !slices.Equal(report.Lines, want) {
		t.Fatalf("Lines =\n%s\nwant\n%s", strings.Join(report.Lines, "\n"), strings.Join(want, "\n"))
	}
}

func TestCaseInsensitiveMatching(t *testing.T) {
	objects := []sharedsql.SchemaObject{
		{Type: "VIEW", Name: "Public.Active_Users", Definition: "SELECT ID, EMAIL FROM PUBLIC.USERS"},
	}

	report := Analyze(objects, "public.users", []string{"id", "email"}, "")
	if len(report.References) != 1 {
		t.Fatalf("References = %#v, want 1", report.References)
	}
	if !slices.Equal(report.References[0].Columns, []string{"id", "email"}) {
		t.Fatalf("Columns = %#v, want [id email]", report.References[0].Columns)
	}
}
