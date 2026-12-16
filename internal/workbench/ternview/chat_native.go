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

type nativeChatSlashArg struct {
	Value, Detail string
}

type nativeChatSlashSpec struct {
	Label, Detail string
	Icon          ui.IconName
	Args          []nativeChatSlashArg
}

type nativeChatSlashCommand struct {
	Label, Insert, Detail string
	Icon                  ui.IconName
	Leaf                  bool
}

func (v *viewer) chatSlashSpecs() []nativeChatSlashSpec {
	return []nativeChatSlashSpec{
		{Label: "/new", Detail: "Start a fresh conversation", Icon: ui.IconPlus},
		{Label: "/resume", Detail: "Resume a saved conversation", Icon: ui.IconHistory},
		{
			Label: "/yolo", Detail: "Set assistant writes: on or off", Icon: ui.IconWrench,
			Args: []nativeChatSlashArg{
				{Value: "on", Detail: "Run assistant writes without confirmation"},
				{Value: "off", Detail: "Require confirmation for assistant writes"},
			},
		},
		{
			Label: "/share", Detail: "Set visible result sharing: on or off", Icon: ui.IconShare,
			Args: []nativeChatSlashArg{
				{Value: "on", Detail: "Share visible results with the assistant"},
				{Value: "off", Detail: "Stop sharing visible results"},
			},
		},
	}
}

func (v *viewer) chatSlashMatches() []nativeChatSlashCommand {
	text := string(v.chatDraft)
	if v.focus != 10 || !strings.HasPrefix(text, "/") || strings.ContainsAny(text, "\t\r\n") {
		return nil
	}
	if v.chatSlashDismissed == text {
		return nil
	}
	specs := v.chatSlashSpecs()
	if index := strings.IndexByte(text, ' '); index >= 0 {
		command := text[:index]
		argPrefix := text[index+1:]
		if strings.ContainsAny(argPrefix, " \t") {
			return nil
		}
		matches := make([]nativeChatSlashCommand, 0, 2)
		for _, spec := range specs {
			if !strings.EqualFold(spec.Label, command) {
				continue
			}
			for _, arg := range spec.Args {
				if strings.HasPrefix(strings.ToLower(arg.Value), strings.ToLower(argPrefix)) {
					label := spec.Label + " " + arg.Value
					matches = append(matches, nativeChatSlashCommand{
						Label: label, Insert: label, Detail: arg.Detail, Icon: spec.Icon, Leaf: true,
					})
				}
			}
		}
		return matches
	}
	prefix := strings.ToLower(text)
	matches := make([]nativeChatSlashCommand, 0, len(specs))
	for _, spec := range specs {
		if !strings.HasPrefix(strings.ToLower(spec.Label), prefix) {
			continue
		}
		insert := spec.Label
		leaf := len(spec.Args) == 0
		if !leaf {
			insert += " "
		}
		matches = append(matches, nativeChatSlashCommand{
			Label: spec.Label, Insert: insert, Detail: spec.Detail, Icon: spec.Icon, Leaf: leaf,
		})
	}
	return matches
}

func (v *viewer) chatSlashExact(text string) bool {
	trimmed := strings.TrimSpace(text)
	for _, spec := range v.chatSlashSpecs() {
		if len(spec.Args) == 0 && strings.EqualFold(trimmed, spec.Label) {
			return true
		}
		for _, arg := range spec.Args {
			if strings.EqualFold(trimmed, spec.Label+" "+arg.Value) {
				return true
			}
		}
	}
	return false
}

func (v *viewer) chatSlashNeedsArgs(text string) bool {
	trimmed := strings.ToLower(strings.TrimSpace(text))
	for _, spec := range v.chatSlashSpecs() {
		if len(spec.Args) > 0 && strings.ToLower(spec.Label) == trimmed {
			return true
		}
	}
	return false
}

func (v *viewer) chatSlashSelection(matches []nativeChatSlashCommand) int {
	if len(matches) == 0 {
		return 0
	}
	return min(max(v.chatSlashIndex, 0), len(matches)-1)
}

