package ternview

import (
	"context"
	"strings"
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

func TestChatMarkdownStylesCodeAndBold(t *testing.T) {
	nodes := renderChatMarkdown("## Result\n\nUse `SELECT` and **carefully**:\n\n```sql\nSELECT 1\n```\n")
	var sawStrong, sawCode bool
	for _, node := range nodes {
		text, ok := node.(ui.Text)
		if !ok {
			continue
		}
		for _, span := range text.Spans {
			if span.S == "strong" && strings.Contains(span.T, "Result") {
				sawStrong = true
			}
			if span.S == "code" && (strings.Contains(span.T, "SELECT") || strings.Contains(span.T, "carefully")) {
				sawCode = true
			}
		}
	}
	if !sawStrong || !sawCode {
		t.Fatalf("markdown styles missing: strong=%t code=%t nodes=%#v", sawStrong, sawCode, nodes)
	}
}
