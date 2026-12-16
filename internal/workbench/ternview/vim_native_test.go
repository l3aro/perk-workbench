package ternview

import (
	"context"
	"testing"

	"github.com/stencil-hq/tern-sdk/go/tern"
	"github.com/stencil-hq/tern-sdk/go/tern/ui"
)

func vimEditor(t *testing.T, v *viewer) ui.Editor {
	t.Helper()
	pane, ok := v.workspacePane(v.viewTabs()).(ui.Col)
	if !ok {
		t.Fatal("workspace pane is not a col")
	}
	for _, child := range pane.Children {
		if editor, ok := child.(ui.Editor); ok {
			return editor
		}
	}
	t.Fatal("workspace has no editor")
	return ui.Editor{}
}

func TestVimNormalModeNeverTypes(t *testing.T) {
	ctx := context.Background()
	v := newViewer(Snapshot{Statement: "select 1", VimMode: true})
	if editor := vimEditor(t, v); editor.Mode != "normal" || editor.Key != "editor" {
		t.Fatalf("editor mode/key = %q/%q, want normal/editor", editor.Mode, editor.Key)
	}
	v.cursor = len(v.draft)
	v.input(ctx, nil, tern.Key{Name: "z", Text: "z"})
	if string(v.draft) != "select 1" {
		t.Fatalf("normal mode typed: %q", string(v.draft))
	}
	v.cursor = 3
	v.input(ctx, nil, tern.Key{Name: "l", Text: "l"})
	v.input(ctx, nil, tern.Key{Name: "l", Text: "l"})
	if v.cursor != 5 {
		t.Fatalf("l motion = %d, want 5", v.cursor)
	}
	v.input(ctx, nil, tern.Key{Name: "h", Text: "h"})
	if v.cursor != 4 {
		t.Fatalf("h motion = %d, want 4", v.cursor)
	}
	v.input(ctx, nil, tern.Key{Name: "0", Text: "0"})
	if v.cursor != 0 {
		t.Fatalf("0 motion = %d, want 0", v.cursor)
	}
	v.input(ctx, nil, tern.Key{Name: "$", Text: "$"})
	if v.cursor != len(v.draft) {
		t.Fatalf("$ motion = %d, want %d", v.cursor, len(v.draft))
	}
	v.cursor = 0
	v.input(ctx, nil, tern.Key{Name: "x", Text: "x"})
	if string(v.draft) != "elect 1" || v.cursor != 0 {
		t.Fatalf("x = %q cursor %d", string(v.draft), v.cursor)
	}
}

func TestVimInsertModeEditsAndEscapeReturns(t *testing.T) {
	ctx := context.Background()
	v := newViewer(Snapshot{Statement: "", VimMode: true})
	v.focus = 0
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "i", Text: "i"}); !changed || !v.vimInsert {
		t.Fatal("i did not enter insert mode")
	}
	if editor := vimEditor(t, v); editor.Mode != "" || editor.Key != "editor-insert" {
		t.Fatalf("editor mode/key = %q/%q, want native editing in insert mode", editor.Mode, editor.Key)
	}
	v.input(ctx, nil, tern.Key{Name: "s", Text: "s"})
	v.input(ctx, nil, tern.Key{Name: "e", Text: "e"})
	v.input(ctx, nil, tern.Key{Name: "l", Text: "l"})
	if string(v.draft) != "sel" {
		t.Fatalf("insert mode draft = %q", string(v.draft))
	}
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "escape"}); !changed || v.vimInsert {
		t.Fatal("escape did not return to normal mode")
	}
	v.input(ctx, nil, tern.Key{Name: "0", Text: "0"})
	v.input(ctx, nil, tern.Key{Name: "x", Text: "x"})
	if string(v.draft) != "el" {
		t.Fatalf("normal x after escape = %q", string(v.draft))
	}
}

func TestVimModeBadgeTogglesInsert(t *testing.T) {
	ctx := context.Background()
	v := newViewer(Snapshot{Statement: "", VimMode: true})
	v.focus = 1
	if changed, _ := v.input(ctx, nil, &tern.Action{Act: "toggle-vim"}); !changed || !v.vimInsert || v.focus != 0 {
		t.Fatalf("badge insert: insert=%t focus=%d", v.vimInsert, v.focus)
	}
	if changed, _ := v.input(ctx, nil, &tern.Action{Act: "toggle-vim"}); !changed || v.vimInsert {
		t.Fatal("badge did not return to normal mode")
	}
}

func TestVimFilterNormalModeNeverTypes(t *testing.T) {
	ctx := context.Background()
	v := newViewer(Snapshot{VimMode: true})
	v.focus = 4
	for _, r := range "sel" {
		v.input(ctx, nil, tern.Key{Name: string(r), Text: string(r)})
	}
	if string(v.filter) != "" || v.vimInsert {
		t.Fatalf("normal mode typed into the filter: %q insert=%t", string(v.filter), v.vimInsert)
	}
	v.filter, v.filterCursor = []rune("albums"), 0
	v.input(ctx, nil, tern.Key{Name: "l", Text: "l"})
	v.input(ctx, nil, tern.Key{Name: "l", Text: "l"})
	if v.filterCursor != 2 {
		t.Fatalf("l motion = %d, want 2", v.filterCursor)
	}
	v.input(ctx, nil, tern.Key{Name: "i", Text: "i"})
	if !v.vimInsert {
		t.Fatal("i did not enter insert mode")
	}
	v.input(ctx, nil, tern.Key{Name: "x", Text: "x"})
	if string(v.filter) != "alxbums" || v.filterCursor != 3 {
		t.Fatalf("insert typing = %q cursor %d", string(v.filter), v.filterCursor)
	}
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "escape"}); !changed || v.vimInsert {
		t.Fatal("escape did not return to normal mode")
	}
	v.input(ctx, nil, tern.Key{Name: "x", Text: "x"})
	if string(v.filter) != "alxums" {
		t.Fatalf("normal x = %q", string(v.filter))
	}
}