func (v *viewer) chatSlashEdited() {
	v.chatSlashIndex = 0
	v.chatSlashDismissed = ""
}

func (v *viewer) dismissChatSlash() {
	v.chatSlashIndex = 0
	v.chatSlashDismissed = string(v.chatDraft)
}

func (v *viewer) acceptChatSlash(command nativeChatSlashCommand) {
	v.chatDraft = []rune(command.Insert)
	v.chatCursor = len(v.chatDraft)
	v.chatHistoryIndex = -1
	v.chatSlashIndex = 0
	if command.Leaf {
		v.chatSlashDismissed = command.Insert
	} else {
		v.chatSlashDismissed = ""
	}
}

func (v *viewer) chatSlashListID() string {
	if v.chatView && !v.narrow {
		return "main.chat.slash.list"
	}
	return "main.body.chat.slash.list"
}

func (v *viewer) chatSlashMenu() (ui.Card, bool) {
	matches := v.chatSlashMatches()
	if len(matches) == 0 {
		return ui.Card{}, false
	}
	list := ui.List{
		CommonWithoutMax: ui.CommonWithoutMax{Key: "list", Aria: "Slash commands"},
		Max:              ui.MaxLines(5),
	}
	for i, command := range matches {
		list.Children = append(list.Children, ui.Item{
			Common: ui.Common{Key: "item-" + strconv.Itoa(i)},
			Label:  ui.Spans(ui.Span{T: command.Label, S: "strong"}),
			Detail: ui.T(command.Detail),
			Icon:   command.Icon,
		})
	}
	list.Selected = v.chatSlashListID() + ".item-" + strconv.Itoa(v.chatSlashSelection(matches))
	return ui.Card{
		Common:   ui.Common{Key: "slash", Role: "chat-slash-menu"},
		Children: tern.Nodes{list},
	}, true
}

func chatSlashItemIndex(item string) (int, bool) {
	index := strings.LastIndex(item, ".item-")
	suffix := ""
	if index >= 0 {
		suffix = item[index+len(".item-"):]
	} else if strings.HasPrefix(item, "item-") {
		suffix = strings.TrimPrefix(item, "item-")
	} else {
		return 0, false
	}
	i, err := strconv.Atoi(suffix)
	return i, err == nil && i >= 0
}

func (v *viewer) chatVisible() bool {
	return v.snapshot.Chat.Enabled && !v.chatHidden
}

func (v *viewer) chatDockVisible() bool {
	return v.chatVisible() && !v.chatView
}

func (v *viewer) chatFocused() bool {
	return v.focus == 10 || v.focus == 11
}

// chatInputID is the rendered id of the composer input for the current
// layout: the dock nests under main.body, fullscreen sits directly in main.
func (v *viewer) chatInputID() string {
	if v.chatView && !v.narrow {
		return "main.chat.composer.body.input"
	}
	return "main.body.chat.composer.body.input"
}

// openChat focuses the docked assistant, showing it if hidden.
func (v *viewer) openChat() {
	if !v.snapshot.Chat.Enabled {
		return
	}
	v.chatHidden = false
	if v.narrow {
		v.narrowPane = narrowPaneChat
	}
	v.focus = 10
	id := v.chatInputID()
	v.focusRequest = &id
}

// toggleChat shows or hides the docked assistant and leaves fullscreen.
func (v *viewer) toggleChat() {
	if !v.snapshot.Chat.Enabled {
		return
	}
	if v.chatHidden {
		v.chatHidden = false
		return
	}
	v.chatHidden = true
	v.chatView = false
	if v.chatFocused() {
		v.focus = 0
	}
}

