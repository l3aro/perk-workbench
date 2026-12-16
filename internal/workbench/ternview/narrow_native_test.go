package ternview

import (
	"context"
	"testing"

	"github.com/stencil-hq/tern-sdk/go/tern"
	"github.com/stencil-hq/tern-sdk/go/tern/el"
	"github.com/stencil-hq/tern-sdk/go/tern/ui"
)

func TestNarrowLayoutUsesSinglePaneWithSwitcher(t *testing.T) {
	v := newViewer(Snapshot{
		Statement: "select 1",
		Schema:    []SchemaItem{{Name: "db", Kind: "database"}, {Name: "items", Kind: "table", Database: "db"}},
		Columns:   []string{"id", "name"},
		Rows:      [][]string{{"1", "x"}},
		QueryLog:  []QueryLogEntry{{Statement: "select 1", Status: "success", Message: "one row", Duration: "1ms", Time: "10:00"}},
	})
	if !v.setViewport(60) || !v.narrow {
		t.Fatal("60 columns did not enable narrow layout")
	}
	view := v.view()
	main, ok := view.Main.(tern.Nodes)
	if !ok || len(main) != 3 {
		t.Fatalf("narrow main = %#v, want header, pane tabs and body", view.Main)
	}
	tabs, ok := main[1].(ui.Tabs)
	if !ok || tabs.Key != "panes" || tabs.Active != narrowPaneWorkspace {
		t.Fatalf("pane switcher = %#v", main[1])
	}
	if len(tabs.Items) != 3 || tabs.Items[0].ID != narrowPaneDatabases || tabs.Items[2].ID != narrowPaneQueryLog {
		t.Fatalf("pane tabs = %#v", tabs.Items)
	}
	body, ok := main[2].(ui.Col)
	if !ok || body.Key != "body" {
		t.Fatalf("narrow body = %#v", main[2])
	}
	right, ok := body.Children[0].(ui.Col)
	if !ok || right.Key != "right" || len(right.Children) != 1 {
		t.Fatalf("narrow body child = %#v", body.Children[0])
	}
	workspace, ok := right.Children[0].(ui.Col)
	if !ok || workspace.Key != "workspace" {
		t.Fatalf("active narrow pane = %#v, want workspace", right.Children[0])
	}

	ctx := context.Background()
	if changed, _ := v.input(ctx, nil, &tern.Select{ID: "main.panes", Item: narrowPaneDatabases}); !changed {
		t.Fatal("pane switcher did not handle databases")
	}
	if v.narrowPane != narrowPaneDatabases || v.focus != 1 {
		t.Fatalf("databases pane = %q focus=%d", v.narrowPane, v.focus)
	}
	body = v.view().Main.(tern.Nodes)[2].(ui.Col)
	if sidebar, ok := body.Children[0].(ui.Col); !ok || sidebar.Key != "sidebar" {
		t.Fatalf("databases pane body = %#v", body.Children[0])
	}

	if changed, _ := v.input(ctx, nil, &tern.Select{ID: "main.panes", Item: narrowPaneQueryLog}); !changed {
		t.Fatal("pane switcher did not handle the query log")
	}
	if v.narrowPane != narrowPaneQueryLog || v.focus != 3 || !v.logView {
		t.Fatalf("query log pane = %q focus=%d log=%t", v.narrowPane, v.focus, v.logView)
	}
	body = v.view().Main.(tern.Nodes)[2].(ui.Col)
	right = body.Children[0].(ui.Col)
	if logPane, ok := right.Children[0].(ui.Col); !ok || logPane.Key != "query-log" {
		t.Fatalf("query log pane body = %#v", right.Children[0])
	}

	if changed, _ := v.input(ctx, nil, &tern.Select{ID: "main.panes", Item: narrowPaneWorkspace}); !changed {
		t.Fatal("pane switcher did not handle workspace")
	}
	if v.narrowPane != narrowPaneWorkspace || v.focus != 0 {
		t.Fatalf("workspace pane = %q focus=%d", v.narrowPane, v.focus)
	}
}

func TestNarrowPaneSwitcherOpensChat(t *testing.T) {
	v := newViewer(Snapshot{Chat: ChatSnapshot{Enabled: true, ActiveID: "conv"}})
	v.setViewport(60)
	ctx := context.Background()
	if changed, _ := v.input(ctx, nil, &tern.Select{ID: "main.panes", Item: narrowPaneChat}); !changed {
		t.Fatal("pane switcher did not handle chat")
	}
	if v.narrowPane != narrowPaneChat || v.focus != 10 || v.chatView {
		t.Fatalf("chat pane = %q focus=%d fullscreen=%t", v.narrowPane, v.focus, v.chatView)
	}
	if got := v.chatInputID(); got != "main.body.chat.composer.body.input" {
		t.Fatalf("narrow chat input id = %q", got)
	}
	body := v.view().Main.(tern.Nodes)[2].(ui.Col)
	if chat, ok := body.Children[0].(ui.Col); !ok || chat.Key != "chat" {
		t.Fatalf("chat pane body = %#v", body.Children[0])
	}
}

