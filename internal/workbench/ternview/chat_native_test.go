package ternview

import (
	"context"
	"fmt"
	"testing"

	"github.com/stencil-hq/tern-sdk/go/tern"
)

func TestNativeChatDraftAndRequests(t *testing.T) {
	ctx := context.Background()
	var requests []ChatRequest
	callback := func(_ context.Context, request ChatRequest) { requests = append(requests, request) }
	v := newViewer(Snapshot{Revision: 1, Statement: "select 1", Chat: ChatSnapshot{Enabled: true}, ChatRequest: callback})
	v.openChat()
	v.input(ctx, nil, tern.Key{Name: "paste", Text: "hello"})
	v.updateSnapshot(Snapshot{Revision: 2, Statement: "other", Chat: ChatSnapshot{Enabled: true, Streaming: "thinking"}, ChatRequest: callback})
	if string(v.draft) != "select 1" || string(v.chatDraft) != "hello" || v.focus != 10 || v.chatView || !v.chatDockVisible() {
		t.Fatal("live update interrupted a draft or focus")
	}
	v.input(ctx, nil, tern.Key{Name: "enter", Ctrl: true})
	if len(requests) != 2 || requests[0].Action != "draft" || requests[1].Action != "send" || requests[1].Text != "hello" || string(v.chatDraft) != "hello" {
		t.Fatalf("send: %#v", requests)
	}
	v.updateSnapshot(Snapshot{Revision: 3, Chat: ChatSnapshot{Enabled: true, Busy: true, SendRequestID: requests[1].RequestID, SendAccepted: true}, ChatRequest: callback})
	if len(v.chatDraft) != 0 {
		t.Fatal("accepted message did not clear draft")
	}
	v.input(ctx, nil, tern.Key{Name: "c", Ctrl: true})
	if len(requests) != 3 || requests[2].Action != "cancel" {
		t.Fatalf("cancel: %#v", requests)
	}
	v.input(ctx, nil, tern.Key{Name: "escape"})
	if v.chatView || v.focus != 0 || string(v.draft) != "select 1" {
		t.Fatal("return lost query draft")
	}
}

func TestNativeChatRejectsStaleAndRepeatedApproval(t *testing.T) {
	ctx := context.Background()
	var requests []ChatRequest
	callback := func(_ context.Context, request ChatRequest) { requests = append(requests, request) }
	v := newViewer(Snapshot{Revision: 1, Chat: ChatSnapshot{Enabled: true, Approval: &ChatApproval{ID: "first", Statement: "delete from a"}}, ChatRequest: callback})
	v.openChat()
	old := fmt.Sprintf("layer.chat-confirm-%d.foot.accept", v.chatApprovalGeneration)
	v.updateSnapshot(Snapshot{Revision: 2, Chat: ChatSnapshot{Enabled: true, Approval: &ChatApproval{ID: "second", Statement: "delete from b"}}, ChatRequest: callback})
	if changed, _ := v.input(ctx, nil, &tern.Action{ID: old}); changed || len(requests) != 0 {
		t.Fatal("stale approval accepted")
	}
	current := fmt.Sprintf("layer.chat-confirm-%d.foot.cancel", v.chatApprovalGeneration)
	v.input(ctx, nil, &tern.Action{ID: current})
	v.input(ctx, nil, &tern.Action{ID: current})
	if len(requests) != 1 || requests[0].Action != "reject" || requests[0].ID != "second" {
		t.Fatalf("approval requests: %#v", requests)
	}
	v.updateSnapshot(Snapshot{Revision: 3, Chat: ChatSnapshot{Enabled: true, Approval: &ChatApproval{ID: "second", Statement: "delete from b"}}, ChatRequest: callback})
	v.input(ctx, nil, &tern.Action{ID: fmt.Sprintf("layer.chat-confirm-%d.foot.accept", v.chatApprovalGeneration)})
	if len(requests) != 1 {
		t.Fatal("approval repeated after update")
	}
}