// toggleChatFullscreen expands the assistant pane to the full workspace or
// returns it to the right dock.
func (v *viewer) toggleChatFullscreen() {
	if !v.snapshot.Chat.Enabled {
		return
	}
	if v.chatHidden {
		v.chatHidden = false
	}
	if v.narrow {
		v.narrowPane = narrowPaneChat
		v.openChat()
		return
	}
	v.chatView = !v.chatView
	if v.chatView && !v.chatFocused() {
		v.focus = 10
	}
	if v.focus == 10 && v.chatVisible() {
		id := v.chatInputID()
		v.focusRequest = &id
	}
}

func (v *viewer) chatControls() []string {
	controls := []string{"main.chat.new", "main.chat.apply-sql", "main.chat.configure", "main.chat.clear", "main.chat.delete"}
	if !v.narrow {
		controls = append(controls, "main.chat.fullscreen")
	}
	if v.snapshot.Chat.Busy {
		controls = append(controls, "main.chat.cancel")
	}
	return append(controls, "main.chat.send")
}

func chatSelected(selected, id string) bool {
	return selected != "" && selected == "main.chat."+id
}

func chatControlButton(selected, id string, button ui.Button) ui.Button {
	button.Common.Key = id
	if chatSelected(selected, id) {
		button.Mark = ui.MarkPick
	}
	return button
}

func chatAssistantAvatar() ui.Avatar {
	return ui.Avatar{Common: ui.Common{Title: "Assistant"}, Variant: ui.AvatarSquare, Icon: ui.IconSparkle, Seed: "perk-workbench", Size: ui.SizeSM}
}

func chatActiveTitle(chat ChatSnapshot) string {
	for _, conversation := range chat.Conversations {
		if conversation.ID == chat.ActiveID && conversation.Title != "" {
			return conversation.Title
		}
	}
	return ""
}

func nativeChatSuggestions() []ui.Suggestion {
	return []ui.Suggestion{
		{ID: "show-tables", Text: "Show all tables", Detail: "List every table in the current database", Keys: []string{}},
		{ID: "explain-schema", Text: "Explain the schema", Detail: "Describe tables, columns and relationships", Keys: []string{}},
		{ID: "write-sql", Text: "Write a SQL query", Detail: "Turn a plain-language request into safe SQL", Keys: []string{}},
		{ID: "summarize-results", Text: "Summarize these results", Detail: "Explain the rows from the last query", Keys: []string{}},
	}
}

func chatSuggestionPrompt(id string) (string, bool) {
	for _, suggestion := range nativeChatSuggestions() {
		if suggestion.ID == id {
			return suggestion.Text, true
		}
	}
	return "", false
}

func (v *viewer) chatContent() ui.Col {
	selected := ""
	if v.focus == 11 {
		selected = v.chatControl
	}
	content := ui.Col{Common: ui.Common{Key: "chat", Role: "chat", Grow: 1}, Gap: ui.GapSM}
	content.Children = append(content.Children, v.chatHeader(selected))
	content.Children = append(content.Children, v.chatThread())
	if menu, ok := v.chatSlashMenu(); ok {
		content.Children = append(content.Children, menu)
	}
	content.Children = append(content.Children, v.chatComposer(selected))
	return content
}

func chatDockAction(selected, id, title string, icon ui.IconName) ui.Button {
	return chatControlButton(selected, id, ui.Button{
		Common:  ui.Common{Title: title, Aria: title},
		Icon:    icon,
		Size:    ui.SizeSM,
		Variant: ui.ButtonQuiet,
	})
}

