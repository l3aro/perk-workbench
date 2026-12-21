package app

import (
	"context"
	"errors"
	"strings"
	"testing"

	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
	tea "github.com/l3aro/perk-workbench/third_party/bubbletea"
)

type explainStubService struct {
	sharedsql.Service
	options func(string) []sharedsql.ExplainMode
	plan    func(sharedsql.ExplainRequest) (sharedsql.ExplainPlan, error)
	calls   []sharedsql.ExplainRequest
}

func (s *explainStubService) ExplainOptions(_ context.Context, statement string) []sharedsql.ExplainMode {
	if s.options == nil {
		return nil
	}
	return s.options(statement)
}

func (s *explainStubService) Explain(_ context.Context, request sharedsql.ExplainRequest) (sharedsql.ExplainPlan, error) {
	s.calls = append(s.calls, request)
	if s.plan == nil {
		return sharedsql.ExplainPlan{Statement: "EXPLAIN " + request.Statement, Mode: request.Mode, Nodes: []sharedsql.ExplainNode{{NodeType: "Seq Scan", Relation: "t"}, {NodeType: "Hash Join"}}}, nil
	}
	return s.plan(request)
}

func TestExplainOptionsComeFromDriverAndReadOnlyFiltersAnalyze(t *testing.T) {
	model := readyModel(t)
	modes := model.explainOptionsFor(context.Background(), "SELECT 1")
	if len(modes) != 2 || modes[0].ID != "query-plan" || modes[1].ID != "bytecode" {
		t.Fatalf("modes = %#v", modes)
	}
	for _, statement := range []string{"", "EXPLAIN SELECT 1", "SELECT 1; SELECT 2"} {
		if got := model.explainOptionsFor(context.Background(), statement); len(got) != 0 {
			t.Fatalf("modes for %q = %#v, want none", statement, got)
		}
	}

	stub := &explainStubService{Service: model.Database, options: func(string) []sharedsql.ExplainMode {
		return []sharedsql.ExplainMode{{ID: "plan", Label: "EXPLAIN"}, {ID: "analyze", Label: "EXPLAIN ANALYZE", Analyze: true}}
	}}
	model.Database = stub
	if got := model.explainOptionsFor(context.Background(), "SELECT 1"); len(got) != 2 {
		t.Fatalf("writable modes = %#v, want 2", got)
	}
	model.ReadOnly = true
	if got := model.explainOptionsFor(context.Background(), "SELECT 1"); len(got) != 1 || got[0].ID != "plan" {
		t.Fatalf("read-only modes = %#v, want only plan", got)
	}
	updated, cmd := model.startExplainStatement("SELECT 1", "analyze")
	model = updated.(Model)
	if cmd != nil || model.Running() {
		t.Fatalf("read-only analyze started: cmd=%v running=%t", cmd != nil, model.Running())
	}
	if model.Status != "explain is unavailable for this statement" {
		t.Fatalf("read-only analyze status = %q", model.Status)
	}
}

func TestTernExplainOptionsUseDriverCapabilities(t *testing.T) {
	model := readyModel(t)
	options := model.ternViewerSnapshot().ExplainOptions
	got := options("SELECT 1")
	if len(got) != 2 || got[0].Label != "EXPLAIN QUERY PLAN" {
		t.Fatalf("options = %#v", got)
	}
	if len(options("SELECT 1; SELECT 2")) != 0 {
		t.Fatal("multiple statements accepted")
	}
	model.Database = &explainStubService{Service: model.Database, options: func(string) []sharedsql.ExplainMode {
		return []sharedsql.ExplainMode{{ID: "plan", Label: "EXPLAIN"}, {ID: "analyze", Label: "EXPLAIN ANALYZE", Analyze: true}}
	}}
	model.ReadOnly = true
	got = model.ternViewerSnapshot().ExplainOptions("SELECT 1")
	if len(got) != 1 || got[0].ID != "plan" {
		t.Fatalf("read-only Tern options = %#v", got)
	}
}

