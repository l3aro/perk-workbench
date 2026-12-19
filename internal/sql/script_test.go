package sql

import (
	"strings"
	"testing"
)

func TestSplitStatements(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  []string
	}{
		{name: "empty", input: "  \n\t", want: nil},
		{name: "comments only", input: "-- hello\n/* x */\n;", want: nil},
		{name: "simple", input: "SELECT 1; SELECT 2", want: []string{"SELECT 1;", "SELECT 2"}},
		{name: "semicolon in string", input: "SELECT 'a;b'; SELECT 2;", want: []string{"SELECT 'a;b';", "SELECT 2;"}},
		{name: "escaped quote", input: "SELECT 'it''s'; SELECT 2", want: []string{"SELECT 'it''s';", "SELECT 2"}},
		{name: "backslash in string", input: "SELECT 'a\\';b'; SELECT 2", want: []string{"SELECT 'a\\';b';", "SELECT 2"}},
		{name: "dollar quoted", input: "CREATE FUNCTION f() RETURNS int AS $$ BEGIN RETURN 1; END; $$ LANGUAGE plpgsql; SELECT 1;", want: []string{"CREATE FUNCTION f() RETURNS int AS $$ BEGIN RETURN 1; END; $$ LANGUAGE plpgsql;", "SELECT 1;"}},
		{name: "tagged dollar", input: "SELECT $tag$a;b$tag$; SELECT 2", want: []string{"SELECT $tag$a;b$tag$;", "SELECT 2"}},
		{name: "line comment", input: "SELECT 1 -- a; b\n; SELECT 2", want: []string{"SELECT 1 -- a; b\n;", "SELECT 2"}},
		{name: "block comment", input: "SELECT 1 /* ; */; SELECT 2", want: []string{"SELECT 1 /* ; */;", "SELECT 2"}},
		{name: "backtick", input: "SELECT `a;b` FROM t;", want: []string{"SELECT `a;b` FROM t;"}},
		{name: "bracket", input: "SELECT [a;b] FROM t;", want: []string{"SELECT [a;b] FROM t;"}},
		{name: "trailing comment no semi", input: "SELECT 1; -- done", want: []string{"SELECT 1;"}},
		{name: "bom", input: "\ufeffSELECT 1;", want: []string{"SELECT 1;"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := SplitStatements(test.input)
			if err != nil {
				t.Fatalf("SplitStatements() error = %v", err)
			}
			if len(got) != len(test.want) {
				t.Fatalf("SplitStatements() = %#v, want %#v", got, test.want)
			}
			for i := range got {
				if got[i] != test.want[i] {
					t.Fatalf("statement %d = %q, want %q", i, got[i], test.want[i])
				}
			}
		})
	}
}

func TestSplitStatementsUnterminated(t *testing.T) {
	for name, input := range map[string]string{
		"quote":   "SELECT 'abc",
		"block":   "SELECT /* abc",
		"bracket": "SELECT [abc",
		"dollar":  "SELECT $$abc",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := SplitStatements(input); err == nil {
				t.Fatalf("SplitStatements(%q) error = nil, want unterminated error", input)
			}
		})
	}
}

func TestSplitStatementsTrailingWhitespace(t *testing.T) {
	got, err := SplitStatements(" ; ; SELECT 1 ;; ")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != "SELECT 1 ;" && got[0] != "SELECT 1 ;;" {
		// trailing semicolons attach to the statement until the next split
		joined := strings.Join(got, "|")
		if joined != "SELECT 1 ;|;" && joined != "SELECT 1 ;;" {
			t.Fatalf("unexpected split: %#v", got)
		}
	}
}