func (v *viewer) chatHeader(selected string) ui.Row {
	chat := v.snapshot.Chat
	if !v.chatView || v.narrow {
		left := ui.Row{
			Common: ui.Common{Key: "brand"},
			Gap:    ui.GapXS,
			Align:  ui.AlignCenter,
			Children: tern.Nodes{
				paneTitle("Assistant", 4, v.chatFocused()),
			},
		}
		if chat.Busy {
			left.Children = append(left.Children, ui.Badge{Common: ui.Common{Key: "working", Tone: ui.TonePending}, Text: "Working"})
		}
		actions := ui.Row{
			Common: ui.Common{Key: "actions"},
			Gap:    ui.GapXS,
			Align:  ui.AlignCenter,
			Wrap:   true,
			Children: func() tern.Nodes {
				nodes := tern.Nodes{
					chatDockAction(selected, "new", "New conversation", ui.IconPlus),
					chatDockAction(selected, "apply-sql", "Apply latest SQL (Ctrl+A)", ui.IconCode),
					chatDockAction(selected, "configure", "AI setup", ui.IconSliders),
					chatDockAction(selected, "clear", "Clear chats (Ctrl+L)", ui.IconEraser),
					chatDockAction(selected, "delete", "Delete chat (Ctrl+D)", ui.IconTrash),
				}
				if !v.narrow {
					nodes = append(nodes, chatDockAction(selected, "fullscreen", "Fullscreen assistant (f)", ui.IconExpand))
				}
				return nodes
			}(),
		}
		return ui.Row{
			Common:   ui.Common{Key: "head", Role: "chat-head"},
			Justify:  ui.JustifyBetween,
			Align:    ui.AlignCenter,
			Gap:      ui.GapSM,
			Wrap:     true,
			Children: tern.Nodes{left, actions},
		}
	}
	subtitle := "Database copilot"
	if title := chatActiveTitle(chat); title != "" {
		subtitle = title
	}
	brand := ui.Row{
		Common: ui.Common{Key: "brand"},
		Gap:    ui.GapSM,
		Align:  ui.AlignCenter,
		Children: tern.Nodes{
			ui.Avatar{Common: ui.Common{Key: "avatar", Title: "Assistant"}, Variant: ui.AvatarSquare, Icon: ui.IconSparkle, Seed: "perk-workbench", Size: ui.SizeSM},
			ui.Col{
				Common: ui.Common{Key: "title"},
				Children: tern.Nodes{
					ui.Text{Spans: []ui.Span{{T: "Assistant", S: "strong"}}},
					ui.Text{Spans: []ui.Span{{T: subtitle, S: "muted"}}},
				},
			},
		},
	}
	if chat.Busy {
		brand.Children = append(brand.Children, ui.Badge{Common: ui.Common{Key: "working", Tone: ui.TonePending}, Text: "Working"})
	}
	actions := ui.Row{
		Common: ui.Common{Key: "actions"},
		Gap:    ui.GapXS,
		Align:  ui.AlignCenter,
		Wrap:   true,
		Children: tern.Nodes{
			chatControlButton(selected, "new", ui.Button{Text: "New", Icon: ui.IconPlus, Title: "New conversation"}),
			chatControlButton(selected, "apply-sql", ui.Button{Text: "Apply SQL", Icon: ui.IconCode, Keys: []string{"ctrl", "a"}, Variant: ui.ButtonQuiet}),
			chatControlButton(selected, "configure", ui.Button{Text: "AI setup", Icon: ui.IconSliders, Variant: ui.ButtonQuiet}),
			chatControlButton(selected, "clear", ui.Button{Text: "Clear chats", Icon: ui.IconEraser, Keys: []string{"ctrl", "l"}, Variant: ui.ButtonQuiet}),
			chatControlButton(selected, "delete", ui.Button{Text: "Delete chat", Icon: ui.IconTrash, Keys: []string{"ctrl", "d"}, Variant: ui.ButtonQuiet}),
			chatControlButton(selected, "fullscreen", ui.Button{Common: ui.Common{Title: "Exit fullscreen", Aria: "Exit fullscreen"}, Text: "Exit fullscreen", Icon: ui.IconShrink, Keys: []string{"f"}, Variant: ui.ButtonQuiet}),
		},
	}
	return ui.Row{
		Common:   ui.Common{Key: "head", Role: "chat-head"},
		Justify:  ui.JustifyBetween,
		Align:    ui.AlignCenter,
		Gap:      ui.GapSM,
		Children: tern.Nodes{brand, actions},
	}
}

func (v *viewer) chatResumeIndex() int {
	for i, conversation := range v.snapshot.Chat.Conversations {
		if conversation.ID == v.chatResumeID {
			return i
		}
	}
	return -1
}

