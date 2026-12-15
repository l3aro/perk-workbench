package ternview

import (
	"context"
	"testing"

	"github.com/stencil-hq/tern-sdk/go/tern"
)

func completionTestViewer(draft string) *viewer {
	v := newViewer(Snapshot{Statement: draft, CompletionWords: []string{"SELECT", "SET", "FROM", "WHERE"}})
	v.focus = 0
	v.draft = []rune(draft)
	v.cursor = len(v.draft)
	return v
}

func TestCompletionPopupOpensFiltersAndAccepts(t *testing.T) {
	v := completionTestViewer("SE")
	ctx := context.Background()
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "space", Ctrl: true}); !changed || !v.completionOpen {
		t.Fatalf("popup did not open: open=%t", v.completionOpen)
	}
	if len(v.completionItems) != 2 || v.completionItems[0] != "SELECT" {
		t.Fatalf("items = %#v", v.completionItems)
	}
	v.input(ctx, nil, tern.Key{Name: "down"})
	if v.completionIndex != 1 {
		t.Fatalf("index = %d", v.completionIndex)
	}
	v.input(ctx, nil, tern.Key{Name: "up"})
	v.input(ctx, nil, tern.Key{Name: "enter"})
	if string(v.draft) != "SELECT" || v.cursor != len("SELECT") {
		t.Fatalf("draft = %q cursor = %d", string(v.draft), v.cursor)
	}
	if v.completionOpen {
		t.Fatal("popup stayed open")
	}
}

func TestCompletionPopupClosesOnTyping(t *testing.T) {
	v := completionTestViewer("SE")
	ctx := context.Background()
	v.input(ctx, nil, tern.Key{Name: "space", Ctrl: true})
	if !v.completionOpen {
		t.Fatal("popup did not open")
	}
	v.input(ctx, nil, tern.Key{Name: "e", Text: "e"})
	if v.completionOpen {
		t.Fatal("typing kept the popup open")
	}
	if string(v.draft) != "SEe" {
		t.Fatalf("draft = %q", string(v.draft))
	}
}

func TestCompletionPopupEscapeOnlyCloses(t *testing.T) {
	v := completionTestViewer("SE")
	ctx := context.Background()
	v.input(ctx, nil, tern.Key{Name: "space", Ctrl: true})
	changed, _ := v.input(ctx, nil, tern.Key{Name: "escape"})
	if !changed || v.completionOpen || string(v.draft) != "SE" {
		t.Fatalf("changed=%t open=%t draft=%q", changed, v.completionOpen, string(v.draft))
	}
}