func TestNativeChatRestoresDelayedDraftWithoutOverwritingEdits(t *testing.T) {
	ctx := context.Background()
	callback := func(context.Context, ChatRequest) {}
	chat := ChatSnapshot{Enabled: true, ActiveID: "conversation"}
	v := newViewer(Snapshot{Chat: chat, ChatRequest: callback})
	v.openChat()
	chat.Drafts = map[string]string{"conversation": "saved"}
	v.updateSnapshot(Snapshot{Chat: chat, ChatRequest: callback})
	if string(v.chatDraft) != "saved" {
		t.Fatal("late saved draft was not restored")
	}
	v.input(ctx, nil, tern.Key{Name: "paste", Text: " edit"})
	chat.Drafts["conversation"] = "stale"
	v.updateSnapshot(Snapshot{Chat: chat, ChatRequest: callback})
	if string(v.chatDraft) != "saved edit" {
		t.Fatal("snapshot overwrote a local edit")
	}
	reopened := newViewer(Snapshot{Chat: ChatSnapshot{Enabled: true, ActiveID: "conversation", Drafts: map[string]string{"conversation": "saved edit"}}})
	if string(reopened.chatDraft) != "saved edit" {
		t.Fatal("reopened conversation did not restore draft")
	}
}

func TestNativeChatPreservesFreshDraftEditedBackToSubmittedText(t *testing.T) {
	ctx := context.Background()
	var requests []ChatRequest
	callback := func(_ context.Context, r ChatRequest) { requests = append(requests, r) }
	chat := ChatSnapshot{Enabled: true}
	v := newViewer(Snapshot{Chat: chat, ChatRequest: callback})
	v.openChat()
	v.input(ctx, nil, tern.Key{Name: "paste", Text: "first"})
	v.input(ctx, nil, tern.Key{Name: "enter", Ctrl: true})
	send := requests[len(requests)-1]
	v.input(ctx, nil, tern.Key{Name: "paste", Text: "!"})
	v.input(ctx, nil, tern.Key{Name: "backspace"})
	if string(v.chatDraft) != "first" || requests[len(requests)-1].RequestID != send.RequestID {
		t.Fatal("edit did not return to the submitted text")
	}
	chat.ActiveID = "created"
	chat.SendRequestID, chat.SendAccepted, chat.SendConversationID = send.RequestID, true, "created"
	v.updateSnapshot(Snapshot{Chat: chat, ChatRequest: callback})
	if string(v.chatDraft) != "first" || v.chatDrafts["created"] != "first" {
		t.Fatalf("edited draft lost: %q", string(v.chatDraft))
	}
}

func TestNativeChatPreservesFreshDraftEditedDuringSend(t *testing.T) {
	ctx := context.Background()
	var requests []ChatRequest
	callback := func(_ context.Context, r ChatRequest) { requests = append(requests, r) }
	chat := ChatSnapshot{Enabled: true}
	v := newViewer(Snapshot{Chat: chat, ChatRequest: callback})
	v.openChat()
	v.input(ctx, nil, tern.Key{Name: "paste", Text: "first"})
	v.input(ctx, nil, tern.Key{Name: "enter", Ctrl: true})
	send := requests[len(requests)-1]
	v.input(ctx, nil, tern.Key{Name: "paste", Text: " next"})
	edit := requests[len(requests)-1]
	if edit.Action != "draft" || edit.RequestID != send.RequestID {
		t.Fatalf("pending edit missing send identity: %#v", edit)
	}
	chat.ActiveID = "created"
	chat.SendRequestID, chat.SendAccepted, chat.SendConversationID = send.RequestID, true, "created"
	v.updateSnapshot(Snapshot{Chat: chat, ChatRequest: callback})
	if string(v.chatDraft) != "first next" || v.chatDrafts["created"] != "first next" {
		t.Fatalf("post-send draft lost: %q", string(v.chatDraft))
	}
}