func (v *viewer) selectChatResume(index int) bool {
	conversations := v.snapshot.Chat.Conversations
	if index < 0 || index >= len(conversations) || conversations[index].ID == v.chatResumeID {
		return false
	}
	v.chatResumeID = conversations[index].ID
	return true
}

func (v *viewer) moveChatResume(delta int) bool {
	count := len(v.snapshot.Chat.Conversations)
	if count == 0 {
		return false
	}
	index := v.chatResumeIndex()
	if index < 0 {
		index = 0
	} else {
		index = min(max(index+delta, 0), count-1)
	}
	return v.selectChatResume(index)
}

func (v *viewer) openChatResume() bool {
	if !v.chatVisible() {
		return false
	}
	v.chatResumeOpen = true
	v.chatResumeID = v.snapshot.Chat.ActiveID
	if v.chatResumeIndex() < 0 {
		if len(v.snapshot.Chat.Conversations) > 0 {
			v.chatResumeID = v.snapshot.Chat.Conversations[0].ID
		} else {
			v.chatResumeID = ""
		}
	}
	v.chatDraft = nil
	v.chatCursor = 0
	v.chatHistoryIndex = -1
	v.chatSlashEdited()
	return true
}

func (v *viewer) closeChatResume() {
	v.chatResumeOpen = false
	if v.chatVisible() && v.focus == 10 {
		id := v.chatInputID()
		v.focusRequest = &id
	}
}

func (v *viewer) resumeChat(ctx context.Context) bool {
	if !v.chatResumeOpen {
		return false
	}
	index := v.chatResumeIndex()
	if index < 0 {
		v.closeChatResume()
		return true
	}
	target := v.snapshot.Chat.Conversations[index].ID
	if target == v.snapshot.Chat.ActiveID {
		v.closeChatResume()
		return true
	}
	if v.chatSwitchPending != 0 || v.snapshot.Chat.Selecting || v.snapshot.ChatRequest == nil {
		return false
	}
	v.chatSwitchPending = chatRequestSequence.Add(1)
	v.closeChatResume()
	v.snapshot.ChatRequest(ctx, ChatRequest{Action: "select", ID: target, ConversationID: v.snapshot.Chat.ActiveID, RunID: v.snapshot.Chat.RunID, RequestID: v.chatSwitchPending})
	return true
}

func chatResumeItemIndex(item string, generation uint64) (int, bool) {
	prefix := fmt.Sprintf("layer.chat-resume.list.item-%d-", generation)
	index, ok := strings.CutPrefix(item, prefix)
	if !ok {
		return 0, false
	}
	i, err := strconv.Atoi(index)
	return i, err == nil && i >= 0
}