func TestNarrowResizeRestoresWideSplit(t *testing.T) {
	v := newViewer(Snapshot{Schema: []SchemaItem{{Name: "items", Kind: "table"}}})
	if !v.setViewport(60) || !v.narrow {
		t.Fatal("narrow viewport not applied")
	}
	if !v.setViewport(120) || v.narrow {
		t.Fatal("wide viewport did not restore split layout")
	}
	main := v.view().Main.(tern.Nodes)
	if _, ok := main[1].(ui.Split); !ok {
		t.Fatalf("wide body = %#v, want split", main[1])
	}
}

func TestNarrowGridLimitsVisibleColumnsAndKeepsClicksValid(t *testing.T) {
	v := newViewer(Snapshot{
		Columns: []string{"a", "b", "c", "d", "e", "f"},
		Rows:    [][]string{{"1", "2", "3", "4", "5", "6"}},
	})
	v.setViewport(50)
	v.results = true
	v.resultCol = 4
	if cols := v.gridColumns(); cols != 2 {
		t.Fatalf("grid columns at 50 cols = %d, want 2", cols)
	}
	grid := resultGrid(v.snapshot, v.resultRow, v.resultCol, 0, gridOptions{
		Scroll: true, TopRow: v.resultRow, TopCol: v.resultCol, PageCols: v.gridColumns(),
	})
	table, ok := grid.Children[0].(el.Table)
	if !ok {
		t.Fatalf("grid child = %#v", grid.Children[0])
	}
	head := table.Children[0].(el.Thead).Children[0].(el.Tr)
	if got := len(head.Children); got != 3 {
		t.Fatalf("visible grid columns = %d, want row number plus 2 data columns", got)
	}
	if !v.selectGridCell(0, 4) || v.resultCol != 4 {
		t.Fatal("click on a visible scrolled-window cell was rejected")
	}
	if v.selectGridCell(0, 2) {
		t.Fatal("click outside the visible column window was accepted")
	}
}

func TestNarrowConnectionAndPluginStackPanes(t *testing.T) {
	connection := &ConnectionSnapshot{Open: true, Fields: []ConnectionField{{Key: "name", Label: "Name"}}}
	v := newViewer(Snapshot{Connection: connection, ConnectionRequest: func(context.Context, ConnectionRequest) {}})
	v.setViewport(60)
	main, ok := v.connectionView().Main.(tern.Nodes)
	if !ok {
		t.Fatal("connection view main missing")
	}
	if _, ok := main[1].(ui.Split); ok {
		t.Fatalf("narrow connection view still uses a split: %#v", main[1])
	}
	if col, ok := main[1].(ui.Col); !ok || len(col.Children) != 2 {
		t.Fatalf("narrow connection body = %#v, want stacked profiles and form", main[1])
	}

	pv := newViewer(Snapshot{Plugin: &PluginSnapshot{Open: true}, PluginRequest: func(context.Context, PluginRequest) {}})
	pv.setViewport(60)
	pmain, ok := pv.pluginView().Main.(tern.Nodes)
	if !ok {
		t.Fatal("plugin view main missing")
	}
	if _, ok := pmain[1].(ui.Split); ok {
		t.Fatalf("narrow plugin view still uses a split: %#v", pmain[1])
	}
	if col, ok := pmain[1].(ui.Col); !ok || len(col.Children) != 2 {
		t.Fatalf("narrow plugin body = %#v, want stacked list and detail", pmain[1])
	}
}

func TestNarrowQueryLogKeepsStatementVisible(t *testing.T) {
	table := queryLogTable([]QueryLogEntry{{Statement: "select 1", Status: "success", Message: "one row", Duration: "1ms", Time: "10:00"}}, 0, 10, 1)
	priorities := map[string]float64{}
	grows := map[string]float64{}
	for _, column := range table.Cols {
		priorities[column.ID] = column.Priority
		grows[column.ID] = column.Grow
	}
	if priorities["statement"] <= priorities["duration"] || priorities["statement"] <= priorities["time"] {
		t.Fatalf("statement priority = %v, want it kept longer than duration/time: %v", priorities["statement"], priorities)
	}
	if priorities["status"] <= priorities["message"] || priorities["status"] <= priorities["time"] {
		t.Fatalf("status priority = %v, want status kept longer than message/time: %v", priorities["status"], priorities)
	}
	if priorities["time"] >= priorities["message"] {
		t.Fatalf("time priority = %v, want time hidden before message: %v", priorities["time"], priorities)
	}
	if grows["statement"] <= 0 || grows["message"] <= 0 {
		t.Fatalf("grow columns = %v, want both statement and message capped during fit", grows)
	}
}