func TestExplainShortcutRunsDriverPlanWithoutOverwritingDraft(t *testing.T) {
	model := resizeModel(readyModel(t), 120, 32)
	model.queryLog.editor.setValue("SELECT current editor")
	model.appendQueryLog(queryLogEntry{Statement: "SELECT 1", Replayable: true})
	updated, _ := model.Update(tea.KeyPressMsg{Code: '3', Text: "3"})
	model = updated.(Model)
	updated, command := model.Update(tea.KeyPressMsg{Code: 'e', Text: "e"})
	model = updated.(Model)
	if command == nil || model.overlay.explainPicker == nil {
		t.Fatal("e did not open the explain command picker")
	}
	model = resolveExplainCommand(model, command)
	updated, _ = model.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	model = updated.(Model)
	updated, command = model.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	model = updated.(Model)
	if command == nil {
		t.Fatal("explain selection did not start a plan request")
	}
	model = driveCommand(model, command)
	if model.overlay.explainPicker != nil {
		t.Fatal("selection did not close the explain command picker")
	}
	if model.Running() || model.queryLog.explain == nil {
		t.Fatalf("explain did not complete: running=%t state=%#v", model.Running(), model.queryLog.explain)
	}
	if got := model.queryLog.editor.value; got != "SELECT current editor" {
		t.Fatalf("explain overwrote draft: %q", got)
	}
	if got := len(model.queryLog.explain.model.Nodes); got < 2 {
		t.Fatalf("plan nodes = %d, want root plus child nodes", got)
	}
	if !model.queryLog.results.Focused() {
		t.Fatal("results area did not take focus")
	}
	view := model.queryPaneView()
	if !strings.Contains(view, "◆ Plan") {
		t.Fatalf("query pane missing plan view:\n%s", view)
	}
	if entries := model.queryLog.component.Entries; len(entries) == 0 || entries[0].Statement != "SELECT 1" || !strings.HasPrefix(entries[0].Message, "explain · ") {
		t.Fatalf("query log = %#v", entries)
	}
}

func TestExplainShortcut_discardsUnsupportedStatements(t *testing.T) {
	model := readyModel(t)
	model.Database = &explainStubService{Service: model.Database, options: func(statement string) []sharedsql.ExplainMode {
		if sharedsql.StatementKeyword(statement) == "SELECT" {
			return []sharedsql.ExplainMode{{ID: "plan", Label: "EXPLAIN"}}
		}
		return nil
	}}
	model.queryLog.editor.setValue("SELECT current editor")
	model.appendQueryLog(queryLogEntry{Statement: "CREATE TABLE projects (id INTEGER)", Replayable: true})
	updated, _ := model.Update(tea.KeyPressMsg{Code: '3', Text: "3"})
	model = updated.(Model)
	updated, command := model.Update(tea.KeyPressMsg{Code: 'e', Text: "e"})
	model = updated.(Model)
	if model.overlay.explainPicker != nil {
		t.Fatalf("unsupported statement opened picker: command=%t picker=%t", command != nil, model.overlay.explainPicker != nil)
	}
	if model.Status != "explain is unavailable for this statement" {
		t.Fatalf("status = %q", model.Status)
	}
	if got := model.queryLog.editor.value; got != "SELECT current editor" {
		t.Fatalf("editor value = %q", got)
	}
}

func TestExplainPlanViewNavigationTogglesGraphSummaryRaw(t *testing.T) {
	model := resizeModel(readyModel(t), 120, 36)
	stub := &explainStubService{Service: model.Database, options: func(string) []sharedsql.ExplainMode {
		return []sharedsql.ExplainMode{{ID: "plan", Label: "EXPLAIN"}}
	}, plan: func(sharedsql.ExplainRequest) (sharedsql.ExplainPlan, error) {
		return sharedsql.ExplainPlan{
			Statement: "EXPLAIN SELECT 1", Mode: "plan", RawFormat: "text", Raw: "plan raw text",
			Nodes: []sharedsql.ExplainNode{{
				NodeType: "Hash Join", Cost: new(float64(100)),
				Children: []sharedsql.ExplainNode{
					{NodeType: "Seq Scan", Relation: "orders", Cost: new(float64(80)), Rows: new(float64(100)), ActualRows: new(float64(250))},
					{NodeType: "Index Scan", Relation: "users", Index: "users_pkey", Cost: new(float64(20)), Rows: new(float64(1))},
				},
			}},
		}, nil
	}}
	model.Database = stub
	updated, cmd := model.startExplainStatement("SELECT 1", "plan")
	model = updated.(Model)
	model = driveCommand(model, cmd)
	state := model.queryLog.explain
	if state == nil || len(state.model.Nodes) != 3 {
		t.Fatalf("state = %#v", state)
	}
	if state.selected != 1 {
		t.Fatalf("selected = %d, want hottest child 1", state.selected)
	}
	if state.model.Nodes[1].RowMismatch == nil {
		t.Fatal("row mismatch not computed")
	}
	graph := model.explainViewportView(state, model.layout.tableViewportWidth)
	if !strings.Contains(graph, "82") && !strings.Contains(graph, "80.0%") {
		t.Fatalf("graph missing cost share:\n%s", graph)
	}
	if !strings.Contains(graph, "Seq Scan") || !strings.Contains(graph, "rows") {
		t.Fatalf("graph missing node details:\n%s", graph)
	}

	updated, _ = model.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	model = updated.(Model)
	if model.queryLog.explain.selected != 2 {
		t.Fatalf("down selected = %d, want 2", model.queryLog.explain.selected)
	}
	updated, _ = model.Update(tea.KeyPressMsg{Code: 'p', Text: "p"})
	model = updated.(Model)
	if model.queryLog.explain.view != explainViewSummary {
		t.Fatalf("view = %v, want summary", model.queryLog.explain.view)
	}
	summary := model.explainViewportView(model.queryLog.explain, model.layout.tableViewportWidth)
	if !strings.Contains(summary, "Hash Join") || !strings.Contains(summary, "orders") {
		t.Fatalf("summary missing rows:\n%s", summary)
	}
	updated, _ = model.Update(tea.KeyPressMsg{Code: 'p', Text: "p"})
	model = updated.(Model)
	if model.queryLog.explain.view != explainViewRaw {
		t.Fatalf("view = %v, want raw", model.queryLog.explain.view)
	}
	raw := model.explainViewportView(model.queryLog.explain, model.layout.tableViewportWidth)
	if !strings.Contains(raw, "plan raw text") {
		t.Fatalf("raw missing plan:\n%s", raw)
	}
	updated, _ = model.Update(tea.KeyPressMsg{Code: 'p', Text: "p"})
	model = updated.(Model)
	if model.queryLog.explain.view != explainViewGraph {
		t.Fatalf("view did not cycle back to graph")
	}
}

