package app

import (
	"context"
	"strings"
	"testing"

	"github.com/l3aro/perk-workbench/internal/workbench/schema"
	"github.com/l3aro/perk-workbench/third_party/bubbles/list"
	tea "github.com/l3aro/perk-workbench/third_party/bubbletea"
)

// officeDemoItems mirrors the sidebar shape of the MySQL office demo:
// database roots plus tables under them.
func officeDemoItems() []list.Item {
	return []list.Item{
		schema.Item{Name: "information_schema", Root: true},
		schema.Item{Name: "mysql", Root: true},
		schema.Item{Name: "office", Root: true},
		schema.Item{Name: "customers", Database: "office", Table: "customers", Kind: "table"},
		schema.Item{Name: "offices", Database: "office", Table: "offices", Kind: "table"},
		schema.Item{Name: "rez_abc_", Database: "office", Table: "rez_abc_", Kind: "table"},
	}
}

func schemaFilterTargets(items []list.Item) []string {
	targets := make([]string, len(items))
	for index, item := range items {
		targets[index] = item.FilterValue()
	}
	return targets
}

func schemaFilterMatches(term string, targets []string) []string {
	ranks := schema.ListFilter(term, targets)
	got := make([]string, 0, len(ranks))
	for _, rank := range ranks {
		got = append(got, targets[rank.Index])
	}
	return got
}

func TestSchemaListFilter_globPatterns(t *testing.T) {
	targets := schemaFilterTargets(officeDemoItems())

	if got := schemaFilterMatches("of*", targets); len(got) != 2 || !strings.Contains(got[0], "office") || !strings.Contains(got[1], "offices") {
		t.Fatalf("of* matches = %#v, want office and offices", got)
	}
	if got := schemaFilterMatches("OF*", targets); len(got) != 2 {
		t.Fatalf("OF* matches = %#v, want case-insensitive office and offices", got)
	}
	if got := schemaFilterMatches("off?ce", targets); len(got) != 1 || !strings.Contains(got[0], "office") {
		t.Fatalf("off?ce matches = %#v, want only office (anchored)", got)
	}
	// _ is literal: rez_*_ matches the rez_abc_ table only.
	if got := schemaFilterMatches("rez_*_", targets); len(got) != 1 || !strings.Contains(got[0], "rez_abc_") {
		t.Fatalf("rez_*_ matches = %#v, want only rez_abc_", got)
	}
	if got := schemaFilterMatches("*", targets); len(got) != len(targets) {
		t.Fatalf("* matches = %d, want all %d", len(got), len(targets))
	}
}

func TestSchemaListFilter_plainTermKeepsFuzzyMatching(t *testing.T) {
	targets := schemaFilterTargets(officeDemoItems())
	// "ffice" is a fuzzy (subsequence) match for office/offices, not a
	// prefix glob; the plain-term path must still run the default filter.
	got := schemaFilterMatches("ffice", targets)
	found := false
	for _, match := range got {
		if strings.Contains(match, "office") {
			found = true
		}
	}
	if !found {
		t.Fatalf("ffice matches = %#v, want fuzzy office match", got)
	}
	// Multi-word fuzzy terms behave as before the separator change.
	if got := schemaFilterMatches("office table", targets); len(got) == 0 {
		t.Fatal("office table matches = none, want fuzzy matches")
	}
}

func TestFocus_schema_filter_globPattern(t *testing.T) {
	model := New("", context.Background(), testOpen, false)
	model.State, model.Focus = stateReady, focusSchema
	if err := model.schema.component.List.SetItems(officeDemoItems()); err != nil {
		t.Fatalf("setting schema items: %v", err)
	}

	updated, _ := model.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	model = updated.(Model)
	for _, key := range []rune{'r', 'e', 'z', '_', '*', '_'} {
		updated, _ = model.Update(tea.KeyPressMsg{Code: key, Text: string(key)})
		model = updated.(Model)
	}
	if got := model.schema.component.List.VisibleItems(); len(got) != 1 || got[0].(schema.Item).Title() != "rez_abc_" {
		t.Fatalf("visible items = %#v, want only rez_abc_", got)
	}
}
