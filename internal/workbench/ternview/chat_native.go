package ternview

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/rivo/uniseg"

	"github.com/stencil-hq/tern-sdk/go/tern"
	"github.com/stencil-hq/tern-sdk/go/tern/el"
	"github.com/stencil-hq/tern-sdk/go/tern/ui"
)

// ChatSnapshot is the authoritative state of the visible assistant conversation.
type ChatSnapshot struct {
	Enabled                 bool
	Messages                []ChatMessage
	Streaming, ToolActivity string
	Busy                    bool
	Conversations           []ChatConversation
	ActiveID                string
	RunID                   string
	PromptHistory           []string
	Drafts                  map[string]string
	SendRequestID           uint64
	SendAccepted            bool
	SendConversationID      string
	SendError               string
	SwitchRequestID         uint64
	SwitchError             string
	Selecting               bool
	Approval                *ChatApproval
	Error                   string
}

type ChatMessage struct{ Role, Content string }
type ChatConversation struct {
	ID, Title string
	Busy      bool
}
type ChatApproval struct{ ID, Statement, Target string }
type ChatRequest struct {
	Action, Text, ID, ConversationID, RunID string
	RequestID                               uint64
}

// AIProviderConfig is one provider endpoint and its model list.
type AIProviderConfig struct {
	ID, Name, API, BaseURL, APIKey string
	Models                         []string
	ModelAPIs                      map[string]string
}

// AIRoleConfig is one routed assistant role.
type AIRoleConfig struct {
	ID, Name, Provider, Model, SystemPrompt string
}

// AISettings is the user-layer AI configuration edited by the native CRUD UI.
type AISettings struct {
	Providers []AIProviderConfig
	Roles     []AIRoleConfig
}

var chatRequestSequence atomic.Uint64

func (v *viewer) openChat() {
	v.chatView, v.notificationsOpen, v.browseView, v.results, v.logView = true, false, false, false, false
	v.focus = 10
}

func (v *viewer) chatControls() []string {
	controls := []string{"main.chat.new", "main.chat.apply-sql", "main.chat.configure", "main.chat.clear", "main.chat.delete"}
	for i := range v.snapshot.Chat.Conversations {
		controls = append(controls, "main.chat."+logActionKey("conversation", v.chatGeneration, i))
	}
	if v.snapshot.Chat.Busy {
		controls = append(controls, "main.chat.cancel")
	}
	return append(controls, "main.chat.send")
}

func labelControl(selected, id, text string) string {
	if selected == "main.chat."+id {
		return "▶ " + text
	}
	return text
}

