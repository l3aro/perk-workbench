package ternview

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stencil-hq/tern-sdk/go/tern"
	"github.com/stencil-hq/tern-sdk/go/tern/el"
	"github.com/stencil-hq/tern-sdk/go/tern/ui"
)

func TestScrollWindowKeepsSelectionVisible(t *testing.T) {
	for _, tc := range []struct {
		index, total, visible int
		wantStart, wantEnd    int
	}{
		{0, 100, 18, 0, 18},
		{17, 100, 18, 8, 26},
		{99, 100, 18, 82, 100},
		{4, 10, 18, 0, 10},
		{3, 0, 18, 0, 0},
	} {
		start, end := scrollWindow(tc.index, tc.total, tc.visible)
		if start != tc.wantStart || end != tc.wantEnd {
			t.Fatalf("scrollWindow(%d,%d,%d) = %d,%d want %d,%d", tc.index, tc.total, tc.visible, start, end, tc.wantStart, tc.wantEnd)
		}
	}
}

func TestPaneFocusAndFullscreenShortcuts(t *testing.T) {
	ctx := context.Background()
	v := newViewer(Snapshot{Schema: []SchemaItem{{Name: "items", Kind: "table"}}})
	v.focus = 1
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "2", Text: "2"}); !changed || v.focus != 2 {
		t.Fatalf("focus = %d", v.focus)
	}
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "f", Text: "f"}); !changed || v.fullscreen != 2 {
		t.Fatalf("fullscreen = %d", v.fullscreen)
	}
	v.input(ctx, nil, tern.Key{Name: "f", Text: "f"})
	if v.fullscreen != 0 {
		t.Fatalf("fullscreen = %d", v.fullscreen)
	}
	// Typing in the editor keeps digits and letters.
	v.focus = 0
	before := string(v.draft)
	v.input(ctx, nil, tern.Key{Name: "2", Text: "2"})
	v.input(ctx, nil, tern.Key{Name: "f", Text: "f"})
	if v.focus != 0 || v.fullscreen != 0 || string(v.draft) != before+"2f" {
		t.Fatalf("focus=%d fullscreen=%d draft=%q", v.focus, v.fullscreen, string(v.draft))
	}
}

func TestPaletteExposesFocusAndChatActions(t *testing.T) {
	v := newViewer(Snapshot{Chat: ChatSnapshot{Enabled: true}, Schema: []SchemaItem{{Name: "items", Kind: "table"}}})
	actions := make([]string, 0)
	for _, command := range v.paletteCommands() {
		actions = append(actions, command.action)
	}
	for _, want := range []string{"focus-schema", "focus-workspace", "focus-log", "fullscreen", "chat-new", "chat-apply", "ai-setup", "tab-next", "complete"} {
		if !slices.Contains(actions, want) {
			t.Fatalf("palette missing %q in %v", want, actions)
		}
	}
}

func TestPaletteWindowFollowsSelection(t *testing.T) {
	ctx := context.Background()
	v := newViewer(Snapshot{Schema: []SchemaItem{{Name: "items", Kind: "table"}}})
	v.paletteOpen = true
	if total := len(v.filteredPaletteCommands()); total <= paletteVisibleRows {
		t.Fatalf("palette has %d commands, window test needs more than %d", total, paletteVisibleRows)
	}
	for range paletteVisibleRows + 3 {
		v.input(ctx, nil, tern.Key{Name: "down"})
	}
	overlay := v.paletteOverlay().(ui.Overlay)
	items, selected := 0, ""
	for _, child := range overlay.Children {
		button, ok := child.(ui.Button)
		if !ok || !strings.HasPrefix(button.Common.Key, "item-") {
			continue
		}
		items++
		if button.Variant == ui.ButtonPrimary {
			selected = button.Common.Key
		}
	}
	if items != paletteVisibleRows {
		t.Fatalf("visible palette rows = %d, want %d", items, paletteVisibleRows)
	}
	if want := "item-" + strconv.Itoa(v.paletteIndex); selected != want {
		t.Fatalf("selected key = %q, want %q (index %d)", selected, want, v.paletteIndex)
	}
}