func TestNativeChatControlFocusReturnsToQueryWhenDisabled(t *testing.T) {
	v := newViewer(Snapshot{Chat: ChatSnapshot{Enabled: true}})
	v.openChat()
	v.focus = 11
	oldFocus := v.focus
	v.updateSnapshot(Snapshot{})
	if v.chatView || v.focus != 0 || !chatFocusReturned(oldFocus, v.focus) {
		t.Fatal("query editor focus was not restored")
	}
}

func TestNativeChatWaitsForSwitchAcknowledgment(t *testing.T) {
	ctx := context.Background()
	var requests []ChatRequest
	callback := func(_ context.Context, r ChatRequest) { requests = append(requests, r) }
	chat := ChatSnapshot{Enabled: true, ActiveID: "a", Drafts: map[string]string{"a": "message"}, Conversations: []ChatConversation{{ID: "b", Title: "B"}}}
	v := newViewer(Snapshot{Chat: chat, ChatRequest: callback})
	v.openChat()
	v.input(ctx, nil, &tern.Edit{ID: "main.chat.input", Len: 7, From: 0, To: 7, Text: "/resume", Cursor: 7})
	v.input(ctx, nil, tern.Key{Name: "enter"})
	if !v.chatResumeOpen {
		t.Fatal("/resume did not open the conversation picker")
	}
	v.input(ctx, nil, tern.Key{Name: "enter"})
	sendCount := func() int {
		count := 0
		for _, r := range requests {
			if r.Action == "send" {
				count++
			}
		}
		return count
	}
	if len(requests) == 0 {
		t.Fatal("resume selection sent no request")
	}
	request := requests[len(requests)-1]
	if request.Action != "select" || request.ID != "b" {
		t.Fatalf("resume request = %#v, want select of b", request)
	}
	v.input(ctx, nil, tern.Key{Name: "enter", Ctrl: true})
	if sendCount() != 0 {
		t.Fatal("sent before switch completed")
	}
	chat.SwitchRequestID, chat.SwitchError = request.RequestID, "not found"
	v.updateSnapshot(Snapshot{Chat: chat, ChatRequest: callback})
	v.input(ctx, nil, tern.Key{Name: "paste", Text: "retry"})
	v.input(ctx, nil, tern.Key{Name: "enter", Ctrl: true})
	if sendCount() != 1 || requests[len(requests)-1].Action != "send" || requests[len(requests)-1].ConversationID != "a" {
		t.Fatalf("switch failure did not restore sending: %#v", requests)
	}
}

