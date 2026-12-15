package ternview

import (
	"context"
	"strings"
	"testing"

	"github.com/stencil-hq/tern-sdk/go/tern"
	"github.com/stencil-hq/tern-sdk/go/tern/ui"
)

func TestChatConfigSavesProviderRequest(t *testing.T) {
	requests := make(chan ChatRequest, 1)
	v := newViewer(Snapshot{Chat: ChatSnapshot{Enabled: true}, ChatRequest: func(_ context.Context, request ChatRequest) { requests <- request }})
	if !v.openChatConfig() {
		t.Fatal("config form did not open")
	}
	v.chatConfig.values = []string{"openai", "OpenAI", "openai", "https://api.example/v1", "env:KEY", "m1, m2", "m1"}
	v.chatConfigInput(context.Background(), tern.Key{Name: "enter"})
	request := <-requests
	if request.Action != "configure-ai" || request.AI == nil {
		t.Fatalf("request = %#v", request)
	}
	config := *request.AI
	if config.ID != "openai" || config.BaseURL != "https://api.example/v1" || config.Models != "m1, m2" || config.Model != "m1" {
		t.Fatalf("config = %#v", config)
	}
	if v.chatConfig != nil {
		t.Fatal("config form stayed open")
	}
}

func TestChatConfigRequiresModels(t *testing.T) {
	v := newViewer(Snapshot{Chat: ChatSnapshot{Enabled: true}, ChatRequest: func(context.Context, ChatRequest) {}})
	v.openChatConfig()
	v.chatConfig.values = []string{"openai", "OpenAI", "openai", "https://api.example/v1", "env:KEY", "", ""}
	v.chatConfigInput(context.Background(), tern.Key{Name: "enter"})
	if v.chatConfig == nil || v.chatConfig.err == "" {
		t.Fatal("missing models did not keep the form with an error")
	}
}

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
