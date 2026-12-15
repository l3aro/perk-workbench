package ternview

import (
	"context"
	"testing"

	"github.com/stencil-hq/tern-sdk/go/tern"
	"github.com/stencil-hq/tern-sdk/go/tern/ui"
)

func TestNativeChatDefaultsToRightDock(t *testing.T) {
	v := newViewer(Snapshot{
		Schema: []SchemaItem{{Name: "orders", Kind: "table"}},
		Chat:   ChatSnapshot{Enabled: true, ActiveID: "conv"},
	})
	if v.chatView || !v.chatDockVisible() {
		t.Fatalf("chat layout = fullscreen:%t dock:%t, want docked default", v.chatView, v.chatDockVisible())
	}
	if tabs := v.viewTabs(); len(tabs.Items) == 0 {
		t.Fatal("workspace tabs missing")
	} else {
		for _, tab := range tabs.Items {
			if tab.ID == "chat" {
				t.Fatalf("assistant is still a workspace tab: %#v", tabs.Items)
			}
		}
	}
	main, ok := v.view().Main.(tern.Nodes)
	if !ok || len(main) < 2 {
		t.Fatal("main view missing body")
	}
	body, ok := main[1].(ui.Split)
	if !ok || body.Dir != ui.SplitRow || len(body.Children) != 3 {
		t.Fatalf("body split = %#v, want sidebar, workspace and chat panes", body)
	}
	chat, ok := body.Children[2].(ui.Col)
	if !ok || chat.Key != "chat" || chat.Role != "chat" {
		t.Fatalf("right pane = %#v, want chat dock", body.Children[2])
	}
	v.openChat()
	if v.focus != 10 || v.chatView {
		t.Fatalf("focus = %d fullscreen = %t, want docked chat focus", v.focus, v.chatView)
	}
	if got := v.focusTarget(); got != "main.body.chat.composer.body.input" {
		t.Fatalf("dock focus target = %q", got)
	}
	if v.focusRequest == nil || *v.focusRequest != v.focusTarget() {
		t.Fatalf("dock focus request = %v, want %q", v.focusRequest, v.focusTarget())
	}
	var variant ui.SuggestionsVariant
	walkChatNode(v.chatContent(), func(node tern.Node) {
		if node.Kind == tern.KindSuggestions {
			if raw, ok := node.Props["variant"].(string); ok {
				variant = ui.SuggestionsVariant(raw)
			}
		}
	})
	if variant != ui.SuggestRows {
		t.Fatalf("dock suggestions variant = %q, want rows", variant)
	}

	v.updateSnapshot(Snapshot{Chat: ChatSnapshot{}})
	if v.chatView || v.chatHidden || v.chatDockVisible() || v.focus != 0 {
		t.Fatalf("disabled chat state = fullscreen:%t hidden:%t focus:%d", v.chatView, v.chatHidden, v.focus)
	}
	body, ok = v.view().Main.(tern.Nodes)[1].(ui.Split)
	if !ok || len(body.Children) != 2 {
		t.Fatalf("body split after disabling chat = %#v, want two panes", body)
	}
}