func TestExplainFailurePreservesPriorPlan(t *testing.T) {
	model := resizeModel(readyModel(t), 120, 32)
	fail := false
	stub := &explainStubService{Service: model.Database, options: func(string) []sharedsql.ExplainMode {
		return []sharedsql.ExplainMode{{ID: "plan", Label: "EXPLAIN"}}
	}, plan: func(sharedsql.ExplainRequest) (sharedsql.ExplainPlan, error) {
		if fail {
			return sharedsql.ExplainPlan{}, errors.New("boom")
		}
		return sharedsql.ExplainPlan{Statement: "EXPLAIN SELECT 1", Mode: "plan", Nodes: []sharedsql.ExplainNode{{NodeType: "Seq Scan"}}}, nil
	}}
	model.Database = stub
	updated, cmd := model.startExplainStatement("SELECT 1", "plan")
	model = updated.(Model)
	model = driveCommand(model, cmd)
	before := model.queryLog.explain
	if before == nil {
		t.Fatal("first plan missing")
	}
	fail = true
	updated, cmd = model.startExplainStatement("SELECT 2", "plan")
	model = updated.(Model)
	model = driveCommand(model, cmd)
	if model.queryLog.explain != before {
		t.Fatal("failed explain cleared prior plan")
	}
	if model.Status != "explain failed: boom" {
		t.Fatalf("status = %q", model.Status)
	}
	if len(model.queryLog.component.Entries) != 2 || model.queryLog.component.Entries[0].Status != "failed" {
		t.Fatalf("query log = %#v", model.queryLog.component.Entries)
	}
}

func TestExplainPaletteCommandOpensPicker(t *testing.T) {
	model := resizeModel(readyModel(t), 120, 32)
	model.queryLog.editor.setValue("SELECT 1")
	updated, cmd := model.handlePaletteCommand("query.explain")
	model = updated.(Model)
	if model.overlay.explainPicker == nil || cmd == nil {
		t.Fatalf("palette explain: picker=%t cmd=%t", model.overlay.explainPicker != nil, cmd != nil)
	}
	updated, _ = model.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	model = updated.(Model)
	updated, cmd = model.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	model = updated.(Model)
	if cmd == nil {
		t.Fatal("picker enter returned no command")
	}
	model = driveCommand(model, cmd)
	if model.overlay.explainPicker != nil {
		t.Fatal("picker enter did not close the picker")
	}
	if model.queryLog.explain == nil {
		t.Fatal("palette explain did not run plan")
	}
}

func resolveExplainCommand(model Model, command tea.Cmd) Model {
	return driveCommand(model, command)
}

func TestExplainKeybindingOpensPickerForCurrentDraft(t *testing.T) {
	model := resizeModel(readyModel(t), 120, 32)
	model.Focus, model.Tab = focusWorkspace, tabQuery
	model.queryLog.editor.setValue("SELECT 1")
	updated, cmd := model.Update(tea.KeyPressMsg{Code: 'e', Mod: tea.ModAlt})
	model = updated.(Model)
	if model.overlay.explainPicker == nil || cmd == nil {
		t.Fatalf("alt+e explain picker=%t cmd=%t", model.overlay.explainPicker != nil, cmd != nil)
	}
	if model.overlay.explainPicker.statement != "SELECT 1" {
		t.Fatalf("picker statement = %q", model.overlay.explainPicker.statement)
	}
}
