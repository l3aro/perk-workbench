package sql

import (
	"strings"
	"testing"
)

func TestSanitizeDisplayLimitOnlyMarksTruncation(t *testing.T) {
	for _, tc := range []struct {
		input string
		want  string
	}{
		{"界a", "界a"},
		{"界a\x1b[31m", "界a"},
		{"界a\n", "界a…"},
		{"界ab", "界a…"},
		{"a \n", "a "},
	} {
		if got := SanitizeDisplay(tc.input, 2); got != tc.want {
			t.Errorf("SanitizeDisplay(%q, 2) = %q, want %q", tc.input, got, tc.want)
		}
	}
}

func TestMaxRunesIs50(t *testing.T) {
	input := strings.Repeat("x", MaxRunes+1)
	if got, want := SanitizeDisplay(input, MaxRunes), strings.Repeat("x", MaxRunes)+"…"; got != want {
		t.Fatalf("SanitizeDisplay() = %q, want %q", got, want)
	}
}