func (v *viewer) chatContent() el.Div {
	chat := v.snapshot.Chat
	selected := ""
	if v.focus == 11 {
		selected = v.chatControl
	}
	label := func(id, text string) string {
		if selected == "main.chat."+id {
			return "▶ " + text
		}
		return text
	}
	content := el.Div{Common: ui.Common{Key: "chat"}}
	content.Children = append(content.Children,
		ui.Text{Text: "Assistant"},
		ui.Button{Common: ui.Common{Key: "new"}, Text: label("new", "New conversation")},
		ui.Row{Gap: ui.GapSM, Wrap: true, Children: tern.Nodes{
			compactButton(ui.Button{Common: ui.Common{Key: "apply-sql"}, Text: label("apply-sql", "Apply SQL"), Keys: []string{"ctrl", "a"}}),
			compactButton(ui.Button{Common: ui.Common{Key: "configure"}, Text: label("configure", "AI setup")}),
			compactButton(ui.Button{Common: ui.Common{Key: "clear"}, Text: label("clear", "Clear chats"), Keys: []string{"ctrl", "l"}}),
			compactButton(ui.Button{Common: ui.Common{Key: "delete"}, Text: label("delete", "Delete chat"), Keys: []string{"ctrl", "d"}}),
		}})
	for i, conversation := range chat.Conversations {
		label := conversation.Title
		if conversation.ID == chat.ActiveID {
			label = "Current: " + label
		}
		if conversation.Busy {
			label += " (running)"
		}
		key := logActionKey("conversation", v.chatGeneration, i)
		content.Children = append(content.Children, ui.Button{Common: ui.Common{Key: key}, Text: labelControl(selected, key, label)})
	}
	for _, message := range chat.Messages {
		content.Children = append(content.Children, ui.Text{Spans: []ui.Span{{T: message.Role + ":", S: "muted"}}})
		content.Children = append(content.Children, renderChatMarkdown(message.Content)...)
	}
	if chat.Streaming != "" {
		content.Children = append(content.Children, ui.Text{Spans: []ui.Span{{T: "Assistant:", S: "muted"}}})
		content.Children = append(content.Children, renderChatMarkdown(chat.Streaming)...)
	}
	if chat.ToolActivity != "" {
		content.Children = append(content.Children, ui.Text{Text: "Tool: " + chat.ToolActivity})
	}
	if chat.Error != "" {
		content.Children = append(content.Children, ui.Text{Text: "Error: " + chat.Error})
	}
	if chat.SendError != "" {
		content.Children = append(content.Children, ui.Text{Text: "Message not sent: " + chat.SendError})
	}
	if chat.SwitchError != "" {
		content.Children = append(content.Children, ui.Text{Text: "Conversation not opened: " + chat.SwitchError})
	}
	if chat.Busy {
		content.Children = append(content.Children, ui.Text{Text: "Assistant is working…"}, ui.Button{Common: ui.Common{Key: "cancel"}, Text: label("cancel", "Cancel assistant")})
	}
	cursor := len(utf16.Encode(v.chatDraft[:v.chatCursor]))
	content.Children = append(content.Children,
		ui.Editor{Common: ui.Common{Key: "input", Aria: "Assistant message"}, Field: ui.Field{Text: string(v.chatDraft), Cursor: &cursor, Placeholder: ui.T("Message assistant")}, MaxLines: 6},
		ui.Button{Common: ui.Common{Key: "send"}, Text: label("send", "Send message (Ctrl+Enter)")},
		ui.Text{Text: "Ctrl+Enter: send · Ctrl+C: cancel assistant · Ctrl+A: apply SQL · Ctrl+L/Ctrl+D: clear/delete chat · Tab: controls · Esc: return to query"},
		ui.Text{Spans: []ui.Span{{T: "Slash commands: /new · /history · /yolo-on|/yolo-off · /share-results|/unshare-results", S: "muted"}}})
	return content
}

func (v *viewer) chatSend(ctx context.Context) bool {
	if v.snapshot.ChatRequest == nil || v.snapshot.Chat.Busy || v.snapshot.Chat.Selecting || v.chatSwitchPending != 0 || v.chatPendingID != 0 || strings.TrimSpace(string(v.chatDraft)) == "" {
		return false
	}
	text := string(v.chatDraft)
	v.chatPendingID = chatRequestSequence.Add(1)
	v.chatPendingConversation = v.snapshot.Chat.ActiveID
	v.chatPendingEdited = false
	v.snapshot.ChatRequest(ctx, ChatRequest{Action: "send", Text: text, ConversationID: v.snapshot.Chat.ActiveID, RunID: v.snapshot.Chat.RunID, RequestID: v.chatPendingID})
	return true
}

func (v *viewer) chatAction(ctx context.Context, id string) bool {
	if v.snapshot.ChatRequest == nil {
		return false
	}
	switch id {
	case "main.chat.send":
		return v.chatSend(ctx)
	case "main.chat.cancel":
		if !v.snapshot.Chat.Busy {
			return false
		}
		v.snapshot.ChatRequest(ctx, ChatRequest{Action: "cancel", ConversationID: v.snapshot.Chat.ActiveID, RunID: v.snapshot.Chat.RunID})
		return true
	case "main.chat.apply-sql":
		v.snapshot.ChatRequest(ctx, ChatRequest{Action: "apply-sql", ConversationID: v.snapshot.Chat.ActiveID, RunID: v.snapshot.Chat.RunID})
		return true
	case "main.chat.configure":
		v.openAISettings()
		return true
	case "main.chat.clear":
		v.snapshot.ChatRequest(ctx, ChatRequest{Action: "clear", ConversationID: v.snapshot.Chat.ActiveID, RunID: v.snapshot.Chat.RunID})
		return true
	case "main.chat.delete":
		v.snapshot.ChatRequest(ctx, ChatRequest{Action: "delete", ID: v.snapshot.Chat.ActiveID, ConversationID: v.snapshot.Chat.ActiveID, RunID: v.snapshot.Chat.RunID})
		return true
	case "main.chat.new":
		if v.chatSwitchPending != 0 || v.snapshot.Chat.Selecting {
			return false
		}
		v.chatSwitchPending = chatRequestSequence.Add(1)
		v.snapshot.ChatRequest(ctx, ChatRequest{Action: "new", ConversationID: v.snapshot.Chat.ActiveID, RunID: v.snapshot.Chat.RunID, RequestID: v.chatSwitchPending})
		return true
	case v.chatConfirmID("accept"), v.chatConfirmID("cancel"):
		if v.snapshot.Chat.Approval == nil || v.chatApprovalHandled {
			return false
		}
		action := "approve"
		if strings.HasSuffix(id, ".cancel") {
			action = "reject"
		}
		v.chatApprovalHandled = true
		v.snapshot.ChatRequest(ctx, ChatRequest{Action: action, ID: v.snapshot.Chat.Approval.ID})
		return true
	}
	prefix := fmt.Sprintf("main.chat.conversation-%d-", v.chatGeneration)
	if index, ok := strings.CutPrefix(id, prefix); ok {
		i, err := strconv.Atoi(index)
		if err == nil && i >= 0 && i < len(v.snapshot.Chat.Conversations) {
			if v.chatSwitchPending != 0 || v.snapshot.Chat.Selecting {
				return false
			}
			target := v.snapshot.Chat.Conversations[i].ID
			if target == v.snapshot.Chat.ActiveID {
				return false
			}
			v.chatSwitchPending = chatRequestSequence.Add(1)
			v.snapshot.ChatRequest(ctx, ChatRequest{Action: "select", ID: target, ConversationID: v.snapshot.Chat.ActiveID, RunID: v.snapshot.Chat.RunID, RequestID: v.chatSwitchPending})
			return true
		}
	}
	return false
}

