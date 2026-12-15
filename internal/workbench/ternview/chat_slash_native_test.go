package ternview

import (
	"context"
	"testing"

	"github.com/stencil-hq/tern-sdk/go/tern"
	"github.com/stencil-hq/tern-sdk/go/tern/ui"
)

func TestNativeChatSlashMenuShowsFiltersSelectsAndAccepts(t *testing.T) {
	ctx := context.Background()
	var requests []ChatRequest
	callback := func(_ context.Context, request ChatRequest) { requests = append(requests, request) }
	chat := ChatSnapshot{Enabled: true, ActiveID: "conv"}
	v := newViewer(Snapshot{Chat: chat, ChatRequest: callback})
	v.openChat()
	if _, ok := v.chatSlashMenu(); ok {
		t.Fatal("slash menu is visible for an empty draft")
	}
	if changed, _ := v.input(ctx, nil, &tern.Edit{ID: "main.chat.input", Len: 0, Text: "/", Cursor: 1}); !changed {
		t.Fatal("typing slash did not update the draft")
	}
	menu, ok := v.chatSlashMenu()
	if !ok || menu.Role != "chat-slash-menu" {
		t.Fatalf("slash menu after / = %#v, want chat-slash-menu card", menu)
	}
	list := slashMenuList(t, menu)
	if len(list.Children) != 4 {
		t.Fatalf("slash commands = %d, want 4", len(list.Children))
	}
	for i, want := range []string{"/new", "/history", "/yolo", "/share"} {
		item, ok := list.Children[i].(ui.Item)
		if !ok {
			t.Fatalf("item %d type = %T", i, list.Children[i])
		}
		if got := item.Label.String(); got != want {
			t.Fatalf("command %d = %q, want %q", i, got, want)
		}
	}
	if list.Selected != "main.body.chat.slash.list.item-0" {
		t.Fatalf("initial selection = %q", list.Selected)
	}
	sawMenu := false
	walkChatNode(v.chatContent(), func(node tern.Node) {
		if node.Kind == tern.KindCard && node.Props["role"] == "chat-slash-menu" {
			sawMenu = true
		}
	})
	if !sawMenu {
		t.Fatal("chat content does not render the slash command card")
	}
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "down"}); !changed {
		t.Fatal("down did not move the slash selection")
	}
	if list := slashMenuList(t, mustSlashMenu(t, v)); list.Selected != "main.body.chat.slash.list.item-1" {
		t.Fatalf("selection after down = %q", list.Selected)
	}
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "up"}); !changed {
		t.Fatal("up did not move the slash selection")
	}

	if changed, _ := v.input(ctx, nil, &tern.Edit{ID: "main.chat.input", Len: 1, From: 1, To: 1, Text: "n", Cursor: 2}); !changed {
		t.Fatal("typing command prefix did not update the draft")
	}
	menu = mustSlashMenu(t, v)
	list = slashMenuList(t, menu)
	if len(list.Children) != 1 || list.Children[0].(ui.Item).Label.String() != "/new" {
		t.Fatalf("filtered commands = %#v, want only /new", list.Children)
	}
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "tab"}); !changed || string(v.chatDraft) != "/new" {
		t.Fatalf("Tab accepted draft = %q, changed=%t", string(v.chatDraft), changed)
	}
	if _, ok := v.chatSlashMenu(); ok {
		t.Fatal("slash menu stayed visible after accepting a command")
	}
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "enter"}); !changed {
		t.Fatal("Enter on accepted exact command was ignored")
	}
	sent := func() []ChatRequest {
		var out []ChatRequest
		for _, request := range requests {
			if request.Action == "send" {
				out = append(out, request)
			}
		}
		return out
	}
	if got := sent(); len(got) != 1 || got[0].Text != "/new" || got[0].ConversationID != "conv" {
		t.Fatalf("accepted command request = %#v", got)
	}
	requests = nil
	v.chatPendingID = 0

	// Editing the accepted command re-opens completion; Enter on an exact
	// command sends it, while Enter on a partial command only completes it.
	v.input(ctx, nil, &tern.Edit{ID: "main.chat.input", Len: 4, From: 4, To: 4, Text: "x", Cursor: 5})
	v.input(ctx, nil, &tern.Edit{ID: "main.chat.input", Len: 5, From: 4, To: 5, Text: "", Cursor: 4})
	if _, ok := v.chatSlashMenu(); !ok {
		t.Fatal("slash menu did not return after editing back to /new")
	}
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "enter"}); !changed {
		t.Fatal("Enter on exact command was ignored")
	}
	if got := sent(); len(got) != 1 || got[0].Text != "/new" || got[0].ConversationID != "conv" {
		t.Fatalf("exact command request = %#v", got)
	}

	// Escape closes the menu without leaving chat focus; clicking an item
	// accepts that command.
	v.chatDraft, v.chatCursor = nil, 0
	v.input(ctx, nil, &tern.Edit{ID: "main.chat.input", Text: "/", Cursor: 1})
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "escape"}); !changed || v.focus != 10 {
		t.Fatalf("Escape dismiss: changed=%t focus=%d", changed, v.focus)
	}
	if _, ok := v.chatSlashMenu(); ok {
		t.Fatal("slash menu stayed visible after Escape")
	}
	v.input(ctx, nil, &tern.Edit{ID: "main.chat.input", Len: 1, From: 0, To: 1, Text: "/", Cursor: 1})
	if changed, _ := v.input(ctx, nil, &tern.Select{
		ID:   "main.body.chat.slash.list",
		Item: "main.body.chat.slash.list.item-1",
	}); !changed || string(v.chatDraft) != "/history" {
		t.Fatalf("pointer select draft = %q, changed=%t", string(v.chatDraft), changed)
	}
	if _, ok := v.chatSlashMenu(); ok {
		t.Fatal("slash menu stayed visible after pointer select")
	}

}