func TestNativeChatResumeModalPicksSavedConversation(t *testing.T) {
	ctx := context.Background()
	var requests []ChatRequest
	callback := func(_ context.Context, request ChatRequest) { requests = append(requests, request) }
	chat := ChatSnapshot{
		Enabled:  true,
		ActiveID: "a",
		Conversations: []ChatConversation{
			{ID: "a", Title: "Alpha"},
			{ID: "b", Title: "Beta", Busy: true},
			{ID: "c", Title: "Gamma"},
		},
	}
	v := newViewer(Snapshot{Chat: chat, ChatRequest: callback})
	v.openChat()
	walkChatNode(v.chatContent(), func(node tern.Node) {
		if node.Props["role"] == "chat-conversations" {
			t.Fatal("inline conversations row is still rendered")
		}
	})

	v.input(ctx, nil, &tern.Edit{ID: "main.chat.input", Len: 0, Text: "/resume", Cursor: 7})
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "enter"}); !changed {
		t.Fatal("Enter on /resume was ignored")
	}
	if !v.chatResumeOpen || string(v.chatDraft) != "" {
		t.Fatalf("resume modal open=%t draft=%q", v.chatResumeOpen, string(v.chatDraft))
	}
	for _, request := range requests {
		if request.Action == "send" {
			t.Fatalf("/resume sent a chat message: %#v", request)
		}
	}
	overlay, ok := modalOverlay(v.view().Layer)
	if !ok || !overlay.Modal || overlay.Common.Key != "chat-resume" {
		t.Fatalf("resume layer = %#v", v.view().Layer)
	}
	if v.chatResumeIndex() != 0 {
		t.Fatalf("initial resume selection = %d, want active conversation", v.chatResumeIndex())
	}
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "down"}); !changed || v.chatResumeID != "b" {
		t.Fatalf("down selection = %q, changed=%t", v.chatResumeID, changed)
	}
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "home"}); !changed || v.chatResumeID != "a" {
		t.Fatalf("home selection = %q, changed=%t", v.chatResumeID, changed)
	}
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "escape"}); !changed || v.chatResumeOpen {
		t.Fatalf("Escape did not close resume modal: changed=%t open=%t", changed, v.chatResumeOpen)
	}
	for _, request := range requests {
		if request.Action == "select" {
			t.Fatalf("cancelled resume selected a conversation: %#v", request)
		}
	}

	v.input(ctx, nil, &tern.Edit{ID: "main.chat.input", Len: 0, Text: "/resume", Cursor: 7})
	v.input(ctx, nil, tern.Key{Name: "enter"})
	v.input(ctx, nil, &tern.Select{
		ID:   "layer.chat-resume.list",
		Item: fmt.Sprintf("layer.chat-resume.list.%s", logActionKey("item", v.chatGeneration, 2)),
	})
	if v.chatResumeID != "c" || !v.chatResumeOpen {
		t.Fatalf("pointer selection = %q open=%t, want c open", v.chatResumeID, v.chatResumeOpen)
	}
	if changed, _ := v.input(ctx, nil, &tern.Action{ID: "layer.chat-resume.foot.resume"}); !changed || v.chatResumeOpen {
		t.Fatalf("resume button changed=%t open=%t", changed, v.chatResumeOpen)
	}
	var selected *ChatRequest
	for i := range requests {
		if requests[i].Action == "select" {
			selected = &requests[i]
		}
	}
	if selected == nil || selected.ID != "c" {
		t.Fatalf("resume selection = %#v, want c", selected)
	}

	// Selecting the active conversation closes the modal without a request.
	requests = nil
	v.input(ctx, nil, &tern.Edit{ID: "main.chat.input", Len: 0, Text: "/resume", Cursor: 7})
	v.input(ctx, nil, tern.Key{Name: "enter"})
	v.input(ctx, nil, tern.Key{Name: "enter"})
	if v.chatResumeOpen {
		t.Fatal("resuming the active conversation left the modal open")
	}
	for _, request := range requests {
		if request.Action == "select" {
			t.Fatalf("active conversation selected again: %#v", request)
		}
	}
}

func TestNativeChatApprovalInvalidatesChangedContentAndTarget(t *testing.T) {
	ctx := context.Background()
	var requests []ChatRequest
	callback := func(_ context.Context, r ChatRequest) { requests = append(requests, r) }
	base := ChatSnapshot{Enabled: true, ActiveID: "one", Approval: &ChatApproval{ID: "same", Statement: "delete from a", Target: "database A"}}
	v := newViewer(Snapshot{Chat: base, ChatRequest: callback})
	v.openChat()
	old := fmt.Sprintf("layer.chat-confirm-%d.foot.accept", v.chatApprovalGeneration)
	base.Approval = &ChatApproval{ID: "same", Statement: "delete from b", Target: "database A"}
	v.updateSnapshot(Snapshot{Chat: base, ChatRequest: callback})
	v.input(ctx, nil, &tern.Action{ID: old})
	old = fmt.Sprintf("layer.chat-confirm-%d.foot.accept", v.chatApprovalGeneration)
	base.Approval = &ChatApproval{ID: "same", Statement: "delete from b", Target: "database B"}
	v.updateSnapshot(Snapshot{Chat: base, ChatRequest: callback})
	v.input(ctx, nil, &tern.Action{ID: old})
	old = fmt.Sprintf("layer.chat-confirm-%d.foot.accept", v.chatApprovalGeneration)
	base.ActiveID = "two"
	v.updateSnapshot(Snapshot{Chat: base, ChatRequest: callback})
	v.input(ctx, nil, &tern.Action{ID: old})
	if len(requests) != 0 {
		t.Fatalf("stale approval accepted: %#v", requests)
	}
}