func (v *viewer) saveChatDraft(ctx context.Context) {
	text, id := string(v.chatDraft), v.snapshot.Chat.ActiveID
	v.chatDrafts[id] = text
	if v.snapshot.ChatRequest != nil {
		var requestID uint64
		if v.chatPendingID != 0 && id == v.chatPendingConversation {
			requestID = v.chatPendingID
			v.chatPendingEdited = true
		}
		v.snapshot.ChatRequest(ctx, ChatRequest{Action: "draft", Text: text, ConversationID: id, RequestID: requestID})
	}
}

func chatBoundary(text []rune, cursor int, next bool) int {
	g := uniseg.NewGraphemes(string(text))
	offset, previous := 0, 0
	for g.Next() {
		offset += utf8.RuneCountInString(g.Str())
		if offset >= cursor {
			if next && offset == cursor && g.Next() {
				return offset + utf8.RuneCountInString(g.Str())
			}
			if next {
				return offset
			}
			return previous
		}
		previous = offset
	}
	return len(text)
}

func (v *viewer) recallChat(older bool) bool {
	history := v.snapshot.Chat.PromptHistory
	if len(history) == 0 {
		return false
	}
	if older {
		if v.chatHistoryIndex < 0 {
			v.chatHistoryDraft = string(v.chatDraft)
		}
		v.chatHistoryIndex = min(len(history)-1, v.chatHistoryIndex+1)
	} else {
		if v.chatHistoryIndex < 0 {
			return false
		}
		v.chatHistoryIndex--
	}
	text := v.chatHistoryDraft
	if v.chatHistoryIndex >= 0 {
		text = history[v.chatHistoryIndex]
	}
	v.chatDraft = []rune(text)
	v.chatCursor = len(v.chatDraft)
	return true
}

func (v *viewer) editChat(e *tern.Edit) bool {
	if !v.chatView || e.Len != len(utf16.Encode(v.chatDraft)) {
		return false
	}
	from, ok := runeOffset(v.chatDraft, e.From)
	if !ok {
		return false
	}
	to, ok := runeOffset(v.chatDraft, e.To)
	if !ok || to < from {
		return false
	}
	next := append(append(append([]rune(nil), v.chatDraft[:from]...), []rune(e.Text)...), v.chatDraft[to:]...)
	cursor, ok := runeOffset(next, e.Cursor)
	if !ok {
		return false
	}
	v.chatDraft, v.chatCursor, v.focus = next, cursor, 10
	return true
}

func (v *viewer) chatConfirmID(button string) string {
	return fmt.Sprintf("layer.chat-confirm-%d.foot.%s", v.chatApprovalGeneration, button)
}

