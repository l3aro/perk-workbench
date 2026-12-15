package ternview

import (
	"context"
	"slices"
	"testing"

	"github.com/stencil-hq/tern-sdk/go/tern"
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