func (v *viewer) chatResumeOverlay() tern.Element {
	selected := v.chatResumeIndex()
	list := ui.List{
		CommonWithoutMax: ui.CommonWithoutMax{Key: "list", Aria: "Saved conversations"},
		Max:              ui.MaxLines(10),
		Empty:            ui.T("No saved conversations"),
	}
	for i, conversation := range v.snapshot.Chat.Conversations {
		title := conversation.Title
		if title == "" {
			title = "Untitled chat"
		}
		item := ui.Item{
			Common: ui.Common{Key: logActionKey("item", v.chatGeneration, i), Title: title},
			Label:  ui.T(title),
			Icon:   ui.IconMessage,
		}
		if conversation.Busy {
			item.Icon = ui.IconActivity
			item.Detail = ui.T("Working")
		}
		if conversation.ID == v.snapshot.Chat.ActiveID {
			item.Value = ui.T("Current")
		}
		list.Children = append(list.Children, item)
	}
	if selected >= 0 {
		list.Selected = "layer.chat-resume.list." + logActionKey("item", v.chatGeneration, selected)
	}
	resume := ui.Button{Common: ui.Common{Key: "resume"}, Text: "Resume", Icon: ui.IconHistory, Variant: ui.ButtonPrimary}
	if selected < 0 {
		resume.Disabled = ui.Because("No saved conversation selected")
	}
	foot := ui.Row{
		Common:  ui.Common{Key: "foot"},
		Gap:     ui.GapSM,
		Justify: ui.JustifyEnd,
		Children: tern.Nodes{
			ui.Button{Common: ui.Common{Key: "cancel"}, Text: "Cancel", Variant: ui.ButtonQuiet, Keys: []string{"escape"}},
			resume,
		},
	}
	return ui.Overlay{
		Common:   ui.Common{Key: "chat-resume", Role: "chat-resume-overlay"},
		Modal:    true,
		Size:     ui.SizeSM,
		Icon:     ui.IconHistory,
		Head:     ui.T("Resume conversation"),
		Foot:     foot,
		Children: tern.Nodes{list},
	}
}
func (v *viewer) chatThread() ui.Scroll {
	chat := v.snapshot.Chat
	live := chat.Busy || chat.Streaming != "" || chat.ToolActivity != ""
	lastAssistant := -1
	for i, message := range chat.Messages {
		if !strings.EqualFold(message.Role, "user") {
			lastAssistant = i
		}
	}
	var items []tern.Element
	lastRole := ""
	for i, message := range chat.Messages {
		role := "assistant"
		if strings.EqualFold(message.Role, "user") {
			role = "user"
		}
		side, author := ui.MessageStart, "Assistant"
		var avatar tern.Element
		if role == "user" {
			side, author = ui.MessageEnd, "You"
		} else {
			avatar = chatAssistantAvatar()
		}
		var actions []ui.IconAction
		if role == "assistant" {
			actions = []ui.IconAction{{Act: "copy", Title: "Copy message"}}
		}
		entry := ui.Message{
			CommonWithoutActions: ui.CommonWithoutActions{Key: fmt.Sprintf("message-%d", i)},
			Variant:              ui.MessageAuto,
			Side:                 side,
			Author:               author,
			Avatar:               avatar,
			Continued:            lastRole == role,
			Actions:              actions,
			Children:             []tern.Element{ui.Md{Text: message.Content}},
		}
		if role == "assistant" && i == lastAssistant && !live {
			entry.Reveal = ui.RevealAlways
		}
		items = append(items, entry)
		lastRole = role
	}
	if live {
		var body []tern.Element
		if chat.ToolActivity != "" {
			body = append(body, ui.Tool{
				CommonWithoutTitle: ui.CommonWithoutTitle{Key: "tool-activity"},
				Name:               "database",
				Title:              ui.T(chat.ToolActivity),
				Status:             ui.Running,
				Frame:              ui.FrameInline,
			})
		}
		if chat.Streaming != "" {
			body = append(body, ui.Md{Text: chat.Streaming, Stream: chat.Busy})
		}
		if len(body) == 0 {
			body = append(body, ui.Spinner{Common: ui.Common{Key: "thinking"}, Label: ui.T("Thinking…")})
		}
		items = append(items, ui.Message{
			CommonWithoutActions: ui.CommonWithoutActions{Key: "message-live"},
			Variant:              ui.MessageAuto,
			Side:                 ui.MessageStart,
			Author:               "Assistant",
			Avatar:               chatAssistantAvatar(),
			Continued:            lastRole == "assistant",
			Children:             body,
		})
		lastRole = "assistant"
	}
	if chat.Error != "" {
		items = append(items, ui.Message{
			CommonWithoutActions: ui.CommonWithoutActions{Key: "message-error"},
			Variant:              ui.MessageAuto,
			Side:                 ui.MessageStart,
			Author:               "Assistant",
			Avatar:               chatAssistantAvatar(),
			Continued:            lastRole == "assistant",
			Children: []tern.Element{ui.Tool{
				CommonWithoutTitle: ui.CommonWithoutTitle{Key: "error"},
				Name:               "x-circle",
				Title:              ui.T("Request failed"),
				Status:             ui.Errored,
				Children:           []tern.Element{ui.Text{Text: chat.Error}},
			}},
		})
	}
	var body tern.Element
	if len(items) == 0 {
		icon := ui.IconSparkle
		body = ui.Col{
			Common: ui.Common{Key: "empty", Role: "chat-empty", Grow: 1},
			Gap:    ui.GapLG,
			Align:  ui.AlignCenter,
			Children: tern.Nodes{
				ui.Empty{
					CommonWithoutTitle: ui.CommonWithoutTitle{Key: "welcome"},
					Icon:               &icon,
					Title:              ui.T("Ask about your database"),
					Text:               ui.T("Generate SQL, explain a schema, or inspect your query results."),
				},
				ui.Suggestions{Common: ui.Common{Key: "suggestions"}, Variant: v.chatSuggestionsVariant(), Items: nativeChatSuggestions()},
			},
		}
	} else {
		body = ui.Col{Common: ui.Common{Key: "list", Role: "chat-list"}, Children: items}
	}
	return ui.Scroll{
		Common:   ui.Common{Key: "messages", Role: "chat-messages", Grow: 1},
		Variant:  ui.ScrollBar,
		Stick:    ui.StickEnd,
		Children: tern.Nodes{body},
	}
}