func (v *viewer) chatKey(ctx context.Context, key tern.Key) bool {
	if v.snapshot.Chat.Approval != nil && !v.chatApprovalHandled {
		switch {
		case key.Is("escape"), key.Is("n"):
			return v.chatAction(ctx, v.chatConfirmID("cancel"))
		case key.Is("y"):
			return v.chatAction(ctx, v.chatConfirmID("accept"))
		}
		return false
	}
	switch {
	case key.Is("ctrl+a"):
		return v.chatAction(ctx, "main.chat.apply-sql")
	case key.Is("ctrl+l"):
		return v.chatAction(ctx, "main.chat.clear")
	case key.Is("ctrl+d"):
		return v.chatAction(ctx, "main.chat.delete")
	}
	if v.focus == 11 {
		controls := v.chatControls()
		index := slices.Index(controls, v.chatControl)
		switch {
		case key.Is("escape"):
			v.chatView, v.focus = false, 0
		case key.Is("tab"), key.Is("shift+tab"):
			v.focus = 10
		case key.Is("up"), key.Is("left"):
			if index < 0 {
				v.chatControl = controls[len(controls)-1]
			} else {
				v.chatControl = controls[max(0, index-1)]
			}
		case key.Is("down"), key.Is("right"):
			v.chatControl = controls[min(len(controls)-1, index+1)]
		case key.Is("enter"), key.Is("space"):
			if index < 0 {
				return false
			}
			return v.chatAction(ctx, v.chatControl)
		case key.Is("ctrl+c"):
			return v.chatAction(ctx, "main.chat.cancel")
		default:
			return false
		}
		return true
	}
	switch {
	case key.Is("ctrl+enter"):
		return v.chatSend(ctx)
	case key.Is("ctrl+c"):
		return v.chatAction(ctx, "main.chat.cancel")
	case key.Is("escape"):
		v.chatView, v.focus = false, 0
		return true
	case key.Is("tab"), key.Is("shift+tab"):
		v.focus, v.chatControl = 11, "main.chat.new"
		return true
	case key.Is("left"):
		v.chatCursor = chatBoundary(v.chatDraft, v.chatCursor, false)
	case key.Is("right"):
		v.chatCursor = chatBoundary(v.chatDraft, v.chatCursor, true)
	case key.Is("up"), key.Is("down"):
		start := v.chatCursor
		for start > 0 && v.chatDraft[start-1] != '\n' {
			start--
		}
		column := v.chatCursor - start
		if key.Is("up") {
			if start == 0 {
				return v.recallChat(true)
			}
			start--
			for start > 0 && v.chatDraft[start-1] != '\n' {
				start--
			}
		} else {
			end := v.chatCursor
			for end < len(v.chatDraft) && v.chatDraft[end] != '\n' {
				end++
			}
			if end == len(v.chatDraft) {
				return v.recallChat(false)
			}
			start = end + 1
		}
		end := start
		for end < len(v.chatDraft) && v.chatDraft[end] != '\n' {
			end++
		}
		v.chatCursor = min(start+column, end)
	case key.Is("home"):
		v.chatCursor = 0
	case key.Is("end"), key.Is("ctrl+e"):
		v.chatCursor = len(v.chatDraft)
	case key.Is("backspace"):
		if v.chatCursor > 0 {
			start := chatBoundary(v.chatDraft, v.chatCursor, false)
			end := v.chatCursor
			if chatBoundary(v.chatDraft, start, true) != end {
				end = chatBoundary(v.chatDraft, end, true)
			}
			v.chatDraft = append(v.chatDraft[:start], v.chatDraft[end:]...)
			v.chatCursor = start
			v.chatHistoryIndex = -1
		}
	case key.Is("delete"):
		if v.chatCursor < len(v.chatDraft) {
			end := chatBoundary(v.chatDraft, v.chatCursor, true)
			start := v.chatCursor
			if start > 0 {
				previous := chatBoundary(v.chatDraft, start, false)
				if chatBoundary(v.chatDraft, previous, true) != start {
					start = previous
				}
			}
			v.chatDraft = append(v.chatDraft[:start], v.chatDraft[end:]...)
			v.chatCursor = start
			v.chatHistoryIndex = -1
		}
	case key.Is("enter"):
		v.insertChat("\n")
	case key.Name == "paste" || key.Text != "" && !key.Ctrl && !key.Alt && !key.Meta:
		v.insertChat(key.Text)
	default:
		return false
	}
	return true
}

func (v *viewer) insertChat(text string) {
	v.chatHistoryIndex = -1
	inserted := []rune(text)
	v.chatDraft = append(v.chatDraft, make([]rune, len(inserted))...)
	copy(v.chatDraft[v.chatCursor+len(inserted):], v.chatDraft[v.chatCursor:len(v.chatDraft)-len(inserted)])
	copy(v.chatDraft[v.chatCursor:], inserted)
	v.chatCursor += len(inserted)
}
