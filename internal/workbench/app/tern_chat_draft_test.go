package app

import (
	"context"
	"testing"

	"github.com/l3aro/perk-workbench/internal/ai"
	"github.com/l3aro/perk-workbench/internal/workbench/chat"
	"github.com/l3aro/perk-workbench/internal/workbench/ternview"
)

type nativeNewConversationHistory struct{ chat.History }

func (nativeNewConversationHistory) NewConversation(context.Context, string, string) (ai.Conversation, error) {
	return ai.Conversation{ID: "saved-conversation"}, nil
}

func TestNativeDraftFollowsAcceptedFreshConversation(t *testing.T) {
	m := nativeChatModel(t, fakeChatClient{})
	m.connectionID, m.ternActive.connectionID = "scope", "scope"
	m.chat.component.History = nativeNewConversationHistory{}
	m, _ = nativeChatAction(m, 7, ternview.ChatRequest{Action: "draft", Text: "first prompt"})
	m, _ = nativeChatAction(m, 7, ternview.ChatRequest{Action: "send", Text: "first prompt", RequestID: 11})
	if snapshot := m.ternChatSnapshot(); !snapshot.SendAccepted || snapshot.SendConversationID != "saved-conversation" {
		t.Fatalf("send acceptance: %+v", snapshot)
	}
	m, _ = nativeChatAction(m, 7, ternview.ChatRequest{Action: "draft", Text: "continued typing", RequestID: 11})
	m, _ = nativeChatAction(m, 7, ternview.ChatRequest{Action: "draft", Text: "new conversation draft"})
	snapshot := m.ternChatSnapshot()
	if snapshot.Drafts["saved-conversation"] != "continued typing" || snapshot.Drafts[""] != "new conversation draft" {
		t.Fatalf("drafts assigned to wrong conversations: %#v", snapshot.Drafts)
	}
	m.ternActive = &ternSessionState{id: 8, connectionID: "scope", ctx: context.Background()}
	snapshot = m.ternChatSnapshot()
	if snapshot.Drafts["saved-conversation"] != "continued typing" || snapshot.Drafts[""] != "new conversation draft" {
		t.Fatalf("drafts lost after reopening viewer: %#v", snapshot.Drafts)
	}
}