func TestNativeChatSlashYoloArguments(t *testing.T) {
	ctx := context.Background()
	var requests []ChatRequest
	callback := func(_ context.Context, request ChatRequest) { requests = append(requests, request) }
	v := newViewer(Snapshot{Chat: ChatSnapshot{Enabled: true, ActiveID: "conv"}, ChatRequest: callback})
	v.openChat()
	v.input(ctx, nil, &tern.Edit{ID: "main.chat.input", Len: 0, Text: "/", Cursor: 1})
	v.input(ctx, nil, &tern.Edit{ID: "main.chat.input", Len: 1, From: 1, To: 1, Text: "yolo", Cursor: 5})
	list := slashMenuList(t, mustSlashMenu(t, v))
	if len(list.Children) != 1 || list.Children[0].(ui.Item).Label.String() != "/yolo" {
		t.Fatalf("filtered yolo command = %#v", list.Children)
	}
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "enter"}); !changed || string(v.chatDraft) != "/yolo " {
		t.Fatalf("Enter on /yolo draft = %q, changed=%t", string(v.chatDraft), changed)
	}
	list = slashMenuList(t, mustSlashMenu(t, v))
	if len(list.Children) != 2 || list.Children[0].(ui.Item).Label.String() != "/yolo on" || list.Children[1].(ui.Item).Label.String() != "/yolo off" {
		t.Fatalf("yolo arguments = %#v", list.Children)
	}
	v.input(ctx, nil, tern.Key{Name: "down"})
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "tab"}); !changed || string(v.chatDraft) != "/yolo off" {
		t.Fatalf("Tab selected argument draft = %q, changed=%t", string(v.chatDraft), changed)
	}
	if _, ok := v.chatSlashMenu(); ok {
		t.Fatal("slash menu stayed visible after accepting /yolo off")
	}
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "enter"}); !changed {
		t.Fatal("Enter on accepted /yolo off was ignored")
	}
	sentOff := false
	for _, request := range requests {
		if request.Action != "send" {
			continue
		}
		sentOff = true
		if request.Text != "/yolo off" {
			t.Fatalf("sent text = %q, want /yolo off", request.Text)
		}
	}
	if !sentOff {
		t.Fatal("Enter on /yolo off sent no request")
	}
	v.chatPendingID = 0
	v.input(ctx, nil, &tern.Edit{ID: "main.chat.input", Len: len("/yolo off"), From: 0, To: len("/yolo off"), Text: "/yolo o", Cursor: 7})
	list = slashMenuList(t, mustSlashMenu(t, v))
	if len(list.Children) != 2 {
		t.Fatalf("partial argument filter = %#v, want on and off", list.Children)
	}
	v.input(ctx, nil, &tern.Edit{ID: "main.chat.input", Len: 7, From: 7, To: 7, Text: "n", Cursor: 8})
	list = slashMenuList(t, mustSlashMenu(t, v))
	if len(list.Children) != 1 || list.Children[0].(ui.Item).Label.String() != "/yolo on" {
		t.Fatalf("exact argument filter = %#v, want /yolo on", list.Children)
	}
}

func TestNativeChatSlashShareArguments(t *testing.T) {
	ctx := context.Background()
	var requests []ChatRequest
	callback := func(_ context.Context, request ChatRequest) { requests = append(requests, request) }
	v := newViewer(Snapshot{Chat: ChatSnapshot{Enabled: true, ActiveID: "conv"}, ChatRequest: callback})
	v.openChat()
	v.input(ctx, nil, &tern.Edit{ID: "main.chat.input", Len: 0, Text: "/", Cursor: 1})
	v.input(ctx, nil, &tern.Edit{ID: "main.chat.input", Len: 1, From: 1, To: 1, Text: "share", Cursor: 6})
	list := slashMenuList(t, mustSlashMenu(t, v))
	if len(list.Children) != 1 || list.Children[0].(ui.Item).Label.String() != "/share" {
		t.Fatalf("filtered share command = %#v", list.Children)
	}
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "enter"}); !changed || string(v.chatDraft) != "/share " {
		t.Fatalf("Enter on /share draft = %q, changed=%t", string(v.chatDraft), changed)
	}
	list = slashMenuList(t, mustSlashMenu(t, v))
	if len(list.Children) != 2 || list.Children[0].(ui.Item).Label.String() != "/share on" || list.Children[1].(ui.Item).Label.String() != "/share off" {
		t.Fatalf("share arguments = %#v", list.Children)
	}
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "tab"}); !changed || string(v.chatDraft) != "/share on" {
		t.Fatalf("Tab selected share argument draft = %q, changed=%t", string(v.chatDraft), changed)
	}
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "enter"}); !changed {
		t.Fatal("Enter on accepted /share on was ignored")
	}
	sentOn := false
	for _, request := range requests {
		if request.Action != "send" {
			continue
		}
		sentOn = true
		if request.Text != "/share on" {
			t.Fatalf("sent text = %q, want /share on", request.Text)
		}
	}
	if !sentOn {
		t.Fatal("Enter on /share on sent no request")
	}
}

func mustSlashMenu(t *testing.T, v *viewer) ui.Card {
	t.Helper()
	menu, ok := v.chatSlashMenu()
	if !ok {
		t.Fatal("slash menu is not visible")
	}
	return menu
}

func slashMenuList(t *testing.T, menu ui.Card) ui.List {
	t.Helper()
	if len(menu.Children) != 1 {
		t.Fatalf("slash menu children = %d, want 1", len(menu.Children))
	}
	list, ok := menu.Children[0].(ui.List)
	if !ok {
		t.Fatalf("slash menu child = %T, want ui.List", menu.Children[0])
	}
	return list
}
