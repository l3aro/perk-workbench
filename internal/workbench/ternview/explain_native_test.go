package ternview

import (
	"context"
	"strings"
	"testing"

	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
	"github.com/stencil-hq/tern-sdk/go/tern"
	"github.com/stencil-hq/tern-sdk/go/tern/ui"
)

func explainTestPlan() *sharedsql.ExplainPlan {
	return &sharedsql.ExplainPlan{
		Statement: "EXPLAIN SELECT 1", Mode: "plan", RawFormat: "text", Raw: "plan raw text",
		Warnings: []string{"Plan reflects optimizer estimates."},
		Nodes: []sharedsql.ExplainNode{{
			NodeType: "Hash Join", Cost: new(float64(100)),
			Children: []sharedsql.ExplainNode{
				{NodeType: "Seq Scan", Relation: "orders", Cost: new(float64(80)), Rows: new(float64(100)), ActualRows: new(float64(250))},
				{NodeType: "Index Scan", Relation: "users", Index: "users_pkey", Cost: new(float64(20)), Rows: new(float64(1))},
			},
		}},
	}
}

func TestExplainPlanNativeViewsAndActions(t *testing.T) {
	ctx := context.Background()
	plan := explainTestPlan()
	v := newViewer(Snapshot{ExplainPlan: plan, Columns: []string{"id"}, Rows: [][]string{{"1"}}})
	v.results, v.focus = true, 2
	if !v.planActive() {
		t.Fatal("plan is not active")
	}
	if v.planSelected != 1 {
		t.Fatalf("selected = %d, want hottest child 1", v.planSelected)
	}
	text := tern.Plain(v.view(), 100)
	for _, want := range []string{"Plan", "Hash Join", "Seq Scan", "orders", "80.0%", "×2.5", "Plan reflects optimizer estimates."} {
		if !strings.Contains(text, want) {
			t.Fatalf("graph view missing %q:\n%s", want, text)
		}
	}
	changed, handled := v.planAction("exp-pick-2")
	if !changed || !handled || v.planSelected != 2 {
		t.Fatalf("pick action: changed=%t handled=%t selected=%d", changed, handled, v.planSelected)
	}
	changed, _ = v.planAction("exp-view-summary")
	if !changed || v.planView != "summary" {
		t.Fatalf("summary action: changed=%t view=%q", changed, v.planView)
	}
	summary := tern.Plain(v.view(), 100)
	if !strings.Contains(summary, "Summary") && !strings.Contains(summary, "Operator") || !strings.Contains(summary, "Hash Join") {
		t.Fatalf("summary missing rows:\n%s", summary)
	}
	changed, _ = v.planAction("exp-view-raw")
	if !changed || v.planView != "raw" {
		t.Fatalf("raw action: changed=%t view=%q", changed, v.planView)
	}
	raw := tern.Plain(v.view(), 100)
	if !strings.Contains(raw, "plan raw text") {
		t.Fatalf("raw missing plan:\n%s", raw)
	}
	changed, _ = v.planAction("exp-view-graph")
	if !changed || v.planView != "graph" {
		t.Fatalf("graph action: changed=%t view=%q", changed, v.planView)
	}
	changed, _ = v.planAction("exp-toggle")
	if !changed || v.planActive() {
		t.Fatalf("toggle hide: changed=%t active=%t", changed, v.planActive())
	}
	changed, _ = v.planAction("exp-toggle")
	if !changed || !v.planActive() {
		t.Fatalf("toggle show: changed=%t active=%t", changed, v.planActive())
	}
	v.focus = 2
	v.input(ctx, nil, tern.Key{Name: "up", Text: ""})
	if v.planSelected != 1 {
		t.Fatalf("up key selected = %d, want 1", v.planSelected)
	}
	v.input(ctx, nil, tern.Key{Name: "p", Text: "p"})
	if v.planView != "summary" {
		t.Fatalf("p key view = %q, want summary", v.planView)
	}
	v.input(ctx, nil, tern.Key{Name: "p", Text: "p"})
	v.input(ctx, nil, tern.Key{Name: "p", Text: "p"})
	if v.planView != "graph" {
		t.Fatalf("p key cycle ended at %q", v.planView)
	}
}

