package ternview

import (
	"context"
	"testing"

	"github.com/stencil-hq/tern-sdk/go/tern"
	"github.com/stencil-hq/tern-sdk/go/tern/ui"
)

func TestChatActionsSendRequests(t *testing.T) {
	requests := make(chan ChatRequest, 4)
	v := newViewer(Snapshot{Chat: ChatSnapshot{Enabled: true, ActiveID: "conv"}, ChatRequest: func(_ context.Context, request ChatRequest) { requests <- request }})
	v.chatView, v.focus = true, 11
	v.chatControls()
	v.chatControl = "main.chat.apply-sql"
	ctx := context.Background()
	if !v.chatKey(ctx, tern.Key{Name: "enter"}) {
		t.Fatal("apply SQL control ignored")
	}
	if request := <-requests; request.Action != "apply-sql" {
		t.Fatalf("request = %#v", request)
	}
	v.chatKey(ctx, tern.Key{Name: "l", Ctrl: true})
	if request := <-requests; request.Action != "clear" {
		t.Fatalf("request = %#v", request)
	}
	v.chatKey(ctx, tern.Key{Name: "d", Ctrl: true})
	if request := <-requests; request.Action != "delete" || request.ID != "conv" {
		t.Fatalf("request = %#v", request)
	}
}

func walkChatNode(element tern.Element, fn func(tern.Node)) {
	node := element.Node()
	fn(node)
	for _, child := range node.Children {
		walkChatNode(child, fn)
	}
	for _, slot := range node.Slots {
		walkChatNode(slot, fn)
	}
}

func TestChatViewUsesNativeMessagesAndMarkdown(t *testing.T) {
	v := newViewer(Snapshot{Chat: ChatSnapshot{
		Enabled: true,
		Messages: []ChatMessage{
			{Role: "user", Content: "hello **world**"},
			{Role: "assistant", Content: "## Result\n\n| a | b |\n| - | - |\n| 1 | 2 |"},
		},
	}})
	v.openChat()
	var messages []tern.Node
	var markdown []string
	walkChatNode(v.chatContent(), func(node tern.Node) {
		switch node.Kind {
		case tern.KindMessage:
			messages = append(messages, node)
		case tern.KindMd:
			if text, ok := node.Props["text"].(string); ok {
				markdown = append(markdown, text)
			}
		}
	})
	if len(messages) != 2 {
		t.Fatalf("messages = %d, want 2", len(messages))
	}
	if messages[0].Props["side"] != string(ui.MessageEnd) || messages[1].Props["side"] != string(ui.MessageStart) {
		t.Fatalf("message sides = %#v / %#v", messages[0].Props["side"], messages[1].Props["side"])
	}
	if len(markdown) != 2 || markdown[0] != "hello **world**" || markdown[1] != "## Result\n\n| a | b |\n| - | - |\n| 1 | 2 |" {
		t.Fatalf("markdown = %#v", markdown)
	}
}

func TestChatViewRendersLiveMarkdownToolAndSpinner(t *testing.T) {
	v := newViewer(Snapshot{Chat: ChatSnapshot{
		Enabled:      true,
		Busy:         true,
		Streaming:    "working on it",
		ToolActivity: "Using database tools",
	}})
	v.openChat()
	var sawStream, sawTool, sawSpinner bool
	walkChatNode(v.chatContent(), func(node tern.Node) {
		switch node.Kind {
		case tern.KindMd:
			if node.Props["text"] == "working on it" && node.Props["stream"] == true {
				sawStream = true
			}
		case tern.KindTool:
			if node.Props["title"] == "Using database tools" && node.Props["status"] == string(ui.Running) {
				sawTool = true
			}
		case tern.KindSpinner:
			sawSpinner = true
		}
	})
	if !sawStream || !sawTool {
		t.Fatalf("live rendering missing: stream=%t tool=%t", sawStream, sawTool)
	}
	if sawSpinner {
		t.Fatal("spinner should wait until streaming and tool activity are empty")
	}
	v.updateSnapshot(Snapshot{Chat: ChatSnapshot{Enabled: true, Busy: true}})
	sawSpinner = false
	walkChatNode(v.chatContent(), func(node tern.Node) {
		if node.Kind == tern.KindSpinner {
			sawSpinner = true
		}
	})
	if !sawSpinner {
		t.Fatal("busy chat without output did not show a spinner")
	}
}

func TestChatEmptySuggestionFillsDraft(t *testing.T) {
	ctx := context.Background()
	var requests []ChatRequest
	callback := func(_ context.Context, request ChatRequest) { requests = append(requests, request) }
	v := newViewer(Snapshot{Chat: ChatSnapshot{Enabled: true, ActiveID: "conv"}, ChatRequest: callback})
	v.openChat()
	var suggestions bool
	walkChatNode(v.chatContent(), func(node tern.Node) {
		if node.Kind == tern.KindSuggestions {
			suggestions = true
		}
	})
	if !suggestions {
		t.Fatal("empty chat has no suggestions")
	}
	if changed, _ := v.input(ctx, nil, &tern.Activate{ID: "main.chat.suggestions", Item: "show-tables"}); !changed {
		t.Fatal("suggestion activation ignored")
	}
	if string(v.chatDraft) != "Show all tables" || v.chatCursor != len(v.chatDraft) || v.focus != 10 {
		t.Fatalf("draft = %q, cursor = %d, focus = %d", string(v.chatDraft), v.chatCursor, v.focus)
	}
	if len(requests) != 1 || requests[0].Action != "draft" || requests[0].Text != "Show all tables" {
		t.Fatalf("draft requests = %#v", requests)
	}
}