func TestNativeChatDraftRetentionRecallAndGraphemes(t *testing.T) {
	ctx := context.Background()
	var requests []ChatRequest
	callback := func(_ context.Context, r ChatRequest) { requests = append(requests, r) }
	chat := ChatSnapshot{Enabled: true, ActiveID: "a", RunID: "run-a", Drafts: map[string]string{"a": "draft", "b": "other"}, PromptHistory: []string{"old prompt"}}
	v := newViewer(Snapshot{Chat: chat, ChatRequest: callback})
	v.openChat()
	v.input(ctx, nil, tern.Key{Name: "up"})
	if string(v.chatDraft) != "old prompt" {
		t.Fatal("prompt recall failed")
	}
	v.input(ctx, nil, tern.Key{Name: "down"})
	if string(v.chatDraft) != "draft" {
		t.Fatal("recall did not restore draft")
	}
	v.input(ctx, nil, tern.Key{Name: "enter", Ctrl: true})
	send := requests[len(requests)-1]
	if send.Action != "send" || send.ConversationID != "a" || send.RunID != "run-a" || string(v.chatDraft) != "draft" {
		t.Fatalf("send: %#v", send)
	}
	chat.SendRequestID, chat.SendError = send.RequestID, "rejected"
	v.updateSnapshot(Snapshot{Chat: chat, ChatRequest: callback})
	if string(v.chatDraft) != "draft" {
		t.Fatal("rejected send discarded draft")
	}
	chat.ActiveID = "b"
	v.updateSnapshot(Snapshot{Chat: chat, ChatRequest: callback})
	if string(v.chatDraft) != "other" {
		t.Fatal("wrong conversation draft")
	}
	chat.ActiveID = "a"
	v.updateSnapshot(Snapshot{Chat: chat, ChatRequest: callback})
	if string(v.chatDraft) != "draft" {
		t.Fatal("conversation draft lost")
	}
	v.chatDraft, v.chatCursor = []rune("A👩‍💻e\u0301"), len([]rune("A👩‍💻e\u0301"))
	v.input(ctx, nil, tern.Key{Name: "backspace"})
	if string(v.chatDraft) != "A👩‍💻" {
		t.Fatalf("split combining cluster: %q", string(v.chatDraft))
	}
	v.input(ctx, nil, tern.Key{Name: "backspace"})
	if string(v.chatDraft) != "A" {
		t.Fatalf("split emoji cluster: %q", string(v.chatDraft))
	}
}

func TestNativeChatApprovalTrapsNavigationUntilExplicitYes(t *testing.T) {
	ctx := context.Background()
	var requests []ChatRequest
	v := newViewer(Snapshot{Chat: ChatSnapshot{Enabled: true, Conversations: []ChatConversation{{ID: "history", Title: "Previous"}}, Approval: &ChatApproval{ID: "write", Statement: "update t set x=1"}}, ChatRequest: func(_ context.Context, request ChatRequest) { requests = append(requests, request) }})
	v.openChat()
	// The modal owns the keyboard: Tab, arrows and Enter never reach the
	// conversation controls behind it, and never approve by accident.
	v.input(ctx, nil, tern.Key{Name: "tab"})
	v.input(ctx, nil, tern.Key{Name: "down"})
	v.input(ctx, nil, tern.Key{Name: "enter"})
	if len(requests) != 0 {
		t.Fatalf("navigation approved a write: %#v", requests)
	}
	v.updateSnapshot(Snapshot{Chat: ChatSnapshot{Enabled: true, Busy: true, Approval: &ChatApproval{ID: "different", Statement: "delete from t"}}, ChatRequest: v.snapshot.ChatRequest})
	v.input(ctx, nil, tern.Key{Name: "enter"})
	if len(requests) != 0 {
		t.Fatalf("stale approval accepted by Enter: %#v", requests)
	}
	v.input(ctx, nil, tern.Key{Name: "y"})
	if len(requests) != 1 || requests[0].Action != "approve" || requests[0].ID != "different" {
		t.Fatalf("explicit approval: %#v", requests)
	}
}