func TestNativeChatDockToggleAndFullscreen(t *testing.T) {
	ctx := context.Background()
	callback := func(context.Context, ChatRequest) {}
	v := newViewer(Snapshot{Chat: ChatSnapshot{Enabled: true, ActiveID: "conv"}, ChatRequest: callback})
	v.focus = 1
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "4", Text: "4"}); !changed || v.focus != 10 || v.chatView || !v.chatDockVisible() {
		t.Fatalf("focus assistant: changed=%t focus=%d fullscreen=%t dock=%t", changed, v.focus, v.chatView, v.chatDockVisible())
	}
	if v.focusRequest == nil || *v.focusRequest != "main.body.chat.composer.body.input" {
		t.Fatalf("dock focus request = %v", v.focusRequest)
	}

	if changed, _ := v.input(ctx, nil, tern.Key{Name: "g", Ctrl: true}); !changed || !v.chatHidden || v.focus != 0 || !chatFocusReturned(10, v.focus) {
		t.Fatalf("hide dock: changed=%t hidden=%t focus=%d", changed, v.chatHidden, v.focus)
	}
	hiddenBody := v.view().Main.(tern.Nodes)[1].(ui.Split)
	if len(hiddenBody.Children) != 2 {
		t.Fatalf("hidden dock body panes = %d, want 2", len(hiddenBody.Children))
	}
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "g", Ctrl: true}); !changed || v.chatHidden || v.focus != 0 {
		t.Fatalf("show dock: changed=%t hidden=%t focus=%d", changed, v.chatHidden, v.focus)
	}
	if shownBody := v.view().Main.(tern.Nodes)[1].(ui.Split); len(shownBody.Children) != 3 {
		t.Fatalf("shown dock body panes = %d, want 3", len(shownBody.Children))
	}

	v.openChat()
	if changed, _ := v.input(ctx, nil, &tern.Action{ID: "main.chat.fullscreen"}); !changed || !v.chatView {
		t.Fatalf("fullscreen action: changed=%t fullscreen=%t", changed, v.chatView)
	}
	if v.focusRequest == nil || *v.focusRequest != "main.chat.composer.body.input" {
		t.Fatalf("fullscreen focus request = %v", v.focusRequest)
	}
	main := v.view().Main.(tern.Nodes)
	if len(main) != 2 {
		t.Fatalf("fullscreen main nodes = %d, want header and chat", len(main))
	}
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "escape"}); !changed || v.chatView || v.focus != 0 || !v.chatDockVisible() {
		t.Fatalf("escape fullscreen: changed=%t fullscreen=%t focus=%d dock=%t", changed, v.chatView, v.focus, v.chatDockVisible())
	}

	v.openChat()
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "tab"}); !changed || v.focus != 1 {
		t.Fatalf("Tab from chat dock = focus %d, want pane 1", v.focus)
	}
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "tab", Shift: true}); !changed || v.focus != 10 || !v.chatDockVisible() {
		t.Fatalf("Shift+Tab from pane 1 = focus %d dock=%t, want chat pane 4", v.focus, v.chatDockVisible())
	}

	v.toggleChatFullscreen()
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "tab"}); !changed || v.focus != 11 || v.chatControl != "main.chat.new" {
		t.Fatalf("fullscreen chat controls focus = %d %q", v.focus, v.chatControl)
	}
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "f", Text: "f"}); !changed || v.chatView {
		t.Fatalf("controls f did not leave fullscreen: changed=%t fullscreen=%t", changed, v.chatView)
	}
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "f", Text: "f"}); !changed || !v.chatView {
		t.Fatalf("controls f did not enter fullscreen: changed=%t fullscreen=%t", changed, v.chatView)
	}
}

func TestTabCycleIncludesDockedAssistantPane(t *testing.T) {
	ctx := context.Background()
	v := newViewer(Snapshot{Chat: ChatSnapshot{Enabled: true}})
	v.focus = 1
	for _, want := range []int{2, 3, 10, 1} {
		if changed, _ := v.input(ctx, nil, tern.Key{Name: "tab"}); !changed || v.focus != want {
			t.Fatalf("Tab from focus %d = %d, want %d", v.focus, v.focus, want)
		}
	}
	v.focus = 1
	for _, want := range []int{10, 3, 2, 1} {
		if changed, _ := v.input(ctx, nil, tern.Key{Name: "tab", Shift: true}); !changed || v.focus != want {
			t.Fatalf("Shift+Tab = %d, want %d", v.focus, want)
		}
	}
	v.toggleChat()
	v.focus = 1
	for _, want := range []int{2, 3, 1} {
		if changed, _ := v.input(ctx, nil, tern.Key{Name: "tab"}); !changed || v.focus != want {
			t.Fatalf("Tab with chat hidden = %d, want %d", v.focus, want)
		}
	}
}