func TestVimWriteFieldNormalModeNeverTypes(t *testing.T) {
	ctx := context.Background()
	v := newWriteViewer(t, writePage(), nil)
	v.vimMode = true
	if changed, _ := v.input(ctx, nil, &tern.Action{ID: "main.browse.write-insert"}); !changed || v.browseWrite == nil {
		t.Fatal("insert did not open")
	}
	v.input(ctx, nil, &tern.Select{ID: "main.browse.write-mode-1", Item: "value"})
	v.input(ctx, nil, &tern.Focus{ID: "main.browse.write-field-1"})

	if !v.writeFocused || !v.vimInsert {
		t.Fatalf("focusing a write field: focused=%t insert=%t", v.writeFocused, v.vimInsert)
	}
	v.input(ctx, nil, tern.Key{Name: "escape"})
	v.input(ctx, nil, tern.Key{Name: "z", Text: "z"})
	if got := v.browseWrite.Values[1]; got != "" {
		t.Fatalf("normal mode typed into the field: %q", got)
	}
	v.input(ctx, nil, tern.Key{Name: "i", Text: "i"})
	for _, r := range "widget" {
		v.input(ctx, nil, tern.Key{Name: string(r), Text: string(r)})
	}
	if got := v.browseWrite.Values[1]; got != "widget" {
		t.Fatalf("insert typing = %q", got)
	}
}

func TestVimFilterEscapeLeavesEditing(t *testing.T) {
	ctx := context.Background()
	v := newViewer(Snapshot{VimMode: true})
	v.focus = 4
	v.filter, v.filterCursor = []rune("alb"), 3
	// The first Escape leaves insert mode; the second leaves the field.
	v.vimInsert = true
	v.input(ctx, nil, tern.Key{Name: "escape"})
	if v.focus != 4 || v.vimInsert {
		t.Fatalf("insert Escape left the filter: focus %d insert %t", v.focus, v.vimInsert)
	}
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "escape"}); !changed || v.focus != 1 {
		t.Fatalf("normal Escape: focus %d", v.focus)
	}
	if v.focusRequest == nil || *v.focusRequest != "" {
		t.Fatal("normal Escape did not blur the filter")
	}
	if string(v.filter) != "alb" {
		t.Fatalf("normal Escape cleared the filter: %q", string(v.filter))
	}
}

func TestVimBadgeFocusesTheFieldItSwitches(t *testing.T) {
	v := newViewer(Snapshot{VimMode: true})
	v.focus = 4
	v.input(context.Background(), nil, &tern.Action{Act: "toggle-vim"})
	if !v.vimInsert || v.focusRequest == nil || *v.focusRequest != nativeSchemaFilterID {
		t.Fatalf("badge insert: insert=%t request=%v", v.vimInsert, v.focusRequest)
	}
	v.focus, v.vimInsert, v.focusRequest = 5, false, nil
	v.input(context.Background(), nil, &tern.Action{Act: "toggle-vim"})
	if !v.vimInsert || v.focusRequest == nil || *v.focusRequest != "main.browse.filter-value" {
		t.Fatalf("badge insert on browse filter: insert=%t request=%v", v.vimInsert, v.focusRequest)
	}
}

func TestVimModeOffKeepsNativeEditing(t *testing.T) {
	v := newViewer(Snapshot{Statement: "select 1"})
	if editor := vimEditor(t, v); editor.Mode != "" {
		t.Fatalf("editor mode = %q, want native editing", editor.Mode)
	}
}

func TestVimNormalModePaneShortcuts(t *testing.T) {
	ctx := context.Background()
	v := newViewer(Snapshot{Statement: "select 1", VimMode: true, Chat: ChatSnapshot{Enabled: true}})
	defer v.stop()
	cases := []struct {
		key   string
		check func() bool
	}{
		{"1", func() bool { return v.focus == 1 && !v.results && !v.logView }},
		{"2", func() bool { return v.focus == 2 && v.results && !v.logView }},
		{"3", func() bool { return v.focus == 3 && v.logView && !v.results }},
		{"4", func() bool { return v.focus == 10 }},
	}
	for _, tc := range cases {
		v.focus, v.vimInsert = 0, false
		if changed, _ := v.input(ctx, nil, tern.Key{Name: tc.key, Text: tc.key}); !changed || !tc.check() {
			t.Fatalf("normal-mode %s: changed=%t focus=%d results=%t log=%t", tc.key, changed, v.focus, v.results, v.logView)
		}
	}
	// 0 stays a line-start motion, not a pane shortcut.
	v.focus, v.vimInsert, v.cursor = 0, false, 4
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "0", Text: "0"}); !changed || v.cursor != 0 {
		t.Fatalf("normal-mode 0: changed=%t cursor=%d", changed, v.cursor)
	}
}