func TestGridWindowKeepsSelectionVisibleAtWindowEdge(t *testing.T) {
	rows := make([][]string, 30)
	for i := range rows {
		rows[i] = []string{strconv.Itoa(i)}
	}
	var findResults func(tern.Nodes) el.Div
	findResults = func(children tern.Nodes) el.Div {
		for _, child := range children {
			switch node := child.(type) {
			case el.Div:
				if node.Common.Key == "results" {
					return node
				}
				if found := findResults(node.Children); found.Common.Key != "" {
					return found
				}
			case ui.Col:
				if found := findResults(node.Children); found.Common.Key != "" {
					return found
				}
			case ui.Row:
				if found := findResults(node.Children); found.Common.Key != "" {
					return found
				}
			}
		}
		return el.Div{}
	}
	gridFor := func(t *testing.T, v *viewer) el.Table {
		t.Helper()
		v.resultRow, v.browseRow = 17, 17
		var div el.Div
		if v.results {
			div = findResults(v.workspacePane(ui.Tabs{}).(ui.Col).Children)
		} else {
			div = findResults(v.browseContent().Children)
		}
		if div.Common.Key != "results" || len(div.Children) == 0 {
			t.Fatal("results grid not rendered")
		}
		table, ok := div.Children[0].(el.Table)
		if !ok {
			t.Fatalf("results child = %#v", div.Children[0])
		}
		return table
	}
	check := func(t *testing.T, table el.Table) {
		t.Helper()
		body, ok := table.Children[1].(el.Tbody)
		if !ok || len(body.Children) != resultPageRows {
			t.Fatalf("visible row count = %d, want %d", len(body.Children), resultPageRows)
		}
		first := body.Children[0].(el.Tr).Children[0].(el.Td).Text
		if first != "9" {
			t.Fatalf("window starts at row %s, want 9", first)
		}
		selected := -1
		for _, line := range body.Children {
			for _, cell := range line.(el.Tr).Children {
				td, ok := cell.(el.Td)
				if !ok || td.Attrs["aria-selected"] != true {
					continue
				}
				selected, _ = td.Attrs["data-row"].(int)
			}
		}
		if selected != 17 {
			t.Fatalf("selected row = %d, want 17 inside the visible window", selected)
		}
	}

	results := newViewer(Snapshot{Columns: []string{"id"}, Rows: rows})
	results.results = true
	check(t, gridFor(t, results))

	browse := newViewer(Snapshot{})
	browse.browseSnapshot = Snapshot{Columns: []string{"id"}, Rows: rows}
	browse.browseColumns = []string{"id"}
	browse.browseItem = SchemaItem{Name: "items"}
	check(t, gridFor(t, browse))
}

func TestPaneSwitchClearsPreviousPaneViewState(t *testing.T) {
	ctx := context.Background()
	v := newViewer(Snapshot{
		Schema:   []SchemaItem{{Name: "items", Kind: "table"}},
		QueryLog: []QueryLogEntry{{Statement: "select 1", Status: "success", Replayable: true}},
	})
	defer v.stop()
	v.inspect = func(context.Context, SchemaItem, SchemaSection) (SchemaInspection, error) {
		return SchemaInspection{}, nil
	}

	// From the query log, 1 focuses Databases; Enter must inspect the
	// selected table rather than open the last query log detail.
	v.paneFocus(3)
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "1", Text: "1"}); !changed || v.focus != 1 || v.logView || v.results {
		t.Fatalf("switch from log: focus=%d log=%t results=%t", v.focus, v.logView, v.results)
	}
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "enter"}); !changed || !v.inspectOpen || v.logDetail != nil {
		t.Fatalf("Enter after log switch: inspect=%t logDetail=%v", v.inspectOpen, v.logDetail)
	}
	v.finishInspect(<-v.inspectDone)
	v.closeInspect()

	// The same stale-state bug existed after focusing the results grid.
	v.focus, v.results = 2, true
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "1", Text: "1"}); !changed || v.focus != 1 || v.results || v.logView {
		t.Fatalf("switch from results: focus=%d results=%t log=%t", v.focus, v.results, v.logView)
	}
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "enter"}); !changed || !v.inspectOpen || v.cellDetail != nil {
		t.Fatalf("Enter after results switch: inspect=%t cellDetail=%v", v.inspectOpen, v.cellDetail)
	}
	v.finishInspect(<-v.inspectDone)
}