func (v *viewer) chatSuggestionsVariant() ui.SuggestionsVariant {
	if v.chatView && !v.narrow {
		return ui.SuggestCards
	}
	return ui.SuggestRows
}

func (v *viewer) chatSendDisabled() (bool, string) {
	chat := v.snapshot.Chat
	switch {
	case v.snapshot.ChatRequest == nil:
		return true, "AI is not configured"
	case chat.Busy:
		return true, "Wait for the current reply"
	case chat.Selecting || v.chatSwitchPending != 0:
		return true, "Opening conversation…"
	case v.chatPendingID != 0:
		return true, "Sending…"
	case strings.TrimSpace(string(v.chatDraft)) == "":
		return true, "Type a message"
	}
	return false, ""
}

func (v *viewer) chatComposer(selected string) ui.Card {
	chat := v.snapshot.Chat
	cursor := len(utf16.Encode(v.chatDraft[:v.chatCursor]))
	fields := tern.Nodes{}
	if chat.SendError != "" {
		fields = append(fields, ui.Text{Spans: []ui.Span{{T: "Message not sent: " + chat.SendError, S: "error"}}})
	}
	if chat.SwitchError != "" {
		fields = append(fields, ui.Text{Spans: []ui.Span{{T: "Conversation not opened: " + chat.SwitchError, S: "error"}}})
	}
	placeholder := "Ask about your database, or type / for commands"
	if !v.chatView || v.narrow {
		placeholder = "Ask about your database…"
	}
	fields = append(fields, ui.Editor{
		Common: ui.Common{Key: "input", Aria: "Assistant message", Role: "chat-input"},
		Field: ui.Field{
			Text:        string(v.chatDraft),
			Cursor:      &cursor,
			Placeholder: ui.T(placeholder),
		},
		MaxLines: 6,
	})
	actions := tern.Nodes{}
	if chat.Busy {
		actions = append(actions, chatControlButton(selected, "cancel", ui.Button{Text: "Cancel", Icon: ui.IconStop, Keys: []string{"ctrl", "c"}, Variant: ui.ButtonQuiet}))
	}
	send := chatControlButton(selected, "send", ui.Button{Text: "Send", Icon: ui.IconSend, Keys: []string{"ctrl", "enter"}, Variant: ui.ButtonPrimary})
	if disabled, reason := v.chatSendDisabled(); disabled {
		send.Disabled = ui.Because(reason)
	}
	actions = append(actions, send)
	fields = append(fields, ui.Row{
		Common:   ui.Common{Key: "actions"},
		Justify:  ui.JustifyEnd,
		Align:    ui.AlignCenter,
		Gap:      ui.GapSM,
		Children: actions,
	})
	return ui.Card{
		Common: ui.Common{Key: "composer", Role: "chat-composer"},
		Children: tern.Nodes{ui.Col{
			Common:   ui.Common{Key: "body"},
			Gap:      ui.GapSM,
			Children: fields,
		}},
	}
}