func TestExplainPlanShortcutsWorkInEditorNormalMode(t *testing.T) {
	ctx := context.Background()
	v := newViewer(Snapshot{
		Statement:   "SELECT 1",
		VimMode:     true,
		ExplainPlan: explainTestPlan(),
		ExplainOptions: func(statement string) []sharedsql.ExplainMode {
			if statement == "SELECT 1" {
				return []sharedsql.ExplainMode{{ID: "plan", Label: "EXPLAIN"}}
			}
			return nil
		},
	})
	v.results, v.focus, v.vimInsert = true, 0, false
	v.input(ctx, nil, tern.Key{Name: "p", Text: "p"})
	if v.planView != "summary" {
		t.Fatalf("p in normal mode view = %q, want summary", v.planView)
	}
	v.input(ctx, nil, tern.Key{Name: "e", Text: "e"})
	if len(v.explainChoices) != 1 || v.explainStatement != "SELECT 1" {
		t.Fatalf("e in normal mode explain choices = %#v statement = %q", v.explainChoices, v.explainStatement)
	}
	if string(v.draft) != "SELECT 1" {
		t.Fatalf("normal mode shortcut typed into draft: %q", string(v.draft))
	}
	v.input(ctx, nil, tern.Key{Name: "escape"})
	if len(v.explainChoices) != 0 {
		t.Fatal("escape did not close explain picker")
	}
	v.focus = 2
	v.input(ctx, nil, tern.Key{Name: "e", Text: "e"})
	if len(v.explainChoices) != 1 {
		t.Fatalf("e in plan focus choices = %#v", v.explainChoices)
	}
}

func TestExplainButtonAndAltEHotkey(t *testing.T) {
	ctx := context.Background()
	v := newViewer(Snapshot{
		Statement: "SELECT 1",
		VimMode:   true,
		ExplainOptions: func(statement string) []sharedsql.ExplainMode {
			if statement == "SELECT 1" || statement == "SELECT" {
				return []sharedsql.ExplainMode{{ID: "plan", Label: "EXPLAIN"}}
			}
			return nil
		},
	})
	pane, ok := v.workspacePane(v.viewTabs()).(ui.Col)
	if !ok {
		t.Fatal("workspace pane is not a col")
	}
	found := false
	for _, child := range pane.Children {
		row, ok := child.(ui.Row)
		if !ok || row.Key != "actions" {
			continue
		}
		for _, node := range row.Children {
			button, ok := node.(ui.Button)
			if !ok || button.Key != "explain" {
				continue
			}
			found = true
			if button.Text != "Explain" || len(button.Keys) != 2 || button.Keys[0] != "alt" || button.Keys[1] != "e" {
				t.Fatalf("explain button = text %q keys %#v", button.Text, button.Keys)
			}
		}
	}
	if !found {
		t.Fatal("workspace actions have no explain button")
	}
	v.focus, v.vimInsert = 0, true
	v.input(ctx, nil, tern.Key{Name: "e", Text: "e", Alt: true})
	if len(v.explainChoices) != 1 || v.explainStatement != "SELECT 1" {
		t.Fatalf("alt+e choices = %#v statement = %q", v.explainChoices, v.explainStatement)
	}
	if string(v.draft) != "SELECT 1" {
		t.Fatalf("alt+e typed into draft: %q", string(v.draft))
	}
	v.explainChoices = nil
	v.anchor, v.cursor, v.selecting = 0, 6, true
	v.input(ctx, nil, tern.Key{Name: "e", Text: "e", Alt: true})
	if v.explainStatement != "SELECT" {
		t.Fatalf("alt+e selection statement = %q, want SELECT", v.explainStatement)
	}
}