func (v *viewer) chatSend(ctx context.Context) bool {
	text := string(v.chatDraft)
	if strings.EqualFold(strings.TrimSpace(text), "/resume") {
		return v.openChatResume()
	}
	if disabled, _ := v.chatSendDisabled(); disabled {
		return false
	}
	v.chatPendingID = chatRequestSequence.Add(1)
	v.chatPendingConversation = v.snapshot.Chat.ActiveID
	v.chatPendingEdited = false
	v.snapshot.ChatRequest(ctx, ChatRequest{Action: "send", Text: text, ConversationID: v.snapshot.Chat.ActiveID, RunID: v.snapshot.Chat.RunID, RequestID: v.chatPendingID})
	return true
}

func (v *viewer) chatAction(ctx context.Context, id string) bool {
	if id == "main.chat.fullscreen" {
		if !v.snapshot.Chat.Enabled {
			return false
		}
		v.toggleChatFullscreen()
		return true
	}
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
	v.chatSlashEdited()
	return true
}

func (v *viewer) editChat(e *tern.Edit) bool {
	if !v.chatVisible() || e.Len != len(utf16.Encode(v.chatDraft)) {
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
	v.chatSlashEdited()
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
	if v.focus != 11 {
		if matches := v.chatSlashMatches(); len(matches) > 0 {
			selected := v.chatSlashSelection(matches)
			switch {
			case key.Is("escape"):
				v.dismissChatSlash()
				return true
			case key.Is("up"), key.Is("ctrl+k"):
				v.chatSlashIndex = (selected - 1 + len(matches)) % len(matches)
				return true
			case key.Is("down"), key.Is("ctrl+j"):
				v.chatSlashIndex = (selected + 1) % len(matches)
				return true
			case key.Is("tab"):
				v.acceptChatSlash(matches[selected])
				return true
			case key.Is("enter"):
				command := matches[selected]
				exact := strings.EqualFold(strings.TrimSpace(string(v.chatDraft)), command.Insert)
				v.acceptChatSlash(command)
				if !exact {
					return true
				}
				if strings.EqualFold(command.Insert, "/resume") {
					return v.openChatResume()
				}
				return v.chatSend(ctx)
			}
		}
	}
	if v.focus == 10 && key.Is("enter") {
		text := string(v.chatDraft)
		if v.chatSlashExact(text) {
			v.dismissChatSlash()
			if strings.EqualFold(strings.TrimSpace(text), "/resume") {
				return v.openChatResume()
			}
			return v.chatSend(ctx)
		}
		if v.chatSlashNeedsArgs(text) {
			v.chatDraft = []rune(strings.TrimSpace(text) + " ")
			v.chatCursor = len(v.chatDraft)
			v.chatHistoryIndex = -1
			v.chatSlashEdited()
			return true
		}
	}
	if v.focus == 11 {
		controls := v.chatControls()
		index := slices.Index(controls, v.chatControl)
		switch {
		case key.Is("escape"):
			v.chatView, v.focus = false, 0
		case key.Is("tab"), key.Is("shift+tab"):
			if v.chatView {
				v.focus = 10
			} else {
				return v.key(key)
			}
		case key.Is("f"):
			v.toggleChatFullscreen()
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
		if v.chatView {
			v.focus, v.chatControl = 11, "main.chat.new"
		} else {
			return v.key(key)
		}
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
			v.chatSlashEdited()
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
			v.chatSlashEdited()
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
	v.chatSlashEdited()
	inserted := []rune(text)
	v.chatDraft = append(v.chatDraft, make([]rune, len(inserted))...)
	copy(v.chatDraft[v.chatCursor+len(inserted):], v.chatDraft[v.chatCursor:len(v.chatDraft)-len(inserted)])
	copy(v.chatDraft[v.chatCursor:], inserted)
	v.chatCursor += len(inserted)
}
